package execution

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/stretchr/testify/require"
)

// responsesLoopback answers the Responses wire API: the first request calls
// the pass grade tool and later requests end the turn.
func responsesLoopback(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, io.LimitReader(r.Body, 4<<20)); err != nil {
			t.Errorf("reading local model request: %v", err)
		}
		if r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected local model path %q", r.URL.Path)
		}
		count := requests.Add(1)
		output := `[{"type":"message","id":"msg_final","role":"assistant","status":"completed","content":[{"type":"output_text","text":"done","annotations":[]}]}]`
		if count == 1 {
			output = `[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"set_waza_grade_pass","arguments":"{}","status":"completed"}]`
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := fmt.Fprintf(w, `{"id":"resp_%d","object":"response","created_at":1765000000,"model":"gpt-4.1","status":"completed","output":%s,"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15}}`, count, output); err != nil {
			t.Errorf("writing local model response: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func runtimeGapExecutor(cache string) *EvidenceJudgeExecutor {
	executor := NewEvidenceJudgeExecutor()
	executor.newDirs = func() (*evidenceJudgeDirs, error) {
		return createEvidenceJudgeDirs(filepath.Join(cache, "waza-evidence-judges"))
	}
	return executor
}

func runtimeGapRequest(callbacks *atomic.Int32) *ExecutionRequest {
	req := evidenceJudgeTestRequest()
	req.ModelID, req.ReasoningEffort = "gpt-4.1", ""
	req.Tools[0].Handler = func(copilot.ToolInvocation) (copilot.ToolResult, error) {
		callbacks.Add(1)
		return copilot.ToolResult{ResultType: "success", TextResultForLLM: "grade accepted"}, nil
	}
	return req
}

// testRuntimeResponsesProviderTag reproduces the provider-only serverTools tag
// with the pinned runtime: on the Responses wire it tags the assistant message
// that requests the grade tool with only its provider. The judge must accept
// that grade instead of ending judge_policy_denied.
func testRuntimeResponsesProviderTag(t *testing.T, cache string) {
	server, requests := responsesLoopback(t)
	t.Setenv("COPILOT_BASE_URL", server.URL+"/v1")
	t.Setenv("COPILOT_WIRE_API", "responses")
	var callbacks atomic.Int32
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	resp, err := runtimeGapExecutor(cache).Execute(ctx, runtimeGapRequest(&callbacks))
	require.NoError(t, err, "denials: %+v", resp.ToolPolicyDenials)
	require.True(t, resp.Success)
	require.Empty(t, resp.ToolPolicyDenials)
	require.EqualValues(t, 1, callbacks.Load())
	require.Positive(t, requests.Load(), "must exercise the actual Responses wire")
	tagged := 0
	for _, event := range copilotevents.ToSDK(resp.Events) {
		if message, ok := event.Data.(*copilot.AssistantMessageData); ok && message.ServerTools != nil {
			require.Equal(t, "openai-responses", message.ServerTools.Provider)
			require.False(t, evidenceJudgeServerToolsUsed(message.ServerTools), "the runtime tag carries no server-tool payload")
			tagged++
		}
	}
	require.Positive(t, tagged, "the pinned runtime must emit the provider-only tag this control depends on")
}

// testRuntimeEmbeddedSelection runs the real judge while the actor pins a
// different COPILOT_CLI_PATH. Without the opt-in the judge refuses before
// launch; with WAZA_EVIDENCE_JUDGE_CLI=embedded it grades on the embedded runtime.
func testRuntimeEmbeddedSelection(t *testing.T, cache string) {
	actorCLI, err := os.Executable()
	require.NoError(t, err)
	server, requests := responsesLoopback(t)
	t.Setenv("COPILOT_BASE_URL", server.URL+"/v1")
	t.Setenv("COPILOT_WIRE_API", "responses")
	t.Setenv("COPILOT_CLI_PATH", actorCLI)

	t.Setenv(evidenceJudgeCLIEnv, "")
	var refused atomic.Int32
	_, err = runtimeGapExecutor(cache).Execute(t.Context(), runtimeGapRequest(&refused))
	require.ErrorContains(t, err, "override is unsupported")
	require.Zero(t, requests.Load(), "a refused runtime must not reach the model")

	t.Setenv(evidenceJudgeCLIEnv, "embedded")
	var callbacks atomic.Int32
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	resp, err := runtimeGapExecutor(cache).Execute(ctx, runtimeGapRequest(&callbacks))
	require.NoError(t, err, "denials: %+v", resp.ToolPolicyDenials)
	require.True(t, resp.Success)
	require.EqualValues(t, 1, callbacks.Load())
	require.Positive(t, requests.Load(), "the embedded runtime must actually run the judgement")
}

// testRuntimeReceivesGitHubHost starts the pinned runtime with the judge's
// hosted-token environment and a reserved, unresolvable host. The runtime must
// validate the token against that host rather than github.com.
func testRuntimeReceivesGitHubHost(t *testing.T, cache string) {
	clearCustomProviderEnv(t)
	t.Setenv("COPILOT_GH_HOST", "example.invalid")
	t.Setenv("GH_HOST", "")
	cli, err := evidenceJudgeEmbeddedPath()
	require.NoError(t, err)
	dirs, err := createEvidenceJudgeDirs(filepath.Join(cache, "waza-evidence-judges"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, dirs.close()) })
	const token = "synthetic-ghe-token"
	no := false
	client := newEvidenceJudgeClient(&copilot.ClientOptions{
		Runtime: copilot.SpawnedStdioConnection{Path: cli, Env: evidenceJudgeRuntimeEnv(dirs, token),
			WorkingDirectory: dirs.work, BaseDirectory: dirs.base},
		Mode:   copilot.ModeEmpty,
		GitHub: copilot.ClientGitHubOptions{Token: token, UseLoggedInUser: &no},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	require.NoError(t, client.Start(ctx))
	t.Cleanup(func() { require.NoError(t, client.Stop()) })
	owned, ok := client.(*evidenceJudgeOwnedClient)
	require.True(t, ok)
	auth, err := owned.inner.RPC.Account.GetCurrentAuth(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, auth.AuthErrors, "a synthetic token cannot authenticate")
	joined := strings.Join(auth.AuthErrors, "\n")
	require.Contains(t, joined, "api.example.invalid", "the runtime must use the forwarded host")
	require.NotContains(t, joined, "Bad credentials", "the token must not be sent to github.com")
}
