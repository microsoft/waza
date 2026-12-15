package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestUnavailableModelRecoveryAtSDKBoundary(t *testing.T) {
	const model = "unavailable-model"
	message := fmt.Sprintf("Execution failed: Model %q is not available.", model)
	for _, stage := range []string{"create", "resume", "send", "session event"} {
		t.Run(stage, func(t *testing.T) {
			clearCustomProviderEnv(t)
			ctrl := gomock.NewController(t)
			client := newClientMock(ctrl)
			cause := error(&copilot.RPCError{Code: -32603, Message: message})
			if stage == "session event" {
				cause = errors.New("session error: " + message)
			}
			var handlers []copilot.SessionEventHandler
			switch stage {
			case "create":
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, opts *copilot.CreateSessionOptions) (CopilotSession, error) {
						require.Equal(t, model, opts.Model)
						return nil, cause
					})
			case "resume":
				client.EXPECT().ResumeSessionWithOptions(gomock.Any(), "existing", gomock.Any()).DoAndReturn(
					func(_ context.Context, _ string, opts *copilot.ResumeSessionOptions) (CopilotSession, error) {
						require.Equal(t, model, opts.Model)
						return nil, cause
					})
			default:
				session := newSessionMock(ctrl)
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, opts *copilot.CreateSessionOptions) (CopilotSession, error) {
						require.Equal(t, model, opts.Model)
						return session, nil
					})
				client.EXPECT().DeleteSession(gomock.Any(), "session")
				session.EXPECT().SessionID().Return("session").AnyTimes()
				session.EXPECT().Disconnect()
				session.EXPECT().On(gomock.Any()).DoAndReturn(func(handler copilot.SessionEventHandler) func() {
					handlers = append(handlers, handler)
					return func() {}
				}).AnyTimes()
				session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
						if stage == "session event" {
							for _, handler := range handlers {
								handler(copilot.SessionEvent{Data: &copilot.SessionErrorData{Message: message}})
							}
						}
						return nil, cause
					})
			}
			engine := NewCopilotEngineBuilder(model, &CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			req := &ExecutionRequest{Message: "hello", WorkspaceDir: t.TempDir(), NoSkills: true,
				SkipWorkspaceCapture: true, EphemeralSession: true}
			if stage == "resume" {
				req.SessionID = "existing"
			}
			resp, err := engine.Execute(t.Context(), req)
			if stage == "send" || stage == "session event" {
				require.NoError(t, err)
				require.NotNil(t, resp)
				require.False(t, resp.Success)
				err = resp.Failure()
				require.Equal(t, model, resp.ModelID)
			} else {
				require.Nil(t, resp)
			}
			require.ErrorIs(t, err, cause)
			require.ErrorContains(t, err, "waza models")
			require.ErrorContains(t, err, "--model <id>")
			require.ErrorContains(t, err, "defaults.model")
			require.ErrorContains(t, err, "config.model")
			require.ErrorContains(t, err, "a prompt grader's explicit config.model takes precedence over --judge-model")
			require.ErrorContains(t, err, "inputs.responder.model takes precedence over the actor model")
		})
	}
}

func TestUnavailableModelRecoveryDoesNotRelabelOtherFailures(t *testing.T) {
	const model = "requested-model"
	message := fmt.Sprintf("Execution failed: Model %q is not available.", model)
	for _, tt := range []struct {
		name  string
		cause error
		event string
	}{
		{name: "plain text spoof", cause: errors.New(message)},
		{name: "authentication", cause: errors.New("not authenticated")},
		{name: "network", cause: errors.New("network timeout")},
		{name: "other RPC code", cause: &copilot.RPCError{Code: -32602, Message: message}},
		{name: "unrelated model", cause: &copilot.RPCError{Code: -32603, Message: `Execution failed: Model "other-model" is not available.`}},
		{name: "message suffix", cause: &copilot.RPCError{Code: -32603, Message: message + " unauthorized"}},
		{name: "unrelated session event", cause: errors.New("session error: " + message), event: "different session error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearCustomProviderEnv(t)
			ctrl := gomock.NewController(t)
			client := newClientMock(ctrl)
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
					if tt.event != "" {
						for _, handler := range handlers {
							handler(copilot.SessionEvent{Data: &copilot.SessionErrorData{Message: tt.event}})
						}
					}
					return nil, tt.cause
				})
			engine := NewCopilotEngineBuilder(model, &CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			resp, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello", WorkspaceDir: t.TempDir(),
				NoSkills: true, SkipWorkspaceCapture: true, EphemeralSession: true})
			require.NoError(t, err)
			require.False(t, resp.Success)
			require.Equal(t, tt.cause.Error(), resp.ErrorMsg)
			require.ErrorIs(t, resp.Failure(), tt.cause)
			require.NotContains(t, resp.ErrorMsg, "waza models")
		})
	}
}

func TestModelOverrideIsSentWithoutCatalogLookupOrSubstitution(t *testing.T) {
	clearCustomProviderEnv(t)
	ctrl := gomock.NewController(t)
	client := newClientMock(ctrl)
	session := newSessionMock(ctrl)
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, opts *copilot.CreateSessionOptions) (CopilotSession, error) {
			require.Equal(t, "available-model", opts.Model)
			return session, nil
		})
	client.EXPECT().DeleteSession(gomock.Any(), "session")
	session.EXPECT().SessionID().Return("session").AnyTimes()
	session.EXPECT().Disconnect()
	session.EXPECT().On(gomock.Any()).Return(func() {}).AnyTimes()
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(nil, nil)
	engine := NewCopilotEngineBuilder("unavailable-model", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	resp, err := engine.Execute(t.Context(), &ExecutionRequest{ModelID: "available-model", Message: "hello",
		WorkspaceDir: t.TempDir(), NoSkills: true, SkipWorkspaceCapture: true, EphemeralSession: true})
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Equal(t, "available-model", resp.ModelID)
}

func TestUnavailableCustomProviderPreservesModelAndReasoning(t *testing.T) {
	clearCustomProviderEnv(t)
	t.Setenv("COPILOT_BASE_URL", "https://provider.example/v1")
	ctrl := gomock.NewController(t)
	client := NewMockCopilotClient(ctrl)
	client.EXPECT().Start(gomock.Any())
	client.EXPECT().Stop()
	const model = "provider/model"
	cause := &copilot.RPCError{Code: -32603, Message: fmt.Sprintf("Execution failed: Model %q is not available.", model)}
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, opts *copilot.CreateSessionOptions) (CopilotSession, error) {
			require.Equal(t, "waza-custom/provider__model", opts.Model)
			require.Equal(t, "max", opts.Inference.ReasoningEffort)
			require.Len(t, opts.Inference.Models, 1)
			require.Equal(t, model, opts.Inference.Models[0].WireModel)
			require.NotNil(t, opts.GitHub.Capi)
			require.NotNil(t, opts.GitHub.Capi.Enabled)
			require.False(t, *opts.GitHub.Capi.Enabled)
			return nil, cause
		})
	engine := NewCopilotEngineBuilder(model, &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	resp, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello", WorkspaceDir: t.TempDir(),
		NoSkills: true, SkipWorkspaceCapture: true, ReasoningEffort: "max"})
	require.Nil(t, resp)
	require.ErrorIs(t, err, cause)
	require.ErrorContains(t, err, "custom provider")
	require.ErrorContains(t, err, "--model <id>")
	require.ErrorContains(t, err, "config.model")
	require.ErrorContains(t, err, "a prompt grader's explicit config.model takes precedence over --judge-model")
	require.ErrorContains(t, err, "inputs.responder.model takes precedence over the actor model")
	require.NotContains(t, err.Error(), "waza models")
}

func TestUnavailableAutoModelRespectsProviderSelection(t *testing.T) {
	for _, tt := range []struct {
		name        string
		custom      bool
		failedModel string
		wantHint    bool
	}{
		{name: "hosted routed model", failedModel: "routed-model", wantHint: true},
		{name: "custom requested model", custom: true, failedModel: "auto", wantHint: true},
		{name: "custom unrelated model", custom: true, failedModel: "other-model"},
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
			cause := &copilot.RPCError{Code: -32603, Message: fmt.Sprintf("Execution failed: Model %q is not available.", tt.failedModel)}
			client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, opts *copilot.CreateSessionOptions) (CopilotSession, error) {
					require.Equal(t, "auto", opts.Model)
					return nil, cause
				})
			engine := NewCopilotEngineBuilder("auto", &CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			_, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello", WorkspaceDir: t.TempDir(), NoSkills: true})
			require.ErrorIs(t, err, cause)
			if tt.wantHint {
				require.ErrorContains(t, err, "--model <id>")
			} else {
				require.NotContains(t, err.Error(), "--model <id>")
			}
		})
	}
}

func TestEvidenceJudgeModelDiagnosticRetainsCauseWithoutPrivateText(t *testing.T) {
	const privateModel = "private-model-canary"
	cause := &copilot.RPCError{Code: -32603, Message: fmt.Sprintf("Execution failed: Model %q is not available.", privateModel)}
	err := evidenceJudgeModelDiagnostic(StageExecute, CodeCreate, cause, "", privateModel, privateModel, false)
	require.ErrorIs(t, err, cause)
	require.ErrorContains(t, err, "waza models")
	require.NotContains(t, err.Error(), privateModel)
	require.NotContains(t, err.Error(), cause.Error())

	unrelated := errors.New("private-provider-error")
	err = evidenceJudgeModelDiagnostic(StageExecute, CodeSend, unrelated, "", privateModel, privateModel, false)
	require.ErrorIs(t, err, unrelated)
	require.NotContains(t, err.Error(), "waza models")
	require.NotContains(t, err.Error(), unrelated.Error())
}

func TestExecutionResponseFailureRetainsRuntimeCausesWithoutSerializingThem(t *testing.T) {
	executionErr := errors.New("private execution cause")
	captureErr := errors.New("private capture cause")
	resp := &ExecutionResponse{ErrorMsg: "rendered error", ExecutionCause: executionErr, WorkspaceCaptureCause: captureErr}
	err := resp.Failure()
	require.ErrorIs(t, err, executionErr)
	require.ErrorIs(t, err, captureErr)
	require.EqualError(t, err, "rendered error")
	data, marshalErr := json.Marshal(resp)
	require.NoError(t, marshalErr)
	require.NotContains(t, string(data), "private execution cause")
	require.NotContains(t, string(data), "private capture cause")
	require.NotContains(t, string(data), "ExecutionCause")
}
