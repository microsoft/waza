package orchestration

import (
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestWeightedStatsAndDigestAlignment(t *testing.T) {
	makeRun := func(num int) models.RunResult {
		return models.RunResult{
			RunNumber: num,
			Status:    models.StatusFailed,
			Validations: map[string]models.GraderResults{
				"keep":    {Name: "keep", Score: 1.0, Passed: true, Weight: 3.0},
				"missing": {Name: "missing", Score: 0.0, Passed: false, Weight: 1.0},
			},
		}
	}

	runs := []models.RunResult{makeRun(1), makeRun(2)}
	stats := ComputeTestStats(runs)
	require.NotNil(t, stats)

	// Unweighted avg_score stays 0.50 for backward-compatible JSON schema;
	// weighted statistics and range/CI metrics align on 0.75.
	require.InDelta(t, 0.50, stats.AvgScore, 1e-9)
	require.InDelta(t, 0.75, stats.AvgWeightedScore, 1e-9)
	require.InDelta(t, 0.75, stats.EffectiveScore(), 1e-9)
	require.InDelta(t, 0.75, stats.MinScore, 1e-9)
	require.InDelta(t, 0.75, stats.MaxScore, 1e-9)
	require.InDelta(t, 0.75, stats.CI95Lo, 1e-9)
	require.InDelta(t, 0.75, stats.CI95Hi, 1e-9)

	outcomes := []models.TestOutcome{
		{
			TestID:      "weighted",
			DisplayName: "Weighted task",
			Group:       "core",
			Status:      models.StatusFailed,
			Runs:        runs,
			Stats:       stats,
		},
	}
	digest := BuildDigest(outcomes, 100, 2)
	require.InDelta(t, 0.50, digest.AggregateScore, 1e-9)
	require.InDelta(t, 0.75, digest.WeightedScore, 1e-9)
	require.InDelta(t, 0.75, digest.EffectiveScore(), 1e-9)
	require.InDelta(t, 0.75, digest.MinScore, 1e-9)
	require.InDelta(t, 0.75, digest.MaxScore, 1e-9)
	require.Len(t, digest.Groups, 1)
	require.InDelta(t, 0.75, digest.Groups[0].AvgScore, 1e-9)
}
