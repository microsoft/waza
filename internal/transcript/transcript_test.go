package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestSanitizeName(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"simple", "simple"},
		{"Hello World", "hello-world"},
		{"task/with/slashes", "taskwithslashes"},
		{"special@chars!", "specialchars"},
		{"", "unnamed"},
		{"  spaces  ", "spaces"},
		{"Mixed-Case_Test", "mixed-case_test"},
	}

	for i, tt := range tests {
		t.Run(fmt.Sprintf("case_%d", i), func(t *testing.T) {
			got := sanitizeName(tt.input)
			if got != tt.want {
				t.Errorf("sanitizeName(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestFilename(t *testing.T) {
	ts := time.Date(2025, 6, 15, 14, 30, 45, 0, time.UTC)
	got := Filename("My Task", ts)
	want := "my-task-20250615-143045.json"
	if got != want {
		t.Errorf("Filename() = %q, want %q", got, want)
	}
}

func TestWrite(t *testing.T) {
	dir := t.TempDir()

	tr := &models.TaskTranscript{
		TaskID:      "test-1",
		TaskName:    "Explain Code",
		Status:      models.StatusPassed,
		StartedAt:   time.Date(2025, 6, 15, 14, 0, 0, 0, time.UTC),
		CompletedAt: time.Date(2025, 6, 15, 14, 0, 1, 0, time.UTC),
		DurationMs:  1000,
		Prompt:      "Explain this function",
		FinalOutput: "This function does X",
		Transcript: []models.TranscriptEvent{
			{
				SessionEvent: copilot.SessionEvent{
					Data: &copilot.UserMessageData{Content: "Explain this function"},
				},
			},
			{
				SessionEvent: copilot.SessionEvent{
					Data: &copilot.AssistantMessageData{Content: "This function does X"},
				},
			},
		},
		Validations: map[string]models.GraderResults{
			"contains-check": {
				Name:   "contains-check",
				Type:   models.GraderKindText,
				Score:  1.0,
				Passed: true,
			},
		},
		Session: models.SessionDigest{
			ToolCallCount: 0,
			Usage: &models.UsageStats{
				Turns:        2,
				InputTokens:  50,
				OutputTokens: 100,
			},
		},
	}

	path, err := Write(dir, tr)
	if err != nil {
		t.Fatalf("Write() error: %v", err)
	}

	// Verify file exists
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			t.Fatal("transcript file was not created")
		}
		t.Fatalf("Stat() error: %v", err)
	}

	// Verify content is valid JSON that round-trips
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}

	var decoded models.TaskTranscript
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}

	if decoded.TaskID != "test-1" {
		t.Errorf("TaskID = %q, want %q", decoded.TaskID, "test-1")
	}
	if decoded.Status != models.StatusPassed {
		t.Errorf("Status = %q, want %q", decoded.Status, models.StatusPassed)
	}
	if decoded.DurationMs != 1000 {
		t.Errorf("DurationMs = %d, want %d", decoded.DurationMs, 1000)
	}
	if len(decoded.Transcript) != 2 {
		t.Errorf("len(Transcript) = %d, want %d", len(decoded.Transcript), 2)
	}
	if decoded.Prompt != "Explain this function" {
		t.Errorf("Prompt = %q, want %q", decoded.Prompt, "Explain this function")
	}
	require.NotNil(t, decoded.Session.Usage)
	if decoded.Session.Usage.InputTokens+decoded.Session.Usage.OutputTokens != 150 {
		t.Errorf("Session tokens total = %d, want %d", decoded.Session.Usage.InputTokens+decoded.Session.Usage.OutputTokens, 150)
	}
}

func TestWrite_CreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "dir")

	tr := &models.TaskTranscript{
		TaskID:    "test-2",
		TaskName:  "Nested Dir Test",
		Status:    models.StatusPassed,
		StartedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	path, err := Write(dir, tr)
	if err != nil {
		t.Fatalf("Write() error: %v", err)
	}

	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			t.Fatal("transcript file was not created in nested dir")
		}
		t.Fatalf("failed to stat transcript file: %v", err)
	}
}

func TestBuildTaskTranscript(t *testing.T) {
	tc := &models.TestCase{
		TestID:      "tc-1",
		DisplayName: "Code Explain",
		Stimulus: models.TaskStimulus{
			Message: "Explain this code",
		},
	}

	outcome := models.TestOutcome{
		TestID:      "tc-1",
		DisplayName: "Code Explain",
		Status:      models.StatusPassed,
		Runs: []models.RunResult{
			{
				RunNumber:  1,
				Status:     models.StatusPassed,
				DurationMs: 500,
				Transcript: []models.TranscriptEvent{
					{SessionEvent: copilot.SessionEvent{Data: &copilot.UserMessageData{Content: "Explain this code"}}},
					{SessionEvent: copilot.SessionEvent{Data: &copilot.AssistantMessageData{Content: "Sure, this code..."}}},
				},
				Validations: map[string]models.GraderResults{
					"check": {Name: "check", Score: 1.0, Passed: true},
				},
				SessionDigest: models.SessionDigest{Usage: &models.UsageStats{Turns: 2, InputTokens: 100}},
				FinalOutput:   "Sure, this code...",
			},
		},
	}

	start := time.Now()
	result := BuildTaskTranscript(tc, outcome, start)

	if result.TaskID != "tc-1" {
		t.Errorf("TaskID = %q, want %q", result.TaskID, "tc-1")
	}
	if result.TaskName != "Code Explain" {
		t.Errorf("TaskName = %q, want %q", result.TaskName, "Code Explain")
	}
	if result.Status != models.StatusPassed {
		t.Errorf("Status = %q, want %q", result.Status, models.StatusPassed)
	}
	if result.Prompt != "Explain this code" {
		t.Errorf("Prompt = %q, want %q", result.Prompt, "Explain this code")
	}
	if result.DurationMs != 500 {
		t.Errorf("DurationMs = %d, want %d", result.DurationMs, 500)
	}
	if len(result.Transcript) != 2 {
		t.Errorf("len(Transcript) = %d, want %d", len(result.Transcript), 2)
	}
	if result.FinalOutput != "Sure, this code..." {
		t.Errorf("FinalOutput = %q, want %q", result.FinalOutput, "Sure, this code...")
	}
}

func TestBuildTaskTranscriptSingleRunKeepsLegacyShape(t *testing.T) {
	tc := &models.TestCase{TestID: "tc-1", DisplayName: "One"}
	outcome := models.TestOutcome{Status: models.StatusPassed, Runs: []models.RunResult{{
		RunNumber: 1, Status: models.StatusPassed, FinalOutput: "",
		Transcript:  []models.TranscriptEvent{},
		Validations: map[string]models.GraderResults{"g": {Name: "g", Passed: true}},
	}}}

	raw := marshalToMap(t, BuildTaskTranscript(tc, outcome, time.Now()))

	require.NotContains(t, raw, "trials")
	for _, key := range []string{"final_output", "transcript", "validations", "session"} {
		require.Contains(t, raw, key)
	}
	require.JSONEq(t, "null", string(raw["transcript"]))
}

func TestBuildTaskTranscriptMultipleRunsKeepsTrialsSeparate(t *testing.T) {
	tc := &models.TestCase{TestID: "tc-1", DisplayName: "Alternating", Stimulus: models.TaskStimulus{Message: "say hello"}}
	prompt := "say hello"
	outcome := models.TestOutcome{
		Status: models.StatusFailed,
		Runs: []models.RunResult{
			{
				RunNumber: 1, Attempts: 2, Prompt: &prompt, Status: models.StatusFailed, DurationMs: 100,
				FinalOutput:   "first",
				Transcript:    []models.TranscriptEvent{{SessionEvent: copilot.SessionEvent{Data: &copilot.AssistantMessageData{Content: "first"}}}},
				Validations:   map[string]models.GraderResults{"g": {Name: "g", Passed: false, Feedback: "odd trial"}},
				SessionDigest: models.SessionDigest{Usage: &models.UsageStats{Turns: 1}},
				ErrorMsg:      "trial one error",
			},
			{
				RunNumber: 2, Attempts: 1, Status: models.StatusError, DurationUnavailable: true,
				FinalOutput:        "second",
				PartialValidations: map[string]models.GraderResults{"g": {Name: "g", Passed: true, Feedback: "even trial"}},
				SessionDigest:      models.SessionDigest{Usage: &models.UsageStats{Turns: 3}},
			},
		},
	}
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	result := BuildTaskTranscript(tc, outcome, start)

	require.Equal(t, models.StatusFailed, result.Status)
	require.Equal(t, int64(100), result.DurationMs)
	require.Len(t, result.Trials, 2)
	first, second := result.Trials[0], result.Trials[1]
	require.Equal(t, 1, first.RunNumber)
	require.Equal(t, 2, first.Attempts)
	require.Equal(t, &prompt, first.Prompt)
	require.Equal(t, models.StatusFailed, first.Status)
	require.Equal(t, "first", first.FinalOutput)
	require.Len(t, first.Transcript, 1)
	require.False(t, first.Validations["g"].Passed)
	require.Equal(t, 1, first.Session.Usage.Turns)
	require.Equal(t, "trial one error", first.ErrorMsg)
	require.Equal(t, models.StatusError, second.Status)
	require.True(t, second.DurationUnavailable)
	require.Equal(t, "second", second.FinalOutput)
	require.Empty(t, second.Transcript)
	require.Empty(t, second.Validations)
	require.True(t, second.PartialValidations["g"].Passed)
	require.Equal(t, 3, second.Session.Usage.Turns)
	require.Empty(t, second.ErrorMsg)

	path, err := Write(t.TempDir(), result)
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	for _, key := range []string{"final_output", "transcript", "validations", "session", "error_msg"} {
		require.NotContains(t, raw, key)
	}
	require.Contains(t, raw, "trials")

	var decoded models.TaskTranscript
	require.NoError(t, json.Unmarshal(data, &decoded))
	again, err := json.MarshalIndent(&decoded, "", "  ")
	require.NoError(t, err)
	require.JSONEq(t, string(data), string(again))
}

func marshalToMap(t *testing.T, tr *models.TaskTranscript) map[string]json.RawMessage {
	t.Helper()
	data, err := json.Marshal(tr)
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	return raw
}
