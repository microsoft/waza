package models

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// An effective score must not change when its artifact is saved and reloaded,
// including a recorded weighted zero next to a nonzero unweighted score.
func TestEffectiveScore_SaveLoadParity(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		want        float64
	}{
		{"legacy omitted", "", 0.5},
		{"null", "null", 0.5},
		{"explicit zero", "0", 0},
		{"recorded", "0.75", 0.75},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suite, task := "", ""
			if tc.field != "" {
				suite, task = `,"weighted_score":`+tc.field, `,"avg_weighted_score":`+tc.field
			}
			data := []byte(`{"summary":{"aggregate_score":0.5` + suite + `},"tasks":[{"id":"t","stats":{"avg_score":0.5` + task + `}}]}`)
			for cycle := 1; cycle <= 2; cycle++ {
				outcome, err := ParseEvaluationOutcome(data, "parity.json")
				require.NoError(t, err)
				require.Equal(t, tc.want, outcome.Digest.EffectiveScore(), "cycle %d", cycle)
				require.Equal(t, tc.want, outcome.TestOutcomes[0].Stats.EffectiveScore(), "cycle %d", cycle)
				data, err = json.Marshal(outcome)
				require.NoError(t, err)
			}
		})
	}

	for _, weighted := range []float64{0, 0.75} {
		written := EvaluationOutcome{
			Digest:       OutcomeDigest{AggregateScore: 0.5, WeightedScore: weighted},
			TestOutcomes: []TestOutcome{{TestID: "t", Stats: &TestStats{AvgScore: 0.5, AvgWeightedScore: weighted}}},
		}
		data, err := json.Marshal(written)
		require.NoError(t, err)
		reloaded, err := ParseEvaluationOutcome(data, "written.json")
		require.NoError(t, err)
		require.Equal(t, weighted, written.Digest.EffectiveScore())
		require.Equal(t, written.Digest.EffectiveScore(), reloaded.Digest.EffectiveScore())
		require.Equal(t, written.TestOutcomes[0].Stats.EffectiveScore(), reloaded.TestOutcomes[0].Stats.EffectiveScore())
	}
}

// Weighted spreads and group scores follow their persisted unweighted
// counterparts: tasks without stats count as 0 in the suite spread and are
// skipped by the group mean.
func TestEffectiveScoreSpreadEdges(t *testing.T) {
	outcome := EvaluationOutcome{
		Digest: OutcomeDigest{WeightedScore: 0.4},
		TestOutcomes: []TestOutcome{
			{Group: "g", Stats: &TestStats{AvgWeightedScore: 0.8}},
			{Group: "g"},
			{Group: "empty"},
		},
	}
	spread, ok := outcome.EffectiveScoreSpread()
	require.True(t, ok)
	require.Equal(t, 0.0, spread.Min)
	require.Equal(t, 0.8, spread.Max)
	require.InDelta(t, ComputeStdDev([]float64{0.8, 0, 0}), spread.StdDev, 1e-12)
	require.Equal(t, 0.8, outcome.EffectiveGroupScore(GroupStats{Name: "g", AvgScore: 0.1}))
	require.Equal(t, 0.0, outcome.EffectiveGroupScore(GroupStats{Name: "empty", AvgScore: 0.1}))

	_, ok = outcome.TestOutcomes[1].EffectiveScoreSpread()
	require.False(t, ok, "a task without stats has no spread")
	_, ok = outcome.TestOutcomes[0].EffectiveScoreSpread()
	require.False(t, ok, "a weighted task without runs has no recomputable spread")
	outcome.TestOutcomes = nil
	_, ok = outcome.EffectiveScoreSpread()
	require.False(t, ok, "a weighted suite without tasks has no recomputable spread")
}
