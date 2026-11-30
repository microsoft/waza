package responder

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Telemetry emitted when a responder turn records a rejected or conflicting
// decision-tool call. Only categorical metadata is recorded: response index,
// tool name, outcome category, and answer length. Argument values, tool-call
// identifiers, and turn identifiers are never emitted.
const (
	responderDecisionEventName = "waza.responder.decision_calls"

	resultRetryAccepted = "retry_accepted"
	resultRejected      = "rejected"
)

var (
	attrResponderResult         = attribute.Key("waza.responder.decision.result")
	attrResponderReason         = attribute.Key("waza.responder.decision.reason")
	attrResponderCallCount      = attribute.Key("waza.responder.decision.call_count")
	attrResponderResponseIndex  = attribute.Key("waza.responder.decision.call.response_index")
	attrResponderCallTool       = attribute.Key("waza.responder.decision.call.tool")
	attrResponderCallOutcome    = attribute.Key("waza.responder.decision.call.outcome")
	attrResponderCallAnswerSize = attribute.Key("waza.responder.decision.call.answer_length")
)

// Reason categories for rejected responder turns.
const (
	reasonConflict        = "conflicting_decisions"
	reasonNoDecision      = "no_valid_decision"
	reasonExecutionFailed = "execution_failed"
	reasonCorrelation     = "correlation_unavailable"
	reasonNotEarlier      = "rejection_not_in_earlier_response"
)

// emitDecisionTelemetry records the per-call metadata of a responder turn that
// contained a rejected or duplicate decision call, as a structured log warning
// and as an event on the active span (a no-op when tracing is disabled).
func emitDecisionTelemetry(ctx context.Context, result, reason string, calls []decisionCall) {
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
		slog.String("result", result),
		slog.String("reason", reason),
		slog.Int("call_count", len(calls)),
		slog.Any("calls", logCallValues(calls)),
	)

	trace.SpanFromContext(ctx).AddEvent(responderDecisionEventName, trace.WithAttributes(
		attrResponderResult.String(result),
		attrResponderReason.String(reason),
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
