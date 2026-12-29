package execution

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// The first-event signal is open until the first event of any type arrives, then
// closed, and stays closed (idempotent) for every subsequent event.
func TestSessionEventsCollector_FirstEvent_ClosesOnFirstEvent(t *testing.T) {
	coll := NewSessionEventsCollector()

	select {
	case <-coll.FirstEvent():
		t.Fatal("FirstEvent must be open before any event is received")
	default:
	}

	coll.On(copilot.SessionEvent{Data: &copilot.SkillInvokedData{Name: "s", Path: "p"}})

	select {
	case <-coll.FirstEvent():
	default:
		t.Fatal("FirstEvent must be closed after the first event")
	}

	// A second event must not re-close the channel (would panic without the once).
	coll.On(copilot.SessionEvent{Data: &copilot.SkillInvokedData{Name: "s2", Path: "p2"}})

	select {
	case <-coll.FirstEvent():
	default:
		t.Fatal("FirstEvent must remain closed after subsequent events")
	}
}

// A session that launches but never produces a first event is a session-start
// hang. The first-event watchdog must abort it WELL before the (necessarily
// large) overall turn deadline and surface a distinct, actionable error.
func TestCopilotExecute_FirstEventTimeout_AbortsSessionStartHang(t *testing.T) {
	synctest.Test(t, testFirstEventTimeoutAbortsSessionStartHang)
}

func testFirstEventTimeoutAbortsSessionStartHang(t *testing.T) {
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	var option copilot.SessionEventHandler
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
			option = cfg.Events.OnEvent
			return sessionMock, nil
		})
	clientMock.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).AnyTimes()
	sessionMock.EXPECT().SessionID().Return("session-first-event").AnyTimes()
	sessionMock.EXPECT().Disconnect().AnyTimes()
	sessionMock.EXPECT().On(gomock.Any()).AnyTimes().Return(func() {})

	// Startup and stale events do not disarm the first-turn watchdog.
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			option(copilot.SessionEvent{Data: &copilot.SessionResumeData{}})
			option(copilot.SessionEvent{Data: &copilot.SessionIdleData{}})
			stale := "previous-message"
			option(copilot.SessionEvent{Data: &copilot.SessionWarningData{WarningType: "policy_blocked", OriginatingMessageID: &stale}})
			option(copilot.SessionEvent{Data: &copilot.SessionErrorData{OriginatingMessageID: &stale}})
			<-ctx.Done()
			time.AfterFunc(50*time.Millisecond, func() { option(copilot.SessionEvent{Data: &copilot.SessionStartData{}}) })
			return nil, ctx.Err()
		},
	)

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(_ *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
	require.NoError(t, engine.Initialize(context.Background()))

	// Overall deadline is generous (30s); the first-event budget is tiny (50ms).
	// A working watchdog returns in well under a second.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	start := time.Now()
	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:           "hello?",
		SourceDir:         sourceDir,
		FirstEventTimeout: 50 * time.Millisecond,
	})
	elapsed := time.Since(start)

	require.NoError(t, err) // the failure is reported in the response, not returned
	require.False(t, resp.Success)
	require.Contains(t, resp.ErrorMsg, "session start timeout")
	require.Contains(t, resp.ErrorMsg, "no first turn")
	timeout, ok := errors.AsType[*FirstEventTimeoutError](resp.ExecutionCause)
	require.True(t, ok, "a first-event timeout is retained as a typed cause")
	require.Contains(t, resp.ErrorMsg, timeout.Error())
	require.Len(t, resp.Events, 5, "a creation marker queued past the watchdog is recorded")
	require.Less(t, elapsed, 5*time.Second,
		"first-event watchdog must fire near its 50ms budget, not the 30s overall deadline (took %s)", elapsed)
}

// When the first event arrives within the budget, the watchdog disarms and the
// run completes normally — the overall deadline (not the first-event budget)
// governs the rest of the turn. This guards against false-aborting a slow-to-
// start but live first turn.
func TestCopilotExecute_FirstEventTimeout_DisarmsOnFirstEvent(t *testing.T) {
	synctest.Test(t, testFirstEventTimeoutDisarmsOnFirstEvent)
}

func testFirstEventTimeoutDisarmsOnFirstEvent(t *testing.T) {
	const firstEventTimeout = 50 * time.Millisecond

	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)

	sourceDir := t.TempDir()

	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(sessionMock, nil)
	clientMock.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).AnyTimes()
	sessionMock.EXPECT().SessionID().Return("session-first-event-ok").AnyTimes()
	sessionMock.EXPECT().Disconnect().AnyTimes()

	var handlers []func(copilot.SessionEvent)
	sessionMock.EXPECT().On(gomock.Any()).AnyTimes().DoAndReturn(func(h func(copilot.SessionEvent)) func() {
		handlers = append(handlers, h)
		return func() {}
	})

	// Work continues past the watchdog budget once the first turn starts.
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			for _, h := range handlers {
				h(copilot.SessionEvent{Data: &copilot.SkillInvokedData{Name: "s", Path: "p"}})
			}
			time.Sleep(2 * firstEventTimeout)
			return &copilot.SessionEvent{}, ctx.Err()
		},
	)

	engine := NewCopilotEngineBuilder("gpt-4o-mini", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(_ *copilot.ClientOptions) CopilotClient { return clientMock },
	}).Build()
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()
	require.NoError(t, engine.Initialize(context.Background()))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:           "hello?",
		SourceDir:         sourceDir,
		FirstEventTimeout: firstEventTimeout,
	})

	require.NoError(t, err)
	require.True(t, resp.Success, resp.ErrorMsg)
	require.NotContains(t, resp.ErrorMsg, "session start timeout")
}

func TestCopilotExecute_FirstEventTimeoutBoundsBlockedCleanup(t *testing.T) {
	t.Run("joined_disconnect", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) { testFirstEventTimeoutBlockedCleanup(t, false) })
	})
	t.Run("abandoned_disconnect", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) { testFirstEventTimeoutBlockedCleanup(t, true) })
	})
}

func testFirstEventTimeoutBlockedCleanup(t *testing.T, abandon bool) {
	const sessionID = "session-watchdog-cleanup"

	oldGrace := sendCancellationGrace
	sendCancellationGrace = 5 * time.Millisecond
	t.Cleanup(func() { sendCancellationGrace = oldGrace })

	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := NewMockCopilotSession(ctrl)
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(sessionMock, nil)
	sessionMock.EXPECT().SessionID().Return(sessionID)
	sessionMock.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	)
	sessionMock.EXPECT().UsageMetrics(gomock.Any()).DoAndReturn(
		func(ctx context.Context) (*rpc.UsageGetMetricsResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	)
	if !abandon {
		sessionMock.EXPECT().ShutdownUsage(gomock.Any()).Return(nil, nil)
	}
	disconnectStarted := make(chan struct{})
	disconnectRelease := make(chan struct{})
	releaseDisconnect := sync.OnceFunc(func() { close(disconnectRelease) })
	defer releaseDisconnect()
	sessionMock.EXPECT().Disconnect().DoAndReturn(func() error {
		close(disconnectStarted)
		<-disconnectRelease
		return nil
	})
	forceStopped := make(chan struct{})
	client := &forceStopTestClient{
		MockCopilotClient: clientMock,
		forceStop: func() {
			close(forceStopped)
			if !abandon {
				releaseDisconnect()
			}
		},
	}
	clientMock.EXPECT().DeleteSession(gomock.Any(), sessionID).Return(nil)

	engine := NewCopilotEngineBuilder("test-model", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(_ *copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := engine.Execute(ctx, &ExecutionRequest{
		Message:              "hello?",
		SourceDir:            t.TempDir(),
		NoSkills:             true,
		SkipWorkspaceCapture: true,
		FirstEventTimeout:    10 * time.Millisecond,
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	require.False(t, resp.Success)
	require.Contains(t, resp.ErrorMsg, "session start timeout")
	require.Contains(t, resp.ErrorMsg, "session teardown failed: context canceled")
	_, marked := errors.AsType[*FirstEventTimeoutError](resp.ExecutionCause)
	require.Equal(t, !abandon, marked, "only an abandoned teardown makes the timeout a mixed failure")
	require.Less(t, time.Since(start), 250*time.Millisecond)
	select {
	case <-disconnectStarted:
	default:
		t.Fatal("disconnect was not attempted")
	}
	select {
	case <-forceStopped:
	default:
		t.Fatal("blocked disconnect did not trigger force-stop")
	}
	require.Equal(t, abandon, engine.unfinishedDisconnects[sessionID] > 0)

	// In the abandoned case, keep disconnect blocked until shutdown has finished.
	require.NoError(t, engine.Shutdown(t.Context()))
}
