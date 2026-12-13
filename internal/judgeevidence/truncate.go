package judgeevidence

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/jsonutil"
	"github.com/microsoft/waza/internal/models"
)

// TruncatedReason marks a tool-event section whose largest results were
// shortened to fit the bundle limit.
const TruncatedReason = "truncated"

// maxTruncationSourceBytes bounds the text in the original tool events that
// is screened for secrets before any of them is shortened. It is checked
// without encoding; JSON escaping at most sextuples each byte, so the screen's
// encoding stays near 100 MiB. maxTruncationSourceNodes bounds their values.
const (
	maxTruncationSourceBytes = 16 << 20
	maxTruncationSourceNodes = 1 << 20
)

// accounting is the redaction and fixture-literal totals that Capture adds to
// the bundle after truncation.
type accounting struct {
	matches, preserved int
	rules              []string
}

// finished returns a copy of bundle with the given final accounting and a
// placeholder digest, so its encoded size equals the sealed bundle's.
func (a accounting) finished(bundle *models.JudgeEvidence) models.JudgeEvidence {
	probe := *bundle
	probe.SHA256 = strings.Repeat("0", 64)
	probe.Redaction.MatchCount += a.matches
	rules := append(slices.Clone(bundle.Redaction.AppliedRules), a.rules...)
	slices.Sort(rules)
	probe.Redaction.AppliedRules = slices.Compact(rules)
	if bundle.FixtureLiterals != nil {
		literals := *bundle.FixtureLiterals
		literals.PreservedMatches += a.preserved
		probe.FixtureLiterals = &literals
	}
	return probe
}

// truncate shortens the held tool events if the finished bundle does not fit.
// current is the capture policy's accounting so far. It returns the
// fixture-literal matches counted by the discarded first projection, which
// Capture excludes from its accounting.
func (h heldTools) truncate(bundle *models.JudgeEvidence, budget projectionBudget, copyValue func(any, any) error,
	selection models.PromptEvidenceContext, current accounting) int {
	if h.tools == nil || !needsToolTruncation(bundle, h.tools, budget, current) {
		return 0
	}
	discarded := h.preservedAfter - h.preservedBefore
	current.preserved -= discarded
	truncateToolEvents(bundle, h.tools, budget, copyValue, selection, current)
	return discarded
}

// needsToolTruncation reports whether the tool events were held back as too
// large, or the finished bundle or its projection budget cannot also hold
// them. It measures the original projection, as untruncated capture does, not
// its JSON-decoded copy, and the bundle's exact final accounting.
func needsToolTruncation(bundle *models.JudgeEvidence, tools []models.ToolEvent, budget projectionBudget, final accounting) bool {
	if bundle.ToolEvents.Items == nil || budget.inspect(reflect.ValueOf(tools), 0) != nil {
		return true
	}
	data, err := json.Marshal(final.finished(bundle))
	return err != nil || len(data) > models.JudgeEvidenceMaxBytes
}

// truncateToolEvents shortens the largest tool results until the bundle fits.
// A shortened result keeps only the start of the content the actor saw,
// followed by a marker, and the section is marked incomplete. Shortening
// never admits a result that untruncated capture would withhold for redaction,
// and fails closed if even marker-only results do not fit.
func truncateToolEvents(bundle *models.JudgeEvidence, tools []models.ToolEvent, budget projectionBudget,
	copyValue func(any, any) error, selection models.PromptEvidenceContext, current accounting) {
	preserved, err := screenToolEvents(tools, selection)
	var copied []models.ToolEvent
	if err == nil {
		// The shortened copy cannot preserve more literals than the originals.
		current.preserved += preserved
		var room int
		room, err = toolEventsRoom(bundle, current)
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

// screenToolEvents applies the capture redaction policy to the complete
// original tool events and fails if it would change anything, exactly as
// untruncated capture does. A secret that the shortened prefix would cut
// through, such as a PEM key without its footer, would otherwise escape
// detection. It uses a separate policy, so the bundle's accounting is
// unchanged, and returns that policy's fixture-literal count.
func screenToolEvents(tools []models.ToolEvent, selection models.PromptEvidenceContext) (int, error) {
	policy, err := capturePolicy(selection)
	if err != nil {
		return 0, errors.New("invalid_fixture_literals")
	}
	bound := projectionBudget{bytes: maxTruncationSourceBytes, nodes: maxTruncationSourceNodes}
	if bound.inspect(reflect.ValueOf(tools), 0) != nil {
		return 0, errors.New("limit_exceeded")
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		return 0, errors.New("invalid_evidence")
	}
	parsed, err := jsonutil.Parse(raw)
	if err != nil {
		return 0, errors.New("invalid_evidence")
	}
	clean, err := json.Marshal(policy.RedactAny(parsed))
	if err != nil {
		return 0, errors.New("invalid_evidence")
	}
	normalized, err := json.Marshal(parsed)
	if err != nil {
		return 0, errors.New("invalid_evidence")
	}
	if !bytes.Equal(normalized, clean) {
		return 0, errors.New("redacted_required")
	}
	return policy.PreservedCount(), nil
}

// toolEventsRoom returns how many encoded bytes the tool events may use once
// the final accounting is written.
func toolEventsRoom(bundle *models.JudgeEvidence, final accounting) (int, error) {
	probe := final.finished(bundle)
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

// shortenResult keeps the start of the model-facing content, cut at the last
// token boundary within keep bytes, and states what was dropped. Cutting inside
// a token could leave a prefix that matches a redaction rule the whole token
// does not, such as part of a declared SHA or of a longer hex string. It reuses
// the result type, so a shortened result never costs more projection nodes
// than its original.
func shortenResult(result any, keep int) *copilot.ToolExecutionCompleteResult {
	content := resultContent(result)
	end := min(keep, len(content))
	if end < len(content) {
		for end > 0 && !tokenBoundary(content[end-1]) {
			end--
		}
	}
	return &copilot.ToolExecutionCompleteResult{Content: content[:end] + fmt.Sprintf(
		"\n[waza: tool result truncated to fit the judge evidence limit; kept %d of %d content bytes; other result fields omitted]",
		end, len(content))}
}

// tokenBoundary reports the ASCII separators that end a token for redaction
// and fixture-literal matching.
func tokenBoundary(b byte) bool {
	return strings.IndexByte(" \t\r\n\f\v,;:'\"()[]{}<>", b) >= 0
}

func resultContent(result any) string {
	if projected, ok := result.(*copilot.ToolExecutionCompleteResult); ok && projected != nil {
		return projected.Content
	}
	return ""
}
