package responder

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const (
	secretAnswer = "PRIVATE_ANSWER_CANARY"
	wantEmptyErr = "responder tool call invalid: responder_reply called with empty answer"
)

type scriptedCall struct {
	id, tool string
	args     map[string]any
}

type scriptedResponse struct {
	turn  string
	calls []scriptedCall
}

// scriptedRounds runs each model response's handlers concurrently, released in
// the order given (or reversed), and returns the session events the SDK emits
// for those responses. mutate may tamper with the events before return.
func scriptedRounds(t *testing.T, rounds []scriptedResponse, reverse bool, mutate func([]copilot.SessionEvent) []copilot.SessionEvent) *fakeExecutor {
	t.Helper()
	return &fakeExecutor{respond: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		var events []copilot.SessionEvent
		for _, round := range rounds {
			turn := round.turn
			requests := make([]copilot.AssistantMessageToolRequest, 0, len(round.calls))
			for _, call := range round.calls {
				requests = append(requests, copilot.AssistantMessageToolRequest{ToolCallID: call.id, Name: call.tool})
			}
			events = append(events, copilot.SessionEvent{Data: &copilot.AssistantMessageData{TurnID: &turn, ToolRequests: requests}})
			order := append([]scriptedCall(nil), round.calls...)
			if reverse {
				for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
					order[i], order[j] = order[j], order[i]
				}
			}
			for _, call := range order {
				handler := findTool(t, req.Tools, call.tool).Handler
				done := make(chan error)
				go func() {
					_, err := handler(copilot.ToolInvocation{ToolCallID: call.id, Arguments: call.args})
					done <- err
				}()
				err := <-done
				events = append(events, copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{
					ToolCallID: call.id, TurnID: &turn, Success: err == nil,
				}})
			}
		}
		if mutate != nil {
			events = mutate(events)
		}
		return &execution.ExecutionResponse{SessionID: "resp-1", Success: true, Events: copilotevents.FromSDK(events)}, nil
	}}
}

func reply(id, answer string) scriptedCall {
	return scriptedCall{id: id, tool: toolRespond, args: map[string]any{"answer": answer}}
}

func classifyScripted(t *testing.T, exec *fakeExecutor) (Decision, error) {
	t.Helper()
	c := New(exec, models.ResponderConfig{Instructions: "synthetic brief"}, "test-model")
	d, err := c.Classify(t.Context(), "Synthetic question?")
	require.Len(t, exec.calls, 1, "classification must not re-execute")
	return d, err
}

func TestClassifyAcceptsDecisionRetriedInLaterResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rounds []scriptedResponse
		want   Decision
	}{
		{"empty then reply", []scriptedResponse{{"t0", []scriptedCall{reply("a", " ")}}, {"t1", []scriptedCall{reply("b", "Blue")}}},
			Decision{Kind: DecisionReply, Answer: "Blue"}},
		{"malformed then stop", []scriptedResponse{
			{"t0", []scriptedCall{{id: "a", tool: toolRespond, args: map[string]any{"answer": 7}}}},
			{"t1", []scriptedCall{{id: "b", tool: toolStop, args: map[string]any{}}}},
		}, Decision{Kind: DecisionStop}},
		{"two rejected responses then abstain", []scriptedResponse{
			{"t0", []scriptedCall{reply("a", ""), reply("b", "")}},
			{"t1", []scriptedCall{{id: "c", tool: toolAbstain, args: map[string]any{"reason": ""}}}},
			{"t2", []scriptedCall{{id: "d", tool: toolAbstain, args: map[string]any{"reason": "missing fact"}}}},
		}, Decision{Kind: DecisionAbstain, Reason: "missing fact"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := classifyScripted(t, scriptedRounds(t, tc.rounds, false, nil))
			require.NoError(t, err)
			require.Equal(t, tc.want, d)
		})
	}
}

func TestClassifyRejectsDecisionNotStrictlyAfterRejection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rounds  []scriptedResponse
		wantErr string
	}{
		{"same response mixed", []scriptedResponse{{"t0", []scriptedCall{reply("a", ""), reply("b", "Blue")}}}, wantEmptyErr},
		{"valid then empty in later response", []scriptedResponse{
			{"t0", []scriptedCall{reply("a", "Blue")}}, {"t1", []scriptedCall{reply("b", "")}},
		}, wantEmptyErr},
		{"retry response also rejects", []scriptedResponse{
			{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "Blue"), reply("c", "")}},
		}, wantEmptyErr},
		{"rejection then conflicting decisions", []scriptedResponse{
			{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "Blue")}},
			{"t2", []scriptedCall{{id: "c", tool: toolStop, args: map[string]any{}}}},
		}, wantEmptyErr},
		{"only rejections", []scriptedResponse{{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "")}}}, wantEmptyErr},
	} {
		for _, reverse := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/forward", true: "/reverse"}[reverse], func(t *testing.T) {
				d, err := classifyScripted(t, scriptedRounds(t, tc.rounds, reverse, nil))
				require.Equal(t, Decision{}, d)
				require.Error(t, err)
				if reverse && tc.name == "same response mixed" || reverse && tc.name == "retry response also rejects" {
					// The first recorded failure depends on release order, but
					// the classification must fail either way.
					require.True(t, strings.HasPrefix(err.Error(), "responder tool call invalid: "), err.Error())
					return
				}
				require.EqualError(t, err, tc.wantErr)
			})
		}
	}
}

func TestClassifyRetryFailsClosedOnUnreliableCorrelation(t *testing.T) {
	rounds := []scriptedResponse{{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "Blue")}}}
	ptr := func(s string) *string { return &s }
	agent := "sub-agent"
	for _, tc := range []struct {
		name   string
		mutate func([]copilot.SessionEvent) []copilot.SessionEvent
		ids    func([]scriptedResponse) []scriptedResponse
	}{
		{name: "no events", mutate: func([]copilot.SessionEvent) []copilot.SessionEvent { return nil }},
		{name: "missing tool call id", ids: func(r []scriptedResponse) []scriptedResponse {
			r[1].calls[0].id = ""
			return r
		}},
		{name: "duplicate tool call id", ids: func(r []scriptedResponse) []scriptedResponse {
			r[1].calls[0].id = "a"
			return r
		}},
		{name: "missing turn id", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			e[2].Data.(*copilot.AssistantMessageData).TurnID = nil
			return e
		}},
		{name: "unknown request name", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			e[2].Data.(*copilot.AssistantMessageData).ToolRequests[0].Name = "custom:" + toolRespond
			return e
		}},
		{name: "missing completion", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent { return e[:3] }},
		{name: "duplicate completion", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent { return append(e, e[3]) }},
		{name: "completion before request", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			return []copilot.SessionEvent{e[0], e[1], e[3], e[2]}
		}},
		{name: "completion turn mismatch", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			e[3].Data.(*copilot.ToolExecutionCompleteData).TurnID = ptr("t0")
			return e
		}},
		{name: "success mismatch", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			e[1].Data.(*copilot.ToolExecutionCompleteData).Success = true
			return e
		}},
		{name: "turn reappears", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			again := "t0"
			return append(e, copilot.SessionEvent{Data: &copilot.AssistantMessageData{TurnID: &again,
				ToolRequests: []copilot.AssistantMessageToolRequest{{ToolCallID: "b", Name: toolRespond}}}})
		}},
		{name: "request repeated", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			return append([]copilot.SessionEvent{e[0], e[1], e[2], e[2]}, e[3:]...)
		}},
		{name: "sub-agent request", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			e[2].AgentID = &agent
			return e
		}},
		{name: "turn id reused out of order", mutate: func(e []copilot.SessionEvent) []copilot.SessionEvent {
			e[2].Data.(*copilot.AssistantMessageData).TurnID = ptr("t0")
			e[3].Data.(*copilot.ToolExecutionCompleteData).TurnID = ptr("t0")
			return e
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := []scriptedResponse{
				{rounds[0].turn, append([]scriptedCall(nil), rounds[0].calls...)},
				{rounds[1].turn, append([]scriptedCall(nil), rounds[1].calls...)},
			}
			if tc.ids != nil {
				r = tc.ids(r)
			}
			d, err := classifyScripted(t, scriptedRounds(t, r, false, tc.mutate))
			require.Equal(t, Decision{}, d)
			require.EqualError(t, err, wantEmptyErr)
		})
	}
}

func TestClassifyRetryRequiresSuccessfulExecution(t *testing.T) {
	rounds := []scriptedResponse{{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "Blue")}}}
	for _, tc := range []struct {
		name  string
		alter func(*execution.ExecutionResponse) (*execution.ExecutionResponse, error)
	}{
		{"unsuccessful response", func(r *execution.ExecutionResponse) (*execution.ExecutionResponse, error) {
			r.Success = false
			return r, nil
		}},
		{"execution error", func(r *execution.ExecutionResponse) (*execution.ExecutionResponse, error) {
			return r, context.DeadlineExceeded
		}},
		{"nil response", func(*execution.ExecutionResponse) (*execution.ExecutionResponse, error) { return nil, nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := scriptedRounds(t, rounds, false, nil)
			exec := &fakeExecutor{respond: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				resp, err := base.respond(req)
				require.NoError(t, err)
				return tc.alter(resp)
			}}
			d, err := classifyScripted(t, exec)
			require.Equal(t, Decision{}, d)
			require.EqualError(t, err, wantEmptyErr)
		})
	}
}

func TestClassifySetsResponderToolAllowlist(t *testing.T) {
	exec := scriptedRounds(t, []scriptedResponse{{"t0", []scriptedCall{reply("a", "Blue")}}}, false, nil)
	_, err := classifyScripted(t, exec)
	require.NoError(t, err)
	policy := exec.calls[0].ToolPolicy
	require.NotNil(t, policy)
	require.Equal(t, execution.ToolPolicyAllowList, policy.Mode)
	require.Equal(t, []string{"custom:" + toolAbstain, "custom:" + toolRespond, "custom:" + toolStop}, policy.SessionToolFilter())
	for _, denied := range []string{"bash", "view", "edit", "web_fetch", "custom:other_tool"} {
		require.False(t, policy.IsAllowed(denied), denied)
	}
}

func TestDecisionTelemetryOmitsArgumentsAndIdentifiers(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rounds     []scriptedResponse
		wantResult string
		wantReason string
		wantIndex  []int64
		wantOut    []string
	}{
		{"retry accepted", []scriptedResponse{
			{"PRIVATE_TURN_A", []scriptedCall{reply("PRIVATE_CALL_A", " ")}},
			{"PRIVATE_TURN_B", []scriptedCall{reply("PRIVATE_CALL_B", secretAnswer)}},
		}, resultRetryAccepted, "", []int64{0, 1}, []string{outcomeRejectedEmpty, outcomeAccepted}},
		{"same response rejected", []scriptedResponse{
			{"PRIVATE_TURN_A", []scriptedCall{reply("PRIVATE_CALL_A", " "), reply("PRIVATE_CALL_B", secretAnswer)}},
		}, resultRejected, reasonNotEarlier, []int64{0, 0}, []string{outcomeRejectedEmpty, outcomeAccepted}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			spans := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
			ctx, span := provider.Tracer("test").Start(t.Context(), "classify")

			c := New(scriptedRounds(t, tc.rounds, false, nil), models.ResponderConfig{Instructions: "synthetic brief"}, "test-model")
			_, _ = c.Classify(ctx, "Synthetic question?")
			span.End()

			var entry struct {
				Msg       string            `json:"msg"`
				Result    string            `json:"result"`
				Reason    string            `json:"reason"`
				CallCount int               `json:"call_count"`
				Calls     []decisionCallLog `json:"calls"`
			}
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry), logs.String())
			require.Equal(t, tc.wantResult, entry.Result)
			require.Equal(t, tc.wantReason, entry.Reason)
			require.Equal(t, 2, entry.CallCount)
			require.Equal(t, []decisionCallLog{
				{ResponseIndex: int(tc.wantIndex[0]), Tool: toolRespond, Outcome: tc.wantOut[0], AnswerLength: 1},
				{ResponseIndex: int(tc.wantIndex[1]), Tool: toolRespond, Outcome: tc.wantOut[1], AnswerLength: len(secretAnswer)},
			}, entry.Calls)

			ended := spans.Ended()
			require.Len(t, ended, 1)
			require.Len(t, ended[0].Events(), 1)
			event := ended[0].Events()[0]
			require.Equal(t, responderDecisionEventName, event.Name)
			attrs := map[string]any{}
			for _, kv := range event.Attributes {
				attrs[string(kv.Key)] = kv.Value.AsInterface()
			}
			require.Equal(t, tc.wantResult, attrs[string(attrResponderResult)])
			require.Equal(t, tc.wantIndex, attrs[string(attrResponderResponseIndex)])
			require.Equal(t, tc.wantOut, attrs[string(attrResponderCallOutcome)])
			require.Equal(t, []int64{1, int64(len(secretAnswer))}, attrs[string(attrResponderCallAnswerSize)])

			rendered, err := json.Marshal(attrs)
			require.NoError(t, err)
			for _, private := range []string{secretAnswer, "PRIVATE_CALL", "PRIVATE_TURN", "Synthetic question", "synthetic brief"} {
				require.NotContains(t, logs.String(), private)
				require.NotContains(t, string(rendered), private)
			}
		})
	}
}

func TestDecisionTelemetryNotEmittedWithoutRejection(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	d, err := classifyScripted(t, scriptedRounds(t, []scriptedResponse{{"t0", []scriptedCall{reply("a", "Blue")}}}, false, nil))
	require.NoError(t, err)
	require.Equal(t, Decision{Kind: DecisionReply, Answer: "Blue"}, d)
	require.Empty(t, logs.String())
}

// The SDK dispatches each call on its own goroutine; under -race, unordered
// parallel handlers must leave the same deterministic result.
func TestClassifyRetryPolicyUnderConcurrentHandlers(t *testing.T) {
	for range 50 {
		exec := &fakeExecutor{respond: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
			turn := "t0"
			handler := findTool(t, req.Tools, toolRespond).Handler
			var wg sync.WaitGroup
			for _, call := range []scriptedCall{reply("a", ""), reply("b", "Blue")} {
				wg.Go(func() {
					_, _ = handler(copilot.ToolInvocation{ToolCallID: call.id, Arguments: call.args})
				})
			}
			wg.Wait()
			events := []copilot.SessionEvent{
				{Data: &copilot.AssistantMessageData{TurnID: &turn, ToolRequests: []copilot.AssistantMessageToolRequest{
					{ToolCallID: "a", Name: toolRespond}, {ToolCallID: "b", Name: toolRespond}}}},
				{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "b", TurnID: &turn, Success: true}},
				{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "a", TurnID: &turn}},
			}
			return &execution.ExecutionResponse{SessionID: "resp-1", Success: true, Events: copilotevents.FromSDK(events)}, nil
		}}
		d, err := classifyScripted(t, exec)
		require.Equal(t, Decision{}, d)
		require.EqualError(t, err, wantEmptyErr)
	}
}
