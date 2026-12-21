package orchestration

import (
	"bytes"
	"encoding/json"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/models"
)

// buildToolEvents derives the normalised []ToolEvent record from raw SDK
// session events. It is a pure function of `events` so Wave 3 snapshot/replay
// can reconstruct identical tool_events from a saved transcript.
//
// Event correlation:
//   - tool.execution.start defines the call (name, arguments, turn).
//   - tool.execution.complete attaches result, success, duration_ms.
//
// Turn numbering increments at each assistant.message event (1-based).
// SDK events that arrive before the first assistant turn are tagged turn=1.
// Calls that never received a matching complete event are still emitted with
// Success=false and DurationMs=0.
func buildToolEvents(events []copilot.SessionEvent) []models.ToolEvent {
	if len(events) == 0 {
		return nil
	}

	openStarts := make(copilotevents.OpenToolStarts)
	out := make([]models.ToolEvent, 0)
	var startedAt []time.Time
	turn := 1
	seenAssistant := false

	for _, evt := range events {
		switch evt.Type() {
		case copilot.SessionEventTypeAssistantMessage:
			if seenAssistant {
				turn++
			}
			seenAssistant = true
		case copilot.SessionEventTypeToolExecutionStart:
			start, ok := copilotevents.ToolStart(evt)
			if !ok || start.ToolCallID == "" || start.ToolName == "" {
				continue
			}
			openStarts.Add(start.ToolCallID, len(out))
			startedAt = append(startedAt, evt.Timestamp)
			out = append(out, models.ToolEvent{
				Turn:       turn,
				Sequence:   len(out) + 1,
				ToolCallID: start.ToolCallID,
				ToolName:   start.ToolName,
				Args:       normalizeToolEventArgsValue(start.Arguments),
			})
		case copilot.SessionEventTypeToolExecutionComplete:
			complete, ok := copilotevents.ToolComplete(evt)
			if !ok || complete.ToolCallID == "" {
				continue
			}
			pos, ok := openStarts.Complete(complete.ToolCallID)
			if !ok {
				continue
			}
			event := &out[pos]
			event.Success = complete.Success
			if complete.Result != nil {
				event.Result = normalizeResultValue(complete.Result)
			}
			if !event.Success {
				// Older completions carried errors only in their result.
				if complete.Error != nil && complete.Error.Message != "" {
					event.Error = complete.Error.Message
				} else if s := stringifyResult(complete.Result); s != "" {
					event.Error = s
				}
			}
			if dur := evt.Timestamp.Sub(startedAt[pos]).Milliseconds(); dur > 0 {
				event.DurationMs = dur
			}
		}
	}

	return out
}

// Tool arguments are grading evidence. Preserve the JSON number tokens
// emitted by the SDK instead of rounding them through float64 while building
// the canonical tape. Other normalized event values retain their old format.
func normalizeToolEventArgsValue(value any) any {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		return nil
	}
	return out
}

// normalizeArgsValue converts an arbitrary engine-provided argument payload
// into a JSON-friendly value (map[string]any / []any / scalar). Returns nil
// when the input is nil or fails to round-trip.
func normalizeArgsValue(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

// normalizeResultValue returns a JSON-friendly snapshot of a tool result.
func normalizeResultValue(r *copilot.ToolExecutionCompleteResult) any {
	if r == nil {
		return nil
	}
	return normalizeArgsValue(r)
}

// stringifyResult returns a JSON encoding of the tool result, or "" when r is
// nil or marshaling fails. Used to populate ToolEvent.Error on failed calls so
// downstream consumers have a stable, replay-friendly string representation.
func stringifyResult(r *copilot.ToolExecutionCompleteResult) string {
	if r == nil {
		return ""
	}
	b, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return string(b)
}
