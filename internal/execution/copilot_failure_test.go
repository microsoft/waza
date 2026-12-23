package execution

import (
	"context"
	"errors"
	"fmt"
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
		"unauthenticated": {func(m *MockCopilotClient) {
			m.EXPECT().Start(gomock.Any())
			m.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{}, nil)
		}, `copilot failed to start: copilot is not authenticated. Use any installed instance of copilot CLI and run "copilot login" before using this command`, CodeAuth},
		"auth status error": {func(m *MockCopilotClient) {
			m.EXPECT().Start(gomock.Any())
			m.EXPECT().GetAuthStatus(gomock.Any()).Return(nil, errors.New("denied"))
		}, `copilot failed to start: failed to get copilot authentication status. Use any installed instance of copilot CLI and run "copilot login" before using this command: denied`, CodeAuth},
	} {
		t.Run(name, func(t *testing.T) {
			engine := copilotFailureEngine(t, tc.setup)
			err := engine.Initialize(t.Context())
			require.EqualError(t, err, tc.text)
			failure, marked := errors.AsType[*CopilotFailure](err)
			if tc.code == "" {
				assert.False(t, marked)
				assert.ErrorIs(t, err, context.DeadlineExceeded)
				return
			}
			require.True(t, marked)
			assert.Equal(t, tc.code, failure.Code)
			_, nested := errors.AsType[*CopilotFailure](failure.Err)
			assert.False(t, nested, "markers do not nest")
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

// A failed cleanup stays outside the auth marker, leaving a mixed cause.
func TestCopilotInitializeKeepsCleanupFailureOutsideAuthMarker(t *testing.T) {
	engine := copilotFailureEngine(t, func(m *MockCopilotClient) {
		m.EXPECT().Start(gomock.Any())
		m.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{}, nil)
		m.EXPECT().Stop().Return(errors.New("stop failed"))
	})
	err := engine.Initialize(t.Context())
	joined, ok := errors.Unwrap(err).(interface{ Unwrap() []error })
	require.True(t, ok)
	causes := joined.Unwrap()
	require.Len(t, causes, 2)
	failure, ok := errors.AsType[*CopilotFailure](causes[0])
	require.True(t, ok)
	assert.Equal(t, CodeAuth, failure.Code)
	assert.EqualError(t, causes[1], "failed to stop unauthenticated Copilot client: stop failed")
	_, marked := errors.AsType[*CopilotFailure](causes[1])
	assert.False(t, marked)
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
