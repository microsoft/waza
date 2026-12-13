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
	"github.com/microsoft/waza/internal/agentevent"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const (
	secretAnswer       = "PRIVATE_ANSWER_CANARY"
	secretResponseText = "PRIVATE_RESPONSE_TEXT_CANARY"
	wantEmptyErr       = "responder tool call invalid: responder_reply called with empty answer"
)

type scriptedCall struct {
	id, tool string
	args     any
}

type scriptedResponse struct {
	turn  string
	calls []scriptedCall
}

// scriptedRounds runs each model response's handlers concurrently, released in
// the order given (or reversed), and returns the session events the SDK emits
// for those responses. mutate may tamper with the events before return.
func scriptedRounds(t *testing.T, rounds []scriptedResponse, reverse bool, mutate func(*testing.T, []copilot.SessionEvent) []copilot.SessionEvent) *fakeExecutor {
	t.Helper()
	return &fakeExecutor{respond: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
		var events []copilot.SessionEvent
		for _, round := range rounds {
			turn := round.turn
			requests := make([]copilot.AssistantMessageToolRequest, 0, len(round.calls))
			for _, call := range round.calls {
				requests = append(requests, copilot.AssistantMessageToolRequest{ToolCallID: call.id, Name: call.tool})
			}
			message := &copilot.AssistantMessageData{TurnID: &turn, ToolRequests: requests}
			if len(requests) == 0 {
				message.Content = secretResponseText
			}
			events = append(events, copilot.SessionEvent{Data: message})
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
			events = mutate(t, events)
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

func stop(id string) scriptedCall {
	return scriptedCall{id: id, tool: toolStop, args: map[string]any{}}
}

// observedEmptyEmptyStop is the decision sequence seen in the no-allowlist
// candidate ablation of the v0.42.1 issue fixture on Windows: two empty replies
// and then a stop, each in its own model response.
func observedEmptyEmptyStop(callID func(string) string, turnID func(string) string) []scriptedResponse {
	return []scriptedResponse{
		{turnID("t0"), []scriptedCall{reply(callID("a"), "")}},
		{turnID("t1"), []scriptedCall{reply(callID("b"), "")}},
		{turnID("t2"), []scriptedCall{stop(callID("c"))}},
	}
}

func same(s string) string { return s }

// A rejected decision call always fails the classification with the first
// rejection, even when a valid decision follows in a later model response:
// the responder never substitutes a later stop or reply for an invalid one.
func TestClassifyRejectsAnyRejectedDecisionCall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rounds  []scriptedResponse
		wantErr string
	}{
		{"observed empty empty stop", observedEmptyEmptyStop(same, same), wantEmptyErr},
		{"empty then reply in later response", []scriptedResponse{
			{"t0", []scriptedCall{reply("a", " ")}}, {"t1", []scriptedCall{reply("b", "Blue")}},
		}, wantEmptyErr},
		{"malformed then stop", []scriptedResponse{
			{"t0", []scriptedCall{{id: "a", tool: toolRespond, args: map[string]any{"answer": 7}}}},
			{"t1", []scriptedCall{stop("b")}},
		}, "responder tool call invalid: decode responder_reply arguments: "},
		{"malformed stop then valid stop", []scriptedResponse{
			{"t0", []scriptedCall{{id: "a", tool: toolStop, args: map[string]any{"unexpected": secretAnswer}}}},
			{"t1", []scriptedCall{stop("b")}},
		}, "responder tool call invalid: responder_stop requires an empty argument object"},
		{"malformed and valid stops in one response", []scriptedResponse{
			{"t0", []scriptedCall{{id: "a", tool: toolStop, args: map[string]any{"unexpected": secretAnswer}}, stop("b")}},
		}, "responder tool call invalid: responder_stop requires an empty argument object"},
		{"empty reason then abstain", []scriptedResponse{
			{"t0", []scriptedCall{{id: "a", tool: toolAbstain, args: map[string]any{"reason": ""}}}},
			{"t1", []scriptedCall{{id: "b", tool: toolAbstain, args: map[string]any{"reason": "missing fact"}}}},
		}, "responder tool call invalid: responder_abstain called with empty reason"},
		{"same response mixed", []scriptedResponse{{"t0", []scriptedCall{reply("a", ""), reply("b", "Blue")}}}, wantEmptyErr},
		{"valid then empty in later response", []scriptedResponse{
			{"t0", []scriptedCall{reply("a", "Blue")}}, {"t1", []scriptedCall{reply("b", "")}},
		}, wantEmptyErr},
		{"only rejections", []scriptedResponse{{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "")}}}, wantEmptyErr},
	} {
		for _, reverse := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/forward", true: "/reverse"}[reverse], func(t *testing.T) {
				d, err := classifyScripted(t, scriptedRounds(t, tc.rounds, reverse, nil))
				require.Equal(t, Decision{}, d)
				require.Error(t, err)
				require.True(t, strings.HasPrefix(err.Error(), tc.wantErr), err.Error())
			})
		}
	}
}

func TestClassifyRejectsMalformedStopArguments(t *testing.T) {
	for _, tc := range []struct {
		name string
		args any
	}{
		{name: "missing or null", args: nil},
		{name: "typed nil object", args: map[string]any(nil)},
		{name: "string", args: secretAnswer},
		{name: "array", args: []any{secretAnswer}},
		{name: "number", args: float64(1)},
		{name: "extra property", args: map[string]any{"unexpected": secretAnswer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			rounds := []scriptedResponse{{"t0", []scriptedCall{{id: "a", tool: toolStop, args: tc.args}}}}
			decision, err := classifyScripted(t, scriptedRounds(t, rounds, false, nil))
			require.Equal(t, Decision{}, decision)
			require.EqualError(t, err, "responder tool call invalid: responder_stop requires an empty argument object")
			require.NotContains(t, err.Error(), secretAnswer)
			require.Equal(t, []decisionCallLog{{ResponseIndex: 0, Tool: toolStop, Outcome: outcomeRejectedMalformed}}, decodeTelemetryLog(t, logs).Calls)
			require.NotContains(t, logs.String(), secretAnswer)
		})
	}
}

// Correlation only feeds telemetry: unreliable session events leave every
// response index at -1 and never change the classification.
func TestDecisionTelemetryUncorrelatedOnUnreliableEvents(t *testing.T) {
	rounds := []scriptedResponse{{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "Blue")}}}
	ptr := func(s string) *string { return &s }
	agent := "sub-agent"
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, []copilot.SessionEvent) []copilot.SessionEvent
		ids    func([]scriptedResponse) []scriptedResponse
	}{
		{name: "no events", mutate: func(*testing.T, []copilot.SessionEvent) []copilot.SessionEvent { return nil }},
		{name: "missing tool call id", ids: func(r []scriptedResponse) []scriptedResponse {
			r[1].calls[0].id = ""
			return r
		}},
		{name: "duplicate tool call id", ids: func(r []scriptedResponse) []scriptedResponse {
			r[1].calls[0].id = "a"
			return r
		}},
		{name: "missing turn id", mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			require.Len(t, e, 4)
			message, ok := e[2].Data.(*copilot.AssistantMessageData)
			require.True(t, ok, "event 2 must contain assistant message data, got %T", e[2].Data)
			require.NotNil(t, message.TurnID)
			require.Equal(t, "t1", *message.TurnID)
			message.TurnID = nil
			return e
		}},
		{name: "missing turn id in leading text", mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			require.Len(t, e, 4)
			message := &copilot.AssistantMessageData{Content: "text without a turn"}
			require.Nil(t, message.TurnID)
			return append([]copilot.SessionEvent{{Data: message}}, e...)
		}},
		{name: "empty turn id in intervening text", mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			require.Len(t, e, 4)
			message := &copilot.AssistantMessageData{TurnID: ptr(""), Content: "text without a turn"}
			require.Empty(t, *message.TurnID)
			return []copilot.SessionEvent{e[0], e[1], {Data: message}, e[2], e[3]}
		}},
		{name: "unknown request name", mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			require.Len(t, e, 4)
			message, ok := e[2].Data.(*copilot.AssistantMessageData)
			require.True(t, ok, "event 2 must contain assistant message data, got %T", e[2].Data)
			require.Len(t, message.ToolRequests, 1)
			require.Equal(t, toolRespond, message.ToolRequests[0].Name)
			message.ToolRequests[0].Name = "custom:" + toolRespond
			return e
		}},
		{name: "missing completion", mutate: func(_ *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent { return e[:3] }},
		{name: "duplicate completion", mutate: func(_ *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent { return append(e, e[3]) }},
		{name: "completion before request", mutate: func(_ *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			return []copilot.SessionEvent{e[0], e[1], e[3], e[2]}
		}},
		{name: "completion turn mismatch", mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			require.Len(t, e, 4)
			completion, ok := e[3].Data.(*copilot.ToolExecutionCompleteData)
			require.True(t, ok, "event 3 must contain tool completion data, got %T", e[3].Data)
			require.NotNil(t, completion.TurnID)
			require.Equal(t, "t1", *completion.TurnID)
			completion.TurnID = ptr("t0")
			return e
		}},
		{name: "success mismatch", mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			require.Len(t, e, 4)
			completion, ok := e[1].Data.(*copilot.ToolExecutionCompleteData)
			require.True(t, ok, "event 1 must contain tool completion data, got %T", e[1].Data)
			require.False(t, completion.Success)
			completion.Success = true
			return e
		}},
		{name: "turn reappears", mutate: func(_ *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			again := "t0"
			return append(e, copilot.SessionEvent{Data: &copilot.AssistantMessageData{TurnID: &again,
				ToolRequests: []copilot.AssistantMessageToolRequest{{ToolCallID: "b", Name: toolRespond}}}})
		}},
		{name: "turn reappears in text", mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			require.Len(t, e, 4)
			again := "t0"
			return append(e, copilot.SessionEvent{Data: &copilot.AssistantMessageData{TurnID: &again, Content: "text"}})
		}},
		{name: "request repeated", mutate: func(_ *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			return append([]copilot.SessionEvent{e[0], e[1], e[2], e[2]}, e[3:]...)
		}},
		{name: "sub-agent request", mutate: func(_ *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
			e[2].AgentID = &agent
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
			logs := captureLogs(t)
			spans := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
			ctx, span := provider.Tracer("test").Start(t.Context(), "classify")
			exec := scriptedRounds(t, r, false, tc.mutate)
			c := New(exec, models.ResponderConfig{Instructions: "synthetic brief"}, "test-model")
			d, err := c.Classify(ctx, "Synthetic question?")
			span.End()
			require.Len(t, exec.calls, 1)
			require.Equal(t, Decision{}, d)
			require.EqualError(t, err, wantEmptyErr)
			entry := decodeTelemetryLog(t, logs)
			require.Len(t, entry.Calls, 2)
			for _, call := range entry.Calls {
				require.Equal(t, -1, call.ResponseIndex)
			}
			ended := spans.Ended()
			require.Len(t, ended, 1)
			require.Len(t, ended[0].Events(), 1)
			var indices []int64
			for _, attr := range ended[0].Events()[0].Attributes {
				if attr.Key == attrResponderResponseIndex {
					indices = attr.Value.AsInt64Slice()
				}
			}
			require.Equal(t, []int64{-1, -1}, indices)
		})
	}
}

func TestDecisionTelemetryHandlesNilMessageData(t *testing.T) {
	rounds := []scriptedResponse{{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "Blue")}}}
	emptyAgent, subagent := "", "sub-agent"
	for _, tc := range []struct {
		name    string
		agentID *string
		want    []int
	}{
		{name: "root message is uncorrelated", want: []int{-1, -1}},
		{name: "empty agent ID is root and uncorrelated", agentID: &emptyAgent, want: []int{-1, -1}},
		{name: "subagent message is ignored", agentID: &subagent, want: []int{0, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := scriptedRounds(t, rounds, false, nil)
			exec := &fakeExecutor{respond: func(req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				resp, err := base.respond(req)
				require.NoError(t, err)
				event := copilot.SessionEvent{AgentID: tc.agentID, Data: (*copilot.AssistantMessageData)(nil)}
				resp.Events = append([]agentevent.Event{agentevent.New(agentevent.KindAssistantMessage, event)}, resp.Events...)
				return resp, nil
			}}
			logs := captureLogs(t)
			decision, err := classifyScripted(t, exec)
			require.Equal(t, Decision{}, decision)
			require.EqualError(t, err, wantEmptyErr)
			entry := decodeTelemetryLog(t, logs)
			require.Len(t, entry.Calls, 2)
			require.Equal(t, tc.want[0], entry.Calls[0].ResponseIndex)
			require.Equal(t, tc.want[1], entry.Calls[1].ResponseIndex)
		})
	}
}

func TestDecisionTelemetryCountsRootResponsesAndIgnoresSubagents(t *testing.T) {
	rounds := []scriptedResponse{{"t0", []scriptedCall{reply("a", "")}}, {"t1", []scriptedCall{reply("b", "Blue")}}}
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, []copilot.SessionEvent) []copilot.SessionEvent
		want   []int
	}{
		{
			name: "empty agent ID decision requests are root",
			mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
				require.Len(t, e, 4)
				require.IsType(t, &copilot.AssistantMessageData{}, e[0].Data)
				require.IsType(t, &copilot.AssistantMessageData{}, e[2].Data)
				emptyAgent := ""
				e[0].AgentID, e[2].AgentID = &emptyAgent, &emptyAgent
				return e
			},
			want: []int{0, 1},
		},
		{
			name: "empty agent ID text response counts",
			mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
				require.Len(t, e, 4)
				emptyAgent, turn := "", "intro"
				leading := copilot.SessionEvent{
					AgentID: &emptyAgent,
					Data:    &copilot.AssistantMessageData{TurnID: &turn, Content: "text"},
				}
				return append([]copilot.SessionEvent{leading}, e...)
			},
			want: []int{1, 2},
		},
		{
			name: "unrelated root tool response",
			mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
				require.Len(t, e, 4)
				turn := "intervening"
				other := copilot.SessionEvent{Data: &copilot.AssistantMessageData{
					TurnID: &turn, ToolRequests: []copilot.AssistantMessageToolRequest{{ToolCallID: "other", Name: "unrelated"}},
				}}
				return []copilot.SessionEvent{e[0], e[1], other, e[2], e[3]}
			},
			want: []int{0, 2},
		},
		{
			name: "subagent messages do not count",
			mutate: func(t *testing.T, e []copilot.SessionEvent) []copilot.SessionEvent {
				require.Len(t, e, 4)
				agent, reusedTurn := "sub-agent", "t0"
				leading := copilot.SessionEvent{AgentID: &agent, Data: &copilot.AssistantMessageData{
					ToolRequests: []copilot.AssistantMessageToolRequest{{ToolCallID: "other", Name: "unrelated"}},
				}}
				intervening := copilot.SessionEvent{AgentID: &agent, Data: &copilot.AssistantMessageData{TurnID: &reusedTurn}}
				return []copilot.SessionEvent{leading, e[0], e[1], intervening, e[2], e[3]}
			},
			want: []int{0, 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			decision, err := classifyScripted(t, scriptedRounds(t, rounds, false, tc.mutate))
			require.Equal(t, Decision{}, decision)
			require.EqualError(t, err, wantEmptyErr)
			entry := decodeTelemetryLog(t, logs)
			require.Equal(t, []decisionCallLog{
				{ResponseIndex: tc.want[0], Tool: toolRespond, Outcome: outcomeRejectedEmpty},
				{ResponseIndex: tc.want[1], Tool: toolRespond, Outcome: outcomeAccepted, AnswerLength: len("Blue")},
			}, entry.Calls)
		})
	}
}

// A rejected call also fails when the turn itself did not succeed; telemetry
// is still emitted.
func TestClassifyRejectionWithFailedExecution(t *testing.T) {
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
			logs := captureLogs(t)
			d, err := classifyScripted(t, exec)
			require.Equal(t, Decision{}, d)
			require.EqualError(t, err, wantEmptyErr)
			require.Len(t, decodeTelemetryLog(t, logs).Calls, 2)
		})
	}
}

type telemetryLog struct {
	Msg       string            `json:"msg"`
	CallCount int               `json:"call_count"`
	Calls     []decisionCallLog `json:"calls"`
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func decodeTelemetryLog(t *testing.T, logs *bytes.Buffer) telemetryLog {
	t.Helper()
	var entry telemetryLog
	require.NoError(t, json.Unmarshal(logs.Bytes(), &entry), logs.String())
	require.Equal(t, "responder decision call rejected", entry.Msg)
	require.Equal(t, len(entry.Calls), entry.CallCount)
	return entry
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
	private := func(prefix string) func(string) string {
		return func(id string) string { return prefix + strings.ToUpper(id) }
	}
	for _, tc := range []struct {
		name    string
		rounds  []scriptedResponse
		want    []decisionCallLog
		wantIdx []int64
	}{
		{"observed empty empty stop", observedEmptyEmptyStop(private("PRIVATE_CALL_"), private("PRIVATE_TURN_")), []decisionCallLog{
			{ResponseIndex: 0, Tool: toolRespond, Outcome: outcomeRejectedEmpty},
			{ResponseIndex: 1, Tool: toolRespond, Outcome: outcomeRejectedEmpty},
			{ResponseIndex: 2, Tool: toolStop, Outcome: outcomeAccepted},
		}, []int64{0, 1, 2}},
		{"rejected then reply", []scriptedResponse{
			{"PRIVATE_TURN_A", []scriptedCall{reply("PRIVATE_CALL_A", " ")}},
			{"PRIVATE_TURN_B", []scriptedCall{reply("PRIVATE_CALL_B", secretAnswer)}},
		}, []decisionCallLog{
			{ResponseIndex: 0, Tool: toolRespond, Outcome: outcomeRejectedEmpty, AnswerLength: 1},
			{ResponseIndex: 1, Tool: toolRespond, Outcome: outcomeAccepted, AnswerLength: len(secretAnswer)},
		}, []int64{0, 1}},
		{"malformed stop", []scriptedResponse{
			{"PRIVATE_TURN_A", []scriptedCall{{id: "PRIVATE_CALL_A", tool: toolStop, args: map[string]any{"unexpected": secretAnswer}}}},
		}, []decisionCallLog{
			{ResponseIndex: 0, Tool: toolStop, Outcome: outcomeRejectedMalformed},
		}, []int64{0}},
		{"leading text response", []scriptedResponse{
			{"PRIVATE_TURN_A", nil},
			{"PRIVATE_TURN_B", []scriptedCall{reply("PRIVATE_CALL_A", " ")}},
			{"PRIVATE_TURN_C", []scriptedCall{reply("PRIVATE_CALL_B", secretAnswer)}},
		}, []decisionCallLog{
			{ResponseIndex: 1, Tool: toolRespond, Outcome: outcomeRejectedEmpty, AnswerLength: 1},
			{ResponseIndex: 2, Tool: toolRespond, Outcome: outcomeAccepted, AnswerLength: len(secretAnswer)},
		}, []int64{1, 2}},
		{"intervening text response", []scriptedResponse{
			{"PRIVATE_TURN_A", []scriptedCall{reply("PRIVATE_CALL_A", " ")}},
			{"PRIVATE_TURN_B", nil},
			{"PRIVATE_TURN_C", []scriptedCall{reply("PRIVATE_CALL_B", secretAnswer)}},
		}, []decisionCallLog{
			{ResponseIndex: 0, Tool: toolRespond, Outcome: outcomeRejectedEmpty, AnswerLength: 1},
			{ResponseIndex: 2, Tool: toolRespond, Outcome: outcomeAccepted, AnswerLength: len(secretAnswer)},
		}, []int64{0, 2}},
		{"text shares response with decision", []scriptedResponse{
			{"PRIVATE_TURN_A", nil},
			{"PRIVATE_TURN_A", []scriptedCall{reply("PRIVATE_CALL_A", " ")}},
			{"PRIVATE_TURN_B", nil},
			{"PRIVATE_TURN_B", []scriptedCall{reply("PRIVATE_CALL_B", secretAnswer)}},
		}, []decisionCallLog{
			{ResponseIndex: 0, Tool: toolRespond, Outcome: outcomeRejectedEmpty, AnswerLength: 1},
			{ResponseIndex: 1, Tool: toolRespond, Outcome: outcomeAccepted, AnswerLength: len(secretAnswer)},
		}, []int64{0, 1}},
		{"same response", []scriptedResponse{
			{"PRIVATE_TURN_A", []scriptedCall{reply("PRIVATE_CALL_A", " "), reply("PRIVATE_CALL_B", secretAnswer)}},
		}, []decisionCallLog{
			{ResponseIndex: 0, Tool: toolRespond, Outcome: outcomeRejectedEmpty, AnswerLength: 1},
			{ResponseIndex: 0, Tool: toolRespond, Outcome: outcomeAccepted, AnswerLength: len(secretAnswer)},
		}, []int64{0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			spans := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
			ctx, span := provider.Tracer("test").Start(t.Context(), "classify")

			c := New(scriptedRounds(t, tc.rounds, false, nil), models.ResponderConfig{Instructions: "synthetic brief"}, "test-model")
			d, err := c.Classify(ctx, "Synthetic question?")
			span.End()
			require.Equal(t, Decision{}, d)
			require.Error(t, err)

			entry := decodeTelemetryLog(t, logs)
			require.Equal(t, tc.want, entry.Calls)

			ended := spans.Ended()
			require.Len(t, ended, 1)
			require.Len(t, ended[0].Events(), 1)
			event := ended[0].Events()[0]
			require.Equal(t, responderDecisionEventName, event.Name)
			attrs := map[string]any{}
			for _, kv := range event.Attributes {
				attrs[string(kv.Key)] = kv.Value.AsInterface()
			}
			require.Equal(t, int64(len(tc.want)), attrs[string(attrResponderCallCount)])
			require.Equal(t, tc.wantIdx, attrs[string(attrResponderResponseIndex)])
			tools, outcomes, lengths := []string{}, []string{}, []int64{}
			for _, call := range tc.want {
				tools = append(tools, call.Tool)
				outcomes = append(outcomes, call.Outcome)
				lengths = append(lengths, int64(call.AnswerLength))
			}
			require.Equal(t, tools, attrs[string(attrResponderCallTool)])
			require.Equal(t, outcomes, attrs[string(attrResponderCallOutcome)])
			require.Equal(t, lengths, attrs[string(attrResponderCallAnswerSize)])
			require.Len(t, attrs, 5, "only the documented attributes are emitted")

			rendered, err := json.Marshal(attrs)
			require.NoError(t, err)
			for _, private := range []string{secretAnswer, secretResponseText, "PRIVATE_CALL", "PRIVATE_TURN", "Synthetic question", "synthetic brief"} {
				require.NotContains(t, logs.String(), private)
				require.NotContains(t, string(rendered), private)
			}
		})
	}
}

func TestDecisionTelemetryNotEmittedWithoutRejection(t *testing.T) {
	logs := captureLogs(t)
	d, err := classifyScripted(t, scriptedRounds(t, []scriptedResponse{{"t0", []scriptedCall{reply("a", "Blue")}}}, false, nil))
	require.NoError(t, err)
	require.Equal(t, Decision{Kind: DecisionReply, Answer: "Blue"}, d)
	require.Empty(t, logs.String())
}

// The SDK dispatches each call on its own goroutine; under -race, unordered
// parallel handlers must leave the same deterministic result.
func TestClassifyRejectionUnderConcurrentHandlers(t *testing.T) {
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
