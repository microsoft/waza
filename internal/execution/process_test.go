package execution

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/models"
)

func TestProcessEngineHelperProcess(t *testing.T) {
	if os.Getenv("WAZA_TEST_PROCESS_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			os.Exit(2)
		}
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "0.1",
					"name":            "test-helper",
				},
			})
		case "execute":
			helperHandleExecute(scanner, enc, req.ID, req.Params)
		case "shutdown":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func helperSendCallback(scanner *bufio.Scanner, enc *json.Encoder, id any, method string, params any) (json.RawMessage, *rpcError) {
	_ = enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if !scanner.Scan() {
		os.Exit(3)
	}
	var reply rpcEnvelope
	if err := json.Unmarshal(scanner.Bytes(), &reply); err != nil {
		os.Exit(4)
	}
	return reply.Result, reply.Error
}

func helperHandleAskUser(scanner *bufio.Scanner, enc *json.Encoder, reqID int64) {
	allowFreeform := false
	res1, err1 := helperSendCallback(scanner, enc, 101, "user_input", map[string]any{
		"question":      "Which environment?",
		"choices":       []string{"staging", "prod"},
		"allowFreeform": allowFreeform,
		"sessionId":     "sess-ui-1",
	})
	if err1 != nil {
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"sessionId": "sess-ui-1", "finalOutput": "callback-error:" + err1.Message, "success": true},
		})
		return
	}
	var ans1 processUserInputResult
	_ = json.Unmarshal(res1, &ans1)
	res2, err2 := helperSendCallback(scanner, enc, "cb-2", "user_input", map[string]any{
		"question":  "Release note?",
		"sessionId": "sess-ui-1",
	})
	if err2 != nil {
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"sessionId": "sess-ui-1", "finalOutput": "callback-error:" + err2.Message, "success": true},
		})
		return
	}
	var ans2 processUserInputResult
	_ = json.Unmarshal(res2, &ans2)
	_ = enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"result":  map[string]any{"sessionId": "sess-ui-1", "finalOutput": "env=" + ans1.Answer + ";note=" + ans2.Answer, "success": true},
	})
}

func helperHandleExecute(scanner *bufio.Scanner, enc *json.Encoder, reqID int64, raw json.RawMessage) {
	var p processExecuteParams
	_ = json.Unmarshal(raw, &p)
	switch p.Message {
	case "fail-rpc":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"error":   map[string]any{"code": -32000, "message": "boom"},
		})
	case "hang":
		time.Sleep(10 * time.Second)
	case "escape-file":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"finalOutput": "trying traversal", "workspaceFiles": map[string]string{"../escape.txt": "bad"}},
		})
	case "check-env":
		out, _ := json.Marshal(map[string]string{
			"secret":   os.Getenv("WAZA_TEST_HOST_SECRET"),
			"exact":    os.Getenv("WAZA_TEST_ALLOW_EXACT"),
			"prefixed": os.Getenv("WAZA_TEST_PREFIX_ITEM"),
			"other":    os.Getenv("WAZA_TEST_OTHER_VAR"),
			"override": os.Getenv("WAZA_TEST_OVERRIDE"),
		})
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"finalOutput": string(out), "success": true},
		})
	case "ask-user":
		helperHandleAskUser(scanner, enc, reqID)
	default:
		sid := p.SessionID
		if sid == "" {
			sid = "conv-test-1"
		}
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result": map[string]any{
				"sessionId":   sid,
				"finalOutput": "Echo: " + p.Message,
				"modelId":     "test-model",
				"success":     true,
				"events": []map[string]any{
					{"kind": "user_message", "content": p.Message},
					{"kind": "assistant_reasoning", "content": "thinking"},
					{"kind": "tool_execution_start", "toolCallId": "tc-1", "toolName": "Skill", "arguments": map[string]any{"skill": "demo-skill"}},
					{"kind": "tool_execution_complete", "toolCallId": "tc-1", "success": true, "result": "loaded"},
					{"kind": "tool_execution_start", "toolCallId": "tc-2", "toolName": "bash", "arguments": map[string]any{"command": "false"}},
					{"kind": "tool_execution_complete", "toolCallId": "tc-2", "success": false, "error": "exit status 1"},
					{"kind": "skill_invoked", "name": "demo-skill", "path": "skills/demo-skill/SKILL.md"},
					{"kind": "assistant_message", "content": "Echo: " + p.Message},
				},
				"toolCalls": []map[string]any{
					{"name": "Skill", "arguments": map[string]any{"skill": "demo-skill"}, "success": true},
				},
				"skillInvocations": []map[string]any{
					{"name": "demo-skill", "path": "skills/demo-skill/SKILL.md"},
				},
				"workspaceFiles": map[string]string{
					"out/result.txt": "saved:" + p.Message,
				},
				"workspaceFilesBase64": map[string]string{
					"out/raw.bin": base64.StdEncoding.EncodeToString([]byte{0x01, 0x02, 0x03}),
				},
				"usage": map[string]any{
					"inputTokens":  12,
					"outputTokens": 34,
					"turns":        1,
				},
			},
		})
	}
}

func newHelperProcessEngine(envAllowlist []string, extraEnv map[string]string) *ProcessEngine {
	env := map[string]string{"WAZA_TEST_PROCESS_HELPER": "1"}
	for k, v := range extraEnv {
		env[k] = v
	}
	return NewProcessEngine("test-model", &models.ProcessConfig{
		Command:      os.Args[0],
		Args:         []string{"-test.run=^TestProcessEngineHelperProcess$"},
		Env:          env,
		EnvAllowlist: envAllowlist,
	})
}

func TestProcessEngine_ExecuteMultiTurnAndShutdown(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(ctx) }()

	resp1, err := eng.Execute(ctx, &ExecutionRequest{Message: "turn 1"})
	require.NoError(t, err)
	require.True(t, resp1.Success)
	require.Equal(t, "Echo: turn 1", resp1.FinalOutput)
	require.Equal(t, "conv-test-1", resp1.SessionID)
	require.Equal(t, "test-model", resp1.ModelID)
	require.Len(t, resp1.ToolCalls, 1)
	require.Equal(t, "Skill", resp1.ToolCalls[0].Name)
	require.Len(t, resp1.SkillInvocations, 1)
	require.Equal(t, "demo-skill", resp1.SkillInvocations[0].Name)
	require.Equal(t, []byte("saved:turn 1"), resp1.WorkspaceFiles["out/result.txt"])
	require.Equal(t, []byte{0x01, 0x02, 0x03}, resp1.WorkspaceFiles["out/raw.bin"])
	sdkEvents := copilotevents.ToSDK(resp1.Events)
	require.Len(t, sdkEvents, 8)
	failedTool, ok := copilotevents.ToolComplete(sdkEvents[5])
	require.True(t, ok)
	require.False(t, failedTool.Success)
	require.NotNil(t, failedTool.Error)
	require.Equal(t, "exit status 1", failedTool.Error.Message)
	require.NotNil(t, eng.SessionUsage("conv-test-1"))
	require.Equal(t, 12, eng.SessionUsage("conv-test-1").InputTokens)

	// Follow-up turn reuses SessionID and WorkspaceDir.
	resp2, err := eng.Execute(ctx, &ExecutionRequest{
		Message:      "turn 2",
		SessionID:    resp1.SessionID,
		WorkspaceDir: resp1.WorkspaceDir,
	})
	require.NoError(t, err)
	require.Equal(t, resp1.SessionID, resp2.SessionID)
	require.Equal(t, resp1.WorkspaceDir, resp2.WorkspaceDir)
	require.Equal(t, []byte("saved:turn 2"), resp2.WorkspaceFiles["out/result.txt"])

	// RPC error propagates cleanly.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "fail-rpc"})
	require.ErrorContains(t, err, "boom")

	// Path traversal in workspaceFiles is rejected.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "escape-file"})
	require.ErrorContains(t, err, "invalid workspace file path")

	ws := resp1.WorkspaceDir
	require.NoError(t, eng.Shutdown(ctx))
	_, statErr := os.Stat(filepath.Join(ws, "out", "result.txt"))
	require.True(t, os.IsNotExist(statErr))
}

func TestProcessEngine_BidirectionalUserInput(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(ctx) }()

	// Scripted choice + adaptive responder fallback answer.
	ans := "staging"
	script, err := NewUserInputScript([]models.UserInputResponseConfig{
		{Question: `Which environment\?`, Answer: &ans},
	})
	require.NoError(t, err)
	script.SetFallback(func(_ context.Context, req copilot.UserInputRequest) (string, error) {
		require.Equal(t, "Release note?", req.Question)
		return "ship it", nil
	})

	resp, err := eng.Execute(ctx, &ExecutionRequest{Message: "ask-user", UserInput: script})
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Equal(t, "env=staging;note=ship it", resp.FinalOutput)
	require.Len(t, resp.UserInputRequests, 2)
	require.Equal(t, models.UserInputSourceScript, resp.UserInputRequests[0].Source)
	require.False(t, *resp.UserInputRequests[0].WasFreeform)
	require.Equal(t, models.UserInputSourceResponder, resp.UserInputRequests[1].Source)
	require.True(t, *resp.UserInputRequests[1].WasFreeform)
	require.NoError(t, script.Finish())

	// Fail closed when UserInput rejects (invalid choice with allowFreeform=false),
	// even if the subprocess ignores the error and reports success: true.
	badAns := "invalid-choice"
	badScript, err := NewUserInputScript([]models.UserInputResponseConfig{{Answer: &badAns}})
	require.NoError(t, err)
	respBad, err := eng.Execute(ctx, &ExecutionRequest{Message: "ask-user", UserInput: badScript})
	require.NoError(t, err)
	require.False(t, respBad.Success)
	require.False(t, respBad.ExecutionSucceeded)
	require.Contains(t, respBad.ErrorMsg, "not an offered choice")
	require.Len(t, respBad.UserInputRequests, 1)
	require.NotEmpty(t, respBad.UserInputRequests[0].Error)

	// Explicit RPC error when req.UserInput is nil.
	respNil, err := eng.Execute(ctx, &ExecutionRequest{Message: "ask-user"})
	require.NoError(t, err)
	require.Contains(t, respNil.FinalOutput, "user_input is not configured")
}

func TestProcessEngine_EnvIsolation(t *testing.T) {
	t.Setenv("WAZA_TEST_HOST_SECRET", "top-secret")
	t.Setenv("WAZA_TEST_ALLOW_EXACT", "exact-ok")
	t.Setenv("WAZA_TEST_PREFIX_ITEM", "prefix-ok")
	t.Setenv("WAZA_TEST_OTHER_VAR", "not-allowed")
	t.Setenv("WAZA_TEST_OVERRIDE", "from-host")

	eng := newHelperProcessEngine(
		[]string{"WAZA_TEST_ALLOW_EXACT", "WAZA_TEST_PREFIX_*", "WAZA_TEST_OVERRIDE"},
		map[string]string{"WAZA_TEST_OVERRIDE": "from-config"},
	)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(ctx) }()

	resp, err := eng.Execute(ctx, &ExecutionRequest{Message: "check-env"})
	require.NoError(t, err)

	var seen map[string]string
	require.NoError(t, json.Unmarshal([]byte(resp.FinalOutput), &seen))
	require.Empty(t, seen["secret"], "ambient host secrets must not leak by default")
	require.Empty(t, seen["other"], "non-allowlisted vars must not leak")
	require.Equal(t, "exact-ok", seen["exact"])
	require.Equal(t, "prefix-ok", seen["prefixed"])
	require.Equal(t, "from-config", seen["override"])
}

func TestProcessEngine_ContextTimeoutCancelsCleanly(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer initCancel()
	require.NoError(t, eng.Initialize(initCtx))
	defer func() { _ = eng.Shutdown(context.Background()) }()

	execCtx, execCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer execCancel()
	_, err := eng.Execute(execCtx, &ExecutionRequest{Message: "hang"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
