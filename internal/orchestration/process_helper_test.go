package orchestration

import (
	"context"
	"sync/atomic"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
)

type spyHelperEngine struct {
	calls atomic.Int32
	fn    func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error)
}

func (s *spyHelperEngine) Initialize(context.Context) error       { return nil }
func (s *spyHelperEngine) Shutdown(context.Context) error         { return nil }
func (s *spyHelperEngine) SessionUsage(string) *models.UsageStats { return nil }
func (s *spyHelperEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	s.calls.Add(1)
	if s.fn != nil {
		return s.fn(req)
	}
	return &execution.ExecutionResponse{Success: true, FinalOutput: "ok"}, nil
}

func TestHelperEngine_DeterministicRunSkipsHelper(t *testing.T) {
	actor := execution.NewMockEngine("actor-model")
	require.NoError(t, actor.Initialize(t.Context()))
	t.Cleanup(func() { _ = actor.Shutdown(t.Context()) })
	helper := &spyHelperEngine{}
	spec := &models.EvalSpec{
		Name:      "deterministic",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "actor-model", TrialsPerTask: 1, TimeoutSec: 30},
		Graders: []models.GraderConfig{{
			Identifier: "contains",
			Kind:       models.GraderKindText,
			Parameters: models.TextGraderParameters{Contains: []string{"hello"}},
		}},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), actor, WithHelperEngine(helper))
	tc := &models.TestCase{
		TestID:   "t1",
		Stimulus: models.TaskStimulus{Message: "say hello"},
	}
	run := runner.executeRun(t.Context(), tc, 1)
	require.Equal(t, models.StatusPassed, run.Status, "error: %s", run.ErrorMsg)
	require.Zero(t, helper.calls.Load(), "deterministic-only run must never call helper engine")
}

func TestHelperEngine_RoutesResponderAndIndependentPromptGrader(t *testing.T) {
	var actorCalls atomic.Int32
	actor := &sessionAccountingEngine{
		execute: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			n := actorCalls.Add(1)
			if n == 1 {
				return &execution.ExecutionResponse{
					SessionID:   "proc-1",
					Success:     true,
					FinalOutput: "Could you confirm the target region?",
				}, nil
			}
			return &execution.ExecutionResponse{
				SessionID:   req.SessionID,
				Success:     true,
				FinalOutput: "Deployed to " + req.Message,
			}, nil
		},
	}

	helper := &spyHelperEngine{
		fn: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			for _, tool := range req.Tools {
				switch tool.Name {
				case "responder_reply":
					_, _ = tool.Handler(copilot.ToolInvocation{ToolName: "responder_reply", Arguments: map[string]any{"answer": "us-east"}})
					return &execution.ExecutionResponse{SessionID: "helper-resp", Success: true, FinalOutput: "replied"}, nil
				case "set_waza_grade_pass":
					_, _ = tool.Handler(copilot.ToolInvocation{ToolName: "set_waza_grade_pass", Arguments: map[string]any{"description": "deploy", "reason": "deployed cleanly"}})
					return &execution.ExecutionResponse{SessionID: "helper-judge", Success: true, FinalOutput: "graded"}, nil
				}
			}
			return &execution.ExecutionResponse{SessionID: "helper-other", Success: true, FinalOutput: "ok"}, nil
		},
	}

	spec := &models.EvalSpec{
		Name:      "helper-split",
		SkillName: "demo",
		Config:    models.Config{EngineType: "process", ModelID: "actor-model", JudgeModel: "judge-model", TrialsPerTask: 1, TimeoutSec: 30},
		Graders: []models.GraderConfig{{
			Identifier: "quality",
			Kind:       models.GraderKindPrompt,
			Parameters: models.PromptGraderParameters{Prompt: "Verify deployment succeeded."},
		}},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), actor, WithHelperEngine(helper))
	tc := &models.TestCase{
		TestID: "t1",
		Stimulus: models.TaskStimulus{
			Message: "Deploy the app",
			Responder: &models.ResponderConfig{
				Instructions: "Answer with us-east when asked for region.",
				MaxFollowups: 1,
			},
		},
	}
	run := runner.executeRun(t.Context(), tc, 1)
	require.Equal(t, models.StatusPassed, run.Status, "error: %s", run.ErrorMsg)
	require.Equal(t, int32(2), actorCalls.Load(), "actor handles initial + follow-up turn")
	require.GreaterOrEqual(t, helper.calls.Load(), int32(2), "helper handles responder and prompt grader")
	require.True(t, run.Validations["quality"].Passed)
}
