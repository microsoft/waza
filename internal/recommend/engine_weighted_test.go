package recommend

import (
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestRecommend_UsesWeightedScore(t *testing.T) {
	engine := NewEngine()
	results := []ModelInput{
		{
			ModelID: "model-weighted-better",
			Outcome: &models.EvaluationOutcome{
				Digest: models.OutcomeDigest{
					AggregateScore: 0.50,
					WeightedScore:  0.80,
					SuccessRate:    0.50,
					StdDev:         0.0,
					DurationMs:     1000,
				},
			},
		},
		{
			ModelID: "model-weighted-worse",
			Outcome: &models.EvaluationOutcome{
				Digest: models.OutcomeDigest{
					AggregateScore: 0.50,
					WeightedScore:  0.25,
					SuccessRate:    0.50,
					StdDev:         0.0,
					DurationMs:     1000,
				},
			},
		},
	}

	rec := engine.Recommend(results)
	require.NotNil(t, rec)
	require.Equal(t, "model-weighted-better", rec.RecommendedModel)
	require.Contains(t, rec.Reason, "Highest aggregate score: 0.80")
}
