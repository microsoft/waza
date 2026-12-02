package responder

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Telemetry emitted when a responder turn fails because a decision-tool call
// was rejected or duplicated. Only categorical metadata is recorded: response
// index, tool name, outcome category, and answer length. Argument values,
// tool-call identifiers, and turn identifiers are never emitted.
const responderDecisionEventName = "waza.responder.decision_calls"

var (
	attrResponderCallCount      = attribute.Key("waza.responder.decision.call_count")
	attrResponderResponseIndex  = attribute.Key("waza.responder.decision.call.response_index")
	attrResponderCallTool       = attribute.Key("waza.responder.decision.call.tool")
	attrResponderCallOutcome    = attribute.Key("waza.responder.decision.call.outcome")
	attrResponderCallAnswerSize = attribute.Key("waza.responder.decision.call.answer_length")
)

// emitDecisionTelemetry records the per-call metadata of a rejected responder
// turn as a structured log warning and as an event on the active span (a no-op
// when tracing is disabled).
func emitDecisionTelemetry(ctx context.Context, calls []decisionCall) {
	indices := make([]int, len(calls))
	tools := make([]string, len(calls))
	outcomes := make([]string, len(calls))
	lengths := make([]int, len(calls))
	for i, call := range calls {
		indices[i] = call.ResponseIndex
		tools[i] = call.Tool
		outcomes[i] = call.Outcome
		lengths[i] = call.AnswerLength
	}

	slog.WarnContext(ctx, "responder decision call rejected",
		slog.Int("call_count", len(calls)),
		slog.Any("calls", logCallValues(calls)),
	)

	trace.SpanFromContext(ctx).AddEvent(responderDecisionEventName, trace.WithAttributes(
		attrResponderCallCount.Int(len(calls)),
		attrResponderResponseIndex.IntSlice(indices),
		attrResponderCallTool.StringSlice(tools),
		attrResponderCallOutcome.StringSlice(outcomes),
		attrResponderCallAnswerSize.IntSlice(lengths),
	))
}

// decisionCallLog is the log shape of one decision call.
type decisionCallLog struct {
	ResponseIndex int    `json:"response_index"`
	Tool          string `json:"tool"`
	Outcome       string `json:"outcome"`
	AnswerLength  int    `json:"answer_length"`
}

func logCallValues(calls []decisionCall) []decisionCallLog {
	out := make([]decisionCallLog, len(calls))
	for i, call := range calls {
		out[i] = decisionCallLog{
			ResponseIndex: call.ResponseIndex,
			Tool:          call.Tool,
			Outcome:       call.Outcome,
			AnswerLength:  call.AnswerLength,
		}
	}
	return out
}
