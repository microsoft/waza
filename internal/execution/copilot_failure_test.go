package execution

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func copilotFailureEngine(t *testing.T, setup func(*MockCopilotClient)) *CopilotEngine {
	t.Helper()
	clientMock := NewMockCopilotClient(gomock.NewController(t))
	setup(clientMock)
	clientMock.EXPECT().Stop().AnyTimes()
	engine := NewCopilotEngineBuilder("test", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	return engine
}

// Initialization failures carry their typed code without changing their text;
// cancellation and deadlines are never marked.
func TestCopilotInitializeMarksTypedFailures(t *testing.T) {
	deadline := fmt.Errorf("rpc: %w", context.DeadlineExceeded)
	for name, tc := range map[string]struct {
		setup func(*MockCopilotClient)
		text  string
		code  DiagnosticCode
	}{
		"start": {func(m *MockCopilotClient) { m.EXPECT().Start(gomock.Any()).Return(errors.New("boom")) },
			"copilot failed to start: boom", CodeStart},
		"start deadline": {func(m *MockCopilotClient) { m.EXPECT().Start(gomock.Any()).Return(deadline) },
			"copilot failed to start: rpc: context deadline exceeded", ""},
		"start with cleanup error": {func(m *MockCopilotClient) {
			m.EXPECT().Start(gomock.Any()).Return(errors.Join(errors.New("boom"), errors.New("stop failed")))
		}, "copilot failed to start: boom\nstop failed", ""},
		"unauthenticated": {func(m *MockCopilotClient) {
			m.EXPECT().Start(gomock.Any())
			m.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{}, nil)
		}, `copilot failed to start: copilot is not authenticated. Use any installed instance of copilot CLI and run "copilot login" before using this command`, CodeAuth},
		"auth status error": {func(m *MockCopilotClient) {
			m.EXPECT().Start(gomock.Any())
			m.EXPECT().GetAuthStatus(gomock.Any()).Return(nil, errors.New("denied"))
		}, `copilot failed to start: failed to get copilot authentication status. Use any installed instance of copilot CLI and run "copilot login" before using this command: denied`, CodeAuth},
		"auth with cleanup error": {func(m *MockCopilotClient) {
			m.EXPECT().Start(gomock.Any())
			m.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{}, nil)
			m.EXPECT().Stop().Return(errors.New("stop failed"))
		}, `copilot failed to start: copilot is not authenticated. Use any installed instance of copilot CLI and run "copilot login" before using this command
` + `failed to stop unauthenticated Copilot client: stop failed`, CodeAuth},
	} {
		t.Run(name, func(t *testing.T) {
			engine := copilotFailureEngine(t, tc.setup)
			err := engine.Initialize(t.Context())
			require.EqualError(t, err, tc.text)
			failure, marked := errors.AsType[*CopilotFailure](err)
			if tc.code == "" {
				assert.False(t, marked)
				return
			}
			require.True(t, marked)
			assert.Equal(t, tc.code, failure.Code)
			_, nested := errors.AsType[*CopilotFailure](failure.Err)
			assert.False(t, nested, "markers do not nest")
			assert.NotContains(t, failure.Error(), "stop failed", "cleanup stays outside the marker")
		})
	}
}

func TestCopilotInitializeReplaysAuthFailureOnce(t *testing.T) {
	engine := copilotFailureEngine(t, func(m *MockCopilotClient) {
		m.EXPECT().Start(gomock.Any()).AnyTimes()
		m.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{}, nil)
	})
	first := engine.Initialize(t.Context())
	second := engine.Initialize(t.Context())
	require.EqualError(t, second, first.Error())
	failure, ok := errors.AsType[*CopilotFailure](second)
	require.True(t, ok)
	assert.Equal(t, CodeAuth, failure.Code)
}

func TestCopilotInitializeMarksProviderFailure(t *testing.T) {
	engine := copilotFailureEngine(t, func(*MockCopilotClient) {})
	engine.provider.err = errors.New("bad provider")
	failure, ok := errors.AsType[*CopilotFailure](engine.Initialize(t.Context()))
	require.True(t, ok)
	assert.Equal(t, CodeProvider, failure.Code)
	assert.EqualError(t, failure, "copilot failed to start: bad provider")
}

func TestCopilotExecuteMarksSessionCreateFailure(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil, errors.New("session create failed"))
	engine := NewCopilotEngineBuilder("test", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

	_, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello"})
	require.ErrorContains(t, err, "failed to create session: session create failed")
	failure, ok := errors.AsType[*CopilotFailure](err)
	require.True(t, ok)
	assert.Equal(t, CodeCreate, failure.Code)
}

func sendFailureEngine(t *testing.T, sendErr, disconnectErr error) *CopilotEngine {
	t.Helper()
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	session := NewMockCopilotSession(ctrl)
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(session, nil)
	clientMock.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).AnyTimes()
	session.EXPECT().SessionID().Return("s").AnyTimes()
	session.EXPECT().On(gomock.Any()).Return(func() {}).AnyTimes()
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(nil, sendErr)
	session.EXPECT().UsageMetrics(gomock.Any()).Return(nil, errors.New("old runtime")).AnyTimes()
	session.EXPECT().ShutdownUsage(gomock.Any()).AnyTimes()
	session.EXPECT().Disconnect().Return(disconnectErr).AnyTimes()
	engine := NewCopilotEngineBuilder("test", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	return engine
}

// A send failure is retained as a typed cause with unchanged text, except a
// model the account lacks or a failure joining several causes.
func TestCopilotExecuteMarksSendFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		err        error
		disconnect error
		marked     bool
	}{
		"send failed":        {errors.New("boom"), nil, true},
		"model unavailable":  {&copilot.RPCError{Code: -32603, Message: `Execution failed: Model "test" is not available.`}, nil, false},
		"joined causes":      {errors.Join(errors.New("boom"), errors.New("cleanup")), nil, false},
		"send then teardown": {errors.New("boom"), errors.New("disconnect failed"), false},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := sendFailureEngine(t, tc.err, tc.disconnect).Execute(t.Context(), &ExecutionRequest{Message: "hello", SkipWorkspaceCapture: true})
			require.NoError(t, err)
			require.Error(t, resp.ExecutionCause)
			assert.True(t, strings.HasPrefix(resp.ErrorMsg, resp.ExecutionCause.Error()))
			if tc.disconnect == nil {
				assert.Equal(t, resp.ExecutionCause.Error(), resp.ErrorMsg)
			}
			failure, marked := errors.AsType[*CopilotFailure](resp.ExecutionCause)
			require.Equal(t, tc.marked, marked)
			if marked {
				assert.Equal(t, CodeSend, failure.Code)
				assert.EqualError(t, failure, tc.err.Error())
			}
		})
	}
}

func TestCopilotExecuteMarksResumeFailure(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	clientMock.EXPECT().ResumeSessionWithOptions(gomock.Any(), "existing", gomock.Any()).Return(nil, errors.New("gone"))
	engine := NewCopilotEngineBuilder("test", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

	_, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello", SessionID: "existing"})
	require.EqualError(t, err, "failed to resume session (existing): gone")
	failure, ok := errors.AsType[*CopilotFailure](err)
	require.True(t, ok)
	assert.Equal(t, CodeResume, failure.Code)

	canceled, cancel := context.WithCancel(t.Context())
	defer cancel()
	clientMock.EXPECT().ResumeSessionWithOptions(gomock.Any(), "existing", gomock.Any()).DoAndReturn(
		func(context.Context, string, *copilot.ResumeSessionOptions) (CopilotSession, error) {
			cancel()
			return nil, errors.New("gone")
		})
	_, err = engine.Execute(canceled, &ExecutionRequest{Message: "hello", SessionID: "existing"})
	require.Error(t, err)
	_, ok = errors.AsType[*CopilotFailure](err)
	assert.False(t, ok, "a canceled resume is never coded")
}

// A send failure after a tool-policy denial is a mixed failure and stays
// unmarked.
func TestCopilotExecuteWithholdsSendMarkerAfterDenial(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	session := NewMockCopilotSession(ctrl)
	declared := []string{"read"}
	var created *copilot.CreateSessionOptions
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
			created = cfg
			return session, nil
		})
	clientMock.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).AnyTimes()
	session.EXPECT().SessionID().Return("s").AnyTimes()
	session.EXPECT().On(gomock.Any()).Return(func() {}).AnyTimes()
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
			_, err := created.Permissions.OnRequest(&copilot.PermissionRequestShell{FullCommandText: "curl example.com"}, copilot.PermissionInvocation{})
			require.NoError(t, err)
			return nil, errors.New("boom")
		})
	session.EXPECT().UsageMetrics(gomock.Any()).Return(nil, errors.New("old runtime")).AnyTimes()
	session.EXPECT().ShutdownUsage(gomock.Any()).AnyTimes()
	session.EXPECT().Disconnect().AnyTimes()
	engine := NewCopilotEngineBuilder("test", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

	resp, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "hello", SkipWorkspaceCapture: true, ToolPolicy: NewToolPolicy(&declared)})
	require.NoError(t, err)
	require.Len(t, resp.ToolPolicyDenials, 1)
	require.ErrorContains(t, resp.ExecutionCause, "boom")
	_, denied := errors.AsType[*ToolPolicyViolationError](resp.ExecutionCause)
	require.True(t, denied)
	_, marked := errors.AsType[*CopilotFailure](resp.ExecutionCause)
	assert.False(t, marked)
}
