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
	"github.com/microsoft/waza/internal/pricing"
	"github.com/microsoft/waza/internal/statistics"
	"github.com/microsoft/waza/internal/storage"
)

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
						Prompt:     "Explain the code under test.",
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
	if taskWithData.Prompt != "Explain the code under test." {
		t.Errorf("expected prompt to be mapped, got %q", taskWithData.Prompt)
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

func TestOutcomeToDetail_PropagatesToolEvidenceUnavailable(t *testing.T) {
	cases := []struct {
		name      string
		run       models.RunResult
		wantTool  bool
		wantUsage bool
		wantTurn  bool
		wantTurns int
	}{
		{
			name: "output-only",
			run: models.RunResult{
				RunNumber:                1,
				ToolEvidenceUnavailable:  true,
				UsageEvidenceUnavailable: true,
				TurnEvidenceUnavailable:  true,
				SessionDigest:            models.SessionDigest{ToolCallCount: 0},
			},
			wantTool: true, wantUsage: true, wantTurn: true,
		},
		{
			name: "observed-empty",
			run: models.RunResult{
				RunNumber:     1,
				SessionDigest: models.SessionDigest{ToolCallCount: 0},
			},
		},
		{
			name: "tokens-only-no-turns",
			run: models.RunResult{
				RunNumber:               1,
				TurnEvidenceUnavailable: true,
				SessionDigest:           models.SessionDigest{Usage: &models.UsageStats{InputTokens: 12, OutputTokens: 4}},
			},
			wantTurn: true,
		},
		{
			name: "turns-only-no-tokens",
			run: models.RunResult{
				RunNumber:                1,
				UsageEvidenceUnavailable: true,
				SessionDigest:            models.SessionDigest{Usage: &models.UsageStats{Turns: 2}},
			},
			wantUsage: true, wantTurns: 2,
		},
	}

	outcome := &models.EvaluationOutcome{BenchName: "process-tool-availability"}
	for _, tc := range cases {
		outcome.TestOutcomes = append(outcome.TestOutcomes, models.TestOutcome{
			DisplayName: tc.name,
			Status:      models.StatusPassed,
			Runs:        []models.RunResult{tc.run},
		})
	}

	detail := outcomeToDetail(outcome)
	if len(detail.Tasks) != len(cases) {
		t.Fatalf("expected %d tasks, got %d", len(cases), len(detail.Tasks))
	}
	for i, tc := range cases {
		sd := detail.Tasks[i].SessionDigest
		if sd == nil {
			t.Fatalf("%s: expected non-nil SessionDigest", tc.name)
		}
		if sd.ToolEvidenceUnavailable != tc.wantTool || sd.UsageEvidenceUnavailable != tc.wantUsage || sd.TurnEvidenceUnavailable != tc.wantTurn || sd.TotalTurns != tc.wantTurns {
			t.Fatalf("%s: unexpected digest %+v", tc.name, sd)
		}
		raw, err := json.Marshal(sd)
		if err != nil {
			t.Fatal(err)
		}
		js := string(raw)
		if strings.Contains(js, `"toolEvidenceUnavailable":true`) != tc.wantTool ||
			strings.Contains(js, `"usageEvidenceUnavailable":true`) != tc.wantUsage ||
			strings.Contains(js, `"turnEvidenceUnavailable":true`) != tc.wantTurn {
			t.Fatalf("%s: unexpected availability JSON %s", tc.name, js)
		}
	}
}

func TestOutcomeToSummary_TokensUnavailable(t *testing.T) {
	unavailSummary := outcomeToSummary(&models.EvaluationOutcome{
		BenchName: "process-unavail",
		TestOutcomes: []models.TestOutcome{{
			Runs: []models.RunResult{{
				UsageEvidenceUnavailable: true,
				SessionDigest:            models.SessionDigest{Usage: &models.UsageStats{Turns: 1, TokensUnavailable: true}},
			}},
		}},
	})
	if !unavailSummary.TokensUnavailable || unavailSummary.Tokens != 0 {
		t.Fatalf("expected tokensUnavailable=true and tokens=0, got %+v", unavailSummary)
	}
	if !unavailSummary.CostUnavailable || unavailSummary.Cost != 0 || unavailSummary.CostSource != "" {
		t.Fatalf("expected costUnavailable=true, cost=0, costSource=\"\", got %+v", unavailSummary)
	}
	sdkCostSummary := outcomeToSummary(&models.EvaluationOutcome{
		BenchName: "process-sdk-cost",
		Digest: models.OutcomeDigest{
			Usage: &models.UsageStats{
				TokensUnavailable: true,
				ModelMetrics:      map[string]models.ModelUsage{"gpt-4o": {RequestCost: 1.75}},
			},
		},
		EvaluationUsage: &models.EvaluationUsage{
			Sessions: []models.EvaluationSessionUsage{{
				SessionID: "proc-1:s1",
				Usage: &models.UsageStats{
					TokensUnavailable: true,
					ModelMetrics:      map[string]models.ModelUsage{"gpt-4o": {RequestCost: 1.75}},
				},
			}},
		},
	})
	if !sdkCostSummary.TokensUnavailable || sdkCostSummary.CostUnavailable || sdkCostSummary.Cost != 1.75 || sdkCostSummary.CostSource != pricing.SourceSDK {
		t.Fatalf("expected authoritative SDK cost preserved despite tokensUnavailable, got %+v", sdkCostSummary)
	}
	availSummary := outcomeToSummary(&models.EvaluationOutcome{
		BenchName: "process-avail",
		TestOutcomes: []models.TestOutcome{{
			Runs: []models.RunResult{{
				SessionDigest: models.SessionDigest{Usage: &models.UsageStats{InputTokens: 10, OutputTokens: 5, Turns: 1}},
			}},
		}},
	})
	if availSummary.TokensUnavailable || availSummary.Tokens != 15 || availSummary.CostUnavailable {
		t.Fatalf("expected tokensUnavailable=false, tokens=15, costUnavailable=false, got %+v", availSummary)
	}
}

func TestProjectRunSnapshot_ExcludesUnavailableTokensFromAverage(t *testing.T) {
	measured := &models.EvaluationOutcome{
		RunID: "r1",
		TestOutcomes: []models.TestOutcome{{
			Runs: []models.RunResult{{
				SessionDigest: models.SessionDigest{Usage: &models.UsageStats{InputTokens: 60, OutputTokens: 40, Turns: 1}},
			}},
		}},
	}
	unmeasured := &models.EvaluationOutcome{
		RunID: "r2",
		TestOutcomes: []models.TestOutcome{{
			Runs: []models.RunResult{{
				UsageEvidenceUnavailable: true,
				SessionDigest:            models.SessionDigest{Usage: &models.UsageStats{Provider: models.UsageProviderCustom, TokensUnavailable: true}},
			}},
		}},
	}
	wantCost, wantSource := pricing.Compute(&models.UsageStats{InputTokens: 60, OutputTokens: 40, Turns: 1})

	// 100-token run + unmeasured run must average to 100 tokens and full measured cost (not halved).
	_, mixed := projectRunSnapshot(map[string]*models.EvaluationOutcome{"r1": measured, "r2": unmeasured})
	if mixed.AvgTokensUnavailable || mixed.AvgTokens != 100 {
		t.Fatalf("expected avgTokens=100 (unavailable=false), got %+v", mixed)
	}
	if mixed.AvgCostUnavailable || mixed.AvgCost != wantCost || mixed.CostSource != wantSource {
		t.Fatalf("expected avgCost=%v source=%q (unavailable=false), got %+v", wantCost, wantSource, mixed)
	}

	// All-unmeasured runs must report avgTokensUnavailable=true and avgCostUnavailable=true.
	_, allUnavail := projectRunSnapshot(map[string]*models.EvaluationOutcome{"r2": unmeasured})
	if !allUnavail.AvgTokensUnavailable || allUnavail.AvgTokens != 0 {
		t.Fatalf("expected avgTokensUnavailable=true and avgTokens=0, got %+v", allUnavail)
	}
	if !allUnavail.AvgCostUnavailable || allUnavail.AvgCost != 0 || allUnavail.CostSource != "" {
		t.Fatalf("expected avgCostUnavailable=true, avgCost=0, costSource=\"\", got %+v", allUnavail)
	}
}

func fetchJSONEndpoint[T any](t *testing.T, handler http.HandlerFunc, target string) T {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d", target, rec.Code)
	}
	var out T
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s: %v", target, err)
	}
	return out
}

func assertSummaryCost(t *testing.T, label string, got SummaryResponse, wantRuns int, wantUnavail bool, wantCost float64, wantSource string) {
	t.Helper()
	if got.TotalRuns != wantRuns || got.AvgCostUnavailable != wantUnavail || got.AvgCost != wantCost || got.CostSource != wantSource {
		t.Fatalf("%s: got=%+v wantRuns=%d wantUnavail=%v wantCost=%v wantSource=%q", label, got, wantRuns, wantUnavail, wantCost, wantSource)
	}
}

func TestPersistedProcessRunCostAvailabilityThroughAPI(t *testing.T) {
	dir := t.TempDir()
	ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	measuredUsage := &models.UsageStats{
		InputTokens:  600,
		OutputTokens: 400,
		Turns:        2,
		Provider:     models.UsageProviderCustom,
		ModelMetrics: map[string]models.ModelUsage{
			"gpt-4o": {InputTokens: 600, OutputTokens: 400},
		},
	}
	wantCost, wantSource := pricing.Compute(measuredUsage)
	if wantCost <= 0 || wantSource != pricing.SourceTable {
		t.Fatalf("precondition failed: expected positive table cost for gpt-4o, got cost=%v source=%q", wantCost, wantSource)
	}

	measured := models.EvaluationOutcome{
		RunID:     "run-measured",
		BenchName: "process-bench",
		Timestamp: ts,
		Setup:     models.OutcomeSetup{ModelID: "gpt-4o", RunsPerTest: 1},
		Digest:    models.OutcomeDigest{TotalTests: 1, Succeeded: 1, DurationMs: 500, Usage: measuredUsage},
		EvaluationUsage: &models.EvaluationUsage{
			Sessions: []models.EvaluationSessionUsage{{
				SessionID: "proc-1:s1",
				Usage:     measuredUsage,
			}},
		},
		TestOutcomes: []models.TestOutcome{{
			TestID:      "t1",
			DisplayName: "task-measured",
			Status:      models.StatusPassed,
			Runs: []models.RunResult{{
				RunNumber:     1,
				Status:        models.StatusPassed,
				SessionDigest: models.SessionDigest{Usage: measuredUsage},
			}},
		}},
	}
	unmeasured := models.EvaluationOutcome{
		RunID:     "run-unmeasured",
		BenchName: "process-bench",
		Timestamp: ts.Add(time.Minute),
		Setup:     models.OutcomeSetup{ModelID: "custom-model", RunsPerTest: 1},
		Digest: models.OutcomeDigest{
			TotalTests: 1,
			Succeeded:  1,
			DurationMs: 400,
			Usage:      &models.UsageStats{Provider: models.UsageProviderCustom, TokensUnavailable: true},
		},
		EvaluationUsage: &models.EvaluationUsage{
			Sessions: []models.EvaluationSessionUsage{{
				SessionID: "proc-2:s2",
				Usage:     &models.UsageStats{Provider: models.UsageProviderCustom, TokensUnavailable: true},
			}},
		},
		TestOutcomes: []models.TestOutcome{{
			TestID:      "t1",
			DisplayName: "task-unmeasured",
			Status:      models.StatusPassed,
			Runs: []models.RunResult{{
				RunNumber:                1,
				Status:                   models.StatusPassed,
				UsageEvidenceUnavailable: true,
				TurnEvidenceUnavailable:  true,
				SessionDigest: models.SessionDigest{
					Usage: &models.UsageStats{Provider: models.UsageProviderCustom, TokensUnavailable: true},
				},
			}},
		}},
	}

	writeOutcomeFile(t, filepath.Join(dir, "run-measured.json"), measured)
	writeOutcomeFile(t, filepath.Join(dir, "run-unmeasured.json"), unmeasured)

	h := NewHandlers(NewFileStore(dir))

	gotMeasured := fetchJSONEndpoint[RunDetail](t, h.HandleRunDetail, "/api/runs/run-measured")
	if gotMeasured.CostUnavailable || gotMeasured.Cost != wantCost || gotMeasured.CostSource != wantSource {
		t.Fatalf("unexpected measured run detail cost: got=%+v wantCost=%v wantSource=%q", gotMeasured.RunSummary, wantCost, wantSource)
	}

	gotUnmeasured := fetchJSONEndpoint[RunDetail](t, h.HandleRunDetail, "/api/runs/run-unmeasured")
	if !gotUnmeasured.CostUnavailable || gotUnmeasured.Cost != 0 || gotUnmeasured.CostSource != "" || !gotUnmeasured.TokensUnavailable {
		t.Fatalf("unexpected unmeasured run detail cost: got=%+v", gotUnmeasured.RunSummary)
	}

	gotSummary := fetchJSONEndpoint[SummaryResponse](t, h.HandleSummary, "/api/summary")
	assertSummaryCost(t, "FileStore /api/summary", gotSummary, 2, false, wantCost, wantSource)

	adapterSummary, err := NewStorageAdapter(storage.NewLocalStore(dir), "local").Summary()
	if err != nil {
		t.Fatalf("StorageAdapter.Summary: %v", err)
	}
	assertSummaryCost(t, "StorageAdapter.Summary", *adapterSummary, 2, false, wantCost, wantSource)

	unavailDir := t.TempDir()
	writeOutcomeFile(t, filepath.Join(unavailDir, "run-unmeasured.json"), unmeasured)
	unavailHandlers := NewHandlers(NewFileStore(unavailDir))
	allUnavailSummary := fetchJSONEndpoint[SummaryResponse](t, unavailHandlers.HandleSummary, "/api/summary")
	assertSummaryCost(t, "FileStore all-unavailable /api/summary", allUnavailSummary, 1, true, 0, "")

	adapterAllUnavail, err := NewStorageAdapter(storage.NewLocalStore(unavailDir), "local").Summary()
	if err != nil {
		t.Fatalf("StorageAdapter.Summary (all unavailable): %v", err)
	}
	assertSummaryCost(t, "StorageAdapter all-unavailable", *adapterAllUnavail, 1, true, 0, "")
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

	if got := detail.Tasks[0].Prompt; got != "Legacy prompt from transcript" {
		t.Fatalf("expected transcript fallback prompt, got %q", got)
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
