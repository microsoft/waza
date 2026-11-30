package execution

import (
	"context"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"go.uber.org/mock/gomock"
)

// SkillSequenceFinalOutput is the assistant message a completed
// [NewSkillSequenceClient] turn emits.
const SkillSequenceFinalOutput = "completed probe output"

// NewSkillSequenceClient returns a mocked Copilot client whose single session
// emits the given skill events in order. Emission stops once the turn context
// is canceled; if every event is delivered the turn completes normally with
// one tool call and a final assistant message (SkillSequenceFinalOutput). It is
// exported for the trigger-runner regression in the external test package.
func NewSkillSequenceClient(t *testing.T, sessionID string, events []copilot.SkillInvokedData) (CopilotClient, *[]string) {
	t.Helper()
	ctrl := gomock.NewController(t)
	clientMock := newClientMock(ctrl)
	sessionMock := newSessionMock(ctrl)
	clientMock.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(sessionMock, nil).AnyTimes()
	clientMock.EXPECT().DeleteSession(gomock.Any(), sessionID).AnyTimes()
	sessionMock.EXPECT().SessionID().Return(sessionID).AnyTimes()
	sessionMock.EXPECT().Disconnect().AnyTimes()

	var handlers []func(copilot.SessionEvent)
	sessionMock.EXPECT().On(gomock.Any()).AnyTimes().DoAndReturn(func(handler func(copilot.SessionEvent)) func() {
		handlers = append(handlers, handler)
		return func() {}
	})
	var emitted []string
	sessionMock.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(ctx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			for i := range events {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				emitted = append(emitted, events[i].Name+"|"+events[i].Path)
				for _, handler := range handlers {
					handler(copilot.SessionEvent{Data: &events[i]})
				}
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			for _, data := range []copilot.SessionEventData{
				&copilot.ToolExecutionStartData{ToolName: "view", ToolCallID: "call-1"},
				&copilot.ToolExecutionCompleteData{ToolCallID: "call-1", Success: true},
				&copilot.AssistantMessageData{Content: SkillSequenceFinalOutput},
			} {
				for _, handler := range handlers {
					handler(copilot.SessionEvent{Data: data})
				}
			}
			return &copilot.SessionEvent{}, nil
		})
	return clientMock, &emitted
}
