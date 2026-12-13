package judgeevidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/jsonutil"
	"github.com/microsoft/waza/internal/models"
)

// TruncatedReason marks a tool-event section whose largest results were
// shortened to fit the bundle limit.
const TruncatedReason = "truncated"

// maxTruncationSourceBytes bounds the original tool results that are screened
// for secrets before any of them is shortened.
const maxTruncationSourceBytes = 64 << 20

// truncate shortens the held tool events if the finished bundle does not fit.
// It returns the fixture-literal matches counted by the discarded first
// projection, which Capture excludes from its accounting.
func (h heldTools) truncate(bundle *models.JudgeEvidence, budget projectionBudget, copyValue func(any, any) error,
	selection models.PromptEvidenceContext) int {
	if h.tools == nil || !needsToolTruncation(bundle, h.tools, budget, selection) {
		return 0
	}
	truncateToolEvents(bundle, h.tools, budget, copyValue, selection)
	return h.preservedAfter - h.preservedBefore
}

// needsToolTruncation reports whether the tool events were held back as too
// large, or the finished bundle or its projection budget cannot also hold
// them. It measures the original projection, as untruncated capture does,
// not its JSON-decoded copy.
func needsToolTruncation(bundle *models.JudgeEvidence, tools []models.ToolEvent, budget projectionBudget,
	selection models.PromptEvidenceContext) bool {
	if bundle.ToolEvents.Items == nil || budget.inspect(reflect.ValueOf(tools), 0) != nil {
		return true
	}
	data, err := json.Marshal(withFinalAccountingBound(bundle, selection))
	return err != nil || len(data) > models.JudgeEvidenceMaxBytes
}

// withFinalAccountingBound returns a copy of bundle whose digest, redaction and
// fixture-literal fields are at least as large as Capture can make them after
// truncation, so sizing cannot be invalidated by the final accounting.
func withFinalAccountingBound(bundle *models.JudgeEvidence, selection models.PromptEvidenceContext) models.JudgeEvidence {
	const largestCount = 1<<31 - 1
	probe := *bundle
	probe.SHA256 = strings.Repeat("0", 64)
	probe.Redaction.MatchCount = largestCount
	rules := append(slices.Clone(bundle.Redaction.AppliedRules), "sensitive_key")
	if policy, err := capturePolicy(selection); err == nil {
		for _, rule := range policy.Rules {
			rules = append(rules, rule.Name)
		}
	}
	slices.Sort(rules)
	probe.Redaction.AppliedRules = slices.Compact(rules)
	if bundle.FixtureLiterals != nil {
		literals := *bundle.FixtureLiterals
		literals.PreservedMatches = largestCount
		probe.FixtureLiterals = &literals
	}
	return probe
}

// truncateToolEvents shortens the largest tool results until the bundle fits.
// A shortened result keeps only the start of the content the actor saw,
// followed by a marker, and the section is marked incomplete. Shortening
// never admits a result that untruncated capture would withhold for redaction,
// and fails closed if even marker-only results do not fit.
func truncateToolEvents(bundle *models.JudgeEvidence, tools []models.ToolEvent, budget projectionBudget,
	copyValue func(any, any) error, selection models.PromptEvidenceContext) {
	err := screenToolResults(tools, selection)
	var copied []models.ToolEvent
	if err == nil {
		var room int
		room, err = toolEventsRoom(bundle, selection)
		if err == nil {
			plan := newTruncationPlan(tools)
			keep, fits := plan.largestFitting(room, budget)
			if !fits {
				err = errors.New("limit_exceeded")
			} else {
				err = copyValue(plan.shortened(keep), &copied)
			}
		}
	}
	if err != nil {
		bundle.ToolEvents = unavailable[[]models.ToolEvent](err.Error())
		bundle.Diagnostics = append(bundle.Diagnostics, diagnostic(err.Error()))
		return
	}
	bundle.ToolEvents = models.JudgeEvidenceSection[[]models.ToolEvent]{
		Availability: "captured", Completeness: "incomplete", Items: &copied, Reason: TruncatedReason}
}

// screenToolResults applies the capture redaction policy to every complete
// original result. A secret that the shortened prefix would cut through, such
// as a PEM key without its footer, would otherwise escape detection. It uses a
// separate policy, so it does not change the bundle's redaction accounting.
func screenToolResults(tools []models.ToolEvent, selection models.PromptEvidenceContext) error {
	policy, err := capturePolicy(selection)
	if err != nil {
		return errors.New("invalid_fixture_literals")
	}
	total := 0
	for _, tool := range tools {
		if tool.Result == nil {
			continue
		}
		data, err := json.Marshal(tool.Result)
		if err != nil {
			return errors.New("invalid_evidence")
		}
		if total += len(data); total > maxTruncationSourceBytes {
			return errors.New("limit_exceeded")
		}
		parsed, err := jsonutil.Parse(data)
		if err != nil {
			return errors.New("invalid_evidence")
		}
		policy.RedactAny(parsed)
	}
	if policy.MatchCount() != 0 {
		return errors.New("redacted_required")
	}
	return nil
}

// toolEventsRoom returns how many encoded bytes the tool events may use once
// the final accounting fields are written.
func toolEventsRoom(bundle *models.JudgeEvidence, selection models.PromptEvidenceContext) (int, error) {
	probe := withFinalAccountingBound(bundle, selection)
	empty := []models.ToolEvent{}
	probe.ToolEvents = models.JudgeEvidenceSection[[]models.ToolEvent]{
		Availability: "captured", Completeness: "incomplete", Items: &empty, Reason: TruncatedReason}
	data, err := json.Marshal(probe)
	if err != nil {
		return 0, errors.New("invalid_evidence")
	}
	return models.JudgeEvidenceMaxBytes - len(data) + len("[]"), nil
}

// projectionCost is a result's encoded size and its projection-budget usage.
type projectionCost struct{ encoded, bytes, nodes int }

func costOf(value any) projectionCost {
	data, err := json.Marshal(value)
	if err != nil {
		return projectionCost{encoded: int(^uint(0) >> 1)}
	}
	budget := projectionBudget{bytes: int(^uint(0) >> 2), nodes: int(^uint(0) >> 2)}
	start := budget
	if budget.inspect(reflect.ValueOf(value), 0) != nil {
		return projectionCost{encoded: len(data), bytes: start.bytes, nodes: start.nodes}
	}
	return projectionCost{encoded: len(data), bytes: start.bytes - budget.bytes, nodes: start.nodes - budget.nodes}
}

// smaller reports whether c is strictly smaller in encoded size and no larger
// in projection budget than other.
func (c projectionCost) smaller(other projectionCost) bool {
	return c.encoded < other.encoded && c.bytes <= other.bytes && c.nodes <= other.nodes
}

type truncationPlan struct {
	tools    []models.ToolEvent
	original []projectionCost
	largest  int
}

func newTruncationPlan(tools []models.ToolEvent) truncationPlan {
	plan := truncationPlan{tools: tools, original: make([]projectionCost, len(tools))}
	for i, tool := range tools {
		if tool.Result != nil {
			plan.original[i] = costOf(tool.Result)
			plan.largest = max(plan.largest, plan.original[i].encoded)
		}
	}
	return plan
}

// shortened keeps each result whose encoding is at most keep bytes, and
// otherwise uses its shortened form only while that is smaller in every
// measure. A shortened form grows with keep, so each result switches from
// shortened to original at most once and every size measure of the whole
// projection is nondecreasing in keep. That keeps the search below exact.
func (p truncationPlan) shortened(keep int) []models.ToolEvent {
	shortened := make([]models.ToolEvent, len(p.tools))
	copy(shortened, p.tools)
	for i, tool := range shortened {
		if tool.Result == nil || p.original[i].encoded <= keep {
			continue
		}
		candidate := shortenResult(tool.Result, keep)
		if costOf(candidate).smaller(p.original[i]) {
			shortened[i].Result = candidate
		}
	}
	return shortened
}

// largestFitting finds the largest per-result size whose projection encodes
// within room and passes the projection budget.
func (p truncationPlan) largestFitting(room int, budget projectionBudget) (int, bool) {
	fits := func(keep int) bool {
		shortened := p.shortened(keep)
		data, err := json.Marshal(shortened)
		if err != nil || len(data) > room {
			return false
		}
		check := budget
		return check.inspect(reflect.ValueOf(shortened), 0) == nil
	}
	if !fits(0) {
		return 0, false
	}
	low, high := 0, p.largest
	for low < high {
		middle := low + (high-low+1)/2
		if fits(middle) {
			low = middle
		} else {
			high = middle - 1
		}
	}
	return low, true
}

// shortenResult keeps the first keep bytes of the model-facing content, cut at
// a rune boundary, and states what was dropped. It reuses the result type, so a
// shortened result never costs more projection nodes than its original.
func shortenResult(result any, keep int) *copilot.ToolExecutionCompleteResult {
	content := resultContent(result)
	end := min(keep, len(content))
	for end > 0 && end < len(content) && !utf8.RuneStart(content[end]) {
		end--
	}
	return &copilot.ToolExecutionCompleteResult{Content: content[:end] + fmt.Sprintf(
		"\n[waza: tool result truncated to fit the judge evidence limit; kept %d of %d content bytes; other result fields omitted]",
		end, len(content))}
}

func resultContent(result any) string {
	if projected, ok := result.(*copilot.ToolExecutionCompleteResult); ok && projected != nil {
		return projected.Content
	}
	return ""
}
