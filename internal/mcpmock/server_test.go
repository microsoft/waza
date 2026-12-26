package mcpmock

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/jsonrpc"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestFromEvalConfig_LoadsFixtureDirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, osWriteFile(filepath.Join(dir, "list_issues.json"), `{
		"description": "List issues",
		"responses": [
			{"match": {"owner": "octocat"}, "return": {"issues": [{"number": 1}]}}
		]
	}`))

	cfg, err := FromEvalConfig(models.MCPMockConfig{Name: "github", Fixtures: dir}, "")
	require.NoError(t, err)
	require.Contains(t, cfg.Tools, "list_issues")
	require.Equal(t, "List issues", cfg.Tools["list_issues"].Description)
}

func TestFromEvalConfig_RejectsInvalidMatchers(t *testing.T) {
	_, err := FromEvalConfig(models.MCPMockConfig{
		Name: "github",
		Tools: map[string]models.MCPMockTool{
			"list_issues": {
				Responses: []models.MCPMockResponse{{MatchRegex: map[string]string{"owner": "["}, Return: map[string]any{"issues": []any{}}}},
			},
		},
	}, "")
	require.ErrorContains(t, err, "invalid regex")

	_, err = FromEvalConfig(models.MCPMockConfig{
		Name: "github",
		Tools: map[string]models.MCPMockTool{
			"list_issues": {
				Responses: []models.MCPMockResponse{{MatchSchema: map[string]any{"type": 42}, Return: map[string]any{"issues": []any{}}}},
			},
		},
	}, "")
	require.ErrorContains(t, err, "match_schema is invalid")
}

func TestServerToolsCallMatchesExactSchemaAndRegex(t *testing.T) {
	srv := NewServer(&Config{
		Name: "github",
		Tools: map[string]Tool{
			"list_issues": {
				Responses: []Response{
					{Match: map[string]any{"owner": "octocat"}, Return: map[string]any{"source": "exact"}},
					{MatchRegex: map[string]string{"owner": "^micro"}, Return: map[string]any{"source": "regex"}},
					{MatchSchema: map[string]any{
						"type":     "object",
						"required": []any{"repo"},
						"properties": map[string]any{
							"repo": map[string]any{"const": "waza"},
						},
					}, Return: map[string]any{"source": "schema"}},
				},
			},
		},
	}, slog.Default())

	requireToolJSON(t, srv, "list_issues", map[string]any{"owner": "octocat"}, `"source":"exact"`)
	requireToolJSON(t, srv, "list_issues", map[string]any{"owner": "microsoft"}, `"source":"regex"`)
	requireToolJSON(t, srv, "list_issues", map[string]any{"repo": "waza"}, `"source":"schema"`)
}

func TestServerFaultSequenceReportsRecoveryAndExhaustion(t *testing.T) {
	cfg, err := FromEvalConfigWithVersion(models.MCPMockConfig{
		Name: "inventory",
		Tools: map[string]models.MCPMockTool{
			"read": {Responses: []models.MCPMockResponse{{
				Match: map[string]any{"id": "item-1"},
				Sequence: []models.MCPMockStep{
					{Error: "temporary timeout"},
					{Return: map[string]any{"ready": true}},
				},
			}}},
		},
	}, "", models.ScenarioSchemaVersion)
	require.NoError(t, err)
	server := NewServer(cfg, nil)

	requireToolError(t, server, "read", map[string]any{"id": "item-1"}, "temporary timeout")
	requireToolJSON(t, server, "read", map[string]any{"id": "item-1"}, `"ready":true`)
	requireToolError(t, server, "read", map[string]any{"id": "item-1"}, "sequence exhausted")
	requireToolError(t, NewServer(cfg, nil), "read", map[string]any{"id": "item-2"}, "unmatched")
	requireToolError(t, NewServer(cfg, nil), "read", map[string]any{"id": "item-1"}, "temporary timeout")
}

func TestServerFaultSequenceCancellationConsumesOnlyTheStartedStep(t *testing.T) {
	server := NewServer(&Config{Name: "inventory", Tools: map[string]Tool{
		"read": {Responses: []Response{{Sequence: []ResponseStep{
			{Error: "late failure", DelayMS: 300000},
			{Return: "recovered"},
		}}}},
	}}, nil)

	req := toolCallRequest(t, "read", map[string]any{})
	var resp *jsonrpc.Response
	// The server reserves the delayed step before it waits on the deadline.
	testutil.DeadlineAfter(t, func() bool {
		server.mu.Lock()
		defer server.mu.Unlock()
		return len(server.steps) > 0
	}, func(ctx context.Context) {
		resp = server.HandleRequest(ctx, req)
	})
	result := decodeToolCall(t, resp)
	require.True(t, result.IsError, "expected tool error")
	require.Contains(t, result.Content[0].Text, "deadline exceeded")
	requireToolJSON(t, server, "read", map[string]any{}, "recovered")
}

func TestServerFaultSequenceConcurrentCallsReserveDistinctSteps(t *testing.T) {
	server := NewServer(&Config{Name: "inventory", Tools: map[string]Tool{
		"read": {Responses: []Response{{Sequence: []ResponseStep{
			{Return: "first"}, {Return: "second"},
		}}}},
	}}, nil)
	results := make(chan string, 2)
	errors := make(chan error, 2)
	var wait sync.WaitGroup
	for range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result, err := server.call(context.Background(), "read", map[string]any{})
			if err != nil {
				errors <- err
				return
			}
			results <- result
		}()
	}
	wait.Wait()
	close(results)
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	var got []string
	for result := range results {
		got = append(got, result)
	}
	require.ElementsMatch(t, []string{`"first"`, `"second"`}, got)
}

func TestServerUnknownAndUnmatchedCallsReturnMCPErrorResult(t *testing.T) {
	srv := NewServer(&Config{
		Name: "github",
		Tools: map[string]Tool{
			"list_issues": {Responses: []Response{{Match: map[string]any{"owner": "octocat"}, Return: map[string]any{"ok": true}}}},
		},
	}, slog.Default())

	requireToolError(t, srv, "missing", map[string]any{}, `unknown tool "missing"`)
	requireToolError(t, srv, "list_issues", map[string]any{"owner": "microsoft"}, `unmatched tool call "list_issues"`)
}

func TestUnmatchedResponseOmitsArbitraryArgumentValues(t *testing.T) {
	srv := NewServer(&Config{
		Name: "dependency",
		Tools: map[string]Tool{
			"read": {Responses: []Response{{Match: map[string]any{"id": "known"}, Return: "ok"}}},
		},
	}, nil)
	args := map[string]any{
		"id": "private-unrecognized-value",
		"nested": map[string]any{
			"password": "private-password",
			"list":     []any{"private-list-value"},
		},
	}
	result := toolCall(t, srv, "read", args)
	require.True(t, result.IsError)
	data, err := json.Marshal(result)
	require.NoError(t, err)
	for _, secret := range []string{"private-unrecognized-value", "private-password", "private-list-value"} {
		require.NotContains(t, string(data), secret)
	}
	require.Contains(t, string(data), "arguments omitted")
	require.Contains(t, string(data), "add a matching fixture response")
	requireToolJSON(t, srv, "read", map[string]any{"id": "known"}, `"ok"`)
}

func TestCancelledToolCallsRejectBeforeFixtureDispatch(t *testing.T) {
	for _, test := range []struct {
		name string
		ctx  func() (context.Context, context.CancelFunc)
		want string
	}{
		{
			name: "canceled",
			ctx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
			want: context.Canceled.Error(),
		},
		{
			name: "expired",
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Unix(0, 0))
			},
			want: context.DeadlineExceeded.Error(),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// An unencodable response proves canceled requests never dispatch fixtures.
			srv := NewServer(&Config{Name: "dependency", Tools: map[string]Tool{
				"read": {Responses: []Response{{Return: make(chan int)}}},
			}}, nil)
			ctx, cancel := test.ctx()
			defer cancel()
			for _, params := range []json.RawMessage{
				json.RawMessage(`{"name":"read","arguments":{}}`),
				json.RawMessage(`not-json`),
			} {
				req := &jsonrpc.Request{Method: "tools/call", Params: params, ID: json.RawMessage(`42`)}
				resp := srv.HandleRequest(ctx, req)
				require.Nil(t, resp.Error)
				require.Equal(t, req.ID, resp.ID)
				data, err := json.Marshal(resp.Result)
				require.NoError(t, err)
				require.Contains(t, string(data), `"isError":true`)
				require.Contains(t, string(data), "before fixture dispatch")
				require.Contains(t, string(data), test.want)
				require.NotContains(t, string(data), "marshal response")
			}
		})
	}
}

func TestCancelledContextPreservesNonToolMethods(t *testing.T) {
	srv := NewServer(&Config{Name: "dependency"}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, method := range []string{"initialize", "tools/list", "notifications/initialized", "unknown"} {
		t.Run(method, func(t *testing.T) {
			req := &jsonrpc.Request{Method: method, ID: json.RawMessage(`1`)}
			require.Equal(t, srv.HandleRequest(context.Background(), req), srv.HandleRequest(ctx, req))
		})
	}
}

func TestToolsListIncludesConfiguredSchemas(t *testing.T) {
	srv := NewServer(&Config{
		Name: "github",
		Tools: map[string]Tool{
			"list_issues": {
				Description: "List issues",
				InputSchema: map[string]any{
					"type": "object",
				},
				Responses: []Response{{Return: map[string]any{"ok": true}}},
			},
		},
	}, slog.Default())

	req := &jsonrpc.Request{JSONRPC: "2.0", Method: "tools/list", ID: json.RawMessage(`1`)}
	resp := srv.HandleRequest(context.Background(), req)
	require.Nil(t, resp.Error)
	data, err := json.Marshal(resp.Result)
	require.NoError(t, err)
	require.Contains(t, string(data), `"name":"list_issues"`)
	require.Contains(t, string(data), `"description":"List issues"`)
	require.Contains(t, string(data), `"inputSchema"`)
}

func requireToolJSON(t *testing.T, srv *Server, name string, args map[string]any, want string) {
	t.Helper()
	result := toolCall(t, srv, name, args)
	require.False(t, result.IsError, "tool returned error: %v", result.Content)
	require.Contains(t, result.Content[0].Text, want)
}

func requireToolError(t *testing.T, srv *Server, name string, args map[string]any, want string) {
	t.Helper()
	result := toolCall(t, srv, name, args)
	require.True(t, result.IsError, "expected tool error")
	require.Contains(t, result.Content[0].Text, want)
}

type callResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

func toolCall(t *testing.T, srv *Server, name string, args map[string]any) callResult {
	t.Helper()
	return decodeToolCall(t, srv.HandleRequest(context.Background(), toolCallRequest(t, name, args)))
}

func toolCallRequest(t *testing.T, name string, args map[string]any) *jsonrpc.Request {
	t.Helper()
	argsJSON, err := json.Marshal(args)
	require.NoError(t, err)
	params, err := json.Marshal(map[string]any{"name": name, "arguments": json.RawMessage(argsJSON)})
	require.NoError(t, err)
	return &jsonrpc.Request{
		JSONRPC: "2.0",
		Method:  "tools/call",
		Params:  params,
		ID:      json.RawMessage(`1`),
	}
}

func decodeToolCall(t *testing.T, resp *jsonrpc.Response) callResult {
	t.Helper()
	require.Nil(t, resp.Error)
	data, err := json.Marshal(resp.Result)
	require.NoError(t, err)
	var result callResult
	require.NoError(t, json.Unmarshal(data, &result))
	require.Len(t, result.Content, 1)
	return result
}

func osWriteFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0644)
}
