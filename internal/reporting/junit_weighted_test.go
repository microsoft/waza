package reporting

import (
	"testing"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestConvertToJUnit_UsesWeightedScore(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		BenchName:   "weight-min",
		SkillTested: "weight-min",
		Timestamp:   time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC),
		Setup:       models.OutcomeSetup{ModelID: "mock", EngineType: "mock"},
		Digest: models.OutcomeDigest{
			TotalTests:     1,
			Failed:         1,
			AggregateScore: 0.50,
			WeightedScore:  0.75,
			DurationMs:     100,
		},
		TestOutcomes: []models.TestOutcome{
			{
				TestID:      "weighted",
				DisplayName: "Weighted task",
				Status:      models.StatusFailed,
				Stats: &models.TestStats{
					AvgScore:         0.50,
					AvgWeightedScore: 0.75,
					AvgDurationMs:    100,
				},
				Runs: []models.RunResult{
					{
						RunNumber: 1,
						Status:    models.StatusFailed,
						Validations: map[string]models.GraderResults{
							"keep":    {Name: "keep", Score: 1.0, Passed: true, Weight: 3.0},
							"missing": {Name: "missing", Score: 0.0, Passed: false, Weight: 1.0, Feedback: "missing text"},
						},
					},
				},
			},
		},
	}

	suites := ConvertToJUnit(outcome)
	require.Len(t, suites.TestSuites, 1)

	var scoreProp string
	for _, p := range suites.TestSuites[0].Properties {
		if p.Name == "score" {
			scoreProp = p.Value
		}
	}
	require.Equal(t, "0.7500", scoreProp)
	require.Len(t, suites.TestSuites[0].TestCases, 1)
	require.NotNil(t, suites.TestSuites[0].TestCases[0].Failure)
	require.Equal(t, "Weighted task: score=0.75", suites.TestSuites[0].TestCases[0].Failure.Message)
}
