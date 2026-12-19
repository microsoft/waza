package webapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/statistics"
	"github.com/microsoft/waza/internal/utils"
)

func promptEqual(got *string, want string) bool {
	return got != nil && *got == want
}

func writeOutcomeFile(t *testing.T, path string, outcome models.EvaluationOutcome) {
	t.Helper()

	data, err := json.Marshal(outcome)
	if err != nil {
		t.Fatalf("marshal outcome: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create parent dir: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write outcome file: %v", err)
	}
}

func TestHandleRunsStoreError(t *testing.T) {
	store := newMockStore()
	store.listErr = errors.New("list failed")
	h := NewHandlers(store)

	req := httptest.NewRequest(http.MethodGet, "/api/runs", nil)
	rec := httptest.NewRecorder()
	h.HandleRuns(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}

	var errResp ErrorResponse
	if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
		t.Fatal(err)
	}
	if errResp.Code != http.StatusInternalServerError {
		t.Errorf("expected error code 500, got %d", errResp.Code)
	}
	if !strings.Contains(errResp.Error, "list failed") {
		t.Errorf("expected error message to contain list failed, got %q", errResp.Error)
	}
}

func TestHandleRunDetailMissingID(t *testing.T) {
	h := NewHandlers(newMockStore())

	req := httptest.NewRequest(http.MethodGet, "/api/runs/", nil)
	rec := httptest.NewRecorder()
	h.HandleRunDetail(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

func TestHandleRunDetailFallbackPathExtraction(t *testing.T) {
	store := newMockStore()
	ts := time.Date(2026, 2, 18, 15, 30, 0, 0, time.UTC)
	store.addRun(sampleRun("fallback-id", "code-explainer", "gpt-4o", 1, 1, 1000, ts))
	h := NewHandlers(store)

	req := httptest.NewRequest(http.MethodGet, "/api/runs/fallback-id/more", nil)
	rec := httptest.NewRecorder()
	h.HandleRunDetail(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var detail RunDetail
	if err := json.NewDecoder(rec.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if detail.ID != "fallback-id" {
		t.Errorf("expected fallback-id, got %q", detail.ID)
	}
}

func TestFileStoreGetRunSummaryAndReload(t *testing.T) {
	dir := t.TempDir()
	ts := time.Date(2026, 2, 18, 10, 0, 0, 0, time.UTC)

	outcome1 := models.EvaluationOutcome{
		RunID:     "run-1",
		BenchName: "bench-a",
		Timestamp: ts,
		Setup:     models.OutcomeSetup{ModelID: "gpt-4o"},
		Digest:    models.OutcomeDigest{TotalTests: 2, Succeeded: 1, Failed: 1, DurationMs: 3000},
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "task-a",
				Status:      models.StatusFailed,
				Runs: []models.RunResult{
					{
						DurationMs: 1400,
						Validations: map[string]models.GraderResults{
							"text": {Name: "text", Type: models.GraderKindText, Passed: false, Score: 0.2, Weight: 1, Feedback: "failed"},
						},
					},
				},
			},
		},
	}

	writeOutcomeFile(t, filepath.Join(dir, "run-1.json"), outcome1)
	store := NewFileStore(dir)

	detail, err := store.GetRun("run-1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.ID != "run-1" {
		t.Errorf("expected run-1, got %q", detail.ID)
	}

	summary, err := store.Summary()
	if err != nil {
		t.Fatal(err)
	}
	if summary.TotalRuns != 1 {
		t.Errorf("expected 1 run, got %d", summary.TotalRuns)
	}
	if summary.TotalTasks != 2 {
		t.Errorf("expected 2 tasks, got %d", summary.TotalTasks)
	}
	if summary.PassRate != 50.0 {
		t.Errorf("expected 50%% pass rate, got %.1f", summary.PassRate)
	}

	if _, err := store.GetRun("missing"); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("expected ErrRunNotFound, got %v", err)
	}

	outcome2 := models.EvaluationOutcome{
		BenchName: "bench-b",
		Timestamp: ts.Add(time.Hour),
		Setup:     models.OutcomeSetup{ModelID: "claude-4.6"},
		Digest:    models.OutcomeDigest{TotalTests: 1, Succeeded: 1, DurationMs: 1000},
	}
	writeOutcomeFile(t, filepath.Join(dir, "nested", "run-2.json"), outcome2)

	if err := store.Reload(); err != nil {
		t.Fatal(err)
	}

	runs, err := store.ListRuns("timestamp", "asc")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs after reload, got %d", len(runs))
	}
	if runs[0].ID != "run-1" {
		t.Errorf("expected first run run-1, got %q", runs[0].ID)
	}
	if runs[1].ID != "nested/run-2" {
		t.Errorf("expected second run nested/run-2, got %q", runs[1].ID)
	}
	summary, err = store.Summary()
	if err != nil {
		t.Fatal(err)
	}
	if summary.TotalRuns != 2 || summary.TotalTasks != 3 {
		t.Fatalf("unexpected summary after reload: %+v", summary)
	}
	if diff := summary.PassRate - (2.0 / 3.0 * 100); diff < -0.001 || diff > 0.001 {
		t.Errorf("expected 66.67%% pass rate after reload, got %.2f", summary.PassRate)
	}
}

func TestFileStoreSkipsIncompatibleResultJSON(t *testing.T) {
	dir := t.TempDir()
	ts := time.Date(2026, 2, 18, 10, 0, 0, 0, time.UTC)

	outcome := models.EvaluationOutcome{
		RunID:     "valid-run",
		BenchName: "bench-a",
		Timestamp: ts,
		Setup:     models.OutcomeSetup{ModelID: "gpt-4o"},
		Digest:    models.OutcomeDigest{TotalTests: 1, Succeeded: 1},
	}
	writeOutcomeFile(t, filepath.Join(dir, "valid-run.json"), outcome)

	badResult := `{"schemaVersion":"2.0","eval_name":"future","tasks":[]}`
	if err := os.WriteFile(filepath.Join(dir, "future.json"), []byte(badResult), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewFileStore(dir)
	runs, err := store.ListRuns("", "")
	if err != nil {
		t.Fatalf("ListRuns() error: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("ListRuns() returned %d, want 1", len(runs))
	}
	if runs[0].ID != "valid-run" {
		t.Errorf("ID = %q, want valid-run", runs[0].ID)
	}
}

func TestOutcomeToDetailMapsStatsTranscriptAndDigest(t *testing.T) {
	success := true
	toolCallID := "call-123"

	outcome := &models.EvaluationOutcome{
		RunID:     "detail-run",
		BenchName: "bench-detail",
		Setup:     models.OutcomeSetup{ModelID: "gpt-4o", JudgeModel: "o3"},
		Digest:    models.OutcomeDigest{TotalTests: 2, Succeeded: 1, Failed: 1, DurationMs: 4000},
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "task-with-data",
				Status:      models.StatusFailed,
				Stats: &models.TestStats{
					AvgScore:      0.3,
					AvgDurationMs: 2500,
					BootstrapCI: &statistics.ConfidenceInterval{
						Lower:           0.1,
						Upper:           0.5,
						Mean:            0.3,
						ConfidenceLevel: 0.95,
					},
				},
				Runs: []models.RunResult{
					{
						Prompt:     utils.Ptr("Explain the code under test."),
						DurationMs: 1500,
						DependencyModes: []models.DependencyMode{
							{Kind: "mcp", Name: "inventory", Mode: "mocked"},
						},
						CommandInvocations: []models.CommandInvocation{
							{Command: "az", Args: []string{"account", "show"}, ExitCode: new(1), ResponseIndex: 0},
							{Command: "az", Args: []string{"account", "show"}, ExitCode: new(0), ResponseIndex: 1},
							{Command: "az", Args: []string{"account", "show"}, ResponseIndex: 0},
						},
						Validations: map[string]models.GraderResults{
							"code": {Name: "code", Type: models.GraderKindInlineScript, Passed: false, Score: 0.2, Weight: 1, Feedback: "failed"},
						},
						Transcript: []models.TranscriptEvent{
							{
								SessionEvent: copilot.SessionEvent{
									Data: &copilot.ToolExecutionCompleteData{
										ToolCallID: toolCallID,
										Result: &copilot.ToolExecutionCompleteResult{
											Content: "hi",
										},
										Success: success,
									},
								},
							},
						},
						SessionDigest: models.SessionDigest{
							ToolCallCount: 1,
							Usage:         &models.UsageStats{Turns: 2, InputTokens: 10, OutputTokens: 20},
						},
					},
				},
			},
			{DisplayName: "task-no-runs", Status: models.StatusPassed},
		},
	}

	detail := outcomeToDetail(outcome)

	if detail.Outcome != "failed" {
		t.Errorf("expected failed outcome, got %q", detail.Outcome)
	}
	if len(detail.Tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(detail.Tasks))
	}

	taskWithData := detail.Tasks[0]
	if taskWithData.BootstrapCI == nil || taskWithData.BootstrapCI.Mean != 0.3 {
		t.Fatalf("expected bootstrap CI mean 0.3, got %+v", taskWithData.BootstrapCI)
	}
	if !promptEqual(taskWithData.Prompt, "Explain the code under test.") {
		t.Errorf("expected prompt to be mapped, got %v", taskWithData.Prompt)
	}
	if len(taskWithData.GraderResults) != 1 {
		t.Fatalf("expected 1 grader result, got %d", len(taskWithData.GraderResults))
	}
	if len(taskWithData.Transcript) != 1 {
		t.Fatalf("expected 1 transcript event, got %d", len(taskWithData.Transcript))
	}
	if taskWithData.Transcript[0].ToolCallID != toolCallID {
		t.Errorf("expected tool call id %q, got %q", toolCallID, taskWithData.Transcript[0].ToolCallID)
	}
	if taskWithData.SessionDigest == nil {
		t.Fatal("expected session digest")
	}
	if len(taskWithData.DependencyModes) != 1 || taskWithData.DependencyModes[0].Mode != "mocked" {
		t.Fatalf("expected configured dependency mode, got %+v", taskWithData.DependencyModes)
	}
	if len(taskWithData.CommandInvocations) != 3 || taskWithData.CommandInvocations[0].ExitCode == nil || *taskWithData.CommandInvocations[0].ExitCode != 1 ||
		taskWithData.CommandInvocations[1].ExitCode == nil || *taskWithData.CommandInvocations[1].ExitCode != 0 || taskWithData.CommandInvocations[2].ExitCode != nil {
		t.Fatalf("expected recorded failed CLI attempt, got %+v", taskWithData.CommandInvocations)
	}
	detailJSON, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(detailJSON), `"dependencyModes":[{"kind":"mcp","name":"inventory","mode":"mocked"}]`) {
		t.Fatalf("dependency modes missing from API JSON: %s", detailJSON)
	}
	if !strings.Contains(string(detailJSON), `"commandInvocations":[{"command":"az","args":["account","show"],"exit_code":1,"response_index":0},{"command":"az","args":["account","show"],"exit_code":0,"response_index":1},{"command":"az","args":["account","show"],"response_index":0}]`) {
		t.Fatalf("CLI invocation history missing from API JSON: %s", detailJSON)
	}
	if taskWithData.SessionDigest.ToolsUsed == nil || len(taskWithData.SessionDigest.ToolsUsed) != 0 {
		t.Errorf("expected empty toolsUsed slice, got %v", taskWithData.SessionDigest.ToolsUsed)
	}
	if taskWithData.SessionDigest.Errors == nil || len(taskWithData.SessionDigest.Errors) != 0 {
		t.Errorf("expected empty errors slice, got %v", taskWithData.SessionDigest.Errors)
	}

	taskNoRuns := detail.Tasks[1]
	if len(taskNoRuns.GraderResults) != 0 {
		t.Errorf("expected empty grader results, got %d entries", len(taskNoRuns.GraderResults))
	}
}

func TestOutcomeToDetailFallsBackToTranscriptPrompt(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		RunID:     "legacy-run",
		BenchName: "bench-detail",
		Setup:     models.OutcomeSetup{ModelID: "gpt-4o"},
		Digest:    models.OutcomeDigest{TotalTests: 1, Succeeded: 1, DurationMs: 1000},
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "legacy-task",
				Status:      models.StatusPassed,
				Runs: []models.RunResult{
					{
						Transcript: []models.TranscriptEvent{
							{
								SessionEvent: copilot.SessionEvent{
									Data: &copilot.SystemMessageData{Content: "System instructions"},
								},
							},
							{
								SessionEvent: copilot.SessionEvent{
									Data: &copilot.AssistantMessageData{Content: "Assistant response"},
								},
							},
							{
								SessionEvent: copilot.SessionEvent{
									Data: &copilot.UserMessageData{},
								},
							},
							{
								SessionEvent: copilot.SessionEvent{
									Data: &copilot.UserMessageData{Content: "Legacy prompt from transcript"},
								},
							},
						},
					},
				},
			},
		},
	}

	detail := outcomeToDetail(outcome)

	if detail.Tasks[0].Prompt == nil || *detail.Tasks[0].Prompt != "Legacy prompt from transcript" {
		t.Fatalf("expected transcript fallback prompt, got %v", detail.Tasks[0].Prompt)
	}
}

func TestOutcomeToDetailMapsResponder(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		RunID:     "responder-run",
		BenchName: "bench-responder",
		Setup:     models.OutcomeSetup{ModelID: "gpt-4o"},
		Digest:    models.OutcomeDigest{TotalTests: 1, Succeeded: 1},
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "task-with-responder",
				Status:      models.StatusPassed,
				Runs: []models.RunResult{
					{
						Responder: &models.ResponderInfo{
							FollowupsSent: 2,
							Outcome:       models.ResponderOutcomeAbstained,
							Reason:        "too vague",
						},
					},
				},
			},
		},
	}

	detail := outcomeToDetail(outcome)

	if len(detail.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(detail.Tasks))
	}
	responder := detail.Tasks[0].Responder
	if responder == nil {
		t.Fatal("expected responder")
		return
	}
	if responder.Outcome != "abstained" {
		t.Errorf("expected outcome abstained, got %q", responder.Outcome)
	}
	if responder.FollowupsSent != 2 {
		t.Errorf("expected 2 followups sent, got %d", responder.FollowupsSent)
	}
	if responder.Reason != "" {
		t.Errorf("expected responder reason to be withheld, got %q", responder.Reason)
	}
}

func TestOutcomeToDetailNoTasks(t *testing.T) {
	detail := outcomeToDetail(&models.EvaluationOutcome{
		RunID:     "empty",
		BenchName: "bench-empty",
		Setup:     models.OutcomeSetup{ModelID: "gpt-4o"},
	})

	if detail.Tasks == nil {
		t.Fatal("expected non-nil tasks slice")
	}
	if len(detail.Tasks) != 0 {
		t.Fatalf("expected 0 tasks, got %d", len(detail.Tasks))
	}
}

func TestOutcomeToDetailDistinguishesEmptyRecordedPromptFromLegacyAbsentPrompt(t *testing.T) {
	// 1. Unmarshaling and re-marshaling a RunResult with an intentionally empty
	// prompt must retain the explicit `"prompt": ""` key.
	emptyJSON := `{
		"eval_id": "empty-prompt-run",
		"eval_name": "bench-empty-prompt",
		"config": {"model_id": "gpt-4o"},
		"tasks": [{
			"display_name": "Edge Case - Empty Input",
			"status": "passed",
			"runs": [{"run_number": 1, "prompt": "", "status": "passed"}]
		}]
	}`
	var roundTripped models.EvaluationOutcome
	if err := json.Unmarshal([]byte(emptyJSON), &roundTripped); err != nil {
		t.Fatalf("unmarshal outcome: %v", err)
	}
	marshaledOutcome, err := json.Marshal(roundTripped)
	if err != nil {
		t.Fatalf("marshal outcome: %v", err)
	}
	if !strings.Contains(string(marshaledOutcome), `"prompt":""`) {
		t.Fatalf("expected marshaled RunResult JSON to contain explicit empty prompt key, got %s", marshaledOutcome)
	}

	// 2. Mapping to API detail must preserve `"prompt": ""`.
	emptyDetail := outcomeToDetail(&roundTripped)
	emptyTaskJSON, err := json.Marshal(emptyDetail.Tasks[0])
	if err != nil {
		t.Fatalf("marshal empty task detail: %v", err)
	}
	var emptyTaskMap map[string]any
	if err := json.Unmarshal(emptyTaskJSON, &emptyTaskMap); err != nil {
		t.Fatalf("unmarshal empty task detail: %v", err)
	}
	gotPrompt, exists := emptyTaskMap["prompt"]
	if !exists {
		t.Fatalf("expected API task JSON to include \"prompt\" key for intentionally empty prompt, got %s", emptyTaskJSON)
	}
	if gotPrompt != "" {
		t.Fatalf("expected empty string prompt, got %#v", gotPrompt)
	}

	// 3. Legacy JSON without a "prompt" key must omit "prompt" in API detail.
	legacyJSON := `{
		"eval_id": "legacy-absent-prompt",
		"eval_name": "bench-legacy",
		"config": {"model_id": "gpt-4o"},
		"tasks": [{
			"display_name": "Legacy Task",
			"status": "passed",
			"runs": [{"run_number": 1, "status": "passed"}]
		}]
	}`
	var legacyOutcome models.EvaluationOutcome
	if err := json.Unmarshal([]byte(legacyJSON), &legacyOutcome); err != nil {
		t.Fatalf("unmarshal legacy outcome: %v", err)
	}
	legacyDetail := outcomeToDetail(&legacyOutcome)
	legacyTaskJSON, err := json.Marshal(legacyDetail.Tasks[0])
	if err != nil {
		t.Fatalf("marshal legacy task detail: %v", err)
	}
	var legacyTaskMap map[string]any
	if err := json.Unmarshal(legacyTaskJSON, &legacyTaskMap); err != nil {
		t.Fatalf("unmarshal legacy task detail: %v", err)
	}
	if _, exists := legacyTaskMap["prompt"]; exists {
		t.Fatalf("expected API task JSON to omit \"prompt\" key for legacy result without prompt, got %s", legacyTaskJSON)
	}
}
