package execution

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCopilotExecuteRetainsEventsEmittedDuringCreateAndResume(t *testing.T) {
	synctest.Test(t, testCopilotSessionEventDelivery)
}
func testCopilotSessionEventDelivery(t *testing.T) {
	const sessionID = "early-event-session"
	ctrl := gomock.NewController(t)
	client := newClientMock(ctrl)
	session := newSessionMock(ctrl)
	var option copilot.SessionEventHandler
	var handlers []copilot.SessionEventHandler
	emit := func(event copilot.SessionEvent) {
		option(event)
		for _, handler := range handlers {
			handler(event)
		}
	}
	var turn int
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Times(3).DoAndReturn(func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
		option, handlers = cfg.Events.OnEvent, nil
		if turn == 0 {
			emit(copilot.SessionEvent{ID: "start", Data: &copilot.SessionStartData{}})
		}
		return session, nil
	})
	client.EXPECT().ResumeSessionWithOptions(gomock.Any(), sessionID, gomock.Any()).Times(2).DoAndReturn(func(_ context.Context, _ string, cfg *copilot.ResumeSessionOptions) (CopilotSession, error) {
		option, handlers = cfg.Events.OnEvent, nil
		if turn == 1 {
			emit(copilot.SessionEvent{ID: "resume", Data: &copilot.SessionResumeData{}})
		}
		return session, nil
	})
	session.EXPECT().SessionID().Return(sessionID).AnyTimes()
	client.EXPECT().DeleteSession(gomock.Any(), sessionID).AnyTimes()
	session.EXPECT().Disconnect().Times(5)
	session.EXPECT().On(gomock.Any()).Times(10).DoAndReturn(func(handler copilot.SessionEventHandler) func() {
		handlers = append(handlers, handler)
		return func() {}
	})
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Times(5).DoAndReturn(
		func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
			turn++
			if turn >= 3 {
				marker := copilot.SessionEvent{ID: "resume", Data: &copilot.SessionResumeData{}}
				if turn == 4 {
					marker = copilot.SessionEvent{ID: "start", Data: &copilot.SessionStartData{}}
				}
				if turn < 5 {
					callback := option
					time.AfterFunc(50*time.Millisecond, func() { callback(marker) })
				}
				if turn == 4 {
					return nil, nil // a no-output success need not drain callbacks
				}
				return nil, errors.New("failed send")
			}
			prefix := []string{"", "first", "second"}[turn]
			tokens := int64(7)
			emit(copilot.SessionEvent{ID: prefix + "-turn", Data: &copilot.AssistantTurnStartData{}})
			emit(copilot.SessionEvent{ID: prefix + "-usage", Data: &copilot.AssistantUsageData{InputTokens: &tokens}})
			message := copilot.SessionEvent{ID: prefix + "-message", Data: &copilot.AssistantMessageData{Content: prefix}}
			emit(message)
			emit(copilot.SessionEvent{ID: prefix + "-idle", Data: &copilot.SessionIdleData{}})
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
		{"resume"},
		{"start"},
		nil,
	} {
		req := &ExecutionRequest{Message: "hi", NoSkills: true, SkipWorkspaceCapture: true, SourceDir: t.TempDir()}
		if i == 1 || i == 2 {
			req.SessionID = sessionID
		}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		resp, err := engine.Execute(ctx, req)
		require.NoError(t, ctx.Err(), "an absent marker must not consume the attempt deadline")
		cancel()
		require.NoError(t, err)
		require.Equal(t, i < 2 || i == 3, resp.Success, resp.ErrorMsg)
		require.Equal(t, i == 2 || i == 4, strings.Contains(resp.ErrorMsg, "failed send"), resp.ErrorMsg)
		var got []string
		for _, event := range resp.Events {
			sdkEvent, ok := copilotevents.AsSDKEvent(event)
			require.True(t, ok)
			got = append(got, sdkEvent.ID)
		}
		require.Equal(t, want, got, "each event is recorded exactly once, in order")
		require.NotNil(t, resp.Usage)
		require.Equal(t, min(i+1, 2), resp.Usage.Turns)
		require.Equal(t, 7*min(i+1, 2), resp.Usage.InputTokens, "usage is not double counted")
	}
}

func TestSessionEventRelayIsolatesHandlerPanics(t *testing.T) {
	relay := &sessionEventRelay{}
	relay.onOption(copilot.SessionEvent{ID: "early", Data: &copilot.SessionStartData{}})
	var got []string
	relay.attach(func(copilot.SessionEvent) { panic("observer failure") },
		func(event copilot.SessionEvent) { got = append(got, event.ID) })
	relay.onOption(copilot.SessionEvent{ID: "live", Data: &copilot.SessionIdleData{}})
	require.Equal(t, []string{"early", "live"}, got)
}

func TestDiagnosticGateDropsOptionEventsAfterFinish(t *testing.T) {
	e, client := diagnosticTestEngine(t, func(ExecutionDiagnostic) error { return nil })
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
	require.Len(t, resp.Events, 1, "the creation event passed the open gate")
	option(copilot.SessionEvent{ID: "late-turn", Data: &copilot.AssistantTurnStartData{}})
	require.Zero(t, turns.turns.Load(), "a late event must not reach the closed collector")
	require.NoError(t, e.Shutdown(t.Context()))
}

type countingActivity struct{ turns atomic.Int32 }

func (a *countingActivity) ModelTurnStarted() { a.turns.Add(1) }
func (a *countingActivity) ToolCallStarted()  {}
