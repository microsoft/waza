package main

import (
	"bytes"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestWeightedScoreReportingAcrossConsolePRAndCompare(t *testing.T) {
	outcomeA := &models.EvaluationOutcome{
		BenchName: "weight-min",
		Setup:     models.OutcomeSetup{ModelID: "model-a"},
		Digest: models.OutcomeDigest{
			TotalTests:     1,
			Failed:         1,
			AggregateScore: 0.50,
			WeightedScore:  0.75,
			MinScore:       0.75,
			MaxScore:       0.75,
			DurationMs:     120,
		},
		TestOutcomes: []models.TestOutcome{
			{
				TestID:      "weighted",
				DisplayName: "Weighted task",
				Status:      models.StatusFailed,
				Stats: &models.TestStats{
					PassRate:         0.0,
					AvgScore:         0.50,
					AvgWeightedScore: 0.75,
					MinScore:         0.75,
					MaxScore:         0.75,
					AvgDurationMs:    120,
				},
				Runs: []models.RunResult{
					{
						RunNumber: 1,
						Status:    models.StatusFailed,
						Validations: map[string]models.GraderResults{
							"keep":    {Name: "keep", Score: 1.0, Passed: true, Weight: 3.0},
							"missing": {Name: "missing", Score: 0.0, Passed: false, Weight: 1.0},
						},
					},
				},
			},
		},
	}

	var console bytes.Buffer
	require.NoError(t, printSummary(&console, outcomeA))
	require.Contains(t, console.String(), "Aggregate Score: 0.75")
	require.Contains(t, console.String(), "avg=0.75  min=0.75  max=0.75")

	comment := FormatGitHubComment(outcomeA)
	require.Contains(t, comment, "**Score:** 0.75")
	require.Contains(t, comment, "| Weighted task | 0.75 |")

	outcomeB := &models.EvaluationOutcome{
		BenchName: "weight-min",
		Setup:     models.OutcomeSetup{ModelID: "model-b"},
		Digest: models.OutcomeDigest{
			TotalTests:     1,
			Failed:         1,
			AggregateScore: 0.50,
			WeightedScore:  0.90,
			MinScore:       0.90,
			MaxScore:       0.90,
			DurationMs:     120,
		},
		TestOutcomes: []models.TestOutcome{
			{
				TestID:      "weighted",
				DisplayName: "Weighted task",
				Status:      models.StatusFailed,
				Stats: &models.TestStats{
					PassRate:         0.0,
					AvgScore:         0.50,
					AvgWeightedScore: 0.90,
					MinScore:         0.90,
					MaxScore:         0.90,
					AvgDurationMs:    120,
				},
			},
		},
	}

	report := buildComparisonReport([]string{"a.json", "b.json"}, []*models.EvaluationOutcome{outcomeA, outcomeB})
	require.Equal(t, []float64{0.75, 0.90}, report.AggScores)
	require.InDelta(t, 0.15, report.AggScoreDelta, 1e-9)
	require.Len(t, report.TaskDeltas, 1)
	require.NotNil(t, report.TaskDeltas[0].Scores[0])
	require.NotNil(t, report.TaskDeltas[0].Scores[1])
	require.InDelta(t, 0.75, *report.TaskDeltas[0].Scores[0], 1e-9)
	require.InDelta(t, 0.90, *report.TaskDeltas[0].Scores[1], 1e-9)
}
