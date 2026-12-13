package webapi

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

// TestOutcomeToDetailSurfacesPartialGraderResults covers #1114: completed
// results retained after a later grader error are exposed separately from the
// scored graderResults, and the field is omitted when no partial evidence exists.
func TestOutcomeToDetailSurfacesPartialGraderResults(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "grader-error",
				Status:      models.StatusError,
				Stats:       &models.TestStats{},
				Runs: []models.RunResult{{
					Status:   models.StatusError,
					ErrorMsg: "running graders: broken",
					PartialValidations: map[string]models.GraderResults{
						"zeta":  {Name: "zeta", Type: models.GraderKindText, Passed: false, Score: 0, Weight: 1, Feedback: "missing"},
						"alpha": {Name: "alpha", Type: models.GraderKindText, Passed: true, Score: 1, Weight: 1, Feedback: "ok"},
					},
				}},
			},
			{
				DisplayName: "complete",
				Status:      models.StatusPassed,
				Runs: []models.RunResult{{
					Status:      models.StatusPassed,
					Validations: map[string]models.GraderResults{"alpha": {Name: "alpha", Passed: true, Score: 1}},
				}},
			},
		},
	}

	detail := outcomeToDetail(outcome)
	require.Len(t, detail.Tasks, 2)
	errored := detail.Tasks[0]
	require.Empty(t, errored.GraderResults, "partial results must not appear as scored graders")
	require.Zero(t, errored.Score)
	require.Equal(t, []GraderResult{
		{Name: "alpha", Type: string(models.GraderKindText), Passed: true, Score: 1, Weight: 1, Message: "ok"},
		{Name: "zeta", Type: string(models.GraderKindText), Passed: false, Score: 0, Weight: 1, Message: "missing"},
	}, errored.PartialGraderResults)

	complete, err := json.Marshal(detail.Tasks[1])
	require.NoError(t, err)
	require.NotContains(t, string(complete), "partialGraderResults")
}
