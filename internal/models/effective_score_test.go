package models

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOutcomeDigest_EffectiveScore(t *testing.T) {
	t.Run("in-memory weighted takes precedence", func(t *testing.T) {
		d := OutcomeDigest{AggregateScore: 0.50, WeightedScore: 0.75}
		require.InDelta(t, 0.75, d.EffectiveScore(), 1e-9)
	})

	t.Run("in-memory falls back when WeightedScore omitted", func(t *testing.T) {
		d := OutcomeDigest{AggregateScore: 0.87}
		require.InDelta(t, 0.87, d.EffectiveScore(), 1e-9)
	})

	t.Run("in-memory both zero", func(t *testing.T) {
		d := OutcomeDigest{}
		require.Equal(t, 0.0, d.EffectiveScore())
	})

	t.Run("decoded JSON with weighted_score uses recorded value including zero", func(t *testing.T) {
		raw := []byte(`{"eval_id":"e","skill":"s","eval_name":"n","timestamp":"2026-01-01T00:00:00Z","config":{"trials_per_task":1,"timeout_seconds":10,"executor":"mock","model":"m"},"summary":{"total_tests":1,"succeeded":0,"failed":1,"aggregate_score":0.5,"weighted_score":0.75},"tasks":[{"id":"t","name":"T","status":"failed","runs":[],"stats":{"avg_score":0.5,"avg_weighted_score":0.75}}]}`)
		outcome, err := ParseEvaluationOutcome(raw, "results.json")
		require.NoError(t, err)
		require.InDelta(t, 0.75, outcome.Digest.EffectiveScore(), 1e-9)
		require.InDelta(t, 0.75, outcome.TestOutcomes[0].Stats.EffectiveScore(), 1e-9)

		zeroRaw := []byte(`{"eval_id":"e","skill":"s","eval_name":"n","timestamp":"2026-01-01T00:00:00Z","config":{"trials_per_task":1,"timeout_seconds":10,"executor":"mock","model":"m"},"summary":{"total_tests":1,"succeeded":0,"failed":1,"aggregate_score":0.5,"weighted_score":0},"tasks":[{"id":"t","name":"T","status":"failed","runs":[],"stats":{"avg_score":0.5,"avg_weighted_score":0}}]}`)
		zeroOutcome, err := ParseEvaluationOutcome(zeroRaw, "results.json")
		require.NoError(t, err)
		require.Equal(t, 0.0, zeroOutcome.Digest.EffectiveScore())
		require.Equal(t, 0.0, zeroOutcome.TestOutcomes[0].Stats.EffectiveScore())
	})

	t.Run("decoded legacy JSON without weighted_score falls back to aggregate_score", func(t *testing.T) {
		raw := []byte(`{"eval_id":"e","skill":"s","eval_name":"n","timestamp":"2026-01-01T00:00:00Z","config":{"trials_per_task":1,"timeout_seconds":10,"executor":"mock","model":"m"},"summary":{"total_tests":1,"succeeded":1,"failed":0,"aggregate_score":0.82},"tasks":[{"id":"t","name":"T","status":"passed","runs":[],"stats":{"avg_score":0.82}}]}`)
		outcome, err := ParseEvaluationOutcome(raw, "results.json")
		require.NoError(t, err)
		require.InDelta(t, 0.82, outcome.Digest.EffectiveScore(), 1e-9)
		require.InDelta(t, 0.82, outcome.TestOutcomes[0].Stats.EffectiveScore(), 1e-9)
	})
}

func TestTestStats_EffectiveScore(t *testing.T) {
	require.InDelta(t, 0.75, (TestStats{AvgScore: 0.50, AvgWeightedScore: 0.75}).EffectiveScore(), 1e-9)
	require.InDelta(t, 0.65, (TestStats{AvgScore: 0.65}).EffectiveScore(), 1e-9)
	require.Equal(t, 0.0, (TestStats{}).EffectiveScore())
}
