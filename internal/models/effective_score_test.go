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
