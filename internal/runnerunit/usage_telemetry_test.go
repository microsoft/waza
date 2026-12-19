package runnerunit

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/executionattempt"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/privacyseed"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/require"
)

// startUsageCollector activates usage telemetry against a local fake collector
// and returns a func that flushes and reports the received events.
func startUsageCollector(t *testing.T) func() []map[string]any {
	t.Helper()
	var mu sync.Mutex
	var events []map[string]any
	collector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&event))
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(collector.Close)
	t.Cleanup(usagetelemetry.OverrideActivationForTesting(collector.URL, collector.Client(), true, false))
	policy := usagetelemetry.Resolve(usagetelemetry.Inputs{Getenv: func(string) string { return "" },
		SettingsPath: filepath.Join(t.TempDir(), "telemetry.json"), WorkDir: t.TempDir()})
	require.True(t, policy.Enabled, "%v", policy.Reasons)
	usagetelemetry.Start(policy, "1.0.0")
	t.Cleanup(func() { usagetelemetry.Shutdown(0) })
	return func() []map[string]any {
		usagetelemetry.Shutdown(5 * time.Second)
		mu.Lock()
		defer mu.Unlock()
		return events
	}
}

func TestRunnerUnitCountsOneUsageExecutionPerAdmittedUnit(t *testing.T) {
	flush := startUsageCollector(t)

	service := NewService(func(cfg models.Config) (execution.AgentEngine, error) {
		return execution.NewMockEngine(cfg.ModelID), nil
	})
	request := fixture(t)
	require.Equal(t, "completed", service.Run(t.Context(), wire(t, request)).Status)
	request.Selection.Task = "neighbor"
	require.Equal(t, "rejected", service.Run(t.Context(), wire(t, request)).Status)
	events := flush()

	require.Len(t, events, 1, "admission rejections are not executions")
	require.Equal(t, "execution_completed", events[0]["event"])
	require.Equal(t, "runner_unit", events[0]["surface"])
	require.Equal(t, "mock", events[0]["execution_mode"])
	require.Equal(t, "passed", events[0]["outcome"])
	require.Equal(t, "1", events[0]["task_count_bucket"])
}

func TestClassifyFailureAdmitsOnlyOneExactTypedDiagnostic(t *testing.T) {
	diag := func(stage execution.DiagnosticStage, code execution.DiagnosticCode) error {
		return &execution.DiagnosticError{Diagnostic: execution.ExecutionDiagnostic{Stage: stage, Code: code, SessionID: "secret-session"}}
	}
	auth := diag(execution.StageInitialize, execution.CodeAuth)
	send := diag(execution.StageExecute, execution.CodeSend)
	cases := map[string]struct {
		err  error
		want usagetelemetry.ErrorCode
	}{
		"nil":                          {nil, usagetelemetry.NoErrorCode},
		"untyped text naming a code":   {errors.New("initialize: auth_failed"), usagetelemetry.NoErrorCode},
		"admitted":                     {auth, usagetelemetry.ErrorCopilotAuthFailed},
		"wrapped":                      {fmt.Errorf("local runner execution: %w", send), usagetelemetry.ErrorCopilotSessionSendFailed},
		"joined duplicate":             {errors.Join(auth, fmt.Errorf("again: %w", auth)), usagetelemetry.ErrorCopilotAuthFailed},
		"joined distinct is ambiguous": {errors.Join(auth, send), usagetelemetry.NoErrorCode},
		"joined with non-admitted":     {errors.Join(send, diag(execution.StageDisconnect, execution.CodeCleanup)), usagetelemetry.ErrorCopilotSessionSendFailed},
		"non-admitted pair":            {diag(execution.StageExecute, execution.CodeAuth), usagetelemetry.NoErrorCode},
		"cleanup only":                 {diag(execution.StageWorkspaceCleanup, execution.CodeCleanup), usagetelemetry.NoErrorCode},
		"formatted not wrapped":        {fmt.Errorf("budget: %v", auth), usagetelemetry.NoErrorCode}, //nolint:errorlint // Text must never be classified.
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, classifyFailure(tc.err))
		})
	}
}

// Classification needs typed CLI provenance: without it the shared service
// (HTTP, run --runner-compat) keeps the unchanged 1.0 event.
func TestRunnerUnitErrorProvenanceComesOnlyFromContext(t *testing.T) {
	t.Cleanup(usagetelemetry.OverrideErrorCollectionForTesting(true))
	flush := startUsageCollector(t)
	failure := &execution.DiagnosticError{Diagnostic: execution.ExecutionDiagnostic{Stage: execution.StageInitialize, Code: execution.CodeAuth}}
	report := Report{Status: "execution_error", Mode: "live", failure: failure}

	recordUsage(t.Context(), report, time.Second)
	recordUsage(usagetelemetry.WithErrorSource(t.Context(), usagetelemetry.SourceRunnerRun), report, time.Second)
	events := flush()

	require.Len(t, events, 2)
	require.Equal(t, "1.0", events[0]["schema_version"])
	require.NotContains(t, events[0], "error_code")
	require.Equal(t, "1.2", events[1]["schema_version"])
	require.Equal(t, "runner run", events[1]["command"])
	require.Equal(t, "copilot_auth_failed", events[1]["error_code"])
	require.Equal(t, "initialize", events[1]["error_stage"])
}

// A provider payload and nested wrappers around the admitted diagnostic carry
// seeded secrets; only the closed classification reaches the event.
func TestRunnerRunProviderPayloadNeverReachesUsageEvent(t *testing.T) {
	t.Cleanup(usagetelemetry.OverrideErrorCollectionForTesting(true))
	flush := startUsageCollector(t)
	diagnostic := &execution.DiagnosticError{Diagnostic: execution.ExecutionDiagnostic{
		Stage: execution.StageInitialize, Code: execution.CodeAuth, SessionID: privacyseed.Values[2]}}
	failure := fmt.Errorf("copilot for %s: %w", privacyseed.Values[0], errors.Join(
		errors.New(privacyseed.ProviderPayload), fmt.Errorf("auth as %s at %s: %w", privacyseed.Values[4], privacyseed.Values[1], diagnostic)))
	require.Contains(t, failure.Error(), privacyseed.Values[3], "the seeded payload is part of the failure")

	recordUsage(usagetelemetry.WithErrorSource(t.Context(), usagetelemetry.SourceRunnerRun),
		Report{Status: "execution_error", Mode: "live", failure: failure}, time.Second)
	events := flush()

	require.Len(t, events, 1)
	require.Equal(t, "copilot_auth_failed", events[0]["error_code"], "the seeded tree was classified")
	body, err := json.Marshal(events[0])
	require.NoError(t, err)
	privacyseed.AssertAbsent(t, "runner run event", body)
}

func TestSubmitCountsOneUsageExecutionAndNoneForReuse(t *testing.T) {
	flush := startUsageCollector(t)
	backend := submissionBackend(t)
	service := NewService(nil)
	request := fixture(t)
	first, err := service.Submit(t.Context(), submissionWire(t, request, nil), backend, SubmissionHooks{})
	require.NoError(t, err)
	require.Equal(t, "completed", first.Status)
	source := executionattempt.Source{ExecutionID: first.Reservation.ExecutionID, ManifestDigest: first.Completion.ManifestDigest}
	reused, err := service.Submit(t.Context(), submissionWire(t, request, &SubmissionPolicy{Mode: "reuse", Source: &source}),
		backend, SubmissionHooks{})
	require.NoError(t, err)
	require.Equal(t, "reused", reused.Status)

	events := flush()
	require.Len(t, events, 1, "fresh submissions count once; reuse does not execute")
	require.Equal(t, "runner_unit", events[0]["surface"])
}
