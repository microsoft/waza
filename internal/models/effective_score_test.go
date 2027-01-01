package models

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/testutil"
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
// counterparts: tasks without stats or runs count as 0 in the suite spread
// and are skipped by the group mean; a digest group without tasks has no score.
func TestEffectiveScoreSpreadEdges(t *testing.T) {
	outcome := EvaluationOutcome{
		Digest: OutcomeDigest{TotalTests: 3, WeightedScore: 0.4, Groups: []GroupStats{{Name: "g", Total: 2, AvgScore: 0.1}, {Name: "empty", Total: 1, AvgScore: 0.1}, {Name: "no tasks", Total: 1, AvgScore: 0.1}}},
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
	require.Equal(t, map[string]float64{"g": 0.8, "empty": 0}, outcome.EffectiveGroupScores())

	_, ok = outcome.TestOutcomes[1].EffectiveScoreSpread()
	require.False(t, ok, "a task without stats has no spread")
	_, ok = outcome.TestOutcomes[0].EffectiveScoreSpread()
	require.False(t, ok, "a weighted task without runs has no recomputable spread")
	outcome.TestOutcomes = nil
	_, ok = outcome.EffectiveScoreSpread()
	require.False(t, ok, "a weighted suite without tasks has no recomputable spread")
}

// A weighted spread uses only complete runs and recorded or reconstructible
// weighted task means.
func TestEffectiveScoreSpreadRequiresWeightedEvidence(t *testing.T) {
	run := func(score float64) RunResult {
		return RunResult{Validations: map[string]GraderResults{"g": {Score: score, Weight: 1}}}
	}
	task := TestOutcome{Stats: &TestStats{TotalRuns: 2, AvgWeightedScore: 0.6}, Runs: []RunResult{run(1)}}
	_, ok := task.EffectiveScoreSpread()
	require.False(t, ok, "a run list shorter than total_runs has no spread")
	task.Runs = append(task.Runs, run(0.2))
	spread, ok := task.EffectiveScoreSpread()
	require.True(t, ok)
	require.Equal(t, [2]float64{0.2, 1}, [2]float64{spread.Min, spread.Max})
	require.InDelta(t, 0.4, spread.StdDev, 1e-12)

	legacy, err := LoadEvaluationOutcome(testutil.RepoFile(t, "internal", "testdata", "compatibility", "v1", "results-1.0.json"))
	require.NoError(t, err)
	require.Nil(t, legacy.TestOutcomes[0].Stats, "fixture task must lack stats")
	spread, ok = legacy.EffectiveScoreSpread()
	require.True(t, ok)
	require.Equal(t, ScoreSpread{Min: 1, Max: 1}, spread, "a task without stats is scored from its runs")

	mixed, err := ParseEvaluationOutcome([]byte(`{"summary":{"total_tests":2,"weighted_score":0.5,"groups":[{"name":"g","total":1,"avg_score":0.5},{"name":"h","total":1,"avg_score":0.3}]},
		"tasks":[{"test_id":"a","group":"g","stats":{"avg_score":0.5}},{"test_id":"b","group":"h","stats":{"avg_score":0.3,"avg_weighted_score":0.9}}]}`), "mixed.json")
	require.NoError(t, err)
	_, ok = mixed.EffectiveScoreSpread()
	require.False(t, ok, "a task without a recorded weighted mean makes the suite spread unavailable")
	require.Equal(t, map[string]float64{"h": 0.9}, mixed.EffectiveGroupScores())

	partial := legacy
	partial.Digest.TotalTests = 2
	partial.TestOutcomes[0].Group = "g"
	partial.Digest.Groups = []GroupStats{{Name: "g", Total: 2}}
	_, ok = partial.EffectiveScoreSpread()
	require.False(t, ok, "a task list shorter than total_tests has no suite spread")
	require.Empty(t, partial.EffectiveGroupScores(), "a group missing recorded tasks has no score")
	partial.Digest.Groups[0].Total = 1
	require.Equal(t, map[string]float64{"g": 1}, partial.EffectiveGroupScores())
}
