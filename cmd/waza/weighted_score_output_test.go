package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/storage"
	"github.com/stretchr/testify/require"
)

func weightedOutcomeFixture(modelID string, unweighted, weighted float64) *models.EvaluationOutcome {
	return &models.EvaluationOutcome{
		BenchName: "weight-min",
		Setup:     models.OutcomeSetup{ModelID: modelID},
		Digest:    models.OutcomeDigest{TotalTests: 1, Failed: 1, AggregateScore: unweighted, WeightedScore: weighted, MinScore: unweighted, MaxScore: unweighted, DurationMs: 120},
		TestOutcomes: []models.TestOutcome{{
			TestID: "weighted", DisplayName: "Weighted task", Status: models.StatusFailed,
			Stats: &models.TestStats{AvgScore: unweighted, AvgWeightedScore: weighted, MinScore: unweighted, MaxScore: unweighted, AvgDurationMs: 120},
		}},
	}
}

func TestWeightedScoreReportingAcrossConsolePRAndCompare(t *testing.T) {
	outcomeA := weightedOutcomeFixture("model-a", 0.50, 0.75)
	outcomeB := weightedOutcomeFixture("model-b", 0.50, 0.90)

	// Without runs a weighted task spread can't be recomputed, so it is n/a
	// rather than the persisted unweighted min/max.
	var console bytes.Buffer
	require.NoError(t, printSummary(&console, outcomeA))
	require.Contains(t, console.String(), "Aggregate Score: 0.75")
	require.Contains(t, console.String(), "avg=0.75  min=n/a  max=n/a  stddev=n/a")

	table := captureStdout(t, func() { printModelComparison([]modelResult{{modelID: "model-b", outcome: outcomeB}}) })
	require.Regexp(t, `(?m)^model-b +0\.90 `, table)
	skills := captureStdout(t, func() {
		printSkillRunSummary([]skillRunResult{{skillName: "weighted-skill", outcomes: []modelResult{{outcome: outcomeA}}}})
	})
	require.Regexp(t, `(?m)^weighted-skill +.* 0\.0% +0\.75 *$`, skills)

	comment := FormatGitHubComment(outcomeA)
	require.Contains(t, comment, "**Score:** 0.75")
	require.Contains(t, comment, "| Weighted task | 0.75 |")

	// Tasks without stats fall back to their runs on the digest's score basis.
	for summary, want := range map[string]string{"": "0.50", `,"weighted_score":0.75`: "0.75"} {
		raw := `{"summary":{"aggregate_score":0.5` + summary + `},"tasks":[{"id":"t","display_name":"No stats","status":"failed","runs":[{"status":"failed","validations":{"keep":{"score":1,"weight":3},"miss":{"score":0,"weight":1}}}]}]}`
		outcome, err := models.ParseEvaluationOutcome([]byte(raw), "fallback.json")
		require.NoError(t, err)
		require.Contains(t, FormatGitHubComment(outcome), "| No stats | "+want+" |", summary)
	}

	report := buildComparisonReport([]string{"a.json", "b.json"}, []*models.EvaluationOutcome{outcomeA, outcomeB})
	require.Equal(t, models.ScoreBasisWeighted, report.ScoreBasis)
	require.Equal(t, []float64{0.75, 0.90}, report.AggScores)
	require.InDelta(t, 0.15, report.AggScoreDelta, 1e-9)
	require.InDelta(t, 0.75, *report.TaskDeltas[0].Scores[0], 1e-9)
	require.InDelta(t, 0.90, *report.TaskDeltas[0].Scores[1], 1e-9)

	// One basis per comparison: any file missing a weighted suite or task score
	// moves suite and task scores together to the unweighted basis.
	parse := func(name, summary, stats string) *models.EvaluationOutcome {
		raw := `{"eval_id":"e","skill":"s","eval_name":"n","timestamp":"2026-01-01T00:00:00Z","config":{"trials_per_task":1,"timeout_seconds":10,"executor":"mock","model":"` + name + `"},"summary":{"total_tests":1,"succeeded":0,"failed":1,"aggregate_score":0.50` + summary + `},"tasks":[{"id":"weighted","name":"Weighted task","status":"failed","runs":[],"stats":{"avg_score":0.50,"pass_rate":0` + stats + `}}]}`
		outcome, err := models.ParseEvaluationOutcome([]byte(raw), name+".json")
		require.NoError(t, err)
		return outcome
	}
	current := parse("current", `,"weighted_score":0.75`, `,"avg_weighted_score":0.75`)
	for name, other := range map[string]*models.EvaluationOutcome{
		"legacy":     parse("legacy", "", ""),
		"suite only": parse("suite-only", `,"weighted_score":0.90`, ""),
		"task only":  parse("task-only", "", `,"avg_weighted_score":0.90`),
	} {
		mixed := buildComparisonReport([]string{"other.json", "current.json"}, []*models.EvaluationOutcome{other, current})
		require.Equal(t, models.ScoreBasisUnweighted, mixed.ScoreBasis, name)
		require.Equal(t, []float64{0.50, 0.50}, mixed.AggScores, name)
		require.Equal(t, floatPtrs(0.50, 0.50), mixed.TaskDeltas[0].Scores, name)
		require.InDelta(t, 0.0, *mixed.TaskDeltas[0].ScoreDelta, 1e-9, name)
	}

	// A recorded weighted zero stays zero after loading.
	zero := parse("zero", `,"weighted_score":0`, `,"avg_weighted_score":0`)
	zeroReport := buildComparisonReport([]string{"zero.json", "current.json"}, []*models.EvaluationOutcome{zero, current})
	require.Equal(t, models.ScoreBasisWeighted, zeroReport.ScoreBasis)
	require.Equal(t, []float64{0, 0.75}, zeroReport.AggScores)
	require.Equal(t, floatPtrs(0, 0.75), zeroReport.TaskDeltas[0].Scores)
}

// Spreads share the basis of the score beside them. Persisted min/max/std are
// unweighted, so weighted spreads come from the runs; legacy artifacts keep
// their persisted spread.
func TestWeightedScoreSpreadDisplay(t *testing.T) {
	run := func(heavy float64) models.RunResult {
		status := models.StatusFailed
		if heavy == 1 {
			status = models.StatusPassed
		}
		return models.RunResult{Status: status, Validations: map[string]models.GraderResults{
			"heavy": {Name: "heavy", Score: heavy, Weight: 4, Passed: heavy == 1},
			"light": {Name: "light", Score: 1, Weight: 1, Passed: true},
		}}
	}
	// Runs score 1.0 and 0.2 weighted, 1.0 and 0.5 unweighted.
	outcome := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			TotalTests: 2, Failed: 2, AggregateScore: 0.475, WeightedScore: 0.5, MinScore: 0.2, MaxScore: 0.75, StdDev: 0.275,
			Groups: []models.GroupStats{{Name: "g", Total: 2, AvgScore: 0.475}},
		},
		TestOutcomes: []models.TestOutcome{
			{DisplayName: "spread", Group: "g", Status: models.StatusFailed, Runs: []models.RunResult{run(1), run(0)},
				Stats: &models.TestStats{
					PassRate: 0.5, PassedRuns: 1, FailedRuns: 1, TotalRuns: 2, AvgScore: 0.75, AvgWeightedScore: 0.6,
					MinScore: 0.5, MaxScore: 1, StdDevScore: 0.25, Flaky: true, FlakinessPercent: 50, CI95Lo: 0.2, CI95Hi: 1,
				}},
			{DisplayName: "no runs", Group: "g", Status: models.StatusFailed,
				Stats: &models.TestStats{AvgScore: 0.2, AvgWeightedScore: 0.4, MinScore: 0.2, MaxScore: 0.2}},
		},
	}
	var console bytes.Buffer
	require.NoError(t, printSummary(&console, outcome))
	for _, want := range []string{
		"Aggregate Score: 0.50\nMin Score:      0.40\nMax Score:      0.60\nStd Dev:        0.1000\n",
		"(0%)  avg: 0.50\n",
		"avg=0.60  min=0.20  max=1.00  stddev=0.4000",
		"avg=0.40  min=n/a  max=n/a  stddev=n/a",
		"score=0.60±0.40  CI95=[0.20, 1.00]",
	} {
		require.Contains(t, console.String(), want)
	}
	comment := FormatGitHubComment(outcome)
	require.Contains(t, comment, "- **Score Range:** 0.40 - 0.60 (σ=0.1000)\n")
	require.Contains(t, comment, "- **spread**: 50% pass rate, score=0.60±0.40\n")

	outcome.TestOutcomes = nil
	require.Contains(t, FormatGitHubComment(outcome), "- **Score Range:** n/a - n/a (σ=n/a)\n")

	legacy, err := models.ParseEvaluationOutcome([]byte(`{"summary":{"total_tests":1,"failed":1,"aggregate_score":0.35,"min_score":0.2,"max_score":0.5,"std_dev":0.15,"groups":[{"name":"g","passed":0,"total":1,"avg_score":0.35}]},"tasks":[{"id":"t","display_name":"legacy","status":"failed","group":"g","stats":{"avg_score":0.2,"min_score":0.1,"max_score":0.3,"std_dev_score":0.1,"pass_rate":0.5,"flaky":true}}]}`), "legacy.json")
	require.NoError(t, err)
	console.Reset()
	require.NoError(t, printSummary(&console, legacy))
	for _, want := range []string{
		"Aggregate Score: 0.35\nMin Score:      0.20\nMax Score:      0.50\nStd Dev:        0.1500\n",
		"(0%)  avg: 0.35\n",
		"avg=0.20  min=0.10  max=0.30  stddev=0.1000",
		"score=0.20±0.10",
	} {
		require.Contains(t, console.String(), want)
	}

	mixed, err := models.ParseEvaluationOutcome([]byte(`{"summary":{"total_tests":1,"failed":1,"aggregate_score":0.35,"weighted_score":0.35,"min_score":0.2,"max_score":0.5,"std_dev":0.15,"groups":[{"name":"g","passed":0,"total":1,"avg_score":0.35}]},"tasks":[{"test_id":"t","display_name":"mixed","status":"failed","group":"g","stats":{"avg_score":0.2,"pass_rate":0.5}}]}`), "mixed.json")
	require.NoError(t, err)
	console.Reset()
	require.NoError(t, printSummary(&console, mixed))
	require.Contains(t, console.String(), "Min Score:      n/a\nMax Score:      n/a\nStd Dev:        n/a\n")
	require.Contains(t, console.String(), "(0%)  avg: n/a\n")
}

// results compare prints both scores, not pass rates, on one basis in the
// table and JSON, and falls back to unweighted when a run lacks weighted scores.
func TestResultsCompareScoreLineUsesOneBasis(t *testing.T) {
	t.Chdir(t.TempDir())
	writeProjectConfigTestFile(t, ".waza.yaml", "storage:\n  provider: local\n  enabled: true\npaths:\n  results: results\n")
	store := storage.NewLocalStore("results")
	for id, weighted := range map[string]float64{"run-a": 0.75, "run-b": 0.90} {
		outcome := weightedOutcomeFixture("m", 0.50, weighted)
		outcome.RunID = id
		require.NoError(t, store.Upload(context.Background(), outcome))
	}
	compare := func(table string, basis string, score1, score2 float64) {
		t.Helper()
		for _, format := range []string{"table", "json"} {
			cmd := newResultsCompareCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"run-a", "run-b", "--format", format})
			require.NoError(t, cmd.Execute())
			if format == "table" {
				require.Contains(t, out.String(), table)
				continue
			}
			var report map[string]any
			require.NoError(t, json.Unmarshal(out.Bytes(), &report))
			require.Equal(t, []any{basis, score1, score2}, []any{report["ScoreBasis"], report["Score1"], report["Score2"]})
		}
	}
	compare("  Score:     0.750 → 0.900 (\033[32m+0.150, weighted)\n", "weighted", 0.75, 0.90)

	path := filepath.Join("results", "run-a.json")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	summary, ok := doc["summary"].(map[string]any)
	require.True(t, ok)
	delete(summary, "weighted_score")
	raw, err = json.Marshal(doc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	compare("  Score:     0.500 → 0.500 (0.000, unweighted)\n", "unweighted", 0.50, 0.50)
}
