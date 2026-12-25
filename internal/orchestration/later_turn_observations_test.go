package orchestration

import (
	"encoding/json"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/responder"
	"github.com/stretchr/testify/require"
)

func TestFailedLaterTurnPreservesObservationsInSavedResult(t *testing.T) {
	for _, mode := range []struct {
		name      string
		responder bool
	}{
		{name: "follow_up"},
		{name: "responder_reply", responder: true},
	} {
		for _, cumulative := range []bool{false, true} {
			t.Run(mode.name+map[bool]string{false: "/per_turn", true: "/cumulative"}[cumulative], func(t *testing.T) {
				workspace := t.TempDir()
				firstUsage := &models.UsageStats{Turns: 1, InputTokens: 10, OutputTokens: 2}
				lastUsage := &models.UsageStats{Turns: 1, InputTokens: 20, OutputTokens: 3}
				if cumulative {
					lastUsage = &models.UsageStats{Turns: 2, InputTokens: 30, OutputTokens: 5}
				}
				first := &execution.ExecutionResponse{
					Success: true, SessionID: "session", WorkspaceDir: workspace,
					WorkspaceFiles: map[string][]byte{"output.txt": []byte("first output")},
					JudgeFiles:     &models.JudgeFileCapture{},
					FinalOutput:    "first output", DurationMs: 100, Usage: firstUsage, UsageIsCumulative: cumulative,
					Events: copilotevents.FromSDK([]copilot.SessionEvent{{
						Data: &copilot.AssistantMessageData{Content: "first output"},
					}}),
					ToolCalls:        []models.ToolCall{{ID: "first", Name: "view", Success: true}},
					SkillInvocations: []execution.SkillInvocation{{Name: "first-skill", Path: "/skills/first"}},
				}
				const failure = "scripted follow-up failed"
				last := &execution.ExecutionResponse{
					Success: false, SessionID: "session", WorkspaceDir: workspace,
					ErrorMsg: failure, FinalOutput: "failed partial output",
					DurationMs: 200, Usage: lastUsage, UsageIsCumulative: cumulative,
					Events: copilotevents.FromSDK([]copilot.SessionEvent{
						{Data: &copilot.SessionResumeData{}},
						{Data: &copilot.ToolExecutionStartData{ToolCallID: "last", ToolName: "edit", Arguments: map[string]any{"path": "output.txt"}}},
						{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "last", Success: true}},
					}),
					ToolCalls:        []models.ToolCall{{ID: "last", Name: "edit", Success: true}},
					SkillInvocations: []execution.SkillInvocation{{Name: "last-skill", Path: "/skills/last"}},
				}
				engine := &workspaceCaptureSequenceEngine{responses: []*execution.ExecutionResponse{first, last}}
				runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{Config: models.Config{TimeoutSec: 30}}), engine, WithSkipGraders())
				stimulus := models.TaskStimulus{Message: "write output", FollowUps: []string{"continue", "must not run"}}
				if mode.responder {
					stimulus.FollowUps = nil
					stimulus.Responder = &models.ResponderConfig{Instructions: "provide defaults", MaxFollowups: 2}
					runner.newClassifier = func(models.ResponderConfig, string) responderClassifier {
						return &scriptedClassifier{decisions: []responder.Decision{{Kind: responder.DecisionReply, Answer: "continue"}}}
					}
				}

				run := runner.executeRun(t.Context(), &models.TestCase{Stimulus: stimulus}, 1)
				raw, err := json.Marshal(run)
				require.NoError(t, err)
				var saved models.RunResult
				require.NoError(t, json.Unmarshal(raw, &saved))

				require.Equal(t, models.StatusError, saved.Status)
				require.Contains(t, saved.ErrorMsg, failure)
				require.Empty(t, saved.Validations)
				require.Equal(t, "first output", saved.FinalOutput)
				require.EqualValues(t, 300, saved.DurationMs)
				require.Equal(t, &models.UsageStats{Turns: 2, InputTokens: 30, OutputTokens: 5}, saved.SessionDigest.Usage)
				require.Equal(t, []models.ToolCall{
					{ID: "first", Name: "view", Success: true}, {ID: "last", Name: "edit", Success: true},
				}, saved.SessionDigest.ToolCalls)
				require.Equal(t, []models.SkillInvocation{
					{Name: "first-skill", Path: "/skills/first"}, {Name: "last-skill", Path: "/skills/last"},
				}, saved.SkillInvocations)
				require.Len(t, saved.Transcript, 4)
				require.Equal(t, copilot.SessionEventTypeSessionResume, saved.Transcript[1].Type())
				require.Len(t, saved.ToolEvents, 1)
				require.Equal(t, "last", saved.ToolEvents[0].ToolCallID)
			})
		}
	}
}

func TestFailedLaterTurnKeepsCompletedTurnCaptures(t *testing.T) {
	resp := &execution.ExecutionResponse{
		Success: true, SessionID: "session", FinalOutput: "first output",
		WorkspaceFiles: map[string][]byte{"output.txt": []byte("first output")},
		JudgeFiles:     &models.JudgeFileCapture{},
		DurationMs:     100, Usage: &models.UsageStats{Turns: 1, InputTokens: 10, OutputTokens: 2},
	}
	turn := &execution.ExecutionResponse{
		Success: false, SessionID: "session", ErrorMsg: "scripted follow-up failed",
		FinalOutput:    "failed partial output",
		WorkspaceFiles: map[string][]byte{"output.txt": []byte("failed partial output")},
		JudgeFiles:     &models.JudgeFileCapture{},
		DurationMs:     200, Usage: &models.UsageStats{Turns: 1, InputTokens: 20, OutputTokens: 3},
		Events: copilotevents.FromSDK([]copilot.SessionEvent{
			{Data: &copilot.SessionResumeData{}},
		}),
		ToolCalls:        []models.ToolCall{{ID: "last", Name: "edit", Success: true}},
		SkillInvocations: []execution.SkillInvocation{{Name: "last-skill", Path: "/skills/last"}},
	}

	require.True(t, mergeLaterTurnResponse(resp, turn, nil))
	require.True(t, resp.Success, "merging observations must not mark the run successful or failed")
	require.Equal(t, "first output", resp.FinalOutput)
	require.Equal(t, map[string][]byte{"output.txt": []byte("first output")}, resp.WorkspaceFiles)
	require.NotNil(t, resp.JudgeFiles)
	require.EqualValues(t, 300, resp.DurationMs)
	require.NotNil(t, resp.Usage)
	require.Equal(t, 2, resp.Usage.Turns)
	require.Equal(t, 30, resp.Usage.InputTokens)
	require.Equal(t, 5, resp.Usage.OutputTokens)
	require.Len(t, resp.Events, 1)
	require.Len(t, resp.ToolCalls, 1)
	require.Len(t, resp.SkillInvocations, 1)
}
