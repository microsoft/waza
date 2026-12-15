package orchestration

import (
	"context"
	"fmt"
	"sync"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

func TestUnavailableModelInLaterTurnsPreservesCauseAndProgress(t *testing.T) {
	for _, tt := range []struct {
		name        string
		failureMode string
		failedModel string
		wantModels  []string
		wantResumes int64
	}{
		{name: "follow-up", failureMode: "follow-up", failedModel: "actor-model", wantModels: []string{"actor-model", "actor-model"}, wantResumes: 1},
		{name: "responder", failureMode: "responder", failedModel: "unavailable-responder", wantModels: []string{"actor-model", "unavailable-responder"}},
		{name: "responder reply", failureMode: "reply", failedModel: "actor-model", wantModels: []string{"actor-model", "responder-model", "actor-model"}, wantResumes: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("COPILOT_BASE_URL", "")
			t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
			cause := &copilot.RPCError{Code: -32603, Message: fmt.Sprintf("Execution failed: Model %q is not available.", tt.failedModel)}
			var mu sync.Mutex
			var seen []string
			client := &copilotfake.Client{Send: func(options *copilot.CreateSessionOptions, message copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				mu.Lock()
				seen = append(seen, options.Model)
				mu.Unlock()
				if tt.failureMode == "responder" && options.Model == tt.failedModel ||
					tt.failureMode == "follow-up" && message.Prompt == "follow-up" ||
					tt.failureMode == "reply" && message.Prompt == "answer" {
					return nil, cause
				}
				if options.Model == "responder-model" {
					for _, tool := range options.Tools.Definitions {
						if tool.Name == "responder_reply" {
							_, err := tool.Handler(copilot.ToolInvocation{ToolName: tool.Name, Arguments: map[string]any{"answer": "answer"}})
							return nil, err
						}
					}
					return nil, fmt.Errorf("responder reply tool was not configured")
				}
				return []copilot.SessionEvent{{Data: &copilot.AssistantMessageData{Content: "question"}}}, nil
			}}
			spec := &models.EvalSpec{Config: models.Config{
				EngineType: "copilot-sdk", ModelID: "actor-model", TimeoutSec: 30, TrialsPerTask: 1,
				DisabledSkills: []string{"*"},
			}}
			tc := &models.TestCase{TestID: "task", DisplayName: "task", Stimulus: models.TaskStimulus{Message: "initial"}}
			configureLaterTurn(tc, tt.failureMode, tt.failedModel)
			engine := execution.NewCopilotEngineBuilder("actor-model", &execution.CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir()), config.WithVerbose(true)),
				engine, WithSkipGraders())
			var reported []string
			runner.OnProgress(func(event ProgressEvent) {
				if message, ok := event.Details["error"].(string); event.EventType == EventAgentResponse && ok && message != "" {
					reported = append(reported, message)
				}
			})
			result := runner.executeAttemptWithRequest(t.Context(), tc, 1, 1, nil, false)
			require.Equal(t, models.StatusError, result.run.Status)
			require.Contains(t, result.run.ErrorMsg, "waza models")
			require.ErrorIs(t, result.cause, cause)
			require.Equal(t, []string{result.run.ErrorMsg}, reported)
			mu.Lock()
			modelsUsed := append([]string(nil), seen...)
			mu.Unlock()
			require.Equal(t, tt.wantModels, modelsUsed)
			require.Equal(t, tt.wantResumes, client.Resumes.Load())
		})
	}
}

func configureLaterTurn(tc *models.TestCase, failureMode, failedModel string) {
	if failureMode == "follow-up" {
		tc.Stimulus.FollowUps = []string{"follow-up"}
		return
	}
	model := "responder-model"
	if failureMode == "responder" {
		model = failedModel
	}
	tc.Stimulus.Responder = &models.ResponderConfig{Model: model, Instructions: "answer", MaxFollowups: 1}
}
