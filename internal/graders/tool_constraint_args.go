package graders

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/microsoft/waza/internal/models"
)

type toolEventProjectionError struct {
	err error
}

func (e *toolEventProjectionError) Error() string { return e.err.Error() }
func (e *toolEventProjectionError) Unwrap() error { return e.err }

// IsToolEventProjectionError reports an admitted run whose canonical tool
// event evidence could not be projected for argument-aware grading.
func IsToolEventProjectionError(err error) bool {
	_, ok := errors.AsType[*toolEventProjectionError](err)
	return ok
}

func usesArgumentEvidence(spec compiledToolSpec) bool {
	return len(spec.raw.Args) > 0 ||
		spec.commandPattern != nil ||
		spec.skillPattern != nil ||
		spec.pathPattern != nil
}

func (tc *toolConstraintGrader) argumentRelevantCalls(calls []models.ToolCall) []bool {
	relevant := make([]bool, len(calls))
	for i, call := range calls {
		for _, group := range [][]compiledToolSpec{tc.compiledExpect, tc.compiledReject} {
			for _, spec := range group {
				if usesArgumentEvidence(spec) && spec.tool.MatchString(call.Name) {
					relevant[i] = true
					break
				}
			}
		}
		if relevant[i] || tc.compiledAllowOnly == nil {
			continue
		}

		nameOnlyAllowed := false
		argumentAllowed := false
		for _, spec := range *tc.compiledAllowOnly {
			if !models.MatchesToolCallName(spec.raw.Tool, call.Name) {
				continue
			}
			if usesArgumentEvidence(spec) {
				argumentAllowed = true
			} else {
				nameOnlyAllowed = true
			}
		}
		relevant[i] = argumentAllowed && !nameOnlyAllowed
	}
	return relevant
}

func resolveConstraintToolCalls(
	calls []models.ToolCall,
	events []models.ToolEvent,
	relevant []bool,
) ([]models.ToolCall, error) {
	if len(events) == 0 {
		return calls, nil
	}

	eventsByID := make(map[string][]int)
	eventsBySequence := make(map[int][]int)
	callsByID := make(map[string][]int)
	for i, call := range calls {
		if call.ID != "" {
			callsByID[call.ID] = append(callsByID[call.ID], i)
		}
	}
	for i, event := range events {
		if event.ToolCallID != "" {
			eventsByID[event.ToolCallID] = append(eventsByID[event.ToolCallID], i)
		}
		if event.Sequence > 0 {
			eventsBySequence[event.Sequence] = append(eventsBySequence[event.Sequence], i)
		}
	}

	resolved := append([]models.ToolCall(nil), calls...)
	selected := make(map[int]bool)
	for i, call := range calls {
		if i >= len(relevant) || !relevant[i] {
			continue
		}
		eventIndex, found, err := correlateConstraintEvent(
			call, i, events, callsByID, eventsByID, eventsBySequence,
		)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if selected[eventIndex] {
			return nil, fmt.Errorf("canonical tool event selected more than once")
		}
		selected[eventIndex] = true

		resolvedCall, err := resolveConstraintCallArguments(call, events[eventIndex])
		if err != nil {
			return nil, err
		}
		resolved[i] = resolvedCall
	}
	return resolved, nil
}

func resolveConstraintCallArguments(call models.ToolCall, event models.ToolEvent) (models.ToolCall, error) {
	if !toolCallIdentityMatches(call.Name, event.ToolName) {
		return models.ToolCall{}, fmt.Errorf(
			"conflicting tool names for call %q: %q and %q", call.ID, call.Name, event.ToolName,
		)
	}
	if !event.HasArgs() {
		return call, nil
	}
	args, err := normalizeToolEventArgs(event)
	if err != nil {
		return models.ToolCall{}, fmt.Errorf("canonical tool arguments for call %q: %w", call.ID, err)
	}
	call.Arguments = canonicalToolCallArgs(args)
	return call, nil
}

func correlateConstraintEvent(
	call models.ToolCall,
	index int,
	events []models.ToolEvent,
	callsByID map[string][]int,
	eventsByID map[string][]int,
	eventsBySequence map[int][]int,
) (int, bool, error) {
	if call.ID != "" {
		identities := callsByID[call.ID]
		if len(identities) > 1 {
			return 0, false, fmt.Errorf("duplicate digest tool call ID %q", call.ID)
		}
		candidates := eventsByID[call.ID]
		if len(candidates) > 1 {
			return 0, false, fmt.Errorf("duplicate canonical tool event ID %q", call.ID)
		}
		if len(candidates) == 1 {
			return candidates[0], true, nil
		}
	}

	sequenceCandidates := eventsBySequence[index+1]
	if len(sequenceCandidates) > 0 {
		return correlateFallbackCandidates(call, events, sequenceCandidates, callsByID, eventsByID)
	}
	if index >= len(events) || events[index].Sequence != 0 {
		return 0, false, nil
	}
	return correlateFallbackCandidates(call, events, []int{index}, callsByID, eventsByID)
}

func correlateFallbackCandidates(
	call models.ToolCall,
	events []models.ToolEvent,
	candidates []int,
	callsByID map[string][]int,
	eventsByID map[string][]int,
) (int, bool, error) {
	if len(candidates) != 1 {
		return 0, false, fmt.Errorf("ambiguous canonical tool event for call %q", call.ID)
	}
	index := candidates[0]
	event := events[index]
	if event.ToolCallID != "" {
		owners := callsByID[event.ToolCallID]
		if len(owners) > 1 {
			return 0, false, fmt.Errorf("duplicate digest tool call ID %q", event.ToolCallID)
		}
		eventsForID := eventsByID[event.ToolCallID]
		if len(eventsForID) > 1 {
			return 0, false, fmt.Errorf("duplicate canonical tool event ID %q", event.ToolCallID)
		}
		if len(owners) == 1 && event.ToolCallID != call.ID {
			return 0, false, nil
		}
	}
	if call.ID != "" && event.ToolCallID != "" {
		return 0, false, fmt.Errorf("conflicting canonical tool call ID for digest call %q", call.ID)
	}
	if call.ID == "" && event.ToolCallID != "" {
		if len(callsByID[event.ToolCallID]) != 0 {
			return 0, false, fmt.Errorf("canonical tool event ID %q belongs to another digest call", event.ToolCallID)
		}
		if len(eventsByID[event.ToolCallID]) != 1 {
			return 0, false, fmt.Errorf("duplicate canonical tool event ID %q", event.ToolCallID)
		}
	}
	if !toolCallIdentityMatches(call.Name, event.ToolName) {
		return 0, false, fmt.Errorf("conflicting tool names for call %q: %q and %q", call.ID, call.Name, event.ToolName)
	}
	return index, true, nil
}

func toolCallIdentityMatches(first, second string) bool {
	return models.MatchesToolCallName(first, second) ||
		models.MatchesToolCallName(second, first)
}

func canonicalToolCallArgs(args map[string]any) models.ToolCallArgs {
	arguments := models.ToolCallArgs{Extra: make(map[string]any, len(args))}
	for key, value := range args {
		switch key {
		case "path":
			arguments.Path, _ = value.(string)
		case "file_text":
			arguments.FileText, _ = value.(string)
		case "command":
			arguments.Command, _ = value.(string)
		case "description":
			arguments.Description, _ = value.(string)
		case "skill":
			arguments.Skill, _ = value.(string)
		}
		arguments.Extra[key] = value
	}
	arguments.MarkCanonicalEvidence()
	return arguments
}

func matchesCanonicalStringPattern(pattern *regexp.Regexp, args models.ToolCallArgs, key, legacy string) bool {
	if pattern == nil {
		return true
	}
	if value, present := args.Extra[key]; present {
		text, ok := value.(string)
		return ok && pattern.MatchString(text)
	}
	if args.HasCanonicalEvidence() {
		return false
	}
	return pattern.MatchString(legacy)
}
