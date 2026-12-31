package graders

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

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
			if argumentEvidenceForSpec(spec) != noArgumentEvidence {
				return true
			}
		}
	}
	return false
}

type argumentEvidence uint8

const (
	noArgumentEvidence argumentEvidence = iota
	typedArgumentEvidence
	extraArgumentEvidence
)

func argumentEvidenceForSpec(spec compiledToolSpec) argumentEvidence {
	if hasUnknownArgKey(spec) {
		return extraArgumentEvidence
	}
	if len(spec.raw.Args) > 0 || spec.commandPattern != nil || spec.pathPattern != nil || spec.skillPattern != nil {
		return typedArgumentEvidence
	}
	return noArgumentEvidence
}

func (tc *toolConstraintGrader) argumentEvidenceForCall(call models.ToolCall) argumentEvidence {
	var evidence argumentEvidence
	for _, group := range [][]compiledToolSpec{tc.compiledExpect, tc.compiledReject} {
		for _, spec := range group {
			if spec.tool == nil || spec.tool.MatchString(call.Name) {
				evidence = max(evidence, argumentEvidenceForSpec(spec))
			}
		}
	}
	if tc.compiledAllowOnly != nil {
		for _, spec := range *tc.compiledAllowOnly {
			if models.MatchesToolCallName(spec.raw.Tool, call.Name) {
				evidence = max(evidence, argumentEvidenceForSpec(spec))
			}
		}
	}
	return evidence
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
func resolveConstraintToolCalls(calls []models.ToolCall, events []models.ToolEvent, classify ...func(models.ToolCall) argumentEvidence) ([]models.ToolCall, error) {
	return (&constraintArgumentMatcher{}).resolveCalls(calls, events, classify...)
}

func (m *constraintArgumentMatcher) resolveCalls(calls []models.ToolCall, events []models.ToolEvent, classify ...func(models.ToolCall) argumentEvidence) ([]models.ToolCall, error) {
	index := newConstraintEventIndex(calls, events)
	resolved := make([]models.ToolCall, len(calls))
	copy(resolved, calls)
	for i, call := range calls {
		evidence := extraArgumentEvidence
		if len(classify) != 0 {
			evidence = classify[0](call)
		}
		if evidence == noArgumentEvidence {
			continue
		}
		event, err := index.bind(call, i)
		if err != nil {
			return nil, err
		}
		inspectExtras := evidence == extraArgumentEvidence
		if event == nil || event.Args == nil {
			if len(classify) > 0 && inspectExtras && call.Arguments.Extra == nil && !hasRecordedEmptyArguments(call, event) {
				return nil, fmt.Errorf("insufficient argument evidence for call %q", call.ID)
			}
			continue
		}
		extra, err := constraintEventExtras(call, *event, inspectExtras)
		if err != nil {
			return nil, err
		}
		if extra != nil {
			resolved[i].Arguments.Extra = extra
			if m.exact != nil {
				m.exact[i] = len(call.ArgumentProjection) > 0
			}
		}
	}
	return resolved, nil
}

func hasRecordedEmptyArguments(call models.ToolCall, event *models.ToolEvent) bool {
	if event == nil || !sameTypedArguments(models.ToolCallArgs{}, call.Arguments) {
		return false
	}
	var projection map[string]json.RawMessage
	return json.Unmarshal(call.ArgumentProjection, &projection) == nil && projection != nil && len(projection) == 0
}

type constraintEventIndex struct {
	events     []models.ToolEvent
	byID       map[string][]int
	bySequence map[int][]int
	callIDs    map[string]int
	selected   map[string]bool
}

func newConstraintEventIndex(calls []models.ToolCall, events []models.ToolEvent) *constraintEventIndex {
	idx := &constraintEventIndex{events: events, byID: make(map[string][]int), bySequence: make(map[int][]int), callIDs: make(map[string]int), selected: make(map[string]bool)}
	for _, call := range calls {
		if call.ID != "" {
			idx.callIDs[call.ID]++
		}
	}
	for i, event := range events {
		if event.ToolCallID != "" {
			idx.byID[event.ToolCallID] = append(idx.byID[event.ToolCallID], i)
		}
		if event.Sequence > 0 {
			idx.bySequence[event.Sequence] = append(idx.bySequence[event.Sequence], i)
		}
	}
	return idx
}

func (idx *constraintEventIndex) candidates(call models.ToolCall, position int) ([]int, error) {
	var candidates []int
	if call.ID != "" {
		candidates = idx.byID[call.ID]
		if len(candidates) == 0 {
			for _, candidate := range idx.bySequence[position+1] {
				if idx.events[candidate].ToolCallID == "" {
					candidates = append(candidates, candidate)
				}
			}
		}
		if len(candidates) > 0 && idx.callIDs[call.ID] != 1 {
			return nil, fmt.Errorf("duplicate digest tool call ID %q", call.ID)
		}
		return candidates, nil
	}
	for _, candidate := range idx.bySequence[position+1] {
		eventID := idx.events[candidate].ToolCallID
		if eventID == "" || idx.callIDs[eventID] == 0 {
			candidates = append(candidates, candidate)
		}
	}
	return candidates, nil
}

func (idx *constraintEventIndex) bind(call models.ToolCall, position int) (*models.ToolEvent, error) {
	candidates, err := idx.candidates(call, position)
	if err != nil || len(candidates) == 0 {
		return nil, err
	}
	if len(candidates) != 1 {
		return nil, fmt.Errorf("ambiguous canonical tool event for call %q", call.ID)
	}
	event := &idx.events[candidates[0]]
	if event.ToolCallID != "" {
		if len(idx.byID[event.ToolCallID]) != 1 || idx.selected[event.ToolCallID] {
			return nil, fmt.Errorf("duplicate canonical tool event ID %q", event.ToolCallID)
		}
		idx.selected[event.ToolCallID] = true
	}
	if !models.MatchesToolCallName(call.Name, event.ToolName) && !models.MatchesToolCallName(event.ToolName, call.Name) {
		return nil, fmt.Errorf("conflicting tool names for call %q: %q and %q", call.ID, call.Name, event.ToolName)
	}
	return event, nil
}

func constraintEventExtras(call models.ToolCall, event models.ToolEvent, inspectExtras bool) (map[string]any, error) {
	args, err := decodeConstraintEventArgs(event)
	if err != nil {
		if isExplicitNonObject(event.Args) && sameTypedArguments(models.ToolCallArgs{}, call.Arguments) && len(call.Arguments.Extra) == 0 {
			return nil, nil // Free-form and array arguments have no named keys.
		}
		return nil, fmt.Errorf("insufficient object argument evidence for call %q: %w", call.ID, err)
	}
	if err := rejectCompetingKnownAliases(args); err != nil {
		return nil, fmt.Errorf("canonical arguments for call %q: %w", call.ID, err)
	}
	projection, err := models.ProjectCanonicalToolArguments(args)
	if err != nil {
		return nil, fmt.Errorf("canonical arguments for call %q: %w", call.ID, err)
	}
	if projection.Path == "" && call.Arguments.Path != "" {
		// Harbor's Claude-style importer projects file_path to Path. Accept
		// that established producer rule only when the raw value proves it.
		if path, ok := args["file_path"].(string); ok && path == call.Arguments.Path {
			projection.Path = path
		}
	}
	if !sameTypedArguments(projection, call.Arguments) {
		return nil, fmt.Errorf("canonical arguments conflict with typed digest for call %q", call.ID)
	}
	return verifiedConstraintExtras(call, projection.Extra, inspectExtras)
}

func verifiedConstraintExtras(call models.ToolCall, extra map[string]any, inspectExtras bool) (map[string]any, error) {
	if len(call.ArgumentProjection) > 0 {
		recorded, err := decodeRecordedArgumentProjection(call.ArgumentProjection)
		if err != nil {
			return nil, fmt.Errorf("invalid saved argument projection for call %q: %w", call.ID, err)
		}
		if !sameJSONArguments(recorded, extra) {
			return nil, fmt.Errorf("saved argument projection conflicts with canonical event for call %q", call.ID)
		}
		if call.Arguments.Extra != nil && !sameJSONArguments(call.Arguments.Extra, recorded) {
			return nil, fmt.Errorf("saved argument projection conflicts with live digest for call %q", call.ID)
		}
		return recorded, nil
	}
	if inspectExtras && call.Arguments.Extra == nil && hasNumericArgument(extra) {
		return nil, fmt.Errorf("insufficient original argument representation for call %q", call.ID)
	}
	if call.Arguments.Extra != nil && !sameJSONArguments(call.Arguments.Extra, extra) {
		return nil, fmt.Errorf("canonical extra arguments conflict with live digest for call %q", call.ID)
	}
	return extra, nil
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
