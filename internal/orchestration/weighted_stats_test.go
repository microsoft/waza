package orchestration

import (
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

// Persisted min/max/std, digest spread and group averages keep their
// unweighted meaning; grader weights reach only weighted_score,
// avg_weighted_score and the bootstrap intervals.
func TestPersistedScoreStatsStayUnweighted(t *testing.T) {
	makeRun := func(num int, secondScore float64) models.RunResult {
		return models.RunResult{
			RunNumber: num, Status: models.StatusFailed,
			Validations: map[string]models.GraderResults{
				"keep":   {Name: "keep", Score: 1.0, Passed: true, Weight: 3.0},
				"second": {Name: "second", Score: secondScore, Passed: secondScore == 1, Weight: 1.0},
			},
		}
	}
	runs := []models.RunResult{makeRun(1, 0), makeRun(2, 1)}
	stats := ComputeTestStats(runs)
	require.InDelta(t, 0.75, stats.AvgScore, 1e-9)
	require.InDelta(t, 0.875, stats.AvgWeightedScore, 1e-9)
	require.InDelta(t, 0.875, stats.EffectiveScore(), 1e-9)
	require.InDelta(t, 0.5, stats.MinScore, 1e-9)
	require.InDelta(t, 1.0, stats.MaxScore, 1e-9)
	require.InDelta(t, 0.25, stats.StdDevScore, 1e-9)

	digest := BuildDigest([]models.TestOutcome{{TestID: "weighted", Group: "core", Status: models.StatusFailed, Runs: runs, Stats: stats}}, 100, 2)
	require.InDelta(t, 0.75, digest.AggregateScore, 1e-9)
	require.InDelta(t, 0.875, digest.WeightedScore, 1e-9)
	require.InDelta(t, 0.875, digest.EffectiveScore(), 1e-9)
	require.InDelta(t, 0.75, digest.MinScore, 1e-9)
	require.InDelta(t, 0.75, digest.MaxScore, 1e-9)
	require.InDelta(t, 0.75, digest.Groups[0].AvgScore, 1e-9)

	// Session-log task_complete events carry the same effective task score.
	require.Equal(t, stats.EffectiveScore(), testOutcomeDetails(&models.TestOutcome{Stats: stats})["score"])
}
