package execution

import (
	"context"
	"errors"
	"fmt"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestUnavailableModelRecoveryInSanitizedDiagnostics(t *testing.T) {
	const model = "private-model-canary"
	message := fmt.Sprintf("Execution failed: Model %q is not available.", model)
	for _, tt := range []struct {
		name        string
		stage       string
		custom      bool
		unavailable bool
	}{
		{name: "create", stage: "create", unavailable: true},
		{name: "resume", stage: "resume", unavailable: true},
		{name: "send", stage: "send", unavailable: true},
		{name: "session event", stage: "event", unavailable: true},
		{name: "unrelated send", stage: "send"},
		{name: "custom provider", stage: "create", custom: true, unavailable: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearCustomProviderEnv(t)
			if tt.custom {
				t.Setenv("COPILOT_BASE_URL", "https://provider.example/v1")
			}
			ctrl := gomock.NewController(t)
			client := NewMockCopilotClient(ctrl)
			client.EXPECT().Start(gomock.Any())
			client.EXPECT().Stop()
			if !tt.custom {
				client.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil)
			}
			cause := errors.New("private unrelated provider failure")
			if tt.unavailable {
				cause = &copilot.RPCError{Code: -32603, Message: message}
				if tt.stage == "event" {
					cause = errors.New("session error: " + message)
				}
			}
			switch tt.stage {
			case "create":
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil, cause)
			case "resume":
				client.EXPECT().ResumeSessionWithOptions(gomock.Any(), "existing", gomock.Any()).Return(nil, cause)
			default:
				session := newSessionMock(ctrl)
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(session, nil)
				client.EXPECT().DeleteSession(gomock.Any(), "session")
				session.EXPECT().SessionID().Return("session").AnyTimes()
				session.EXPECT().Disconnect()
				var handlers []copilot.SessionEventHandler
				session.EXPECT().On(gomock.Any()).DoAndReturn(func(handler copilot.SessionEventHandler) func() {
					handlers = append(handlers, handler)
					return func() {}
				}).AnyTimes()
				session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
						if tt.stage == "event" {
							for _, handler := range handlers {
								handler(copilot.SessionEvent{Data: &copilot.SessionErrorData{Message: message}})
							}
						}
						return nil, cause
					})
			}
			engine := NewCopilotEngineBuilder(model, &CopilotEngineBuilderOptions{
				NewCopilotClient:   func(*copilot.ClientOptions) CopilotClient { return client },
				DiagnosticObserver: func(ExecutionDiagnostic) error { return nil },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			req := &ExecutionRequest{Message: "hello", WorkspaceDir: t.TempDir(), NoSkills: true,
				SkipWorkspaceCapture: true, EphemeralSession: true}
			if tt.stage == "resume" {
				req.SessionID = "existing"
			}
			resp, err := engine.Execute(t.Context(), req)
			require.Error(t, err)
			var diagnostic *DiagnosticError
			require.ErrorAs(t, err, &diagnostic)
			require.NotErrorIs(t, err, cause)
			require.NotContains(t, err.Error(), model)
			require.NotContains(t, err.Error(), cause.Error())
			if resp != nil {
				require.Equal(t, err.Error(), resp.ErrorMsg)
			}
			if tt.unavailable {
				require.ErrorContains(t, err, "--model <id>")
				if tt.custom {
					require.ErrorContains(t, err, "custom provider")
					require.NotContains(t, err.Error(), "waza models")
				} else {
					require.ErrorContains(t, err, "waza models")
				}
			} else {
				require.NotContains(t, err.Error(), "waza models")
				require.NotContains(t, err.Error(), "--model <id>")
			}
		})
	}
}
