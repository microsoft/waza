package graders

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/microsoft/waza/internal/models"
)

// usesArgumentConstraints avoids changing name-only grading for historical
// results that have no reason to inspect argument evidence.
func (tc *toolConstraintGrader) usesArgumentConstraints() bool {
	groups := [][]compiledToolSpec{tc.compiledExpect, tc.compiledReject}
	if tc.compiledAllowOnly != nil {
		groups = append(groups, *tc.compiledAllowOnly)
	}
	for _, group := range groups {
		for _, spec := range group {
			if len(spec.raw.Args) > 0 || spec.commandPattern != nil || spec.pathPattern != nil || spec.skillPattern != nil {
				return true
			}
		}
	}
	return false
}

// Unknown argument keys disappear from the saved typed digest. Only calls
// that can match an argument-bearing tool spec require that extra evidence;
// an unrelated tool name cannot change that spec's verdict.
func (tc *toolConstraintGrader) needsExtraEvidenceForCall(call models.ToolCall) bool {
	for _, group := range [][]compiledToolSpec{tc.compiledExpect, tc.compiledReject} {
		for _, spec := range group {
			if (spec.tool == nil || spec.tool.MatchString(call.Name)) && hasUnknownArgKey(spec) {
				return true
			}
		}
	}
	if tc.compiledAllowOnly != nil {
		for _, spec := range *tc.compiledAllowOnly {
			if models.MatchesToolCallName(spec.raw.Tool, call.Name) && hasUnknownArgKey(spec) {
				return true
			}
		}
	}
	return false
}

func hasUnknownArgKey(spec compiledToolSpec) bool {
	for key := range spec.raw.Args {
		if !isTypedArgumentKey(key) {
			return true
		}
	}
	return false
}

func isTypedArgumentKey(key string) bool {
	switch key {
	case "path", "file_text", "command", "description", "skill":
		return true
	}
	return false
}

// resolveConstraintToolCalls restores only extras that the live decoder would
// have retained. The typed digest is checked independently before event data
// can affect a verdict. Ambiguous evidence is an error rather than a guess.
func resolveConstraintToolCalls(calls []models.ToolCall, events []models.ToolEvent, needsExtra ...func(models.ToolCall) bool) ([]models.ToolCall, error) {
	requiresEvidence := func(call models.ToolCall) bool {
		return len(needsExtra) > 0 && needsExtra[0](call) && call.Arguments.Extra == nil
	}
	if len(events) == 0 {
		for _, call := range calls {
			if requiresEvidence(call) {
				return nil, fmt.Errorf("insufficient argument evidence for call %q", call.ID)
			}
		}
		return calls, nil
	}
	byID := make(map[string][]int)
	bySequence := make(map[int][]int)
	callIDs := make(map[string]int)
	for _, call := range calls {
		if call.ID != "" {
			callIDs[call.ID]++
		}
	}
	for i, event := range events {
		if event.ToolCallID != "" {
			byID[event.ToolCallID] = append(byID[event.ToolCallID], i)
		}
		if event.Sequence > 0 {
			bySequence[event.Sequence] = append(bySequence[event.Sequence], i)
		}
	}

	resolved := make([]models.ToolCall, len(calls))
	copy(resolved, calls)
	selectedIDs := make(map[string]bool)
	for i, call := range calls {
		var candidates []int
		if call.ID != "" {
			candidates = byID[call.ID]
			if len(candidates) == 0 {
				// Some engines keep the digest ID but omit it from canonical
				// events. Sequence is usable only when the event has no other ID.
				for _, candidate := range bySequence[i+1] {
					if events[candidate].ToolCallID == "" {
						candidates = append(candidates, candidate)
					}
				}
			}
			if len(candidates) > 0 && callIDs[call.ID] != 1 {
				return nil, fmt.Errorf("duplicate digest tool call ID %q", call.ID)
			}
		} else {
			for _, candidate := range bySequence[i+1] {
				eventID := events[candidate].ToolCallID
				if eventID == "" || callIDs[eventID] == 0 {
					candidates = append(candidates, candidate)
				}
			}
		}
		if len(candidates) == 0 {
			if requiresEvidence(call) {
				return nil, fmt.Errorf("insufficient argument evidence for call %q", call.ID)
			}
			continue
		}
		if len(candidates) != 1 {
			return nil, fmt.Errorf("ambiguous canonical tool event for call %q", call.ID)
		}
		event := events[candidates[0]]
		if event.ToolCallID != "" {
			if len(byID[event.ToolCallID]) != 1 {
				return nil, fmt.Errorf("duplicate canonical tool event ID %q", event.ToolCallID)
			}
			if selectedIDs[event.ToolCallID] {
				return nil, fmt.Errorf("duplicate canonical tool event ID %q", event.ToolCallID)
			}
			selectedIDs[event.ToolCallID] = true
		}
		if !models.MatchesToolCallName(call.Name, event.ToolName) &&
			!models.MatchesToolCallName(event.ToolName, call.Name) {
			return nil, fmt.Errorf("conflicting tool names for call %q: %q and %q", call.ID, call.Name, event.ToolName)
		}
		if event.Args == nil {
			if requiresEvidence(call) {
				return nil, fmt.Errorf("insufficient argument evidence for call %q", call.ID)
			}
			continue
		}
		args, err := decodeConstraintEventArgs(event)
		if err != nil {
			if isExplicitNonObject(event.Args) &&
				sameTypedArguments(models.ToolCallArgs{}, call.Arguments) && len(call.Arguments.Extra) == 0 {
				// Free-form and array arguments have no named keys. The live
				// projector leaves the digest empty for these values.
				continue
			}
			return nil, fmt.Errorf("insufficient object argument evidence for call %q: %w", call.ID, err)
		}
		if err := rejectCompetingKnownAliases(args); err != nil {
			return nil, fmt.Errorf("canonical arguments for call %q: %w", call.ID, err)
		}
		// Reapply the same decoder used by FilterToolCalls. In particular it
		// consumes known fields case-insensitively; PATH must not become an
		// extra key that a live argument matcher could never see. The digest
		// projection is an independent consistency check, not a destination
		// for blindly overlaid event values.
		var projection models.ToolCallArgs
		// The live projector keeps its successfully decoded fields even when
		// another known field has an invalid type (for example command: []).
		// Reproduce that partial projection and verify it against the digest.
		projectionJSON, err := json.Marshal(args)
		if err != nil {
			return nil, fmt.Errorf("canonical arguments for call %q: %w", call.ID, err)
		}
		var projectionInput map[string]any
		if err := json.Unmarshal(projectionJSON, &projectionInput); err != nil {
			return nil, fmt.Errorf("canonical arguments for call %q: %w", call.ID, err)
		}
		_ = mapstructure.Decode(projectionInput, &projection)
		if !sameTypedArguments(projection, call.Arguments) {
			return nil, fmt.Errorf("canonical arguments conflict with typed digest for call %q", call.ID)
		}
		// Preserve exact JSON tokens after the decoder has decided which
		// keys were extras. In particular, a consumed PATH alias must never
		// reappear in Extra simply because it was in the raw event object.
		for key := range projection.Extra {
			projection.Extra[key] = args[key]
		}
		if len(call.ArgumentProjection) > 0 {
			recorded, err := decodeRecordedArgumentProjection(call.ArgumentProjection)
			if err != nil {
				return nil, fmt.Errorf("invalid saved argument projection for call %q: %w", call.ID, err)
			}
			if !sameJSONArguments(recorded, projection.Extra) {
				return nil, fmt.Errorf("saved argument projection conflicts with canonical event for call %q", call.ID)
			}
			if call.Arguments.Extra != nil && !sameJSONArguments(call.Arguments.Extra, recorded) {
				return nil, fmt.Errorf("saved argument projection conflicts with live digest for call %q", call.ID)
			}
			resolved[i].Arguments.Extra = recorded
		} else {
			// A legacy event with a numeric extra cannot reveal whether the
			// live decoder retained a number or converted json.Number to a
			// string. Do not invent a saved verdict for that ambiguity.
			if hasNumericArgument(projection.Extra) && call.Arguments.Extra == nil {
				return nil, fmt.Errorf("insufficient original argument representation for call %q", call.ID)
			}
			if call.Arguments.Extra != nil && !sameJSONArguments(call.Arguments.Extra, projection.Extra) {
				return nil, fmt.Errorf("canonical extra arguments conflict with live digest for call %q", call.ID)
			}
			resolved[i].Arguments.Extra = projection.Extra
		}
	}
	return resolved, nil
}

func isExplicitNonObject(value any) bool {
	data, err := json.Marshal(value)
	if err != nil {
		return false
	}
	return len(data) > 0 && data[0] != '{' && string(data) != "null"
}

func rejectCompetingKnownAliases(args map[string]any) error {
	for _, known := range []string{"path", "file_text", "command", "description", "skill"} {
		count := 0
		for key := range args {
			if strings.EqualFold(key, known) {
				count++
			}
		}
		if count > 1 {
			return fmt.Errorf("competing aliases for consumed key %q", known)
		}
	}
	return nil
}

func sameTypedArguments(a, b models.ToolCallArgs) bool {
	return a.Path == b.Path && a.FileText == b.FileText &&
		a.Command == b.Command && a.Description == b.Description && a.Skill == b.Skill
}

func sameJSONArguments(a, b map[string]any) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

func decodeRecordedArgumentProjection(raw json.RawMessage) (map[string]any, error) {
	var projection map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&projection); err != nil {
		return nil, err
	}
	if projection == nil {
		return nil, fmt.Errorf("argument projection must be an object")
	}
	return projection, nil
}

func hasNumericArgument(value any) bool {
	switch typed := value.(type) {
	case json.Number, float64, float32, int, int64, uint64:
		return true
	case map[string]any:
		for _, nested := range typed {
			if hasNumericArgument(nested) {
				return true
			}
		}
	case []any:
		for _, nested := range typed {
			if hasNumericArgument(nested) {
				return true
			}
		}
	}
	return false
}

// Keep numeric JSON tokens intact for tool_constraint without changing the
// separate tool_calls grader's historical argument normalization.
func decodeConstraintEventArgs(event models.ToolEvent) (map[string]any, error) {
	data, err := json.Marshal(event.Args)
	if err != nil {
		return nil, err
	}
	var args map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&args); err != nil {
		return nil, err
	}
	if args == nil {
		return nil, fmt.Errorf("tool event arguments are null")
	}
	return args, nil
}
