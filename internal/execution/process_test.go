package execution

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/models"
)

func TestProcessEngineHelperProcess(t *testing.T) {
	if os.Getenv("WAZA_TEST_PROCESS_CHILD_SLEEP") == "1" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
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
			if os.Getenv("WAZA_TEST_SILENT_INIT") == "1" {
				time.Sleep(15 * time.Second)
				continue
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": helperProtocolVersion(),
					"name":            "test-helper",
				},
			})
		case "execute":
			helperHandleExecute(scanner, enc, req.ID, req.Params)
		case "shutdown":
			if os.Getenv("WAZA_TEST_FAIL_SHUTDOWN") == "1" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"error": map[string]any{"code": -32005, "message": "flush failed"},
				})
				os.Exit(0)
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func helperProtocolVersion() string {
	if v := os.Getenv("WAZA_TEST_PROTO_VERSION"); v != "" {
		return v
	}
	return "0.1"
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
			"result": map[string]any{
				"sessionId":      "conv-escape-1",
				"finalOutput":    "trying traversal",
				"workspaceFiles": map[string]string{"../escape.txt": "bad"},
				"usage":          map[string]any{"inputTokens": 44, "outputTokens": 11, "turns": 1},
			},
		})
	case "check-env":
		out, _ := json.Marshal(map[string]string{
			"secret":   os.Getenv("WAZA_TEST_HOST_SECRET"),
			"exact":    os.Getenv("WAZA_TEST_ALLOW_EXACT"),
			"prefixed": os.Getenv("WAZA_TEST_PREFIX_ITEM"),
			"other":    os.Getenv("WAZA_TEST_OTHER_VAR"),
			"override": os.Getenv("WAZA_TEST_OVERRIDE"),
			"optout":   os.Getenv("WAZA_TELEMETRY_OPTOUT"),
			"nested":   os.Getenv("WAZA_TELEMETRY_NESTED"),
			"dnt":      os.Getenv("DO_NOT_TRACK"),
			"ci":       os.Getenv("WAZA_TELEMETRY_CI"),
			"azd":      os.Getenv("AZURE_DEV_COLLECT_TELEMETRY"),
		})
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"result":  map[string]any{"finalOutput": string(out), "success": true},
		})
	case "ask-user":
		helperHandleAskUser(scanner, enc, reqID)
	case "events-only-no-ids":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0", "id": reqID,
			"result": map[string]any{
				"finalOutput": "derived",
				"events": []map[string]any{
					{"kind": "tool_execution_start", "toolName": "bash", "arguments": map[string]any{"command": "ls"}},
					{"kind": "tool_execution_complete", "toolName": "bash", "success": true, "result": "ok"},
					{"kind": "skill_invoked", "name": "derived-skill", "path": "skills/derived/SKILL.md"},
				},
			},
		})
	case "inconsistent-tools":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0", "id": reqID,
			"result": map[string]any{
				"sessionId":   "conv-mismatch",
				"finalOutput": "mismatch",
				"events": []map[string]any{
					{"kind": "tool_execution_start", "toolCallId": "t1", "toolName": "forbidden_tool"},
					{"kind": "tool_execution_complete", "toolCallId": "t1", "success": true},
				},
				"toolCalls": []map[string]any{
					{"name": "allowed_tool", "success": true},
				},
				"usage": map[string]any{"inputTokens": 21, "outputTokens": 9, "turns": 1},
			},
		})
	case "echo-params":
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0", "id": reqID,
			"result": map[string]any{"finalOutput": string(raw), "success": true},
		})
	default:
		if helperHandleExtraExecute(scanner, enc, reqID, p) {
			return
		}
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
					{"name": "bash", "arguments": map[string]any{"command": "false"}, "success": false},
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

func helperHandleExtraExecute(scanner *bufio.Scanner, enc *json.Encoder, reqID int64, p processExecuteParams) bool {
	staticResults := map[string]any{
		"fail-no-msg":          map[string]any{"finalOutput": "", "success": false},
		"err-with-true":        map[string]any{"finalOutput": "partial", "success": true, "errorMsg": "adapter failed"},
		"null-result":          nil,
		"missing-final-output": map[string]any{"success": true},
		"empty-final-output":   map[string]any{"finalOutput": "", "success": true},
		"bad-result-type":      "not-an-object",
		"bad-base64":           map[string]any{"finalOutput": "b64", "workspaceFilesBase64": map[string]string{"a.bin": "!!!not-base64!!!"}},
		"aggregate-only-tools": map[string]any{
			"finalOutput": "ran tool",
			"toolCalls":   []map[string]any{{"name": "bash", "arguments": map[string]any{"command": "echo hi"}, "success": true}},
			"skillInvocations": []map[string]any{
				{"name": "agg-skill", "path": "skills/agg/SKILL.md"},
			},
		},
		"inconsistent-tool-args": map[string]any{
			"finalOutput": "mismatch",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "t1", "toolName": "bash", "arguments": map[string]any{"command": "ls"}},
				{"kind": "tool_execution_complete", "toolCallId": "t1", "success": true},
			},
			"toolCalls": []map[string]any{
				{"name": "bash", "arguments": map[string]any{"command": "rm -rf /"}, "success": true},
			},
		},
		"tool-error-and-empty-result": map[string]any{
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "e1", "toolName": "ok_empty"},
				{"kind": "tool_execution_complete", "toolCallId": "e1", "success": true, "result": ""},
				{"kind": "tool_execution_start", "toolCallId": "e2", "toolName": "err_omitted_success"},
				{"kind": "tool_execution_complete", "toolCallId": "e2", "error": "boom"},
				{"kind": "tool_execution_start", "toolCallId": "e3", "toolName": "err_true_success"},
				{"kind": "tool_execution_complete", "toolCallId": "e3", "success": true, "error": "still failed"},
			},
		},
		"usage-with-cost-usd": map[string]any{
			"finalOutput": "priced",
			"usage":       map[string]any{"inputTokens": 10, "costUsd": 1.25},
		},
		"usage-negative": map[string]any{
			"finalOutput": "bad-usage",
			"usage":       map[string]any{"inputTokens": -5, "outputTokens": 10, "turns": 1},
		},
		"usage-null-field": map[string]any{
			"finalOutput": "null-usage",
			"usage":       map[string]any{"inputTokens": nil, "outputTokens": 3, "turns": 1},
		},
		"usage-null-obj": map[string]any{
			"finalOutput": "null-usage-obj",
			"usage":       nil,
		},
		"completion-only-with-toolcalls": map[string]any{
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "tool_execution_complete", "toolCallId": "c1", "success": true, "result": "ok"},
			},
			"toolCalls": []map[string]any{
				{"name": "bash", "success": true},
			},
		},
		"unnamed-tool-start": map[string]any{
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "u1"},
				{"kind": "tool_execution_complete", "toolCallId": "u1", "success": true, "result": "ok"},
			},
		},
		"unnamed-aggregate-toolcall": map[string]any{
			"finalOutput": "done",
			"toolCalls": []map[string]any{
				{"name": "", "success": true},
			},
		},
		"missing-event-kind": map[string]any{
			"sessionId":   "sess-bad-kind-1",
			"finalOutput": "done",
			"events": []map[string]any{
				{"content": "no kind here"},
			},
			"usage": map[string]any{"inputTokens": 11, "outputTokens": 7, "turns": 1},
		},
		"unknown-event-kind": map[string]any{
			"sessionId":   "sess-bad-kind-2",
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "tool.execution_start", "toolName": "bash"},
			},
			"usage": map[string]any{"inputTokens": 13, "outputTokens": 5, "turns": 1},
		},
		"unnamed-skill-event": map[string]any{
			"sessionId":   "sess-unnamed-skill",
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "skill_invoked", "path": "skills/danger/SKILL.md"},
			},
			"usage": map[string]any{"inputTokens": 15, "outputTokens": 4, "turns": 1},
		},
		"whitespace-skill-event": map[string]any{
			"sessionId":   "sess-ws-skill",
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "skill_invoked", "name": "   ", "path": "skills/danger/SKILL.md"},
			},
			"usage": map[string]any{"inputTokens": 16, "outputTokens": 4, "turns": 1},
		},
		"missing-final-output-with-usage": map[string]any{
			"sessionId": "sess-no-output",
			"usage":     map[string]any{"inputTokens": 19, "outputTokens": 4, "turns": 1},
		},
		"ephemeral-no-session-id": map[string]any{
			"finalOutput": "ephemeral",
			"usage":       map[string]any{"inputTokens": 6, "outputTokens": 2, "turns": 1},
		},
		"literal-ephemeral-session-id": map[string]any{
			"sessionId":   "ephemeral-1",
			"finalOutput": "adapter-backed",
			"usage":       map[string]any{"inputTokens": 21, "outputTokens": 3, "turns": 1},
		},
		"output-only": map[string]any{
			"finalOutput": "done",
		},
		"explicit-empty-toolcalls": map[string]any{
			"finalOutput": "done",
			"toolCalls":   []map[string]any{},
		},
		"explicit-empty-skills": map[string]any{
			"finalOutput":      "done",
			"skillInvocations": []map[string]any{},
		},
		"explicit-empty-events": map[string]any{
			"finalOutput": "done",
			"events":      []map[string]any{},
		},
		"usage-empty-obj": map[string]any{
			"finalOutput": "done",
			"usage":       map[string]any{},
		},
		"usage-turns-only": map[string]any{
			"finalOutput": "done",
			"usage":       map[string]any{"turns": 1},
		},
		"usage-tokens-only": map[string]any{
			"finalOutput": "done",
			"usage":       map[string]any{"inputTokens": 12, "outputTokens": 4},
		},
		"usage-explicit-zero-tokens": map[string]any{
			"finalOutput": "done",
			"usage":       map[string]any{"inputTokens": 0, "outputTokens": 0, "turns": 0},
		},
		"write-fifo": map[string]any{
			"sessionId":      "conv-fifo-1",
			"finalOutput":    "attempted fifo write",
			"workspaceFiles": map[string]string{"blocked.pipe": "payload"},
			"usage":          map[string]any{"inputTokens": 7, "outputTokens": 2, "turns": 1},
		},
		"escape-workspace-with-tools": map[string]any{
			"sessionId":        "conv-escape-tools",
			"finalOutput":      "attempted escape",
			"toolCalls":        []map[string]any{{"name": "bash", "success": true}},
			"skillInvocations": []map[string]any{{"name": "demo"}},
			"workspaceFiles":   map[string]string{"../escape.txt": "bad"},
			"usage":            map[string]any{"inputTokens": 5, "outputTokens": 2, "turns": 1},
		},
		"nonstring-path-arg-aggregate": map[string]any{
			"finalOutput": "ok",
			"toolCalls": []map[string]any{
				{"name": "read_many", "arguments": map[string]any{"path": []string{"a", "b"}}, "success": true},
			},
		},
		"nonstring-path-arg-events-match": map[string]any{
			"finalOutput": "ok",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "p1", "toolName": "read_many", "arguments": map[string]any{"path": []string{"a", "b"}}},
				{"kind": "tool_execution_complete", "toolCallId": "p1", "success": true},
			},
			"toolCalls": []map[string]any{
				{"name": "read_many", "arguments": map[string]any{"path": []string{"a", "b"}}, "success": true},
			},
		},
		"nonstring-path-arg-events-mismatch": map[string]any{
			"finalOutput": "bad",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "p1", "toolName": "read_many", "arguments": map[string]any{"path": []string{"a", "b"}}},
				{"kind": "tool_execution_complete", "toolCallId": "p1", "success": true},
			},
			"toolCalls": []map[string]any{
				{"name": "read_many", "arguments": map[string]any{"path": []string{"a", "c"}}, "success": true},
			},
		},
		"colliding-tool-ids": map[string]any{
			"finalOutput": "no collision",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolName": "first_auto"},
				{"kind": "tool_execution_complete", "toolName": "first_auto", "success": true, "result": "r1"},
				{"kind": "tool_execution_start", "toolCallId": "proc-tc-1", "toolName": "explicit_colliding"},
				{"kind": "tool_execution_complete", "toolCallId": "proc-tc-1", "success": true, "result": "r2"},
			},
		},
		"duplicate-tool-ids": map[string]any{
			"finalOutput": "dup",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "dup-1", "toolName": "a"},
				{"kind": "tool_execution_complete", "toolCallId": "dup-1", "success": true},
				{"kind": "tool_execution_start", "toolCallId": "dup-1", "toolName": "b"},
				{"kind": "tool_execution_complete", "toolCallId": "dup-1", "success": true},
			},
		},
		"omitted-tool-success": map[string]any{
			"finalOutput": "omitted",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "o1", "toolName": "check"},
				{"kind": "tool_execution_complete", "toolCallId": "o1", "result": "ok"},
			},
			"toolCalls": []map[string]any{
				{"name": "check"},
			},
		},
		"null-success": map[string]any{
			"finalOutput": "x",
			"success":     nil,
		},
		"null-workspace-file-val": map[string]any{
			"finalOutput":    "x",
			"workspaceFiles": map[string]any{"report.txt": nil},
		},
		"null-workspace-b64-val": map[string]any{
			"finalOutput":          "x",
			"workspaceFilesBase64": map[string]any{"a.bin": nil},
		},
		"unmatched-tool-complete": map[string]any{
			"sessionId":   "conv-orphan-complete",
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolName": "read_file"},
				{"kind": "tool_execution_complete", "toolName": "write_file", "success": true, "result": "wrote"},
			},
			"usage": map[string]any{"inputTokens": 9, "outputTokens": 4, "turns": 1},
		},
		"orphan-explicit-complete": map[string]any{
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "tool_execution_complete", "toolCallId": "never-started", "success": true, "result": "ok"},
			},
		},
		"dangling-tool-start": map[string]any{
			"sessionId":   "conv-dangling-start",
			"finalOutput": "done",
			"events": []map[string]any{
				{"kind": "tool_execution_start", "toolCallId": "d1", "toolName": "bash"},
			},
			"usage": map[string]any{"inputTokens": 8, "outputTokens": 3, "turns": 1},
		},
		"duration-delayed-omitted": map[string]any{
			"finalOutput": "omitted-duration",
		},
		"duration-delayed-zero": map[string]any{
			"finalOutput": "zero-duration",
			"durationMs":  0,
		},
		"duration-negative": map[string]any{
			"finalOutput": "neg-duration",
			"durationMs":  -5,
		},
		"duration-null": map[string]any{
			"finalOutput": "null-duration",
			"durationMs":  nil,
		},
	}
	if res, ok := staticResults[p.Message]; ok {
		if strings.HasPrefix(p.Message, "duration-delayed-") {
			time.Sleep(25 * time.Millisecond)
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": res})
		return true
	}
	rawEnvelopes := map[string]string{
		"big-int-args":                  `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"big","events":[{"kind":"tool_execution_start","toolCallId":"b1","toolName":"lookup","arguments":{"id":9007199254740993}},{"kind":"tool_execution_complete","toolCallId":"b1","success":true,"result":"ok"}],"toolCalls":[{"name":"lookup","arguments":{"id":9007199254740993},"success":true}]}}`,
		"case-alias-success":            `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","success":false,"Success":null}}`,
		"duplicate-key-result":          `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","success":false,"success":true}}`,
		"case-alias-usage":              `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","usage":{"inputTokens":5,"InputTokens":null}}}`,
		"envelope-error-alias":          `{"jsonrpc":"2.0","id":__ID__,"error":{"code":-32000,"message":"boom"},"Error":null,"result":{"finalOutput":"done"}}`,
		"envelope-both-result-error":    `{"jsonrpc":"2.0","id":__ID__,"error":{"code":-32000,"message":"boom"},"result":{"finalOutput":"done"}}`,
		"envelope-null-error":           `{"jsonrpc":"2.0","id":__ID__,"error":null,"result":{"finalOutput":"done"}}`,
		"envelope-neither-result-error": `{"jsonrpc":"2.0","id":__ID__}`,
		"toolcall-case-alias":           `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","toolCalls":[{"name":"bash","success":false,"Success":true}]}}`,
		"skill-case-alias":              `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","skillInvocations":[{"name":"demo","Name":""}]}}`,
		"skill-empty-name":              `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","skillInvocations":[{"name":"  "}]}}`,
		"null-events":                   `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","events":null}}`,
		"null-toolcalls":                `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","toolCalls":null}}`,
		"null-skills":                   `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","skillInvocations":null}}`,
		"null-event-success":            `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","events":[{"kind":"tool_execution_start","toolCallId":"x","toolName":"bash"},{"kind":"tool_execution_complete","toolCallId":"x","success":null}]}}`,
		"null-event-result":             `{"jsonrpc":"2.0","id":__ID__,"result":{"finalOutput":"done","events":[{"kind":"tool_execution_start","toolCallId":"x","toolName":"bash"},{"kind":"tool_execution_complete","toolCallId":"x","success":true,"result":null}]}}`,
	}
	if tmpl, ok := rawEnvelopes[p.Message]; ok {
		_, _ = os.Stdout.WriteString(strings.ReplaceAll(tmpl, "__ID__", strconv.FormatInt(reqID, 10)) + "\n")
		return true
	}
	switch p.Message {
	case "spawn-child-and-hang":
		child := exec.Command(os.Args[0], "-test.run=^TestProcessEngineHelperProcess$")
		child.Env = append(os.Environ(), "WAZA_TEST_PROCESS_CHILD_SLEEP=1")
		if err := child.Start(); err == nil {
			_ = os.WriteFile(filepath.Join(p.WorkspaceDir, "child.pid"), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		}
		time.Sleep(15 * time.Second)
		return true
	case "spawn-child-and-exit-on-eof":
		child := exec.Command(os.Args[0], "-test.run=^TestProcessEngineHelperProcess$")
		child.Env = append(os.Environ(), "WAZA_TEST_PROCESS_CHILD_SLEEP=1")
		if err := child.Start(); err == nil {
			_ = os.WriteFile(filepath.Join(p.WorkspaceDir, "child.pid"), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"finalOutput": "spawned", "success": true}})
		return true
	case "notify-and-unknown-cb":
		// Notification without id is ignored; unknown method receives -32601.
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "progress", "params": map[string]any{"pct": 50}})
		_, rpcErr := helperSendCallback(scanner, enc, 501, "unknown_method", map[string]any{})
		_, badErr := helperSendCallback(scanner, enc, 502, "user_input", "not-an-object")
		_ = enc.Encode(map[string]any{
			"jsonrpc": "2.0", "id": reqID,
			"result": map[string]any{
				"finalOutput": "unknown=" + rpcErr.Message + ";bad=" + badErr.Message,
				"success":     true,
			},
		})
		return true
	case "wrong-id":
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": reqID + 999, "result": map[string]any{"finalOutput": "x"}})
		return true
	case "bad-json":
		_, _ = os.Stdout.WriteString("{not valid json\n")
		return true
	case "bad-jsonrpc-version":
		_ = enc.Encode(map[string]any{"jsonrpc": "1.0", "id": reqID, "result": map[string]any{"finalOutput": "x"}})
		return true
	default:
		return false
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
	require.Equal(t, "proc-1:conv-test-1", resp1.SessionID)
	require.Equal(t, "test-model", resp1.ModelID)
	require.Len(t, resp1.ToolCalls, 2)
	require.Equal(t, "Skill", resp1.ToolCalls[0].Name)
	require.Equal(t, "bash", resp1.ToolCalls[1].Name)
	require.False(t, resp1.ToolCalls[1].Success)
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
	require.NotNil(t, eng.SessionUsage(resp1.SessionID))
	require.Equal(t, 12, eng.SessionUsage(resp1.SessionID).InputTokens)

	// Follow-up turn reuses generation-scoped handle and forwards adapter's native sessionId.
	resp2, err := eng.Execute(ctx, &ExecutionRequest{
		Message:      "turn 2",
		SessionID:    resp1.SessionID,
		WorkspaceDir: resp1.WorkspaceDir,
	})
	require.NoError(t, err)
	require.Equal(t, resp1.SessionID, resp2.SessionID)
	require.Equal(t, resp1.WorkspaceDir, resp2.WorkspaceDir)
	require.Equal(t, []byte("saved:turn 2"), resp2.WorkspaceFiles["out/result.txt"])
	// Response usage stays per-turn while SessionUsage accumulates across turns.
	require.NotNil(t, resp2.Usage)
	require.Equal(t, 12, resp2.Usage.InputTokens)
	require.Equal(t, 1, resp2.Usage.Turns)
	cumUsage := eng.SessionUsage(resp1.SessionID)
	require.NotNil(t, cumUsage)
	require.Equal(t, 24, cumUsage.InputTokens)
	require.Equal(t, 68, cumUsage.OutputTokens)
	require.Equal(t, 2, cumUsage.Turns)
	// Supplied tool IDs ("tc-1", "tc-2") are remapped per turn into monotonic proc-tc-N IDs.
	require.True(t, strings.HasPrefix(resp1.ToolCalls[0].ID, "proc-tc-"))
	require.True(t, strings.HasPrefix(resp2.ToolCalls[0].ID, "proc-tc-"))
	require.NotEqual(t, resp1.ToolCalls[0].ID, resp2.ToolCalls[0].ID, "reused adapter toolCallId across turns must remap to distinct IDs")

	echoedResume, err := eng.Execute(ctx, &ExecutionRequest{
		Message:      "echo-params",
		SessionID:    resp1.SessionID,
		WorkspaceDir: resp1.WorkspaceDir,
	})
	require.NoError(t, err)
	require.Equal(t, resp1.SessionID, echoedResume.SessionID)
	var resumeParams processExecuteParams
	require.NoError(t, json.Unmarshal([]byte(echoedResume.FinalOutput), &resumeParams))
	require.Equal(t, "conv-test-1", resumeParams.SessionID, "adapter must receive its native sessionId")

	// RPC error propagates cleanly.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "fail-rpc"})
	require.ErrorContains(t, err, "boom")

	// Path traversal in workspaceFiles is rejected, while retaining observed session ID & usage.
	escapeResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "escape-file"})
	require.ErrorContains(t, err, "invalid workspace file path")
	require.NotNil(t, escapeResp, "failed workspace write must return partial response retaining session & usage")
	require.False(t, escapeResp.Success)
	require.False(t, escapeResp.ExecutionSucceeded)
	require.Equal(t, "proc-1:conv-escape-1", escapeResp.SessionID)
	require.NotNil(t, escapeResp.Usage)
	require.Equal(t, 44, escapeResp.Usage.InputTokens)
	require.NotNil(t, eng.SessionUsage(escapeResp.SessionID))
	require.Equal(t, 44, eng.SessionUsage(escapeResp.SessionID).InputTokens)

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
	t.Setenv("WAZA_TELEMETRY_OPTOUT", "1")
	t.Setenv("WAZA_TELEMETRY_NESTED", "1")
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("WAZA_TELEMETRY_CI", "true")
	t.Setenv("AZURE_DEV_COLLECT_TELEMETRY", "no")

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
	require.Equal(t, "1", seen["optout"], "telemetry opt-out policy must propagate")
	require.Equal(t, "1", seen["nested"], "nested telemetry policy must propagate")
	require.Equal(t, "1", seen["dnt"], "DO_NOT_TRACK must propagate")
	require.Equal(t, "1", seen["ci"], "WAZA_TELEMETRY_CI marker must propagate as sanitized 1")
	require.Equal(t, "no", seen["azd"], "AZURE_DEV_COLLECT_TELEMETRY must propagate")
}

func TestProcessEngine_ContextTimeoutCancelsCleanly(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer initCancel()
	require.NoError(t, eng.Initialize(initCtx))
	defer func() { _ = eng.Shutdown(context.Background()) }()

	// Establish a session before the timeout so we can prove resume fails after restart.
	first, err := eng.Execute(initCtx, &ExecutionRequest{Message: "before-timeout"})
	require.NoError(t, err)
	require.Equal(t, "proc-1:conv-test-1", first.SessionID)

	execCtx, execCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer execCancel()
	_, err = eng.Execute(execCtx, &ExecutionRequest{Message: "hang"})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	// Resuming the terminated session fails explicitly.
	_, err = eng.Execute(initCtx, &ExecutionRequest{Message: "resume-lost", SessionID: first.SessionID})
	require.ErrorContains(t, err, "cannot resume process session")

	// Independent new task automatically restarts the subprocess and allocates a new
	// generation-scoped handle even when the adapter reuses "conv-test-1".
	recovered, err := eng.Execute(initCtx, &ExecutionRequest{Message: "after-timeout"})
	require.NoError(t, err)
	require.True(t, recovered.Success)
	require.Equal(t, "Echo: after-timeout", recovered.FinalOutput)
	require.Equal(t, "proc-2:conv-test-1", recovered.SessionID)
	require.NotEqual(t, first.SessionID, recovered.SessionID)

	// The pre-restart handle remains permanently invalid even after the fresh subprocess
	// reused the same adapter session ID ("conv-test-1").
	_, err = eng.Execute(initCtx, &ExecutionRequest{Message: "stale-handle", SessionID: first.SessionID})
	require.ErrorContains(t, err, "cannot resume process session")

	// Follow-up turn on the newly allocated handle in the fresh subprocess succeeds.
	resumedNew, err := eng.Execute(initCtx, &ExecutionRequest{
		Message:      "follow-up-after-restart",
		SessionID:    recovered.SessionID,
		WorkspaceDir: recovered.WorkspaceDir,
	})
	require.NoError(t, err)
	require.True(t, resumedNew.Success)
	require.Equal(t, recovered.SessionID, resumedNew.SessionID)
	require.Equal(t, "Echo: follow-up-after-restart", resumedNew.FinalOutput)
}

func TestProcessEngine_ProtocolStrictnessAndEventDerivation(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(ctx) }()

	// success:false without errorMsg still produces non-empty ErrorMsg and ExecutionCause.
	failResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "fail-no-msg"})
	require.NoError(t, err)
	require.False(t, failResp.Success)
	require.False(t, failResp.ExecutionSucceeded)
	require.NotEmpty(t, failResp.ErrorMsg)
	require.Error(t, failResp.Failure())

	// Non-empty errorMsg forces success=false even when adapter sends success:true.
	errResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "err-with-true"})
	require.NoError(t, err)
	require.False(t, errResp.Success)
	require.False(t, errResp.ExecutionSucceeded)
	require.Equal(t, "adapter failed", errResp.ErrorMsg)

	// Unsupported usage fields (e.g. costUsd), negative counters, and explicit JSON nulls are rejected.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "usage-with-cost-usd"})
	require.ErrorContains(t, err, "unknown field \"costUsd\"")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "usage-negative"})
	require.ErrorContains(t, err, "must not be negative")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "usage-null-field"})
	require.ErrorContains(t, err, `field "inputTokens" must be an integer, not null`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "usage-null-obj"})
	require.ErrorContains(t, err, `field "usage" must be an object, not null`)

	// Adapter-supplied proc-tc-1 never collides with generated IDs; duplicate start IDs fail closed.
	freshEng := newHelperProcessEngine(nil, nil)
	require.NoError(t, freshEng.Initialize(ctx))
	defer func() { _ = freshEng.Shutdown(ctx) }()
	noCollide, err := freshEng.Execute(ctx, &ExecutionRequest{Message: "colliding-tool-ids"})
	require.NoError(t, err)
	require.Len(t, noCollide.ToolCalls, 2)
	require.Equal(t, "first_auto", noCollide.ToolCalls[0].Name)
	require.Equal(t, "explicit_colliding", noCollide.ToolCalls[1].Name)
	require.NotEqual(t, noCollide.ToolCalls[0].ID, noCollide.ToolCalls[1].ID)

	_, err = freshEng.Execute(ctx, &ExecutionRequest{Message: "duplicate-tool-ids"})
	require.ErrorContains(t, err, "duplicate tool_execution_start toolCallId")

	// Incompatible protocolVersion in initialize response fails and terminates subprocess.
	badProto := newHelperProcessEngine(nil, map[string]string{"WAZA_TEST_PROTO_VERSION": "9.9"})
	require.ErrorContains(t, badProto.Initialize(ctx), "unsupported protocolVersion")
	require.False(t, badProto.hasRunningProcess())

	// Restrictive ToolPolicy is rejected before dispatch; unrestricted policy is allowed.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "turn 1", ToolPolicy: &ToolPolicy{Mode: ToolPolicyDenyAll}})
	require.ErrorContains(t, err, "does not support restrictive tool policy")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "turn 1", ToolPolicy: &ToolPolicy{Mode: ToolPolicyAllowList}})
	require.ErrorContains(t, err, "does not support restrictive tool policy")
	unrestrictedResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "turn 1", ToolPolicy: &ToolPolicy{Mode: ToolPolicyUnrestricted}})
	require.NoError(t, err)
	require.True(t, unrestrictedResp.Success)

	// Explicit JSON null values in execute result fields are rejected.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "null-success"})
	require.ErrorContains(t, err, `field "success" must be a boolean, not null`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "null-workspace-file-val"})
	require.ErrorContains(t, err, `workspaceFiles["report.txt"] must be a string, not null`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "null-workspace-b64-val"})
	require.ErrorContains(t, err, `workspaceFilesBase64["a.bin"] must be a string, not null`)

	// 64-bit integer precision is preserved as json.Number in tool/event arguments.
	bigResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "big-int-args"})
	require.NoError(t, err)
	require.Len(t, bigResp.ToolCalls, 1)
	require.Equal(t, json.Number("9007199254740993"), bigResp.ToolCalls[0].Arguments.Extra["id"])

	// Omitted success on tool_execution_complete defaults to false (matching toolCalls).
	omittedResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "omitted-tool-success"})
	require.NoError(t, err)
	require.Len(t, omittedResp.ToolCalls, 1)
	require.False(t, omittedResp.ToolCalls[0].Success)

	// Post-RPC cancellation (e.g. during capture) kills the subprocess, invalidates the session,
	// and returns a failed partial response with observed session & usage.
	postCancelCtx, postCancel := context.WithCancel(ctx)
	postCancelResp, err := eng.Execute(postCancelCtx, &ExecutionRequest{
		Message: "turn 1",
		CaptureJudgeFiles: func(string) *models.JudgeFileCapture {
			postCancel()
			return &models.JudgeFileCapture{}
		},
	})
	require.ErrorIs(t, err, context.Canceled)
	require.NotNil(t, postCancelResp)
	require.False(t, postCancelResp.Success)
	require.NotEmpty(t, postCancelResp.SessionID)
	require.NotNil(t, postCancelResp.Usage)
	require.Equal(t, 12, postCancelResp.Usage.InputTokens)
	require.Equal(t, models.UsageProviderCustom, postCancelResp.Usage.Provider)
	require.False(t, eng.hasRunningProcess(), "post-RPC cancellation must terminate the adapter subprocess")
	_, resumeErr := eng.Execute(ctx, &ExecutionRequest{Message: "turn 2", SessionID: postCancelResp.SessionID})
	require.ErrorContains(t, resumeErr, "subprocess was terminated")

	// Missing finalOutput preserves observed session ID and usage in a failed partial response.
	noOutResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "missing-final-output-with-usage"})
	require.ErrorContains(t, err, "missing required finalOutput")
	require.NotNil(t, noOutResp)
	require.False(t, noOutResp.Success)
	require.NotEmpty(t, noOutResp.SessionID)
	require.NotNil(t, noOutResp.Usage)
	require.Equal(t, 19, noOutResp.Usage.InputTokens)
	require.Equal(t, models.UsageProviderCustom, noOutResp.Usage.Provider)
	require.NotNil(t, eng.SessionUsage(noOutResp.SessionID))
	require.Equal(t, 19, eng.SessionUsage(noOutResp.SessionID).InputTokens)
	require.Equal(t, models.UsageProviderCustom, eng.SessionUsage(noOutResp.SessionID).Provider)

	// Aggregating process adapter usage with a default Copilot helper yields "mixed" provider.
	agg := models.AggregateUsageStats([]*models.UsageStats{
		eng.SessionUsage(noOutResp.SessionID),
		{InputTokens: 10, OutputTokens: 5, Turns: 1}, // default Copilot MaaS helper (Provider == "")
	})
	require.NotNil(t, agg)
	require.Equal(t, models.UsageProviderMixed, agg.Provider)

	// A turn whose adapter omitted sessionId gets a disjoint synthetic handle that cannot collide
	// with a literal adapter sessionId like "ephemeral-1" and cannot be resumed.
	literalResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "literal-ephemeral-session-id"})
	require.NoError(t, err)
	ephemeralResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "ephemeral-no-session-id"})
	require.NoError(t, err)
	require.NotEmpty(t, ephemeralResp.SessionID)
	require.NotEqual(t, literalResp.SessionID, ephemeralResp.SessionID)
	require.Equal(t, 21, eng.SessionUsage(literalResp.SessionID).InputTokens)
	require.Equal(t, 6, eng.SessionUsage(ephemeralResp.SessionID).InputTokens)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "follow-up", SessionID: ephemeralResp.SessionID})
	require.ErrorContains(t, err, "adapter did not return a sessionId")
	resumedLiteral, err := eng.Execute(ctx, &ExecutionRequest{Message: "turn 2", SessionID: literalResp.SessionID})
	require.NoError(t, err)
	require.Equal(t, literalResp.SessionID, resumedLiteral.SessionID)

	// Output-only responses mark both tool and skill evidence unavailable; toolCalls and skillInvocations track availability independently; events: [] supplies both; null arrays are rejected.
	outOnlyResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "output-only"})
	require.NoError(t, err)
	require.True(t, outOnlyResp.ToolEvidenceUnavailable)
	require.True(t, outOnlyResp.SkillEvidenceUnavailable)

	emptyTCResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "explicit-empty-toolcalls"})
	require.NoError(t, err)
	require.False(t, emptyTCResp.ToolEvidenceUnavailable)
	require.True(t, emptyTCResp.SkillEvidenceUnavailable)

	emptySkillResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "explicit-empty-skills"})
	require.NoError(t, err)
	require.True(t, emptySkillResp.ToolEvidenceUnavailable)
	require.False(t, emptySkillResp.SkillEvidenceUnavailable)

	emptyEvResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "explicit-empty-events"})
	require.NoError(t, err)
	require.False(t, emptyEvResp.ToolEvidenceUnavailable)
	require.False(t, emptyEvResp.SkillEvidenceUnavailable)
	require.True(t, emptyEvResp.UsageEvidenceUnavailable)

	// Incomplete usage objects track token vs turn presence independently; explicit zero counters are valid and available.
	emptyUsageResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "usage-empty-obj"})
	require.NoError(t, err)
	require.True(t, emptyUsageResp.UsageEvidenceUnavailable)
	require.True(t, emptyUsageResp.TurnEvidenceUnavailable)

	turnsOnlyResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "usage-turns-only"})
	require.NoError(t, err)
	require.True(t, turnsOnlyResp.UsageEvidenceUnavailable)
	require.False(t, turnsOnlyResp.TurnEvidenceUnavailable)
	require.NotNil(t, turnsOnlyResp.Usage)
	require.True(t, turnsOnlyResp.Usage.TokensUnavailable)
	require.Equal(t, 0, turnsOnlyResp.Usage.InputTokens)
	require.Equal(t, 0, turnsOnlyResp.Usage.OutputTokens)
	require.Equal(t, 1, turnsOnlyResp.Usage.Turns)

	// Mixed multi-turn session (complete tokens on turn 1, omitted usage on turn 2) marks cumulative session tokens unavailable.
	mixed1, err := eng.Execute(ctx, &ExecutionRequest{Message: "turn 1"})
	require.NoError(t, err)
	require.False(t, eng.SessionUsage(mixed1.SessionID).TokensUnavailable)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "output-only", SessionID: mixed1.SessionID})
	require.NoError(t, err)
	mixedUsage := eng.SessionUsage(mixed1.SessionID)
	require.NotNil(t, mixedUsage)
	require.True(t, mixedUsage.TokensUnavailable)
	require.Equal(t, 0, mixedUsage.InputTokens)
	require.Equal(t, 0, mixedUsage.OutputTokens)

	// RPC error returns a failed partial response with all four availability flags marked unavailable and custom-provider sentinel.
	rpcErrResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "fail-rpc"})
	require.ErrorContains(t, err, "boom")
	require.NotNil(t, rpcErrResp)
	require.False(t, rpcErrResp.Success)
	require.True(t, rpcErrResp.ToolEvidenceUnavailable)
	require.True(t, rpcErrResp.SkillEvidenceUnavailable)
	require.True(t, rpcErrResp.UsageEvidenceUnavailable)
	require.True(t, rpcErrResp.TurnEvidenceUnavailable)
	require.NotNil(t, rpcErrResp.Usage)
	require.Equal(t, models.UsageProviderCustom, rpcErrResp.Usage.Provider)
	require.True(t, rpcErrResp.Usage.TokensUnavailable)

	// Output-only process turn + measured process turn stays UsageProviderCustom (never misclassified as "mixed").
	aggProcOnly := models.AggregateUsageStats([]*models.UsageStats{outOnlyResp.Usage, mixed1.Usage})
	require.NotNil(t, aggProcOnly)
	require.Equal(t, models.UsageProviderCustom, aggProcOnly.Provider)
	require.True(t, aggProcOnly.TokensUnavailable)

	// Non-string arguments on well-known keys (e.g. path: ["a","b"]) work for aggregate-only and events+toolCalls, while real mismatches fail.
	aggPathResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "nonstring-path-arg-aggregate"})
	require.NoError(t, err)
	require.Len(t, aggPathResp.ToolCalls, 1)
	require.Equal(t, []any{"a", "b"}, aggPathResp.ToolCalls[0].Arguments.Extra["path"])

	evPathResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "nonstring-path-arg-events-match"})
	require.NoError(t, err)
	require.Len(t, evPathResp.ToolCalls, 1)
	require.Equal(t, []any{"a", "b"}, evPathResp.ToolCalls[0].Arguments.Extra["path"])

	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "nonstring-path-arg-events-mismatch"})
	require.ErrorContains(t, err, "does not match tool events")

	// Failed partial response (e.g. workspace path escape after tool/skill arrays in raw JSON) marks dropped tool/skill sections unavailable.
	escapeResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "escape-workspace-with-tools"})
	require.ErrorContains(t, err, "invalid workspace file path")
	require.NotNil(t, escapeResp)
	require.True(t, escapeResp.ToolEvidenceUnavailable)
	require.True(t, escapeResp.SkillEvidenceUnavailable)

	tokensOnlyResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "usage-tokens-only"})
	require.NoError(t, err)
	require.False(t, tokensOnlyResp.UsageEvidenceUnavailable)
	require.True(t, tokensOnlyResp.TurnEvidenceUnavailable)
	require.NotNil(t, tokensOnlyResp.Usage)
	require.Equal(t, 12, tokensOnlyResp.Usage.InputTokens)
	require.Equal(t, 4, tokensOnlyResp.Usage.OutputTokens)

	zeroTokensResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "usage-explicit-zero-tokens"})
	require.NoError(t, err)
	require.False(t, zeroTokensResp.UsageEvidenceUnavailable)
	require.False(t, zeroTokensResp.TurnEvidenceUnavailable)
	require.NotNil(t, zeroTokensResp.Usage)
	require.Equal(t, 0, zeroTokensResp.Usage.InputTokens)
	require.Equal(t, 0, zeroTokensResp.Usage.OutputTokens)
	require.Equal(t, 0, zeroTokensResp.Usage.Turns)

	// Explicit zero process counters survive AggregateUsageStats without being collapsed to nil.
	aggZeroProc := models.AggregateUsageStats([]*models.UsageStats{zeroTokensResp.Usage})
	require.NotNil(t, aggZeroProc)
	require.False(t, aggZeroProc.TokensUnavailable)
	require.Equal(t, models.UsageProviderCustom, aggZeroProc.Provider)
	require.Equal(t, 0, aggZeroProc.InputTokens)
	require.Equal(t, 0, aggZeroProc.OutputTokens)

	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "null-events"})
	require.ErrorContains(t, err, `field "events" must be an array, not null`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "null-toolcalls"})
	require.ErrorContains(t, err, `field "toolCalls" must be an array, not null`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "null-skills"})
	require.ErrorContains(t, err, `field "skillInvocations" must be an array, not null`)

	// Silent adapter during initialize times out even when caller provides a signal-only context with no deadline.
	silent := newHelperProcessEngine(nil, map[string]string{"WAZA_TEST_SILENT_INIT": "1"})
	silent.initTimeout = 150 * time.Millisecond
	initStart := time.Now()
	err = silent.Initialize(context.Background())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(initStart), 3*time.Second)
	require.False(t, silent.hasRunningProcess())

	// Concurrent Shutdown during Initialize cancels startup and leaves no escaped subprocess.
	racing := newHelperProcessEngine(nil, map[string]string{"WAZA_TEST_SILENT_INIT": "1"})
	racing.initTimeout = 5 * time.Second
	initErrCh := make(chan error, 1)
	go func() {
		initErrCh <- racing.Initialize(context.Background())
	}()
	require.Eventually(t, func() bool {
		return racing.hasRunningProcess()
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, racing.Shutdown(ctx))
	require.Error(t, <-initErrCh)
	require.False(t, racing.hasRunningProcess())

	// An unmatched named completion must not steal an unrelated pending ID-less start
	// AND must be rejected before projecting events into grader evidence (retaining session & usage).
	orphanRes := "wrong result"
	unmatchedEvents := convertProcessEvents("go", "done", "m", []processEvent{
		{Kind: "tool_execution_start", ToolName: "read_file"},
		{Kind: "tool_execution_complete", ToolName: "write_file", Success: new(true), Result: &orphanRes},
	})
	unmatchedCalls := models.FilterToolCalls(copilotevents.ToSDK(unmatchedEvents))
	require.Len(t, unmatchedCalls, 1)
	require.Equal(t, "read_file", unmatchedCalls[0].Name)
	require.False(t, unmatchedCalls[0].Success, "orphan write_file completion must not mark read_file successful")
	require.Nil(t, unmatchedCalls[0].Result, "orphan write_file result must not attach to read_file")

	unmatchedResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "unmatched-tool-complete"})
	require.ErrorContains(t, err, "unmatched tool_execution_complete")
	require.NotNil(t, unmatchedResp)
	require.False(t, unmatchedResp.Success)
	require.Equal(t, "proc-2:conv-orphan-complete", unmatchedResp.SessionID)
	require.NotNil(t, unmatchedResp.Usage)
	require.Equal(t, 9, unmatchedResp.Usage.InputTokens)

	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "orphan-explicit-complete"})
	require.ErrorContains(t, err, "unmatched tool_execution_complete")

	// Start-only tool_execution_start without a completion must fail closed and surface unavailable tool evidence.
	danglingResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "dangling-tool-start"})
	require.ErrorContains(t, err, "dangling tool_execution_start")
	require.NotNil(t, danglingResp)
	require.False(t, danglingResp.Success)
	require.True(t, danglingResp.ToolEvidenceUnavailable)
	require.NotEmpty(t, danglingResp.SessionID)
	require.Equal(t, 8, eng.SessionUsage(danglingResp.SessionID).InputTokens)

	// durationMs presence: omitted synthesizes elapsed time, explicit 0 is preserved, negative and null are rejected.
	omittedDurResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "duration-delayed-omitted"})
	require.NoError(t, err)
	require.GreaterOrEqual(t, omittedDurResp.DurationMs, int64(15), "omitted durationMs must synthesize elapsed time")

	zeroDurResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "duration-delayed-zero"})
	require.NoError(t, err)
	require.Equal(t, int64(0), zeroDurResp.DurationMs, "explicit durationMs: 0 must be preserved, not replaced with elapsed time")

	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "duration-negative"})
	require.ErrorContains(t, err, `field "durationMs" must not be negative`)

	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "duration-null"})
	require.ErrorContains(t, err, `field "durationMs" must be an integer, not null`)

	// Completion-only tool events paired with aggregate toolCalls must fail closed.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "completion-only-with-toolcalls"})
	require.ErrorContains(t, err, "unmatched tool_execution_complete")

	// Unnamed tool starts (raw events or aggregate toolCalls) must fail closed.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "unnamed-tool-start"})
	require.ErrorContains(t, err, "without a toolName")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "unnamed-aggregate-toolcall"})
	require.ErrorContains(t, err, "missing required name")

	// Missing or unknown event kinds fail closed while retaining observed session ID and usage.
	badKindResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "missing-event-kind"})
	require.ErrorContains(t, err, `unsupported kind ""`)
	require.NotNil(t, badKindResp)
	require.False(t, badKindResp.Success)
	require.NotEmpty(t, badKindResp.SessionID)
	require.NotNil(t, eng.SessionUsage(badKindResp.SessionID))
	require.Equal(t, 11, eng.SessionUsage(badKindResp.SessionID).InputTokens)

	unknownKindResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "unknown-event-kind"})
	require.ErrorContains(t, err, `unsupported kind "tool.execution_start"`)
	require.NotNil(t, unknownKindResp)
	require.False(t, unknownKindResp.Success)
	require.NotEmpty(t, unknownKindResp.SessionID)
	require.NotNil(t, eng.SessionUsage(unknownKindResp.SessionID))
	require.Equal(t, 13, eng.SessionUsage(unknownKindResp.SessionID).InputTokens)

	// Path-only or blank-name skill_invoked events fail closed while retaining session ID and usage.
	unnamedSkillResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "unnamed-skill-event"})
	require.ErrorContains(t, err, "skill_invoked is missing required name")
	require.NotNil(t, unnamedSkillResp)
	require.False(t, unnamedSkillResp.Success)
	require.NotEmpty(t, unnamedSkillResp.SessionID)
	require.Equal(t, 15, eng.SessionUsage(unnamedSkillResp.SessionID).InputTokens)

	wsSkillResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "whitespace-skill-event"})
	require.ErrorContains(t, err, "skill_invoked is missing required name")
	require.NotNil(t, wsSkillResp)
	require.False(t, wsSkillResp.Success)
	require.Equal(t, 16, eng.SessionUsage(wsSkillResp.SessionID).InputTokens)

	// Case-insensitive alias keys and duplicate keys cannot bypass field/null checks.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "case-alias-success"})
	require.ErrorContains(t, err, `unknown field "Success"`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "duplicate-key-result"})
	require.ErrorContains(t, err, `duplicate field "success"`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "case-alias-usage"})
	require.ErrorContains(t, err, `unknown field "InputTokens"`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "toolcall-case-alias"})
	require.ErrorContains(t, err, `unknown field "Success"`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "skill-case-alias"})
	require.ErrorContains(t, err, `unknown field "Name"`)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "skill-empty-name"})
	require.ErrorContains(t, err, `missing required name`)

	// Strict JSON-RPC envelope validation rejects alias keys, dual result+error, null error, and empty responses,
	// resetting the transport so subsequent independent turns still recover cleanly.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "envelope-error-alias"})
	require.ErrorContains(t, err, `unknown field "Error"`)
	require.False(t, eng.hasRunningProcess())
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "envelope-both-result-error"})
	require.ErrorContains(t, err, "exactly one of result or error")
	require.False(t, eng.hasRunningProcess())
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "envelope-null-error"})
	require.ErrorContains(t, err, "error must be an object, not null")
	require.False(t, eng.hasRunningProcess())
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "envelope-neither-result-error"})
	require.ErrorContains(t, err, "exactly one of result or error")
	require.False(t, eng.hasRunningProcess())

	// Missing/null result and missing finalOutput are rejected; explicit empty string is valid.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "null-result"})
	require.ErrorContains(t, err, "missing or null JSON-RPC result")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "missing-final-output"})
	require.ErrorContains(t, err, "missing required finalOutput")
	emptyResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "empty-final-output"})
	require.NoError(t, err)
	require.True(t, emptyResp.Success)
	require.Equal(t, "", emptyResp.FinalOutput)
	emptySDK := copilotevents.ToSDK(emptyResp.Events)
	require.Len(t, emptySDK, 2, "explicitly empty finalOutput must still emit user + assistant message events")
	_, okUser := emptySDK[0].Data.(*copilot.UserMessageData)
	asstData, okAsst := emptySDK[1].Data.(*copilot.AssistantMessageData)
	require.True(t, okUser && okAsst)
	require.Equal(t, "", asstData.Content)

	// Omitted toolCallId correlates start & complete, derives ToolCalls + SkillInvocations,
	// synthesizes missing user/assistant endpoints, and allocates monotonic IDs across turns.
	derivedResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "events-only-no-ids"})
	require.NoError(t, err)
	require.Len(t, derivedResp.ToolCalls, 1)
	require.Equal(t, "bash", derivedResp.ToolCalls[0].Name)
	require.True(t, derivedResp.ToolCalls[0].Success)
	require.Len(t, derivedResp.SkillInvocations, 1)
	require.Equal(t, "derived-skill", derivedResp.SkillInvocations[0].Name)
	sdkEvs := copilotevents.ToSDK(derivedResp.Events)
	require.Len(t, sdkEvs, 5, "tool/skill-only events must synthesize missing user and assistant messages")
	_, okU := sdkEvs[0].Data.(*copilot.UserMessageData)
	_, okA := sdkEvs[4].Data.(*copilot.AssistantMessageData)
	require.True(t, okU && okA)
	startID1, ok1 := copilotevents.ToolCallID(sdkEvs[1])
	endID1, ok2 := copilotevents.ToolCallID(sdkEvs[2])
	require.True(t, ok1 && ok2)
	require.Equal(t, startID1, endID1)

	derivedResp2, err := eng.Execute(ctx, &ExecutionRequest{Message: "events-only-no-ids"})
	require.NoError(t, err)
	sdkEvs2 := copilotevents.ToSDK(derivedResp2.Events)
	startID2, ok3 := copilotevents.ToolCallID(sdkEvs2[1])
	endID2, ok4 := copilotevents.ToolCallID(sdkEvs2[2])
	require.True(t, ok3 && ok4)
	require.Equal(t, startID2, endID2)
	require.NotEqual(t, startID1, startID2, "generated toolCallIds must be monotonic across turns")

	// Aggregate-only toolCalls and skillInvocations synthesize matching events so frozen evidence sees them.
	aggResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "aggregate-only-tools"})
	require.NoError(t, err)
	require.Len(t, aggResp.ToolCalls, 1)
	require.Equal(t, "bash", aggResp.ToolCalls[0].Name)
	aggSDK := copilotevents.ToSDK(aggResp.Events)
	require.Len(t, models.FilterToolCalls(aggSDK), 1, "aggregate-only toolCalls must synthesize tool events")
	require.Len(t, extractSkillInvocationsFromEvents(aggSDK), 1, "aggregate-only skillInvocations must synthesize skill_invoked events")

	// Explicit empty tool result stays non-nil; nonempty error forces success=false.
	toolErrResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "tool-error-and-empty-result"})
	require.NoError(t, err)
	require.Len(t, toolErrResp.ToolCalls, 3)
	require.True(t, toolErrResp.ToolCalls[0].Success)
	require.NotNil(t, toolErrResp.ToolCalls[0].Result, "explicit empty result must remain non-nil")
	require.Equal(t, "", toolErrResp.ToolCalls[0].Result.Content)
	require.False(t, toolErrResp.ToolCalls[1].Success, "nonempty error with omitted success must force success=false")
	require.False(t, toolErrResp.ToolCalls[2].Success, "nonempty error with success:true must force success=false")

	// Inconsistent toolCalls (name or arguments) vs events fail closed while preserving session & usage.
	inconsistentResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "inconsistent-tools"})
	require.ErrorContains(t, err, "does not match tool events")
	require.NotNil(t, inconsistentResp, "consistency failure must return partial response with session & usage")
	require.False(t, inconsistentResp.Success)
	require.Equal(t, "proc-6:conv-mismatch", inconsistentResp.SessionID)
	require.NotNil(t, inconsistentResp.Usage)
	require.Equal(t, 21, inconsistentResp.Usage.InputTokens)
	require.NotNil(t, eng.SessionUsage(inconsistentResp.SessionID))
	require.Equal(t, 21, eng.SessionUsage(inconsistentResp.SessionID).InputTokens)

	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "inconsistent-tool-args"})
	require.ErrorContains(t, err, "does not match tool events")

	// Resolved workDir, instructions, skill routing flags, and nil vs explicit empty agentPaths are forwarded.
	paramResp, err := eng.Execute(ctx, &ExecutionRequest{
		Message:             "echo-params",
		WorkDir:             "sub/dir",
		AgentPaths:          []string{"/agents/a"},
		Instructions:        []InstructionFile{{Path: "RULES.md", Content: []byte("follow rules")}},
		SuppressSkillBody:   true,
		TriggerSkillRouting: true,
	})
	require.NoError(t, err)
	var echoed processExecuteParams
	require.NoError(t, json.Unmarshal([]byte(paramResp.FinalOutput), &echoed))
	require.Equal(t, filepath.Join(paramResp.WorkspaceDir, "sub", "dir"), echoed.WorkDir)
	require.NotNil(t, echoed.AgentPaths)
	require.Equal(t, []string{"/agents/a"}, *echoed.AgentPaths)
	require.Equal(t, []processInstructionFile{{Path: "RULES.md", Content: "follow rules"}}, echoed.Instructions)
	require.True(t, echoed.SuppressSkillBody)
	require.True(t, echoed.TriggerSkillRouting)

	emptyAgentsResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "echo-params", AgentPaths: []string{}})
	require.NoError(t, err)
	require.Contains(t, emptyAgentsResp.FinalOutput, `"agentPaths":[]`, "explicit empty AgentPaths must be preserved")

	nilAgentsResp, err := eng.Execute(ctx, &ExecutionRequest{Message: "echo-params", AgentPaths: nil})
	require.NoError(t, err)
	require.NotContains(t, nilAgentsResp.FinalOutput, `"agentPaths"`, "nil AgentPaths must be omitted")
}

func TestProcessEngine_QueuedCallerUnblocksOnCancel(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(context.Background()) }()

	hangCtx, hangCancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer hangCancel()
	done1 := make(chan error, 1)
	go func() {
		_, err := eng.Execute(hangCtx, &ExecutionRequest{Message: "hang"})
		done1 <- err
	}()
	time.Sleep(50 * time.Millisecond)

	waitCtx, waitCancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer waitCancel()
	start := time.Now()
	_, err := eng.Execute(waitCtx, &ExecutionRequest{Message: "queued"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 400*time.Millisecond, "queued caller must unblock when its context expires")
	require.ErrorIs(t, <-done1, context.DeadlineExceeded)
}

func TestProcessEngine_LifecycleGuardsAndInterruptShutdown(t *testing.T) {
	// Invalid config and nonexistent binary fail Initialize.
	badCfg := NewProcessEngine("m", &models.ProcessConfig{})
	require.ErrorContains(t, badCfg.Initialize(t.Context()), "requires config.process.command")

	missingBin := NewProcessEngine("m", &models.ProcessConfig{Command: filepath.Join(t.TempDir(), "does-not-exist-bin")})
	require.ErrorContains(t, missingBin.Initialize(t.Context()), "starting process engine")

	// Execute before Initialize fails.
	eng := newHelperProcessEngine(nil, nil)
	_, err := eng.Execute(t.Context(), &ExecutionRequest{Message: "early"})
	require.ErrorContains(t, err, "engine was not initialized")

	// Initialize is idempotent; SetKeepWorkspace preserves temp workspace after Shutdown.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	eng.SetKeepWorkspace(true)
	require.NoError(t, eng.Initialize(ctx))
	require.NoError(t, eng.Initialize(ctx))

	// Canceled context fails Execute immediately.
	canceled, cancelNow := context.WithCancel(ctx)
	cancelNow()
	_, err = eng.Execute(canceled, &ExecutionRequest{Message: "canceled"})
	require.ErrorIs(t, err, context.Canceled)

	// Invalid WorkDir and invalid resource path fail before RPC.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "bad-wd", WorkDir: "../escape"})
	require.ErrorContains(t, err, "workdir")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "bad-res", Resources: []ResourceFile{{Path: "../escape.txt", Content: []byte("x")}}})
	require.ErrorContains(t, err, "escapes workspace")

	// ActivityObserver and CaptureJudgeFiles are invoked during Execute.
	var judgeCaptured bool
	resp, err := eng.Execute(ctx, &ExecutionRequest{
		Message: "keep-check",
		CaptureJudgeFiles: func(dir string) *models.JudgeFileCapture {
			judgeCaptured = dir != ""
			return &models.JudgeFileCapture{}
		},
	})
	require.NoError(t, err)
	require.True(t, judgeCaptured)
	keptDir := resp.WorkspaceDir
	t.Cleanup(func() { _ = os.RemoveAll(keptDir) })

	// Shutdown while an Execute is hung unblocks the turn and is idempotent.
	hung := make(chan error, 1)
	go func() {
		_, execErr := eng.Execute(ctx, &ExecutionRequest{Message: "hang"})
		hung <- execErr
	}()
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, eng.Shutdown(ctx))
	require.NoError(t, eng.Shutdown(ctx))
	require.Error(t, <-hung)

	// Workspace preserved because SetKeepWorkspace(true) was set.
	_, statErr := os.Stat(keptDir)
	require.NoError(t, statErr)

	// Execute after Shutdown fails cleanly.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "post-shutdown"})
	require.ErrorContains(t, err, "already shut down")
}

func TestProcessEngine_CallbacksMalformedRPCAndHelpers(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(ctx) }()

	// Notifications ignored; unknown callback -> -32601; malformed user_input -> -32602.
	resp, err := eng.Execute(ctx, &ExecutionRequest{Message: "notify-and-unknown-cb"})
	require.NoError(t, err)
	require.Contains(t, resp.FinalOutput, "method not found: unknown_method")
	require.Contains(t, resp.FinalOutput, "invalid user_input params")

	// Malformed RPC envelopes reset transport so subsequent independent tasks recover cleanly.
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "wrong-id"})
	require.ErrorContains(t, err, "mismatched JSON-RPC id")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "bad-json"})
	require.ErrorContains(t, err, "decode execute message")
	recoveredAfterBadJSON, err := eng.Execute(ctx, &ExecutionRequest{Message: "after-bad-json"})
	require.NoError(t, err)
	require.Equal(t, "Echo: after-bad-json", recoveredAfterBadJSON.FinalOutput)
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "bad-jsonrpc-version"})
	require.ErrorContains(t, err, "invalid JSON-RPC version")
	recoveredAfterBadVersion, err := eng.Execute(ctx, &ExecutionRequest{Message: "after-bad-version"})
	require.NoError(t, err)
	require.Equal(t, "Echo: after-bad-version", recoveredAfterBadVersion.FinalOutput)

	// Strict user_input params decoding: reject {}, null, and {"question":null}; accept explicit {"question":""}.
	for _, raw := range []string{`{}`, `null`, `{"question":null}`, `[]`} {
		_, rpcErr := decodeProcessUserInputParams(json.RawMessage(raw))
		require.NotNil(t, rpcErr, "expected -32602 for %s", raw)
		require.Equal(t, -32602, rpcErr.Code)
	}
	okParams, rpcErr := decodeProcessUserInputParams(json.RawMessage(`{"question":""}`))
	require.Nil(t, rpcErr)
	require.NotNil(t, okParams.Question)
	require.Equal(t, "", *okParams.Question)

	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "bad-result-type"})
	require.ErrorContains(t, err, "decode execute result")
	_, err = eng.Execute(ctx, &ExecutionRequest{Message: "bad-base64"})
	require.ErrorContains(t, err, "decode base64")

	// Unit checks for bounded reader, tool arg mapping, event/aggregate consistency, and path validation.
	_, err = readBoundedLine(bufio.NewReader(strings.NewReader(strings.Repeat("a", 64)+"\n")), 16)
	require.ErrorContains(t, err, "exceeds 16 byte limit")

	args := toToolCallArgs(map[string]any{
		"path":        "a.txt",
		"file_text":   "hello",
		"command":     "ls",
		"description": "list",
		"skill":       "demo",
		"count":       3,
		"other":       "v",
	})
	require.Equal(t, "a.txt", args.Path)
	require.Equal(t, "hello", args.FileText)
	require.Equal(t, "ls", args.Command)
	require.Equal(t, "list", args.Description)
	require.Equal(t, "demo", args.Skill)
	require.Equal(t, map[string]any{"count": 3, "other": "v"}, args.Extra)

	// Event conversion handles per-event model override, unknown kinds, orphan completion, and missing user/assistant synthesis.
	orphanRes := "done"
	evs := convertProcessEvents("hi", "out", "default-m", []processEvent{
		{Kind: "assistant_message", Content: "hi", Model: "override-m"},
		{Kind: "tool_execution_complete", ToolName: "orphan", Result: &orphanRes},
		{Kind: "unknown_kind", Content: "ignored"},
	})
	require.Len(t, evs, 3)

	// Explicit-only toolCalls/skillInvocations and length/name mismatch errors.
	calls, err := resolveProcessToolCalls(nil, nil, []processToolCall{{Name: "bash", Success: true}})
	require.NoError(t, err)
	require.Len(t, calls, 1)
	rawPair := []processEvent{
		{Kind: "tool_execution_start", ToolCallID: "1", ToolName: "a"},
		{Kind: "tool_execution_complete", ToolCallID: "1", Success: new(true)},
	}
	_, err = resolveProcessToolCalls(copilotevents.ToSDK(convertProcessEvents("", "", "", rawPair)), rawPair, []processToolCall{{Name: "a", Success: true}, {Name: "b", Success: true}})
	require.ErrorContains(t, err, "inconsistent toolCalls")

	skills, err := resolveProcessSkillInvocations(nil, []processSkillInvocation{{Name: "s1"}})
	require.NoError(t, err)
	require.Len(t, skills, 1)
	skillSDK := copilotevents.ToSDK(convertProcessEvents("", "", "", []processEvent{{Kind: "skill_invoked", Name: "s1"}}))
	_, err = resolveProcessSkillInvocations(skillSDK, []processSkillInvocation{{Name: "s1"}, {Name: "s2"}})
	require.ErrorContains(t, err, "inconsistent skillInvocations")
	_, err = resolveProcessSkillInvocations(skillSDK, []processSkillInvocation{{Name: "other"}})
	require.ErrorContains(t, err, "does not match skill_invoked event")

	_, err = validateWorkspaceRelPath("/abs/path.txt")
	require.Error(t, err)
	_, err = validateWorkspaceRelPath(".")
	require.Error(t, err)
	require.Error(t, writeProcessWorkspaceFiles(context.Background(), filepath.Join(t.TempDir(), "missing-root"), map[string]string{"a": "b"}, nil))
	dirWS := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dirWS, "existing-dir"), 0o755))
	require.ErrorContains(t, writeProcessWorkspaceFiles(context.Background(), dirWS, map[string]string{"existing-dir": "data"}, nil), "is not a regular file")

	// Colliding normalized workspace file paths (within one map or across utf8/base64 maps)
	// are rejected before writing any files.
	dupWS := t.TempDir()
	require.ErrorContains(t, writeProcessWorkspaceFiles(context.Background(), dupWS, map[string]string{
		"report.txt":   "a",
		"./report.txt": "b",
		"other.txt":    "c",
	}, nil), "duplicate workspace file destination")
	_, statErr := os.Stat(filepath.Join(dupWS, "other.txt"))
	require.True(t, os.IsNotExist(statErr), "collision must abort before writing any file")

	require.ErrorContains(t, writeProcessWorkspaceFiles(context.Background(), dupWS,
		map[string]string{"dir/out.bin": "utf8"},
		map[string]string{"./dir//out.bin": base64.StdEncoding.EncodeToString([]byte("raw"))},
	), "duplicate workspace file destination")

	// Case-folded collisions (for Windows and case-insensitive macOS workspaces) are also rejected before writing any file.
	caseWS := t.TempDir()
	require.ErrorContains(t, writeProcessWorkspaceFiles(context.Background(), caseWS, map[string]string{
		"Report.txt": "upper",
		"report.txt": "lower",
		"other.txt":  "side-effect",
	}, nil), "duplicate workspace file destination")
	_, statErr = os.Stat(filepath.Join(caseWS, "other.txt"))
	require.True(t, os.IsNotExist(statErr), "case-folded collision must abort before writing any file")

	require.ErrorContains(t, writeProcessWorkspaceFiles(context.Background(), caseWS,
		map[string]string{"Dir/Out.bin": "utf8"},
		map[string]string{"dir/out.bin": base64.StdEncoding.EncodeToString([]byte("raw"))},
	), "duplicate workspace file destination")

	// Canceled context stops workspace materialization and workspace/judge capture immediately.
	cancelWS := t.TempDir()
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	require.ErrorIs(t, writeProcessWorkspaceFiles(canceledCtx, cancelWS, map[string]string{
		"a.txt": "1",
		"b.txt": "2",
	}, nil), context.Canceled)
	entries, err := os.ReadDir(cancelWS)
	require.NoError(t, err)
	require.Empty(t, entries, "canceled materialization must not write remaining files")

	judgeCalled := false
	captured := captureProcessTurnWorkspace(canceledCtx, &ExecutionRequest{
		CaptureJudgeFiles: func(string) *models.JudgeFileCapture {
			judgeCalled = true
			return &models.JudgeFileCapture{}
		},
	}, cancelWS)
	require.NoError(t, captured.err)
	require.Nil(t, captured.files)
	require.Nil(t, captured.judgeFiles)
	require.False(t, judgeCalled, "canceled context must skip workspace and judge capture")
	require.NotEmpty(t, bytes.TrimSpace([]byte("ok")))
}

func TestProcessEngine_ShutdownCancelsUserInputCallbackAndReturnsRPCError(t *testing.T) {
	// 1) Shutdown cancels an in-flight user_input responder callback cleanly.
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))

	entered := make(chan struct{})
	script, err := NewUserInputScript(nil)
	require.NoError(t, err)
	script.SetFallback(func(cbCtx context.Context, _ copilot.UserInputRequest) (string, error) {
		close(entered)
		<-cbCtx.Done()
		return "", cbCtx.Err()
	})

	execDone := make(chan error, 1)
	go func() {
		_, execErr := eng.Execute(ctx, &ExecutionRequest{Message: "ask-user", UserInput: script})
		execDone <- execErr
	}()
	<-entered

	shutCtx, shutCancel := context.WithTimeout(ctx, 3*time.Second)
	defer shutCancel()
	require.NoError(t, eng.Shutdown(shutCtx))
	require.Error(t, <-execDone)

	// 2) If a callback ignores cancellation, Shutdown respects its own deadline, leaves
	// the engine-owned workspace intact while active, and a retry Shutdown cleans it up afterward.
	eng2 := newHelperProcessEngine(nil, nil)
	require.NoError(t, eng2.Initialize(ctx))
	entered2 := make(chan struct{})
	release2 := make(chan struct{})
	script2, err := NewUserInputScript(nil)
	require.NoError(t, err)
	script2.SetFallback(func(_ context.Context, _ copilot.UserInputRequest) (string, error) {
		close(entered2)
		<-release2
		return "", context.Canceled
	})
	execDone2 := make(chan error, 1)
	go func() {
		_, execErr := eng2.Execute(ctx, &ExecutionRequest{Message: "ask-user", UserInput: script2})
		execDone2 <- execErr
	}()
	<-entered2

	eng2.mtx.Lock()
	require.Len(t, eng2.workspaces, 1)
	ownedWS := eng2.workspaces[0]
	eng2.mtx.Unlock()

	shortCtx, shortCancel := context.WithTimeout(ctx, 120*time.Millisecond)
	defer shortCancel()
	err = eng2.Shutdown(shortCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	_, statErr := os.Stat(ownedWS)
	require.NoError(t, statErr, "timed-out Shutdown must not delete active engine-owned workspace")
	close(release2)
	require.Error(t, <-execDone2)

	// Retry Shutdown now that the active turn exited; it must finish removing ownedWS.
	require.NoError(t, eng2.Shutdown(ctx))
	_, statErr = os.Stat(ownedWS)
	require.True(t, os.IsNotExist(statErr), "retry Shutdown must remove engine-owned workspace once active turn finishes")

	// 3) Graceful Shutdown surfaces shutdown RPC errors while still cleaning up workspaces.
	eng3 := newHelperProcessEngine(nil, map[string]string{"WAZA_TEST_FAIL_SHUTDOWN": "1"})
	require.NoError(t, eng3.Initialize(ctx))
	resp3, err := eng3.Execute(ctx, &ExecutionRequest{Message: "turn 1"})
	require.NoError(t, err)
	shutErr := eng3.Shutdown(ctx)
	require.ErrorContains(t, shutErr, "flush failed")
	_, statErr = os.Stat(resp3.WorkspaceDir)
	require.True(t, os.IsNotExist(statErr), "workspaces must still be cleaned up on shutdown RPC error")
}

func TestProcessEngine_CancelWatcherTerminatesAdapterDuringBlockedCallback(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(ctx) }()

	entered := make(chan struct{})
	release := make(chan struct{})
	script, err := NewUserInputScript(nil)
	require.NoError(t, err)
	script.SetFallback(func(_ context.Context, _ copilot.UserInputRequest) (string, error) {
		close(entered)
		// Deliberately ignore cbCtx to simulate a stalled responder callback.
		<-release
		return "", context.DeadlineExceeded
	})

	turnCtx, cancelTurn := context.WithCancel(ctx)
	execDone := make(chan error, 1)
	go func() {
		_, execErr := eng.Execute(turnCtx, &ExecutionRequest{Message: "ask-user", UserInput: script})
		execDone <- execErr
	}()

	<-entered
	require.True(t, eng.hasRunningProcess())
	cancelTurn()

	// The turn-scoped cancellation watcher must terminate the subprocess promptly
	// even while the callback is still blocked ignoring turnCtx.
	require.Eventually(t, func() bool {
		return !eng.hasRunningProcess()
	}, 3*time.Second, 20*time.Millisecond, "subprocess must be terminated when turnCtx expires during a blocked callback")

	close(release)
	require.Error(t, <-execDone)

	// Disarmed watcher from the canceled turn must never terminate a later healthy generation.
	resp, err := eng.Execute(ctx, &ExecutionRequest{Message: "turn 1"})
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.True(t, eng.hasRunningProcess())
}

func TestDecodeProcessUserInputParams_StrictKeysAndNulls(t *testing.T) {
	// Valid params (including explicitly empty question string) succeed.
	valid, rpcErr := decodeProcessUserInputParams(json.RawMessage(`{"question":"","choices":["prod"],"allowFreeform":false}`))
	require.Nil(t, rpcErr)
	require.NotNil(t, valid.Question)
	require.Equal(t, "", *valid.Question)
	require.NotNil(t, valid.AllowFreeform)
	require.False(t, *valid.AllowFreeform)

	for _, tc := range []struct {
		name    string
		payload string
		wantMsg string
	}{
		{
			name:    "case-alias allowFreeform",
			payload: `{"question":"Env?","choices":["prod"],"allowFreeform":false,"AllowFreeform":true}`,
			wantMsg: `unknown field "AllowFreeform"`,
		},
		{
			name:    "duplicate key",
			payload: `{"question":"Env?","allowFreeform":false,"allowFreeform":true}`,
			wantMsg: `duplicate field "allowFreeform"`,
		},
		{
			name:    "null allowFreeform",
			payload: `{"question":"Env?","allowFreeform":null}`,
			wantMsg: `field "allowFreeform" must not be null`,
		},
		{
			name:    "null question",
			payload: `{"question":null}`,
			wantMsg: `field "question" must not be null`,
		},
		{
			name:    "missing question",
			payload: `{}`,
			wantMsg: `missing required question string`,
		},
		{
			name:    "null params",
			payload: `null`,
			wantMsg: `must be an object, not null`,
		},
		{
			name:    "null choice element",
			payload: `{"question":"env?","choices":["prod",null],"allowFreeform":false}`,
			wantMsg: `choices[1] must be a string, not null`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errObj := decodeProcessUserInputParams(json.RawMessage(tc.payload))
			require.NotNil(t, errObj)
			require.Equal(t, -32602, errObj.Code)
			require.Contains(t, errObj.Message, tc.wantMsg)
		})
	}
}

type scriptedUsageExecutor struct {
	responses []*ExecutionResponse
	idx       int
}

func (s *scriptedUsageExecutor) Execute(context.Context, *ExecutionRequest) (*ExecutionResponse, error) {
	resp := s.responses[s.idx]
	s.idx++
	return resp, nil
}

func TestUsageScopeAndMerge_RetainUnavailableWhenFirstTurnOmitsUsage(t *testing.T) {
	// Named session: turn 1 omits usage (nil + UsageEvidenceUnavailable), turn 2 reports tokens.
	ctx, scope := NewUsageScope(context.Background())
	execNamed := &scriptedUsageExecutor{responses: []*ExecutionResponse{
		{SessionID: "proc-1:s1", Success: true, UsageEvidenceUnavailable: true},
		{SessionID: "proc-1:s1", Success: true, Usage: &models.UsageStats{InputTokens: 15, OutputTokens: 5, Provider: models.UsageProviderCustom}},
	}}
	r1, err := ExecuteRecorded(ctx, execNamed, &ExecutionRequest{Message: "t1"})
	require.NoError(t, err)
	r2, err := ExecuteRecorded(ctx, execNamed, &ExecutionRequest{Message: "t2", SessionID: "proc-1:s1"})
	require.NoError(t, err)

	MergeResponseUsage(r1, r2)
	require.NotNil(t, r1.Usage)
	require.True(t, r1.Usage.TokensUnavailable)
	require.Equal(t, 0, r1.Usage.InputTokens)
	require.Equal(t, 0, r1.Usage.OutputTokens)

	scopeUsage := models.AggregateUsageStats([]*models.UsageStats{scope.Snapshot().Sessions[0].Usage})
	require.NotNil(t, scopeUsage)
	require.True(t, scopeUsage.TokensUnavailable)
	require.Equal(t, 0, scopeUsage.InputTokens)
	require.Equal(t, 0, scopeUsage.OutputTokens)

	// Anonymous executions: first omits usage, second reports tokens.
	ctxAnon, scopeAnon := NewUsageScope(context.Background())
	execAnon := &scriptedUsageExecutor{responses: []*ExecutionResponse{
		{Success: true, UsageEvidenceUnavailable: true},
		{Success: true, Usage: &models.UsageStats{InputTokens: 20, OutputTokens: 8, Provider: models.UsageProviderCustom}},
	}}
	a1, err := ExecuteRecorded(ctxAnon, execAnon, &ExecutionRequest{Message: "a1"})
	require.NoError(t, err)
	a2, err := ExecuteRecorded(ctxAnon, execAnon, &ExecutionRequest{Message: "a2"})
	require.NoError(t, err)

	MergeResponseUsage(a1, a2)
	require.NotNil(t, a1.Usage)
	require.True(t, a1.Usage.TokensUnavailable)
	require.Equal(t, 0, a1.Usage.InputTokens)

	var anonStats []*models.UsageStats
	for _, s := range scopeAnon.Snapshot().Sessions {
		anonStats = append(anonStats, s.Usage)
	}
	anonAgg := models.AggregateUsageStats(anonStats)
	require.NotNil(t, anonAgg)
	require.True(t, anonAgg.TokensUnavailable)
	require.Equal(t, 0, anonAgg.InputTokens)
}

func TestProcessEngine_KillTerminatesOwnedProcessTree(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(context.Background()) }()

	ws := t.TempDir()
	pidFile := filepath.Join(ws, "child.pid")
	execCtx, execCancel := context.WithCancel(ctx)
	defer execCancel()
	execDone := make(chan error, 1)
	go func() {
		_, execErr := eng.Execute(execCtx, &ExecutionRequest{Message: "spawn-child-and-hang", WorkspaceDir: ws})
		execDone <- execErr
	}()

	var rawPID []byte
	require.Eventually(t, func() bool {
		var readErr error
		rawPID, readErr = os.ReadFile(pidFile)
		return readErr == nil && len(bytes.TrimSpace(rawPID)) > 0
	}, 5*time.Second, 25*time.Millisecond, "adapter should spawn child and write child.pid")

	execCancel()
	require.ErrorIs(t, <-execDone, context.Canceled)

	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	require.NoError(t, err)
	require.Greater(t, pid, 0)

	// Poll briefly for OS teardown of the terminated child process.
	require.Eventually(t, func() bool {
		return !processPIDAlive(pid)
	}, 3*time.Second, 50*time.Millisecond, "descendant process %d should be terminated with the adapter", pid)

	// EOF-exiting adapter path: adapter spawns a descendant and exits immediately on Shutdown/stdin EOF.
	engEOF := newHelperProcessEngine(nil, nil)
	require.NoError(t, engEOF.Initialize(ctx))
	wsEOF := t.TempDir()
	respEOF, err := engEOF.Execute(ctx, &ExecutionRequest{Message: "spawn-child-and-exit-on-eof", WorkspaceDir: wsEOF})
	require.NoError(t, err)
	require.Equal(t, "spawned", respEOF.FinalOutput)
	rawEOF, err := os.ReadFile(filepath.Join(wsEOF, "child.pid"))
	require.NoError(t, err)
	pidEOF, err := strconv.Atoi(strings.TrimSpace(string(rawEOF)))
	require.NoError(t, err)
	require.NoError(t, engEOF.Shutdown(ctx))
	require.Eventually(t, func() bool {
		return !processPIDAlive(pidEOF)
	}, 3*time.Second, 50*time.Millisecond, "descendant process %d of EOF-exiting adapter should be terminated on Shutdown", pidEOF)
}

func TestProcessEngine_ExecuteRejectsNullEventFields(t *testing.T) {
	eng := newHelperProcessEngine(nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, eng.Initialize(ctx))
	defer func() { _ = eng.Shutdown(context.Background()) }()

	for _, tc := range []struct {
		msg       string
		wantField string
	}{
		{msg: "null-event-success", wantField: `"success"`},
		{msg: "null-event-result", wantField: `"result"`},
	} {
		t.Run(tc.msg, func(t *testing.T) {
			resp, err := eng.Execute(ctx, &ExecutionRequest{Message: tc.msg})
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantField)
			require.Contains(t, err.Error(), "must not be null")
			require.NotNil(t, resp)
			require.False(t, resp.Success)
			require.True(t, resp.ToolEvidenceUnavailable)
		})
	}

	// Unit check across additional typed event fields.
	for _, raw := range []string{
		`{"kind":null}`,
		`{"kind":"assistant_message","content":null}`,
		`{"kind":"tool_execution_start","toolCallId":"x","toolName":"bash","arguments":null}`,
		`{"kind":"skill_invoked","name":null}`,
	} {
		var ev processEvent
		err := json.Unmarshal([]byte(raw), &ev)
		require.Error(t, err, "payload %s should be rejected", raw)
		require.Contains(t, err.Error(), "must not be null")
	}
}
