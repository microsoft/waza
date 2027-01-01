package main

import (
	"bytes"
	"testing"

	"github.com/microsoft/waza/internal/models"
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

	// Persisted min/max stay unweighted, as the producer writes them.
	var console bytes.Buffer
	require.NoError(t, printSummary(&console, outcomeA))
	require.Contains(t, console.String(), "Aggregate Score: 0.75")
	require.Contains(t, console.String(), "avg=0.75  min=0.50  max=0.50")

	table := captureStdout(t, func() { printModelComparison([]modelResult{{modelID: "model-b", outcome: outcomeB}}) })
	require.Regexp(t, `(?m)^model-b +0\.90 `, table)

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

	// Flaky task summary uses weighted EffectiveScore alongside weighted CI.
	st := outcomeA.TestOutcomes[0].Stats
	st.Flaky, st.FlakinessPercent, st.StdDevScore, st.CI95Lo, st.CI95Hi = true, 50.0, 0.10, 0.65, 0.85
	var flakyOut bytes.Buffer
	require.NoError(t, printSummary(&flakyOut, outcomeA))
	require.Contains(t, flakyOut.String(), "score=0.75±0.10  CI95=[0.65, 0.85]")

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
