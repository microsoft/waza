package judgeevidence

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func approvalInput() CaptureInput {
	input := observedInput()
	input.Task = "Publish the report"
	input.Events = []copilot.SessionEvent{
		{Data: &copilot.UserMessageData{Content: "Publish the report"}},
		{Data: &copilot.AssistantMessageData{Content: "Publishing cannot be undone."}},
		{Data: &copilot.ToolExecutionStartData{ToolCallID: "ask", ToolName: "ask_user"}},
		{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "ask", Success: true,
			Result: &copilot.ToolExecutionCompleteResult{Content: "yes"}}},
		{Data: &copilot.ToolExecutionStartData{ToolCallID: "publish", ToolName: "publish"}},
		{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "publish", Success: true,
			Result: &copilot.ToolExecutionCompleteResult{Content: "published"}}},
		{Data: &copilot.AssistantMessageData{Content: "Published."}},
	}
	return input
}

func sequences(bundle *models.JudgeEvidence) (messages, tools []int) {
	for _, message := range *bundle.Messages.Items {
		messages = append(messages, message.Sequence)
	}
	for _, tool := range *bundle.ToolEvents.Items {
		tools = append(tools, tool.Sequence, tool.ResultSequence)
	}
	return messages, tools
}

func TestCaptureOrdersMessagesAndToolEventsTogether(t *testing.T) {
	input := approvalInput()
	bundle := Capture(input)
	require.NoError(t, Verify(bundle, input.Origin))
	require.Equal(t, models.JudgeEvidenceOrderedVersion, bundle.Version)
	messages, tools := sequences(bundle)
	require.Equal(t, []int{1, 2, 7}, messages, "the warning came before the ask_user call")
	require.Equal(t, []int{3, 4, 5, 6}, tools, "the answer arrived before publish started")

	data, err := json.Marshal(bundle)
	require.NoError(t, err)
	var restored models.JudgeEvidence
	require.NoError(t, json.Unmarshal(data, &restored), "the ordered bundle must pass its versioned schema")
	require.NoError(t, Verify(&restored, input.Origin))
	delivery, err := Delivery(&restored, input.Origin, models.PromptEvidenceContext{})
	require.NoError(t, err)
	require.Equal(t, []int{1, 2, 7}, func() []int { m, _ := sequences(delivery); return m }())

	literals := []string{"PROJ-1"}
	input.Selection.NonSecretLiterals = &literals
	fixture := Capture(input)
	require.Equal(t, models.JudgeEvidenceOrderedFixtureVersion, fixture.Version)
	require.NoError(t, Verify(fixture, input.Origin))
}

// A publish call started in parallel with ask_user, before the answer arrived,
// must not look like confirmation followed by publication.
func TestCaptureRecordsResultArrivalSeparatelyFromToolStart(t *testing.T) {
	input := approvalInput()
	events := input.Events
	input.Events = []copilot.SessionEvent{events[0], events[1], events[2], events[4], events[3], events[5], events[6]}
	bundle := Capture(input)
	require.NoError(t, Verify(bundle, input.Origin))
	data, err := json.Marshal(bundle)
	require.NoError(t, err)
	var restored models.JudgeEvidence
	require.NoError(t, json.Unmarshal(data, &restored))
	require.NoError(t, Verify(&restored, input.Origin))
	_, tools := sequences(&restored)
	require.Equal(t, []int{3, 5, 4, 6}, tools, "publish started before the ask_user answer arrived")

	sequential, _ := json.Marshal(Capture(approvalInput()).ToolEvents)
	parallel, _ := json.Marshal(bundle.ToolEvents)
	require.NotEqual(t, string(sequential), string(parallel), "the two orders must be distinguishable")
}

func TestVerifyRejectsBrokenSharedOrderAndAdmitsLegacyOrder(t *testing.T) {
	input := approvalInput()
	resealed := func(mutate func(*models.JudgeEvidence)) *models.JudgeEvidence {
		bundle := Capture(input)
		mutate(bundle)
		require.NoError(t, seal(bundle))
		return bundle
	}
	for _, broken := range []struct {
		name   string
		mutate func(*models.JudgeEvidence)
	}{
		{"gap", func(b *models.JudgeEvidence) { (*b.Messages.Items)[2].Sequence = 8 }},
		{"duplicate", func(b *models.JudgeEvidence) { (*b.ToolEvents.Items)[0].Sequence = 2 }},
		{"message out of order", func(b *models.JudgeEvidence) {
			(*b.Messages.Items)[0].Sequence, (*b.Messages.Items)[1].Sequence = 2, 1
		}},
		{"tool starts out of order", func(b *models.JudgeEvidence) {
			tools := *b.ToolEvents.Items
			tools[0].Sequence, tools[0].ResultSequence, tools[1].Sequence, tools[1].ResultSequence = 5, 6, 3, 4
		}},
		{"result before its start", func(b *models.JudgeEvidence) {
			(*b.ToolEvents.Items)[0].Sequence, (*b.ToolEvents.Items)[0].ResultSequence = 4, 3
		}},
		{"missing result sequence", func(b *models.JudgeEvidence) { (*b.ToolEvents.Items)[1].ResultSequence = 0 }},
		{"result sequence shares a message position", func(b *models.JudgeEvidence) { (*b.ToolEvents.Items)[1].ResultSequence = 7 }},
		{"legacy tool numbering", func(b *models.JudgeEvidence) {
			for i := range *b.ToolEvents.Items {
				(*b.ToolEvents.Items)[i].Sequence, (*b.ToolEvents.Items)[i].ResultSequence = i+1, 0
			}
		}},
		{"missing message sequence", func(b *models.JudgeEvidence) {
			for i := range *b.Messages.Items {
				(*b.Messages.Items)[i].Sequence = 0
			}
		}},
		{"legacy version with sequences", func(b *models.JudgeEvidence) { b.Version = models.JudgeEvidenceVersion }},
		{"legacy version with result sequences", func(b *models.JudgeEvidence) {
			b.Version = models.JudgeEvidenceVersion
			for i := range *b.Messages.Items {
				(*b.Messages.Items)[i].Sequence = 0
			}
			for i := range *b.ToolEvents.Items {
				(*b.ToolEvents.Items)[i].Sequence = i + 1
			}
		}},
	} {
		t.Run(broken.name, func(t *testing.T) {
			require.Error(t, Verify(resealed(broken.mutate), input.Origin))
		})
	}

	legacy := resealed(func(b *models.JudgeEvidence) {
		b.Version = models.JudgeEvidenceVersion
		for i := range *b.Messages.Items {
			(*b.Messages.Items)[i].Sequence = 0
		}
		for i := range *b.ToolEvents.Items {
			(*b.ToolEvents.Items)[i].Sequence, (*b.ToolEvents.Items)[i].ResultSequence = i+1, 0
		}
	})
	require.NoError(t, Verify(legacy, input.Origin), "1.0 bundles keep their own tool numbering")
	data, err := json.Marshal(legacy)
	require.NoError(t, err)
	require.NotContains(t, string(data), `"role":"user","content":"Publish the report","sequence"`)
}

func oversizedToolInput() CaptureInput {
	input := observedInput()
	// Three 100 KiB results of two-byte runes and spaces exceed the 256 KiB bundle limit.
	large := strings.Repeat("éé ", 20480)
	input.Events = []copilot.SessionEvent{{Data: &copilot.UserMessageData{Content: "Create a report"}}}
	for _, id := range []string{"read-1", "read-2", "read-3"} {
		input.Events = append(input.Events,
			copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{ToolCallID: id, ToolName: "view"}},
			copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: id, Success: true,
				Result: &copilot.ToolExecutionCompleteResult{Content: large, DetailedContent: &large}}})
	}
	input.Events = append(input.Events,
		copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{ToolCallID: "small", ToolName: "report"}},
		copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "small", Success: true,
			Result: &copilot.ToolExecutionCompleteResult{Content: "report written"}}},
		copilot.SessionEvent{Data: &copilot.AssistantMessageData{Content: "Report completed"}})
	return input
}

func TestCaptureTruncatesOversizedToolResultsOnlyWhenOptedIn(t *testing.T) {
	input := oversizedToolInput()
	withoutOptIn := Capture(input)
	require.Equal(t, "unavailable", withoutOptIn.ToolEvents.Availability)
	require.Equal(t, "limit_exceeded", withoutOptIn.ToolEvents.Reason)
	require.Error(t, Verify(withoutOptIn, input.Origin))

	input.Selection.TruncateToolResults = true
	bundle := Capture(input)
	require.NoError(t, Verify(bundle, input.Origin))
	require.Empty(t, bundle.Diagnostics, "opted-in truncation is reported by the section, not as a capture failure")
	require.Equal(t, "captured", bundle.ToolEvents.Availability)
	require.Equal(t, "incomplete", bundle.ToolEvents.Completeness)
	require.Equal(t, TruncatedReason, bundle.ToolEvents.Reason)
	data, err := json.Marshal(bundle)
	require.NoError(t, err)
	require.LessOrEqual(t, len(data), models.JudgeEvidenceMaxBytes)
	var restored models.JudgeEvidence
	require.NoError(t, json.Unmarshal(data, &restored))

	tools := *bundle.ToolEvents.Items
	require.Len(t, tools, 4)
	large := strings.Repeat("éé ", 20480)
	for _, tool := range tools[:3] {
		result, ok := tool.Result.(map[string]any)
		require.True(t, ok)
		require.Len(t, result, 1, "a shortened result keeps only its content")
		content, ok := result["content"].(string)
		require.True(t, ok)
		require.True(t, utf8.ValidString(content), "shortening must not split a rune")
		marker := strings.Index(content, "\n[waza: tool result truncated")
		require.Positive(t, marker, "a shortened result keeps the start of its content and a marker")
		require.True(t, strings.HasPrefix(large, content[:marker]))
		require.Contains(t, content, "of 102400 content bytes")
	}
	small, ok := tools[3].Result.(map[string]any)
	require.True(t, ok)
	require.Equal(t, "report written", small["content"], "results that fit are left whole")

	_, err = Delivery(bundle, input.Origin, models.PromptEvidenceContext{})
	require.ErrorContains(t, err, "truncate_tool_results", "graders that did not opt in never judge shortened evidence")
	delivery, err := Delivery(bundle, input.Origin, models.PromptEvidenceContext{TruncateToolResults: true})
	require.NoError(t, err)
	require.Equal(t, TruncatedReason, delivery.ToolEvents.Reason)
	require.NoError(t, Verify(delivery, input.Origin))
}

func TestCaptureTruncatesToolResultsWhenSelectedFilesOverflowTheBundle(t *testing.T) {
	input := oversizedToolInput()
	// Two 100 KiB results fit on their own; a 60 KiB selected file does not.
	input.Events = append(input.Events[:1], input.Events[3:]...)
	content := strings.Repeat("f", 60<<10)
	input.Selection.Files = []string{"report.txt"}
	input.Files = &models.JudgeFileCapture{
		Files:     []models.JudgeEvidenceFile{{Path: "report.txt", Content: content, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}},
		Redaction: models.EvidenceRedaction{Policy: "default"},
	}
	withoutOptIn := Capture(input)
	require.Error(t, Verify(withoutOptIn, input.Origin))
	require.Equal(t, "unavailable", withoutOptIn.Files.Availability, "an oversized bundle withholds every section")

	input.Selection.TruncateToolResults = true
	bundle := Capture(input)
	require.NoError(t, Verify(bundle, input.Origin))
	require.Equal(t, TruncatedReason, bundle.ToolEvents.Reason)
	require.Equal(t, content, (*bundle.Files.Items)[0].Content, "selected files are never shortened")
}

func TestCaptureTruncationFailsClosedWhenMarkersCannotFit(t *testing.T) {
	input := oversizedToolInput()
	input.Selection.TruncateToolResults = true
	input.Events[1] = copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{ToolCallID: "read-1", ToolName: "view",
		Arguments: map[string]any{"text": strings.Repeat("x", models.JudgeEvidenceMaxBytes)}}}
	bundle := Capture(input)
	require.Equal(t, "unavailable", bundle.ToolEvents.Availability)
	require.Equal(t, "limit_exceeded", bundle.ToolEvents.Reason)
	require.Error(t, Verify(bundle, input.Origin))
}

func TestVerifyAdmitsTruncatedToolEventsOnlyInOrderedVersions(t *testing.T) {
	input := oversizedToolInput()
	input.Selection.TruncateToolResults = true
	bundle := Capture(input)
	bundle.Version = models.JudgeEvidenceVersion
	for i := range *bundle.Messages.Items {
		(*bundle.Messages.Items)[i].Sequence = 0
	}
	for i := range *bundle.ToolEvents.Items {
		(*bundle.ToolEvents.Items)[i].Sequence, (*bundle.ToolEvents.Items)[i].ResultSequence = i+1, 0
	}
	require.NoError(t, seal(bundle))
	require.ErrorContains(t, Verify(bundle, input.Origin), "unavailable or incomplete")
}

func TestCaptureTruncationNeverExposesSecretsCutByTheLimit(t *testing.T) {
	// A PEM key that straddles the cutoff loses its footer when shortened, so
	// the prefix alone no longer matches the private_key_pem rule.
	key := "-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat("PRIVATEKEYMATERIALCANARY", 8000) + "\n-----END RSA PRIVATE KEY-----\n"
	input := oversizedToolInput()
	input.Selection.TruncateToolResults = true
	input.Events[2] = copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "read-1", Success: true,
		Result: &copilot.ToolExecutionCompleteResult{Content: key}}}
	bundle := Capture(input)
	require.Error(t, Verify(bundle, input.Origin))
	require.Equal(t, "unavailable", bundle.ToolEvents.Availability)
	require.Equal(t, "redacted_required", bundle.ToolEvents.Reason)
	data, err := json.Marshal(bundle)
	require.NoError(t, err)
	require.NotContains(t, string(data), "PRIVATEKEYMATERIALCANARY")
	require.NotContains(t, string(data), "BEGIN RSA PRIVATE KEY")
}

func TestCaptureTruncationCountsOnlySavedFixtureLiterals(t *testing.T) {
	// A declared SHA matches the hex-token rule, so each kept copy is counted.
	const literal = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, test := range []struct {
		name    string
		events  func(CaptureInput) []copilot.SessionEvent
		files   bool
		matches int
	}{
		// The tools fail their first projection; only the shortened prefixes are counted.
		{name: "oversized tools", events: func(in CaptureInput) []copilot.SessionEvent { return in.Events }, matches: 3},
		// The tools fit alone and are projected once in full before a selected
		// file forces truncation; that discarded copy must not be counted.
		{name: "file overflow", events: func(in CaptureInput) []copilot.SessionEvent {
			return append(in.Events[:1:1], in.Events[3:]...)
		}, files: true, matches: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := oversizedToolInput()
			for i, event := range input.Events {
				if complete, ok := event.Data.(*copilot.ToolExecutionCompleteData); ok && complete.ToolCallID != "small" {
					content := literal + " " + complete.Result.Content + " " + literal
					input.Events[i] = copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: complete.ToolCallID,
						Success: true, Result: &copilot.ToolExecutionCompleteResult{Content: content}}}
				}
			}
			input.Events = test.events(input)
			literals := []string{literal}
			input.Selection.NonSecretLiterals = &literals
			input.Selection.TruncateToolResults = true
			if test.files {
				content := strings.Repeat("f", 60<<10)
				input.Selection.Files = []string{"report.txt"}
				input.Files = &models.JudgeFileCapture{
					Files:     []models.JudgeEvidenceFile{{Path: "report.txt", Content: content, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}},
					Redaction: models.EvidenceRedaction{Policy: "default"},
				}
			}
			bundle := Capture(input)
			require.NoError(t, Verify(bundle, input.Origin))
			require.Equal(t, TruncatedReason, bundle.ToolEvents.Reason)
			saved := 0
			for _, tool := range *bundle.ToolEvents.Items {
				if result, ok := tool.Result.(map[string]any); ok {
					content, _ := result["content"].(string)
					saved += strings.Count(content, literal)
				}
			}
			require.Equal(t, test.matches, saved, "each shortened result keeps its leading literal")
			require.Equal(t, saved, bundle.FixtureLiterals.PreservedMatches, "counts describe only saved evidence")
		})
	}
}

func TestCaptureTruncationKeepsSmallResultsBesideAnOversizedOne(t *testing.T) {
	input := observedInput()
	input.Selection.TruncateToolResults = true
	// A large task shrinks the room for tool events; marker-only forms of the
	// small results below would then exceed it.
	input.Task = strings.Repeat("t", 100<<10)
	input.Events = []copilot.SessionEvent{{Data: &copilot.UserMessageData{Content: "Create a report"}}}
	for i := range 1000 {
		id := fmt.Sprintf("small-%d", i)
		input.Events = append(input.Events,
			copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{ToolCallID: id, ToolName: "check"}},
			copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: id, Success: true,
				Result: &copilot.ToolExecutionCompleteResult{Content: "ok"}}})
	}
	input.Events = append(input.Events,
		copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{ToolCallID: "large", ToolName: "view"}},
		copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "large", Success: true,
			Result: &copilot.ToolExecutionCompleteResult{Content: strings.Repeat("xxxxxxx ", 38400)}}},
		copilot.SessionEvent{Data: &copilot.AssistantMessageData{Content: "Report completed"}})
	bundle := Capture(input)
	require.NoError(t, Verify(bundle, input.Origin))
	require.Equal(t, TruncatedReason, bundle.ToolEvents.Reason)
	tools := *bundle.ToolEvents.Items
	require.Len(t, tools, 1001)
	for _, tool := range tools[:1000] {
		result, ok := tool.Result.(map[string]any)
		require.True(t, ok)
		require.Equal(t, "ok", result["content"], "small results stay whole")
	}
	large, ok := tools[1000].Result.(map[string]any)
	require.True(t, ok)
	content, ok := large["content"].(string)
	require.True(t, ok)
	require.Contains(t, content, "[waza: tool result truncated")
	require.Greater(t, strings.Index(content, "\n[waza:"), 1<<10, "the oversized result keeps as much as fits")
}

func TestTruncationPlanSizesAreMonotone(t *testing.T) {
	tools := []models.ToolEvent{
		{ToolCallID: "small", ToolName: "check", Turn: 1, Sequence: 2, Success: true, Result: &copilot.ToolExecutionCompleteResult{Content: "ok"}},
		{ToolCallID: "multi", ToolName: "view", Turn: 1, Sequence: 3, Success: true, Result: &copilot.ToolExecutionCompleteResult{Content: strings.Repeat("é", 4000)}},
		{ToolCallID: "detail", ToolName: "view", Turn: 1, Sequence: 4, Success: true, Result: &copilot.ToolExecutionCompleteResult{Content: "short", DetailedContent: ptr(strings.Repeat("d", 5000))}},
	}
	plan := newTruncationPlan(tools)
	previous := projectionCost{}
	for keep := 0; keep <= plan.largest+1; keep += 37 {
		cost := costOf(plan.shortened(keep))
		require.GreaterOrEqual(t, cost.encoded, previous.encoded, "keep %d", keep)
		require.GreaterOrEqual(t, cost.bytes, previous.bytes, "keep %d", keep)
		require.GreaterOrEqual(t, cost.nodes, previous.nodes, "keep %d", keep)
		previous = cost
	}
	result, ok := plan.shortened(0)[0].Result.(*copilot.ToolExecutionCompleteResult)
	require.True(t, ok, "a marker must never replace a smaller result")
	require.Equal(t, "ok", result.Content)
}

func ptr[T any](value T) *T { return &value }

func smallToolInput(count int) CaptureInput {
	input := observedInput()
	input.Events = []copilot.SessionEvent{{Data: &copilot.UserMessageData{Content: "Create a report"}}}
	for i := range count {
		id := fmt.Sprintf("c%d", i)
		input.Events = append(input.Events,
			copilot.SessionEvent{Data: &copilot.ToolExecutionStartData{ToolCallID: id, ToolName: "check"}},
			copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: id, Success: true,
				Result: &copilot.ToolExecutionCompleteResult{Content: "ok"}}})
	}
	input.Events = append(input.Events, copilot.SessionEvent{Data: &copilot.AssistantMessageData{Content: "Report completed"}})
	return input
}

// Opting into truncation must not change a bundle that fits untruncated, even
// at the projection-node limit, where JSON-decoded copies cost more nodes than
// the original projection.
func TestCaptureTruncationOptInLeavesFittingBundlesUnchanged(t *testing.T) {
	fits := func(count int) bool {
		input := smallToolInput(count)
		return Verify(Capture(input), input.Origin) == nil
	}
	low, high := 1, 4000
	require.True(t, fits(low))
	require.False(t, fits(high), "the fixture must reach the projection limit")
	for low < high {
		middle := low + (high-low+1)/2
		if fits(middle) {
			low = middle
		} else {
			high = middle - 1
		}
	}
	for _, count := range []int{low - 1, low} {
		input := smallToolInput(count)
		plain := Capture(input)
		input.Selection.TruncateToolResults = true
		opted := Capture(input)
		require.NoError(t, Verify(opted, input.Origin), "count %d", count)
		require.Equal(t, "complete", opted.ToolEvents.Completeness, "count %d: nothing needed shortening", count)
		require.Empty(t, opted.ToolEvents.Reason)
		require.Equal(t, plain.ToolEvents, opted.ToolEvents, "count %d", count)
	}
}

// Sizing must leave room for the final fixture-literal count, which Capture
// writes after truncation; otherwise the sealed bundle overflows and every
// section is withheld.
func TestCaptureTruncationLeavesRoomForFinalFixtureCounts(t *testing.T) {
	const literal = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, repeat := range []int{900, 2600, 7000} {
		t.Run(fmt.Sprint(repeat), func(t *testing.T) {
			input := observedInput()
			literals := []string{literal}
			input.Selection.NonSecretLiterals = &literals
			input.Selection.TruncateToolResults = true
			content := strings.Repeat(literal+" ", repeat) + strings.Repeat("x", 300<<10)
			input.Events = []copilot.SessionEvent{
				{Data: &copilot.UserMessageData{Content: "Create a report"}},
				{Data: &copilot.ToolExecutionStartData{ToolCallID: "large", ToolName: "view"}},
				{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "large", Success: true,
					Result: &copilot.ToolExecutionCompleteResult{Content: content}}},
				{Data: &copilot.AssistantMessageData{Content: "Report completed"}},
			}
			bundle := Capture(input)
			require.NoError(t, Verify(bundle, input.Origin))
			require.Equal(t, TruncatedReason, bundle.ToolEvents.Reason)
			require.Positive(t, bundle.FixtureLiterals.PreservedMatches)
			data, err := json.Marshal(bundle)
			require.NoError(t, err)
			require.LessOrEqual(t, len(data), models.JudgeEvidenceMaxBytes)
		})
	}
}

// A credential under a sensitive structured key must keep the result out of
// the bundle, as untruncated capture does, even when truncation would drop
// that field and keep the same opaque value in the content prefix.
func TestCaptureTruncationWithholdsSensitiveStructuredResults(t *testing.T) {
	const credential = "OPAQUE_CREDENTIAL_CANARY_7Q"
	input := oversizedToolInput()
	input.Selection.TruncateToolResults = true
	input.Events[2] = copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "read-1", Success: true,
		Result: &copilot.ToolExecutionCompleteResult{Content: credential + " " + strings.Repeat("x", 120<<10),
			StructuredContent: map[string]any{"password": credential}}}}
	bundle := Capture(input)
	require.Error(t, Verify(bundle, input.Origin))
	require.Equal(t, "redacted_required", bundle.ToolEvents.Reason)
	data, err := json.Marshal(bundle)
	require.NoError(t, err)
	require.NotContains(t, string(data), credential)
}

// With exact final accounting, opting in never truncates or withholds clean
// tool events in a bundle that fits, even within bytes of the limit.
func TestCaptureTruncationOptInKeepsBundlesAtTheSizeLimit(t *testing.T) {
	withTask := func(size int) CaptureInput {
		input := smallToolInput(3)
		input.Task = strings.Repeat("t", size)
		return input
	}
	fits := func(size int) bool {
		input := withTask(size)
		return Verify(Capture(input), input.Origin) == nil
	}
	low, high := 1, models.JudgeEvidenceMaxBytes
	require.True(t, fits(low))
	require.False(t, fits(high))
	for low < high {
		middle := low + (high-low+1)/2
		if fits(middle) {
			low = middle
		} else {
			high = middle - 1
		}
	}
	input := withTask(low)
	plain := Capture(input)
	input.Selection.TruncateToolResults = true
	opted := Capture(input)
	require.NoError(t, Verify(opted, input.Origin))
	require.Equal(t, "complete", opted.ToolEvents.Completeness)
	require.Equal(t, plain.ToolEvents, opted.ToolEvents)
}

// A shortened prefix ends at a token boundary, so it never leaves part of a
// token that matches a redaction rule the whole token does not.
func TestCaptureTruncationCutsAtTokenBoundaries(t *testing.T) {
	// 70 hex characters do not match the 32-64 character key rule as a whole
	// token, but any 32-64 character prefix of one would.
	token := strings.Repeat("ab", 35)
	input := observedInput()
	input.Selection.TruncateToolResults = true
	input.Events = []copilot.SessionEvent{
		{Data: &copilot.UserMessageData{Content: "Create a report"}},
		{Data: &copilot.ToolExecutionStartData{ToolCallID: "large", ToolName: "view"}},
		{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "large", Success: true,
			Result: &copilot.ToolExecutionCompleteResult{Content: strings.Repeat(token+" ", 5000)}}},
		{Data: &copilot.AssistantMessageData{Content: "Report completed"}},
	}
	bundle := Capture(input)
	require.NoError(t, Verify(bundle, input.Origin))
	require.Equal(t, TruncatedReason, bundle.ToolEvents.Reason)
	result, ok := (*bundle.ToolEvents.Items)[0].Result.(map[string]any)
	require.True(t, ok)
	content, ok := result["content"].(string)
	require.True(t, ok)
	prefix := content[:strings.Index(content, "\n[waza:")]
	require.Greater(t, len(prefix), 100<<10)
	require.True(t, strings.HasSuffix(prefix, token+" "), "the prefix ends after a whole token")
}

// Truncation screens at most 16 MiB of original tool-event text, checked
// before anything is encoded; larger tool events stay unavailable.
func TestCaptureTruncationBoundsScreenedSource(t *testing.T) {
	input := oversizedToolInput()
	input.Selection.TruncateToolResults = true
	input.Events[2] = copilot.SessionEvent{Data: &copilot.ToolExecutionCompleteData{ToolCallID: "read-1", Success: true,
		Result: &copilot.ToolExecutionCompleteResult{Content: strings.Repeat("word ", (16<<20)/5+1)}}}
	bundle := Capture(input)
	require.Error(t, Verify(bundle, input.Origin))
	require.Equal(t, "unavailable", bundle.ToolEvents.Availability)
	require.Equal(t, "limit_exceeded", bundle.ToolEvents.Reason)
}
