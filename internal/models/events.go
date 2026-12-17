package models

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"reflect"

	"github.com/go-viper/mapstructure/v2"
	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/copilotevents"
)

// ToolCall represents a tool invocation
type ToolCall struct {
	// ID is the engine-assigned identifier for this call (e.g. the
	// Copilot SDK's ToolCallID). Used to correlate tool invocations in
	// observability backends.
	ID        string       `json:"id,omitempty"`
	Name      string       `json:"name"`
	Arguments ToolCallArgs `json:"arguments,omitempty"`
	// ArgumentProjection records the extra keys and value types produced by
	// the live decoder. The typed Arguments JSON omits Extra, while a raw tool
	// event alone cannot distinguish e.g. a json.Number decoded as a string
	// from an integer passed through unchanged.
	ArgumentProjection json.RawMessage                      `json:"argument_projection,omitempty"`
	Result             *copilot.ToolExecutionCompleteResult `json:"result,omitempty"`
	Success            bool                                 `json:"success"`
}

// CaptureArgumentProjection persists the exact extra-key view used by live
// argument matchers. A nil projection means this evidence was not recorded.
func (call *ToolCall) CaptureArgumentProjection() error {
	if call.Arguments.Extra == nil {
		return nil
	}
	projection, err := json.Marshal(call.Arguments.Extra)
	if err != nil {
		return err
	}
	call.ArgumentProjection = projection
	return nil
}

// ProjectCanonicalToolArguments reconstructs typed fields without interpreting
// a canonical JSON number as a string. As in live capture, an invalid typed
// field stays zero without discarding the other fields or the extra keys.
func ProjectCanonicalToolArguments(args map[string]any) (ToolCallArgs, error) {
	var projection ToolCallArgs
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result: &projection,
		DecodeHook: mapstructure.DecodeHookFuncValue(func(from, to reflect.Value) (any, error) {
			if number, ok := from.Interface().(json.Number); ok && to.Kind() == reflect.String {
				// Pass a non-string value to retain the decoder's existing
				// type handling for numeric inputs to a typed string field.
				return number.Float64()
			}
			return from.Interface(), nil
		}),
	})
	if err != nil {
		return ToolCallArgs{}, err
	}
	_ = decoder.Decode(args)
	return projection, nil
}

type ToolCallArgs struct {
	// these are filled out for file-based tools (view/edit)
	Path     string `json:"path"      mapstructure:"path"`
	FileText string `json:"file_text" mapstructure:"file_text"`

	// filled out for tools like bash or powershell
	Command     string `json:"command"     mapstructure:"command"`
	Description string `json:"description" mapstructure:"description"`

	// filled out for skill invocations
	Skill string `json:"skill" mapstructure:"skill"`

	// Extra captures any tool-specific argument keys that aren't part of
	// the fixed fields above (e.g. `query`/`limit` for search tools,
	// MCP-specific payloads). Populated automatically by mapstructure's
	// ",remain" support so argument matchers in tool_calls /
	// tool_constraint graders can see the full argument bag.
	//
	// Excluded from JSON marshaling: callers consuming arguments as a
	// generic map should use graders.normalizeToolCallArgs, which merges
	// Extra into the known fields. Persisting the raw bag in results.json
	// happens through RunResult.ToolEvents instead, which preserves the
	// engine's original argument value verbatim.
	Extra map[string]any `json:"-" mapstructure:",remain"`
}

type TranscriptEvent struct {
	copilot.SessionEvent `json:"-"`
}

type transcriptEventJSON struct {
	Content    *string                              `json:"content,omitempty"`
	Type       copilot.SessionEventType             `json:"type"`
	Message    *string                              `json:"message,omitempty"`
	Arguments  any                                  `json:"arguments,omitempty"`
	Success    *bool                                `json:"success,omitempty"`
	ToolCallID *string                              `json:"tool_call_id,omitempty"`
	ToolName   *string                              `json:"tool_name,omitempty"`
	ToolResult *copilot.ToolExecutionCompleteResult `json:"tool_result,omitempty"`
}

func (te TranscriptEvent) MarshalJSON() ([]byte, error) {
	v := transcriptEventJSON{
		Type: te.Type(),
	}

	if content, ok := copilotevents.Content(te.SessionEvent); ok {
		v.Content = &content
	}
	if message, ok := copilotevents.Message(te.SessionEvent); ok {
		v.Message = &message
	}
	if start, ok := copilotevents.ToolStart(te.SessionEvent); ok {
		v.ToolCallID = &start.ToolCallID
		v.ToolName = &start.ToolName
		v.Arguments = start.Arguments
	}
	if complete, ok := copilotevents.ToolComplete(te.SessionEvent); ok {
		v.ToolCallID = &complete.ToolCallID
		v.ToolResult = complete.Result
		v.Success = &complete.Success
	}
	if output, toolCallID, ok := copilotevents.ToolOutput(te.SessionEvent); ok {
		v.ToolCallID = &toolCallID
		v.Message = &output
	}

	return json.Marshal(v)
}

func (te *TranscriptEvent) UnmarshalJSON(data []byte) error {
	return te.unmarshalJSON(data, false)
}

func (te *TranscriptEvent) unmarshalJSON(data []byte, exact bool) error {
	var v transcriptEventJSON
	var err error
	if exact {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		err = decoder.Decode(&v)
	} else {
		err = json.Unmarshal(data, &v)
	}
	if err != nil {
		return err
	}

	te.Data = transcriptData(v.Type, v.Content, v.Message, v.ToolCallID, v.ToolName, v.Arguments, v.ToolResult, v.Success)

	return nil
}

func transcriptData(
	eventType copilot.SessionEventType,
	content *string,
	message *string,
	toolCallID *string,
	toolName *string,
	arguments any,
	toolResult *copilot.ToolExecutionCompleteResult,
	success *bool,
) copilot.SessionEventData {
	switch eventType {
	case copilot.SessionEventTypeUserMessage:
		return &copilot.UserMessageData{Content: derefString(content)}
	case copilot.SessionEventTypeAssistantMessage:
		return &copilot.AssistantMessageData{Content: derefString(content)}
	case copilot.SessionEventTypeAssistantMessageDelta:
		return &copilot.AssistantMessageDeltaData{DeltaContent: derefString(content)}
	case copilot.SessionEventTypeToolExecutionStart:
		return &copilot.ToolExecutionStartData{
			Arguments:  arguments,
			ToolCallID: derefString(toolCallID),
			ToolName:   derefString(toolName),
		}
	case copilot.SessionEventTypeToolExecutionComplete:
		return &copilot.ToolExecutionCompleteData{
			Result:     toolResult,
			Success:    derefBool(success),
			ToolCallID: derefString(toolCallID),
		}
	case copilot.SessionEventTypeToolShellOutput:
		return &copilot.ToolShellOutputData{
			Text:       derefString(message),
			ToolCallID: derefString(toolCallID),
		}
	case "tool.execution_partial_result":
		return copilotevents.RawData(eventType, map[string]any{
			"partialOutput": derefString(message),
			"toolCallId":    derefString(toolCallID),
		})
	case copilot.SessionEventTypeSessionError:
		return &copilot.SessionErrorData{Message: derefString(message)}
	default:
		return copilotevents.RawData(eventType, map[string]any{
			"content":      content,
			"message":      message,
			"arguments":    arguments,
			"success":      success,
			"tool_call_id": toolCallID,
			"tool_name":    toolName,
			"tool_result":  toolResult,
		})
	}
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefBool(value *bool) bool {
	return value != nil && *value
}

// FilterToolCalls goes through the list of session events and correlates tool starts
// with Success.
func FilterToolCalls(sessionEvents []copilot.SessionEvent) []ToolCall {
	toolCallsMap := map[string]*ToolCall{}
	var toolCallIDs []string // preserve the start order of the events.

	for _, evt := range sessionEvents {
		switch evt.Type() {
		case copilot.SessionEventTypeToolExecutionStart:
			start, ok := copilotevents.ToolStart(evt)
			if !ok || start.ToolName == "" || start.ToolCallID == "" {
				continue
			}

			tc := &ToolCall{
				ID:   start.ToolCallID,
				Name: start.ToolName,
			}

			// Free-form tools have no structured projection. Their original
			// arguments remain in the transcript and canonical ToolEvents.
			if start.Arguments == nil {
				tc.ArgumentProjection = json.RawMessage(`{}`)
			} else if _, freeform := start.Arguments.(string); !freeform {
				if err := mapstructure.Decode(start.Arguments, &tc.Arguments); err != nil {
					// Decode errors can embed argument values as well as keys.
					slog.Warn("tool arguments could not be projected into the session digest", "name", start.ToolName, "tool_call_id", start.ToolCallID)
				}
				if err := tc.CaptureArgumentProjection(); err != nil {
					slog.Warn("tool argument projection could not be persisted", "name", start.ToolName, "tool_call_id", start.ToolCallID)
				}
			}

			toolCallsMap[start.ToolCallID] = tc
			toolCallIDs = append(toolCallIDs, start.ToolCallID)
		case copilot.SessionEventTypeToolExecutionComplete:
			complete, ok := copilotevents.ToolComplete(evt)
			if !ok || complete.ToolCallID == "" {
				continue
			}
			tc := toolCallsMap[complete.ToolCallID]
			if tc == nil {
				continue
			}

			tc.Success = complete.Success
			tc.Result = complete.Result
		}
	}

	var toolCalls []ToolCall

	for _, id := range toolCallIDs {
		toolCalls = append(toolCalls, *toolCallsMap[id])
	}

	return toolCalls
}
