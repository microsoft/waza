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
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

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

func TestRunBenchmarkRecordsCanonicalCorrelationErrorAsUnscored(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(`id: ambiguous
name: ambiguous
inputs:
  prompt: Search.
graders:
  - name: completed
    type: code
    config:
      assertions: ["true"]
  - name: constrained
    type: tool_constraint
    config:
      expect_tools:
        - tool: ^search$
          args:
            query: {equals: auth}
`), 0o600))
	events := []copilot.SessionEvent{
		{Data: &copilot.ToolExecutionStartData{
			ToolCallID: "duplicate", ToolName: "search", Arguments: map[string]any{"query": "auth"},
		}},
		{Data: &copilot.ToolExecutionStartData{
			ToolCallID: "duplicate", ToolName: "search", Arguments: map[string]any{"query": "other"},
		}},
		{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "duplicate", Success: true}},
		{Data: &copilot.AssistantMessageData{Content: "done"}},
		{Data: &copilot.SessionIdleData{}},
	}
	client := &copilotfake.Client{Send: func(*copilot.CreateSessionOptions, copilot.MessageOptions) ([]copilot.SessionEvent, error) {
		return events, nil
	}}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "canonical-error"},
		Config: models.Config{
			EngineType: "copilot-sdk", ModelID: "actor-model", TrialsPerTask: 1, TimeoutSec: 30,
		},
		Tasks: []string{"task.yaml"},
	}

	outcome, err := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), client.Engine()).RunBenchmark(t.Context())
	require.NoError(t, err)
	run := outcome.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, "duplicate digest tool call ID")
	require.Empty(t, run.Validations)
	require.Contains(t, run.PartialValidations, "completed")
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

func TestBuildToolEvents_LiveNilArgsAreOmitted(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "x", ToolName: "bash"}),
		mkEvent(t0.Add(time.Millisecond), &copilot.ToolExecutionCompleteData{ToolCallID: "x", Success: true}),
	}
	out := buildToolEvents(events)
	require.Len(t, out, 1)
	require.Nil(t, out[0].Args)
	require.False(t, out[0].HasArgs())
	data, err := json.Marshal(out[0])
	require.NoError(t, err)
	require.NotContains(t, string(data), `"args"`)
}

func TestBuildToolEvents_ResultKeepsLiveJSONNormalization(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	events := []copilot.SessionEvent{
		mkEvent(t0, &copilot.ToolExecutionStartData{ToolCallID: "x", ToolName: "read", Arguments: map[string]any{}}),
		mkEvent(t0.Add(time.Millisecond), &copilot.ToolExecutionCompleteData{
			ToolCallID: "x",
			Success:    true,
			Result: &copilot.ToolExecutionCompleteResult{
				StructuredContent: map[string]any{"value": json.Number("9007199254740993")},
			},
		}),
	}

	out := buildToolEvents(events)
	require.Len(t, out, 1)
	result := out[0].Result.(map[string]any)
	structured := result["structuredContent"].(map[string]any)
	require.IsType(t, float64(0), structured["value"])
	require.Equal(t, float64(9007199254740992), structured["value"])
}
