package graders

import (
	"fmt"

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

// resolveConstraintToolCalls overlays canonical arguments on a copy of the
// digest. Old results without a matching event retain their typed arguments.
// An ambiguous or contradictory identity is an error rather than a guess.
func resolveConstraintToolCalls(calls []models.ToolCall, events []models.ToolEvent) ([]models.ToolCall, error) {
	if len(events) == 0 {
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
			continue // historical event without raw argument evidence
		}
		args, err := normalizeToolEventArgs(event)
		if err != nil {
			// A non-object argument value cannot satisfy an object-key matcher.
			resolved[i].Arguments = models.ToolCallArgs{}
			continue
		}
		resolved[i].Arguments = models.ToolCallArgs{Extra: args}
		for key, target := range map[string]*string{
			"path":        &resolved[i].Arguments.Path,
			"file_text":   &resolved[i].Arguments.FileText,
			"command":     &resolved[i].Arguments.Command,
			"description": &resolved[i].Arguments.Description,
			"skill":       &resolved[i].Arguments.Skill,
		} {
			if value, ok := args[key].(string); ok {
				*target = value
			}
		}
	}
	return resolved, nil
}
