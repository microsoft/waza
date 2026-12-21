package orchestration

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/graders/argmatcher"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

func TestToolConstraintGradeWithNullOrOmittedLiveArguments(t *testing.T) {
	grader, err := graders.NewToolConstraintGrader("query", models.ToolConstraintGraderParameters{
		RejectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: map[string]argmatcher.Matcher{
			"query": {Kind: argmatcher.KindEquals, Equals: "auth"},
		}}},
	})
	require.NoError(t, err)
	for _, args := range []string{`,"arguments":null`, ""} {
		t.Run(args, func(t *testing.T) {
			events := decodeEventLines(t, wireEvent("tool.execution_start", `{"toolCallId":"x","toolName":"search"`+args+`}`))
			session := &models.SessionDigest{ToolCalls: models.FilterToolCalls(events)}
			canonical := buildToolEvents(events)
			require.Len(t, session.ToolCalls, 1)
			require.Len(t, canonical, 1)
			require.Nil(t, canonical[0].Args)
			require.JSONEq(t, `{}`, string(session.ToolCalls[0].ArgumentProjection))

			ctx := &graders.Context{Session: session, ToolEvents: canonical}
			result, err := grader.Grade(t.Context(), ctx)
			require.NoError(t, err)
			require.True(t, result.Passed)

			data, err := json.Marshal(session)
			require.NoError(t, err)
			ctx.Session = new(models.SessionDigest)
			require.NoError(t, json.Unmarshal(data, ctx.Session))
			result, err = grader.Grade(t.Context(), ctx)
			require.NoError(t, err)
			require.True(t, result.Passed)

			ctx.Session.ToolCalls[0].ArgumentProjection = nil
			result, err = grader.Grade(t.Context(), ctx)
			require.ErrorContains(t, err, "insufficient argument evidence")
			require.Nil(t, result)
		})
	}
}

func TestToolConstraintDuplicateStartEvidence(t *testing.T) {
	const search = `{"toolCallId":"c1","toolName":"search","arguments":{"query":"auth"}}`
	const other = `{"toolCallId":"c1","toolName":"other","arguments":{}}`
	const distinct = `{"toolCallId":"c2","toolName":"other","arguments":{}}`
	for _, tc := range []struct {
		name, first, second, tool string
		wantError, wantPass       bool
	}{
		{"search first", search, other, "^search$", true, false},
		{"search last", other, search, "^search$", true, false},
		{"distinct IDs", search, distinct, "^search$", false, false},
		{"unrelated constraint", search, other, "^unrelated$", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := decodeEventLines(t, wireEvent("tool.execution_start", tc.first), wireEvent("tool.execution_start", tc.second))
			grader, err := graders.NewToolConstraintGrader("query", models.ToolConstraintGraderParameters{
				RejectTools: []models.ToolSpecParameters{{Tool: tc.tool, Args: map[string]argmatcher.Matcher{
					"query": {Kind: argmatcher.KindEquals, Equals: "auth"},
				}}},
			})
			require.NoError(t, err)
			ctx := &graders.Context{
				Session:    &models.SessionDigest{ToolCalls: models.FilterToolCalls(events)},
				ToolEvents: buildToolEvents(events),
			}
			result, err := grader.Grade(t.Context(), ctx)
			if tc.wantError {
				require.ErrorContains(t, err, `duplicate digest tool call ID "c1"`)
				require.Nil(t, result)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantPass, result.Passed)
		})
	}
}

func TestRunBenchmarkPreservesFreeformToolEvidence(t *testing.T) {
	const patch = "*** Begin Patch\n*** Add File: report.txt\n+PRIVATE_PATCH_CANARY\n*** End Patch"
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"),
		[]byte("id: patch\nname: patch\ninputs:\n  prompt: Write the synthetic report.\n"), 0o600))
	args, err := json.Marshal(patch)
	require.NoError(t, err)
	events := decodeEventLines(t,
		wireEvent("tool.execution_start", `{"toolCallId":"patch-call","toolName":"apply_patch","arguments":`+string(args)+`}`),
		wireEvent("tool.execution_complete", `{"toolCallId":"patch-call","success":true,"result":{"content":"applied"}}`),
		wireEvent("assistant.message", `{"content":"done"}`),
		wireEvent("session.idle", `{}`),
	)
	client := &copilotfake.Client{Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
		return events, nil
	}}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "freeform-evidence"},
		Config: models.Config{EngineType: "copilot-sdk", ModelID: "actor-model",
			TrialsPerTask: 1, TimeoutSec: 30},
		Tasks: []string{"task.yaml"},
		Graders: []models.GraderConfig{{
			Kind: models.GraderKindInlineScript, Identifier: "raw-evidence",
			Parameters: models.InlineScriptGraderParameters{
				Language: models.LanguageJavascript,
				Assertions: []string{
					"tool_calls.length === 1 && tool_calls[0].name === 'apply_patch' && tool_calls[0].success === true",
					"Object.values(tool_calls[0].arguments).every(v => v === '')",
					"tool_events.length === 1 && typeof tool_events[0].args === 'string' && tool_events[0].args.includes('PRIVATE_PATCH_CANARY') && tool_events[0].success === true",
					"transcript.some(e => e.type === 'tool.execution_start' && e.arguments === tool_events[0].args)",
				},
			},
		}},
	}
	outcome, err := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), client.Engine()).RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Len(t, outcome.TestOutcomes, 1)
	require.Len(t, outcome.TestOutcomes[0].Runs, 1)
	run := outcome.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusPassed, run.Status)
	require.True(t, run.Validations["raw-evidence"].Passed, "%+v", run.Validations)
	data, err := json.Marshal(outcome)
	require.NoError(t, err)
	restored, err := models.ParseEvaluationOutcome(data, "results.json")
	require.NoError(t, err)
	saved := restored.TestOutcomes[0].Runs[0]
	require.Len(t, saved.ToolEvents, 1)
	require.Equal(t, patch, saved.ToolEvents[0].Args)
	require.True(t, saved.ToolEvents[0].Success)
	require.Len(t, saved.SessionDigest.ToolCalls, 1)
	require.Equal(t, models.ToolCallArgs{}, saved.SessionDigest.ToolCalls[0].Arguments)
	require.NotContains(t, logs.String(), "PRIVATE_PATCH_CANARY")
	require.NotContains(t, logs.String(), "WARN")
}

func mkEvent(ts time.Time, data copilot.SessionEventData) copilot.SessionEvent {
	return copilot.SessionEvent{Timestamp: ts, Data: data}
}

func TestBuildToolEvents_EmptyReturnsNil(t *testing.T) {
	require.Nil(t, buildToolEvents(nil))
	require.Nil(t, buildToolEvents([]copilot.SessionEvent{}))
}

func TestBuildToolEvents_PairsStartAndCompleteByID(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{
			ToolCallID: "call-a",
			ToolName:   "bash",
			Arguments:  map[string]any{"command": "go test ./..."},
		}),
		mkEvent(t0.Add(150*time.Millisecond), &copilot.ToolExecutionCompleteData{
			ToolCallID: "call-a",
			Success:    true,
			Result:     &copilot.ToolExecutionCompleteResult{Content: "ok"},
		}),
	}

	out := buildToolEvents(events)
	require.Len(t, out, 1)
	te := out[0]
	require.Equal(t, "call-a", te.ToolCallID)
	require.Equal(t, "bash", te.ToolName)
	require.Equal(t, 1, te.Sequence)
	require.Equal(t, 1, te.Turn)
	require.True(t, te.Success)
	require.Equal(t, int64(150), te.DurationMs)
	require.Equal(t, "", te.Error)

	argsMap, ok := te.Args.(map[string]any)
	require.True(t, ok)
	require.Equal(t, "go test ./...", argsMap["command"])
}

func TestBuildToolEvents_PreservesDuplicateStartOccurrences(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	firstArgs := map[string]any{"query": "auth"}
	secondArgs := map[string]any{"query": "docs"}
	firstResult := &copilot.ToolExecutionCompleteResult{Content: "first"}
	secondResult := &copilot.ToolExecutionCompleteResult{Content: "second"}
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.AssistantMessageData{Content: "first turn"}),
		mkEvent(t0.Add(time.Millisecond), &copilot.ToolExecutionStartData{ToolCallID: "c1", ToolName: "search", Arguments: firstArgs}),
		mkEvent(t0.Add(2*time.Millisecond), &copilot.AssistantMessageData{Content: "second turn"}),
		mkEvent(t0.Add(3*time.Millisecond), &copilot.ToolExecutionStartData{ToolCallID: "c1", ToolName: "other", Arguments: secondArgs}),
		mkEvent(t0.Add(4*time.Millisecond), &copilot.ToolExecutionStartData{ToolCallID: "c1", ToolName: "pending"}),
		mkEvent(t0.Add(5*time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "c1", Success: true, Result: firstResult}),
		mkEvent(t0.Add(9*time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "c1", Success: false, Result: secondResult}),
	}
	tape := buildToolEvents(events)
	calls := models.FilterToolCalls(events)
	require.Len(t, tape, 3)
	require.Len(t, calls, 3)
	require.Equal(t, []string{"search", "other", "pending"}, []string{tape[0].ToolName, tape[1].ToolName, tape[2].ToolName})
	require.Equal(t, []string{"search", "other", "pending"}, []string{calls[0].Name, calls[1].Name, calls[2].Name})
	require.Equal(t, []int{1, 2, 3}, []int{tape[0].Sequence, tape[1].Sequence, tape[2].Sequence})
	require.Equal(t, []int{1, 2, 2}, []int{tape[0].Turn, tape[1].Turn, tape[2].Turn})
	require.Equal(t, []int64{4, 6, 0}, []int64{tape[0].DurationMs, tape[1].DurationMs, tape[2].DurationMs})
	require.Equal(t, []bool{true, false, false}, []bool{tape[0].Success, tape[1].Success, tape[2].Success})
	require.Equal(t, []bool{true, false, false}, []bool{calls[0].Success, calls[1].Success, calls[2].Success})
	require.Equal(t, firstArgs, tape[0].Args)
	require.Equal(t, secondArgs, tape[1].Args)
	require.JSONEq(t, `{"query":"auth"}`, string(calls[0].ArgumentProjection))
	require.JSONEq(t, `{"query":"docs"}`, string(calls[1].ArgumentProjection))
	require.Equal(t, normalizeResultValue(firstResult), tape[0].Result)
	require.Equal(t, normalizeResultValue(secondResult), tape[1].Result)
	require.Equal(t, firstResult, calls[0].Result)
	require.Equal(t, secondResult, calls[1].Result)
	require.Nil(t, tape[2].Result)
	require.Nil(t, calls[2].Result)
}

func TestBuildToolEvents_TurnIncrementsAtAssistantMessage(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		// pre-turn tool call lands in turn 1
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "c0", ToolName: "view"}),
		mkEvent(t0.Add(10*time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "c0", Success: true}),
		mkEvent(t0.Add(20*time.Millisecond), &copilot.AssistantMessageData{Content: "first turn"}),
		mkEvent(t0.Add(30*time.Millisecond), &copilot.ToolExecutionStartData{ToolCallID: "c1", ToolName: "bash"}),
		mkEvent(t0.Add(40*time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "c1", Success: true}),
		mkEvent(t0.Add(50*time.Millisecond), &copilot.AssistantMessageData{Content: "second turn"}),
		mkEvent(t0.Add(60*time.Millisecond), &copilot.ToolExecutionStartData{ToolCallID: "c2", ToolName: "edit"}),
		mkEvent(t0.Add(70*time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "c2", Success: true}),
	}

	out := buildToolEvents(events)
	require.Len(t, out, 3)
	require.Equal(t, 1, out[0].Turn)
	require.Equal(t, 1, out[1].Turn)
	require.Equal(t, 2, out[2].Turn)

	// Sequence is monotonically increasing in start order.
	require.Equal(t, 1, out[0].Sequence)
	require.Equal(t, 2, out[1].Sequence)
	require.Equal(t, 3, out[2].Sequence)
}

func TestBuildToolEvents_MissingCompleteStaysPending(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "orphan", ToolName: "bash"}),
	}
	out := buildToolEvents(events)
	require.Len(t, out, 1)
	require.Equal(t, "orphan", out[0].ToolCallID)
	require.False(t, out[0].Success)
	require.Equal(t, int64(0), out[0].DurationMs)
}

func TestBuildToolEvents_FailureCapturesErrorMessage(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "x", ToolName: "bash"}),
		mkEvent(t0.Add(5*time.Millisecond), &copilot.ToolExecutionCompleteData{
			ToolCallID: "x",
			Success:    false,
			Result:     &copilot.ToolExecutionCompleteResult{Content: "boom"},
		}),
	}
	out := buildToolEvents(events)
	require.Len(t, out, 1)
	require.False(t, out[0].Success)
	require.NotEmpty(t, out[0].Error, "Error should be populated when Success=false")
}

func TestBuildToolEvents_IgnoresUnknownCompleteIDs(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "a", ToolName: "bash"}),
		mkEvent(t0.Add(1*time.Millisecond), &copilot.ToolExecutionCompleteData{
			ToolCallID: "ghost",
			Success:    true,
		}),
	}
	out := buildToolEvents(events)
	require.Len(t, out, 1)
	require.Equal(t, "a", out[0].ToolCallID)
	require.False(t, out[0].Success, "matching event was the ghost ID; original 'a' has no complete")
}

func TestBuildToolEvents_SkipsStartEventsMissingRequiredFields(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "", ToolName: "bash"}),
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "id", ToolName: ""}),
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "good", ToolName: "view"}),
		mkEvent(t0.Add(time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "good", Success: true}),
	}
	out := buildToolEvents(events)
	require.Len(t, out, 1)
	require.Equal(t, "good", out[0].ToolCallID)
}

func TestBuildToolEvents_NilArgsAreNotEmitted(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "x", ToolName: "bash"}),
		mkEvent(t0.Add(time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "x", Success: true}),
	}
	out := buildToolEvents(events)
	require.Len(t, out, 1)
	require.Nil(t, out[0].Args)
}
