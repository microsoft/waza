package judgeevidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
)

// TruncatedReason marks a tool-event section whose largest results were
// shortened to fit the bundle limit.
const TruncatedReason = "truncated"

// needsToolTruncation reports whether the tool events were held back as too
// large, or the finished bundle does not fit with them.
func needsToolTruncation(bundle *models.JudgeEvidence) bool {
	if bundle.ToolEvents.Items == nil {
		return true
	}
	probe := *bundle
	probe.SHA256 = strings.Repeat("0", 64)
	data, err := json.Marshal(probe)
	return err != nil || len(data) > models.JudgeEvidenceMaxBytes
}

// truncateToolEvents shortens the largest tool results until the bundle fits
// its limit. A shortened result keeps only the start of the content the actor
// saw, followed by a marker, and the section is marked incomplete. Shortening
// fails closed: if even marker-only results do not fit, the section stays
// unavailable.
func truncateToolEvents(bundle *models.JudgeEvidence, tools []models.ToolEvent, budget projectionBudget, copyValue func(any, any) error) {
	room, err := toolEventsRoom(bundle)
	var copied []models.ToolEvent
	if err == nil {
		keep, fits := largestFittingResult(tools, room, budget)
		if !fits {
			err = errors.New("limit_exceeded")
		} else {
			err = copyValue(shortenToolResults(tools, keep), &copied)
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

// toolEventsRoom returns how many encoded bytes the tool events may use.
func toolEventsRoom(bundle *models.JudgeEvidence) (int, error) {
	probe := *bundle
	probe.SHA256 = strings.Repeat("0", 64)
	empty := []models.ToolEvent{}
	probe.ToolEvents = models.JudgeEvidenceSection[[]models.ToolEvent]{
		Availability: "captured", Completeness: "incomplete", Items: &empty, Reason: TruncatedReason}
	data, err := json.Marshal(probe)
	if err != nil {
		return 0, errors.New("invalid_evidence")
	}
	return models.JudgeEvidenceMaxBytes - len(data) + len("[]"), nil
}

// largestFittingResult finds the largest per-result size whose shortened
// events encode within room and pass the projection budget.
func largestFittingResult(tools []models.ToolEvent, room int, budget projectionBudget) (int, bool) {
	fits := func(keep int) bool {
		shortened := shortenToolResults(tools, keep)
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
	low, high := 0, 0
	for _, tool := range tools {
		high = max(high, resultSize(tool.Result))
	}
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

// shortenToolResults replaces every result whose encoding exceeds keep bytes
// with the first keep bytes of its model-facing content and a marker.
func shortenToolResults(tools []models.ToolEvent, keep int) []models.ToolEvent {
	shortened := make([]models.ToolEvent, len(tools))
	copy(shortened, tools)
	for i, tool := range shortened {
		size := resultSize(tool.Result)
		if tool.Result == nil || size <= keep {
			continue
		}
		content := resultContent(tool.Result)
		end := min(keep, len(content))
		for end > 0 && end < len(content) && !utf8.RuneStart(content[end]) {
			end--
		}
		shortened[i].Result = map[string]any{"content": content[:end] + fmt.Sprintf(
			"\n[waza: tool result truncated to fit the judge evidence limit; kept %d of %d content bytes; other result fields omitted]",
			end, len(content))}
	}
	return shortened
}

func resultSize(result any) int {
	if result == nil {
		return 0
	}
	data, err := json.Marshal(result)
	if err != nil {
		return 0
	}
	return len(data)
}

func resultContent(result any) string {
	if projected, ok := result.(*copilot.ToolExecutionCompleteResult); ok && projected != nil {
		return projected.Content
	}
	return ""
}
