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
		tools = append(tools, tool.Sequence)
	}
	return messages, tools
}

func TestCaptureOrdersMessagesAndToolEventsTogether(t *testing.T) {
	input := approvalInput()
	bundle := Capture(input)
	require.NoError(t, Verify(bundle, input.Origin))
	require.Equal(t, models.JudgeEvidenceOrderedVersion, bundle.Version)
	messages, tools := sequences(bundle)
	require.Equal(t, []int{1, 2, 5}, messages, "the warning came before the ask_user call")
	require.Equal(t, []int{3, 4}, tools)

	data, err := json.Marshal(bundle)
	require.NoError(t, err)
	var restored models.JudgeEvidence
	require.NoError(t, json.Unmarshal(data, &restored), "the ordered bundle must pass its versioned schema")
	require.NoError(t, Verify(&restored, input.Origin))
	delivery, err := Delivery(&restored, input.Origin, models.PromptEvidenceContext{})
	require.NoError(t, err)
	require.Equal(t, []int{1, 2, 5}, func() []int { m, _ := sequences(delivery); return m }())

	literals := []string{"PROJ-1"}
	input.Selection.NonSecretLiterals = &literals
	fixture := Capture(input)
	require.Equal(t, models.JudgeEvidenceOrderedFixtureVersion, fixture.Version)
	require.NoError(t, Verify(fixture, input.Origin))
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
		{"gap", func(b *models.JudgeEvidence) { (*b.Messages.Items)[2].Sequence = 6 }},
		{"duplicate", func(b *models.JudgeEvidence) { (*b.ToolEvents.Items)[0].Sequence = 2 }},
		{"message out of order", func(b *models.JudgeEvidence) {
			(*b.Messages.Items)[0].Sequence, (*b.Messages.Items)[1].Sequence = 2, 1
		}},
		{"legacy tool numbering", func(b *models.JudgeEvidence) {
			(*b.ToolEvents.Items)[0].Sequence, (*b.ToolEvents.Items)[1].Sequence = 1, 2
		}},
		{"missing message sequence", func(b *models.JudgeEvidence) {
			for i := range *b.Messages.Items {
				(*b.Messages.Items)[i].Sequence = 0
			}
		}},
		{"legacy version with sequences", func(b *models.JudgeEvidence) { b.Version = models.JudgeEvidenceVersion }},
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
			(*b.ToolEvents.Items)[i].Sequence = i + 1
		}
	})
	require.NoError(t, Verify(legacy, input.Origin), "1.0 bundles keep their own tool numbering")
	data, err := json.Marshal(legacy)
	require.NoError(t, err)
	require.NotContains(t, string(data), `"role":"user","content":"Publish the report","sequence"`)
}

func oversizedToolInput() CaptureInput {
	input := observedInput()
	// Three 100 KiB results of two-byte runes exceed the 256 KiB bundle limit.
	large := strings.Repeat("é", 50<<10)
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
	large := strings.Repeat("é", 50<<10)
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
		(*bundle.ToolEvents.Items)[i].Sequence = i + 1
	}
	require.NoError(t, seal(bundle))
	require.ErrorContains(t, Verify(bundle, input.Origin), "unavailable or incomplete")
}
