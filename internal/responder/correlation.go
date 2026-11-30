package responder

import (
	"errors"
	"fmt"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// Outcome categories recorded for each responder decision-tool call. They are
// also the values emitted in failure-path telemetry, so they must never carry
// argument content.
const (
	outcomeAccepted          = "accepted"
	outcomeRejectedEmpty     = "rejected_empty"
	outcomeRejectedMalformed = "rejected_malformed"
	outcomeDuplicateDecision = "duplicate_decision"
)

// decisionCall is the metadata recorded for one responder decision-tool call.
// id is the SDK tool-call identifier used only for correlation; it is never
// emitted. AnswerLength is the byte length of a reply answer (0 otherwise).
// ResponseIndex is the zero-based model response that issued the call, or -1
// when it could not be established.
type decisionCall struct {
	id            string
	Tool          string
	Outcome       string
	AnswerLength  int
	ResponseIndex int
}

// errCorrelation marks a failure to place every responder call in a model
// response from the session events. Classify fails closed on it.
var errCorrelation = errors.New("responder call correlation unavailable")

// correlateResponses assigns each recorded call the zero-based index of the
// model response that requested it, using the per-Execute session events. A
// model response is identified by the assistant.message turnId; consecutive
// assistant messages may share a turnId, but a turnId that reappears after a
// different one is inconsistent. Every call must have a non-empty tool-call
// ID, appear in exactly one root-agent tool request with a non-empty turnId,
// and have exactly one later tool.execution_complete whose turnId (when
// present) and success flag agree with the recorded outcome. Any missing,
// ambiguous, or inconsistent data returns an error wrapping errCorrelation.
// turnId values are compared only for equality, never ordered.
func correlateResponses(calls []decisionCall, events []copilot.SessionEvent) ([]int, error) {
	byID := make(map[string]int, len(calls))
	for i, call := range calls {
		if call.id == "" {
			return nil, fmt.Errorf("%w: tool call has no identifier", errCorrelation)
		}
		if _, dup := byID[call.id]; dup {
			return nil, fmt.Errorf("%w: duplicate tool call identifier", errCorrelation)
		}
		byID[call.id] = i
	}

	indices := make([]int, len(calls))
	requestTurn := make([]string, len(calls))
	requested := make([]bool, len(calls))
	completed := make([]bool, len(calls))
	turnIndex := map[string]int{}
	lastTurn := ""

	for _, event := range events {
		switch data := event.Data.(type) {
		case *copilot.AssistantMessageData:
			if data == nil {
				continue
			}
			for _, request := range data.ToolRequests {
				i, ok := byID[request.ToolCallID]
				if !ok {
					continue
				}
				if event.AgentID != nil {
					return nil, fmt.Errorf("%w: decision requested by a sub-agent", errCorrelation)
				}
				if requested[i] {
					return nil, fmt.Errorf("%w: tool call requested more than once", errCorrelation)
				}
				if request.Name != calls[i].Tool {
					return nil, fmt.Errorf("%w: tool request name does not match the invoked tool", errCorrelation)
				}
				if data.TurnID == nil || *data.TurnID == "" {
					return nil, fmt.Errorf("%w: tool request has no turn identifier", errCorrelation)
				}
				turn := *data.TurnID
				if turn != lastTurn {
					if _, seen := turnIndex[turn]; seen {
						return nil, fmt.Errorf("%w: turn identifiers are out of order", errCorrelation)
					}
					turnIndex[turn] = len(turnIndex)
					lastTurn = turn
				}
				requested[i] = true
				requestTurn[i] = turn
				indices[i] = turnIndex[turn]
			}
		case *copilot.ToolExecutionCompleteData:
			if data == nil {
				continue
			}
			i, ok := byID[data.ToolCallID]
			if !ok {
				continue
			}
			if !requested[i] {
				return nil, fmt.Errorf("%w: tool completion precedes its request", errCorrelation)
			}
			if completed[i] {
				return nil, fmt.Errorf("%w: tool call completed more than once", errCorrelation)
			}
			if data.TurnID != nil && *data.TurnID != requestTurn[i] {
				return nil, fmt.Errorf("%w: tool completion turn does not match its request", errCorrelation)
			}
			if data.Success != (calls[i].Outcome == outcomeAccepted) {
				return nil, fmt.Errorf("%w: tool completion status does not match the recorded outcome", errCorrelation)
			}
			completed[i] = true
		}
	}

	for i := range calls {
		if !requested[i] {
			return nil, fmt.Errorf("%w: tool call missing from model responses", errCorrelation)
		}
		if !completed[i] {
			return nil, fmt.Errorf("%w: tool call has no completion event", errCorrelation)
		}
	}
	return indices, nil
}

// retryAccepted reports whether a single accepted decision may stand despite
// earlier rejected calls: every rejection must belong to a strictly earlier
// model response than the accepted decision, and no other call may share or
// follow the accepting response.
func retryAccepted(calls []decisionCall) bool {
	accepted := -1
	for _, call := range calls {
		if call.Outcome == outcomeAccepted {
			if accepted >= 0 {
				return false
			}
			accepted = call.ResponseIndex
		}
	}
	if accepted < 0 {
		return false
	}
	acceptedSeen := false
	for _, call := range calls {
		if call.Outcome == outcomeAccepted && !acceptedSeen {
			acceptedSeen = true
			continue
		}
		if call.ResponseIndex < 0 || call.ResponseIndex >= accepted {
			return false
		}
	}
	return true
}
