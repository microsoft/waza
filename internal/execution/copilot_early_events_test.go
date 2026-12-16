package execution

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// sdkLikeSession mimics the SDK: the option handler is subscribed before the
// create/resume RPC, and each live event reaches handlers serially in
// registration order (option handler first, then session.On handlers).
type sdkLikeSession struct {
	option   copilot.SessionEventHandler
	handlers []copilot.SessionEventHandler
}

func (s *sdkLikeSession) emit(event copilot.SessionEvent) {
	if s.option != nil {
		s.option(event)
	}
	for _, handler := range s.handlers {
		handler(event)
	}
}

func TestCopilotExecuteRetainsEventsEmittedDuringCreateAndResume(t *testing.T) {
	const sessionID = "early-event-session"
	ctrl := gomock.NewController(t)
	client := newClientMock(ctrl)
	session := newSessionMock(ctrl)
	sdk := &sdkLikeSession{}
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
			sdk.option = cfg.Events.OnEvent
			sdk.emit(copilot.SessionEvent{ID: "start", Data: &copilot.SessionStartData{}})
			return session, nil
		})
	client.EXPECT().ResumeSessionWithOptions(gomock.Any(), sessionID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, cfg *copilot.ResumeSessionOptions) (CopilotSession, error) {
			sdk.option = cfg.Events.OnEvent
			sdk.handlers = nil
			sdk.emit(copilot.SessionEvent{ID: "resume", Data: &copilot.SessionResumeData{}})
			return session, nil
		})
	session.EXPECT().SessionID().Return(sessionID).AnyTimes()
	client.EXPECT().DeleteSession(gomock.Any(), sessionID).AnyTimes()
	session.EXPECT().Disconnect().Times(2)
	session.EXPECT().On(gomock.Any()).Times(4).DoAndReturn(func(handler copilot.SessionEventHandler) func() {
		sdk.handlers = append(sdk.handlers, handler)
		return func() {}
	})
	turn := 0
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Times(2).DoAndReturn(
		func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
			turn++
			prefix := []string{"", "first", "second"}[turn]
			tokens := int64(7)
			sdk.emit(copilot.SessionEvent{ID: prefix + "-turn", Data: &copilot.AssistantTurnStartData{}})
			sdk.emit(copilot.SessionEvent{ID: prefix + "-usage", Data: &copilot.AssistantUsageData{InputTokens: &tokens}})
			message := copilot.SessionEvent{ID: prefix + "-message", Data: &copilot.AssistantMessageData{Content: prefix}}
			sdk.emit(message)
			sdk.emit(copilot.SessionEvent{ID: prefix + "-idle", Data: &copilot.SessionIdleData{}})
			return &message, nil
		})

	engine := NewCopilotEngineBuilder("actor-model", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

	for i, want := range [][]string{
		{"start", "first-turn", "first-usage", "first-message", "first-idle"},
		{"resume", "second-turn", "second-usage", "second-message", "second-idle"},
	} {
		req := &ExecutionRequest{Message: "hi", NoSkills: true, SkipWorkspaceCapture: true, SourceDir: t.TempDir()}
		if i == 1 {
			req.SessionID = sessionID
		}
		resp, err := engine.Execute(t.Context(), req)
		require.NoError(t, err)
		require.True(t, resp.Success, resp.ErrorMsg)
		var got []string
		for _, event := range resp.Events {
			sdkEvent, ok := copilotevents.AsSDKEvent(event)
			require.True(t, ok)
			got = append(got, sdkEvent.ID)
		}
		require.Equal(t, want, got, "each event is recorded exactly once, in order")
		require.NotNil(t, resp.Usage)
		require.Equal(t, i+1, resp.Usage.Turns)
		require.Equal(t, 7*(i+1), resp.Usage.InputTokens, "usage is not double counted")
	}
}

// Lifecycle events replayed from session creation precede the turn, so they
// must not disarm the first-event watchdog for a turn that never starts.
func TestCopilotExecute_FirstEventTimeoutIgnoresCreationEvents(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := newClientMock(ctrl)
	session := newSessionMock(ctrl)
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
			if cfg.Events.OnEvent != nil {
				cfg.Events.OnEvent(copilot.SessionEvent{ID: "start", Data: &copilot.SessionStartData{}})
			}
			return session, nil
		})
	client.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).AnyTimes()
	session.EXPECT().SessionID().Return("watchdog-session").AnyTimes()
	session.EXPECT().Disconnect().AnyTimes()
	session.EXPECT().On(gomock.Any()).AnyTimes().Return(func() {})
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})

	engine := NewCopilotEngineBuilder("actor-model", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message: "hi", NoSkills: true, SkipWorkspaceCapture: true, SourceDir: t.TempDir(),
		FirstEventTimeout: 50 * time.Millisecond,
	})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.Contains(t, resp.ErrorMsg, "session start timeout")
	require.Less(t, time.Since(start), 5*time.Second)
	require.Len(t, resp.Events, 1, "the creation event is still recorded")
}

// The SDK cannot unsubscribe an option-registered handler, so after the turn
// finishes the relay unsubscribe and diagnostics callback gate must drop
// events the runtime still delivers.
func TestDiagnosticGateDropsOptionEventsAfterFinish(t *testing.T) {
	var seen []ExecutionDiagnostic
	e, client := diagnosticTestEngine(t, func(d ExecutionDiagnostic) error {
		seen = append(seen, d)
		return nil
	})
	session := NewMockCopilotSession(gomock.NewController(t))
	client.EXPECT().Start(gomock.Any()).Return(nil)
	client.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil)
	client.EXPECT().Stop().Return(nil)
	var option copilot.SessionEventHandler
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
			option = cfg.Events.OnEvent
			option(copilot.SessionEvent{ID: "start", Data: &copilot.SessionStartData{}})
			return session, nil
		})
	client.EXPECT().DeleteSession(gomock.Any(), "gated").Return(nil)
	session.EXPECT().SessionID().Return("gated")
	session.EXPECT().Disconnect().Return(nil)
	session.EXPECT().UsageMetrics(gomock.Any()).Return(completeDiagnosticMetrics(), nil)
	session.EXPECT().On(gomock.Any()).Return(func() {}).Times(1)
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(nil, nil)

	require.NoError(t, e.Initialize(t.Context()))
	turns := &countingActivity{}
	resp, err := e.Execute(WithActivityObserver(t.Context(), turns), diagnosticRequest(t))
	require.NoError(t, err)
	require.True(t, resp.Success, resp.ErrorMsg)
	require.Len(t, resp.Events, 1, "the creation event passed the open gate")
	require.Empty(t, seen)

	option(copilot.SessionEvent{ID: "late-turn", Data: &copilot.AssistantTurnStartData{}})
	option(copilot.SessionEvent{ID: "late-error", Data: &copilot.SessionErrorData{Message: privateDiagnosticSentinel}})
	require.Zero(t, turns.turns.Load(), "a late event must not reach the closed collector")
	require.Empty(t, seen, "a late event must not report a diagnostic")
	require.Len(t, resp.Events, 1)
	require.NoError(t, e.Shutdown(t.Context()))
}

type countingActivity struct{ turns atomic.Int32 }

func (a *countingActivity) ModelTurnStarted() { a.turns.Add(1) }
func (a *countingActivity) ToolCallStarted()  {}
