package trigger

import (
	"context"
	"errors"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

const failedResponseSkill = "target-skill"

type failedResponseSession struct {
	mode     string
	handlers []copilot.SessionEventHandler
}

func (s *failedResponseSession) SessionID() string { return "trigger-session" }
func (s *failedResponseSession) Disconnect() error { return nil }
func (s *failedResponseSession) On(handler copilot.SessionEventHandler) func() {
	s.handlers = append(s.handlers, handler)
	return func() {}
}
func (s *failedResponseSession) UsageMetrics(context.Context) (*rpc.UsageGetMetricsResult, error) {
	return nil, errors.New("test runtime has no usage metrics")
}
func (s *failedResponseSession) ShutdownUsage(context.Context) (*copilot.SessionShutdownData, error) {
	return nil, nil
}
func (s *failedResponseSession) emit(data copilot.SessionEventData) {
	for _, handler := range s.handlers {
		handler(copilot.SessionEvent{Data: data})
	}
}
func (s *failedResponseSession) SendAndWait(ctx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
	s.emit(&copilot.AssistantMessageData{Content: "partial output"})
	switch s.mode {
	case "send_failure":
		return nil, errors.New("send failed")
	case "skill_cancel":
		s.emit(&copilot.SkillInvokedData{Name: failedResponseSkill, Path: "/skills/target-skill/SKILL.md"})
		<-ctx.Done()
		return nil, ctx.Err()
	default:
		return nil, nil
	}
}

type failedResponseClient struct{ session *failedResponseSession }

func (c *failedResponseClient) Start(context.Context) error { return nil }
func (c *failedResponseClient) Stop() error                 { return nil }
func (c *failedResponseClient) GetAuthStatus(context.Context) (*copilot.GetAuthStatusResponse, error) {
	return &copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil
}
func (c *failedResponseClient) ListModels(context.Context) ([]copilot.Model, error) { return nil, nil }
func (c *failedResponseClient) DeleteSession(context.Context, string) error         { return nil }
func (c *failedResponseClient) CreateSession(context.Context, *copilot.CreateSessionOptions) (execution.CopilotSession, error) {
	return c.session, nil
}
func (c *failedResponseClient) ResumeSessionWithOptions(context.Context, string, *copilot.ResumeSessionOptions) (execution.CopilotSession, error) {
	return c.session, nil
}

// TestRunDetailedRealEngineFailedResponse drives the production trigger
// runner through the real CopilotEngine, which reports send failures in the
// response with a nil Go error (#1133).
func TestRunDetailedRealEngineFailedResponse(t *testing.T) {
	for _, test := range []struct {
		name          string
		mode          string
		shouldTrigger bool
		wantError     string
		wantTriggered bool
	}{
		{name: "send_failure_negative", mode: "send_failure", wantError: "trigger execution failed: send failed"},
		{name: "send_failure_positive", mode: "send_failure", shouldTrigger: true, wantError: "trigger execution failed: send failed"},
		{name: "observed_non_invocation", mode: "complete"},
		{name: "expected_skill_cancellation", mode: "skill_cancel", shouldTrigger: true, wantTriggered: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &failedResponseClient{session: &failedResponseSession{mode: test.mode}}
			engine := execution.NewCopilotEngineBuilder("test-model", &execution.CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

			spec := &TestSpec{Skill: failedResponseSkill}
			if test.shouldTrigger {
				spec.ShouldTriggerPrompts = []TestPrompt{{Prompt: "use the skill"}}
			} else {
				spec.ShouldNotTriggerPrompts = []TestPrompt{{Prompt: "unrelated request"}}
			}
			cfg := config.NewEvalConfig(&models.EvalSpec{
				Config: models.Config{ModelID: "test-model", TimeoutSec: 30, WorkspaceCapture: "none"},
			}, config.WithSpecDir(t.TempDir()))
			results, metrics, err := NewRunner(spec, engine, cfg, nil).RunDetailed(t.Context())
			require.NoError(t, err)
			require.Len(t, results, 1)
			result := results[0]
			require.Equal(t, "partial output", result.FinalOutput)
			require.Equal(t, "trigger-session", result.SessionID)

			if test.wantError != "" {
				require.Equal(t, test.wantError, result.ErrorMsg)
				require.Equal(t, 1, metrics.Errors)
				require.Zero(t, metrics.TP+metrics.TN, "a failed probe is never a correct observation")
				require.Zero(t, metrics.Accuracy)
				require.NotEqual(t, result.ShouldTrigger, result.DidTrigger)
				return
			}
			require.Empty(t, result.ErrorMsg)
			require.Zero(t, metrics.Errors)
			require.Equal(t, test.wantTriggered, result.DidTrigger)
			require.Equal(t, float64(1), metrics.Accuracy)
		})
	}
}
