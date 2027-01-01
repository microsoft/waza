package reporting

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestOutcome() *models.EvaluationOutcome {
	return &models.EvaluationOutcome{
		RunID:       "run-1",
		SkillTested: "code-explainer",
		BenchName:   "Code Explainer Eval",
		Timestamp:   time.Date(2025, 6, 15, 12, 0, 0, 0, time.UTC),
		Setup: models.OutcomeSetup{
			RunsPerTest: 1,
			ModelID:     "gpt-4o",
			EngineType:  "mock",
			TimeoutSec:  60,
		},
		Digest: models.OutcomeDigest{
			TotalTests:     3,
			Succeeded:      2,
			Failed:         1,
			Errors:         0,
			SuccessRate:    0.67,
			AggregateScore: 0.75,
			WeightedScore:  0.75,
			DurationMs:     3500,
		},
		TestOutcomes: []models.TestOutcome{
			{
				TestID:      "task-1",
				DisplayName: "explain-function",
				Status:      models.StatusPassed,
				Stats:       &models.TestStats{AvgScore: 0.95, AvgWeightedScore: 0.95, AvgDurationMs: 1000},
				Runs: []models.RunResult{
					{
						RunNumber: 1, Status: models.StatusPassed, DurationMs: 1000,
						Validations: map[string]models.GraderResults{
							"text": {Name: "text", Type: "text", Score: 1.0, Passed: true, Feedback: "ok"},
						},
					},
				},
			},
			{
				TestID:      "task-2",
				DisplayName: "explain-class",
				Status:      models.StatusFailed,
				Stats:       &models.TestStats{AvgScore: 0.40, AvgWeightedScore: 0.40, AvgDurationMs: 1500},
				Runs: []models.RunResult{
					{
						RunNumber: 1, Status: models.StatusFailed, DurationMs: 1500,
						Validations: map[string]models.GraderResults{
							"text":     {Name: "text", Type: "text", Score: 0.0, Passed: false, Feedback: "pattern not found"},
							"behavior": {Name: "behavior", Type: "behavior", Score: 0.8, Passed: true, Feedback: "ok"},
						},
					},
				},
			},
			{
				TestID:      "task-3",
				DisplayName: "explain-module",
				Status:      models.StatusPassed,
				Stats:       &models.TestStats{AvgScore: 0.90, AvgWeightedScore: 0.90, AvgDurationMs: 1000},
				Runs: []models.RunResult{
					{
						RunNumber: 1, Status: models.StatusPassed, DurationMs: 1000,
						Validations: map[string]models.GraderResults{
							"code": {Name: "code", Type: "code", Score: 0.9, Passed: true, Feedback: "good"},
						},
					},
				},
			},
		},
	}
}

func TestConvertToJUnit_Structure(t *testing.T) {
	outcome := newTestOutcome()
	suites := ConvertToJUnit(outcome)

	assert.Equal(t, 3, suites.Tests)
	assert.Equal(t, 1, suites.Failures)
	assert.Equal(t, 0, suites.Errors)
	assert.InDelta(t, 3.5, suites.Time, 0.01)

	require.Len(t, suites.TestSuites, 1)
	suite := suites.TestSuites[0]

	assert.Equal(t, "Code Explainer Eval", suite.Name)
	assert.Equal(t, 3, suite.Tests)
	assert.Equal(t, 1, suite.Failures)
	assert.Equal(t, "2025-06-15T12:00:00Z", suite.Timestamp)
	require.Len(t, suite.TestCases, 3)
}

func TestConvertToJUnit_PassedTestCase(t *testing.T) {
	outcome := newTestOutcome()
	suites := ConvertToJUnit(outcome)
	tc := suites.TestSuites[0].TestCases[0]

	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=task-1", tc.Name)
	assert.Equal(t, "code-explainer", tc.Classname)
	assert.InDelta(t, 1.0, tc.Time, 0.01)
	assert.Nil(t, tc.Failure)
	assert.Nil(t, tc.Error)
}

func TestConvertToJUnit_FailedTestCase(t *testing.T) {
	outcome := newTestOutcome()
	suites := ConvertToJUnit(outcome)
	tc := suites.TestSuites[0].TestCases[1]

	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=task-2", tc.Name)
	require.NotNil(t, tc.Failure)
	assert.Equal(t, "GraderFailure", tc.Failure.Type)
	assert.Contains(t, tc.Failure.Message, "score=0.40")
	assert.Contains(t, tc.Failure.Body, "[FAIL] text")
	assert.Contains(t, tc.Failure.Body, "pattern not found")
	// behavior passed, so it should NOT appear in failure body
	assert.NotContains(t, tc.Failure.Body, "[FAIL] behavior")
}

func TestConvertToJUnit_ErrorTestCase(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		BenchName: "err-test",
		Timestamp: time.Now(),
		Digest:    models.OutcomeDigest{TotalTests: 1, Errors: 1, DurationMs: 500},
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "broken-task",
				Status:      models.StatusError,
				Runs: []models.RunResult{
					{Status: models.StatusError, ErrorMsg: "timeout after 60s"},
				},
			},
		},
	}

	suites := ConvertToJUnit(outcome)
	tc := suites.TestSuites[0].TestCases[0]

	assert.Nil(t, tc.Failure)
	require.NotNil(t, tc.Error)
	assert.Equal(t, "ExecutionError", tc.Error.Type)
	assert.Equal(t, "timeout after 60s", tc.Error.Message)
}

func TestConvertToJUnit_SkippedTestCase(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		BenchName: "skip-test",
		Timestamp: time.Now(),
		Digest:    models.OutcomeDigest{TotalTests: 1, Skipped: 1, DurationMs: 500},
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "ungraded-task",
				Status:      models.StatusSkipped,
			},
		},
	}

	suites := ConvertToJUnit(outcome)
	tc := suites.TestSuites[0].TestCases[0]

	assert.Nil(t, tc.Failure)
	assert.Nil(t, tc.Error)
	require.NotNil(t, tc.Skipped)
	assert.Equal(t, "grading skipped", tc.Skipped.Message)
	assert.Equal(t, 1, suites.TestSuites[0].Skipped)
}

func TestConvertToJUnit_Properties(t *testing.T) {
	outcome := newTestOutcome()
	suites := ConvertToJUnit(outcome)
	props := suites.TestSuites[0].Properties

	propMap := make(map[string]string)
	for _, p := range props {
		propMap[p.Name] = p.Value
	}

	assert.Equal(t, "code-explainer", propMap["skill"])
	assert.Equal(t, "gpt-4o", propMap["model"])
	assert.Equal(t, "mock", propMap["engine"])
	assert.Contains(t, propMap["score"], "0.75")
}

func TestConvertToJUnit_EmptyOutcome(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		BenchName: "empty",
		Timestamp: time.Now(),
		Digest:    models.OutcomeDigest{},
	}

	suites := ConvertToJUnit(outcome)
	assert.Equal(t, 0, suites.Tests)
	require.Len(t, suites.TestSuites, 1)
	assert.Empty(t, suites.TestSuites[0].TestCases)
}

func TestWriteJUnitXML_ValidXML(t *testing.T) {
	outcome := newTestOutcome()
	dir := t.TempDir()
	path := filepath.Join(dir, "results.xml")

	err := WriteJUnitXML(outcome, path)
	require.NoError(t, err)

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	content := string(data)
	assert.True(t, strings.HasPrefix(content, "<?xml"))

	// Verify it parses as valid XML
	var parsed JUnitTestSuites
	err = xml.Unmarshal(data, &parsed)
	require.NoError(t, err)
	assert.Equal(t, 3, parsed.Tests)
	assert.Equal(t, 1, parsed.Failures)
	require.Len(t, parsed.TestSuites, 1)
	assert.Len(t, parsed.TestSuites[0].TestCases, 3)
}

func TestWriteJUnitXML_FailedGraderDetails(t *testing.T) {
	outcome := newTestOutcome()
	dir := t.TempDir()
	path := filepath.Join(dir, "results.xml")

	err := WriteJUnitXML(outcome, path)
	require.NoError(t, err)

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	content := string(data)
	assert.Contains(t, content, "pattern not found")
	assert.Contains(t, content, "GraderFailure")
}

func TestConvertToJUnit_DurationFromRuns(t *testing.T) {
	// Test that duration is computed from runs when stats are nil
	outcome := &models.EvaluationOutcome{
		BenchName: "dur-test",
		Timestamp: time.Now(),
		Digest:    models.OutcomeDigest{TotalTests: 1, Succeeded: 1, DurationMs: 2000},
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "task-a",
				Status:      models.StatusPassed,
				Runs: []models.RunResult{
					{DurationMs: 1000},
					{DurationMs: 3000},
				},
			},
		},
	}

	suites := ConvertToJUnit(outcome)
	tc := suites.TestSuites[0].TestCases[0]
	// Average of 1000ms and 3000ms = 2000ms = 2.0s
	assert.InDelta(t, 2.0, tc.Time, 0.01)
}

func TestConvertToJUnitOutcomes_AggregatesAndQualifiesRequestedModels(t *testing.T) {
	first := newTestOutcome()
	second := newTestOutcome()
	second.RunID = "run-2"
	second.Setup.ModelID = "model/b + unicode-雪"
	second.Timestamp = first.Timestamp.Add(time.Minute)
	second.Digest.DurationMs = 1500
	second.Digest.TotalTests = 3
	second.Digest.Failed = 0
	second.Digest.Succeeded = 3
	second.TestOutcomes[1].Status = models.StatusPassed
	second.TestOutcomes[1].Runs[0].Status = models.StatusPassed
	second.TestOutcomes[1].Runs[0].Validations["text"] = models.GraderResults{
		Name: "text", Type: "text", Score: 1, Passed: true, Feedback: "ok",
	}

	report, usedFallback := ConvertToJUnitOutcomes([]JUnitOutcome{
		{Outcome: first, RequestedModelCount: 2},
		{Outcome: second, RequestedModelCount: 2},
	})

	assert.False(t, usedFallback)
	assert.Equal(t, 6, report.Tests)
	assert.Equal(t, 1, report.Failures)
	assert.Zero(t, report.Errors)
	assert.InDelta(t, 5, report.Time, 0.001)
	require.Len(t, report.TestSuites, 2)
	assert.Equal(t, "Code Explainer Eval [model=gpt-4o]", report.TestSuites[0].Name)
	assert.Equal(t, "Code Explainer Eval [model=model%2Fb+%2B+unicode-%E9%9B%AA]", report.TestSuites[1].Name)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;model=gpt-4o;task=task-1", report.TestSuites[0].TestCases[0].Name)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;model=model%2Fb+%2B+unicode-%E9%9B%AA;task=task-1", report.TestSuites[1].TestCases[0].Name)
	assert.NotNil(t, report.TestSuites[0].TestCases[1].Failure)
	assert.Nil(t, report.TestSuites[1].TestCases[1].Failure)
}

func TestConvertToJUnitOutcomes_StableCollisionFallbacks(t *testing.T) {
	first := newTestOutcome()
	first.TestOutcomes = []models.TestOutcome{
		{TestID: "same", DisplayName: "Duplicate label", Status: models.StatusPassed},
		{TestID: "same", DisplayName: "Duplicate label", Status: models.StatusPassed},
		{TestID: "", DisplayName: "Legacy duplicate", Status: models.StatusSkipped},
		{TestID: "", DisplayName: "Legacy other", Status: models.StatusSkipped},
	}
	first.Digest.TotalTests = 4
	first.Digest.Failed = 0
	first.Digest.Succeeded = 2
	first.Digest.Skipped = 2

	second := newTestOutcome()
	second.TestOutcomes = []models.TestOutcome{
		{TestID: "same", DisplayName: "Duplicate label renamed", Status: models.StatusPassed},
	}
	second.Digest.TotalTests = 1
	second.Digest.Failed = 0
	second.Digest.Succeeded = 1

	report, usedFallback := ConvertToJUnitOutcomes([]JUnitOutcome{{Outcome: first}, {Outcome: second}})

	assert.True(t, usedFallback)
	require.Len(t, report.TestSuites, 2)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=same;occurrence=1;suite=1", report.TestSuites[0].TestCases[0].Name)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=same;occurrence=2;suite=1", report.TestSuites[0].TestCases[1].Name)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=;occurrence=1;suite=1", report.TestSuites[0].TestCases[2].Name)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=;occurrence=2;suite=1", report.TestSuites[0].TestCases[3].Name)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=same;suite=2", report.TestSuites[1].TestCases[0].Name)

	renamed := *first
	renamed.TestOutcomes = append([]models.TestOutcome(nil), first.TestOutcomes...)
	renamed.TestOutcomes[0].DisplayName = "cosmetic change"
	renamedReport, _ := ConvertToJUnitOutcomes([]JUnitOutcome{{Outcome: &renamed}, {Outcome: second}})
	assert.Equal(t, report.TestSuites[0].TestCases[0].Name, renamedReport.TestSuites[0].TestCases[0].Name)
}

func TestConvertToJUnitOutcomes_DifferentSingleModelsUseEmittedNamespaceForCollisions(t *testing.T) {
	first := newTestOutcome()
	first.Setup.ModelID = "configured-model-a"
	second := newTestOutcome()
	second.RunID = "run-2"
	second.Setup.ModelID = "configured-model-b"

	report, usedFallback := ConvertToJUnitOutcomes([]JUnitOutcome{
		{Outcome: first, RequestedModelCount: 1},
		{Outcome: second, RequestedModelCount: 1},
	})

	assert.True(t, usedFallback)
	require.Len(t, report.TestSuites, 2)
	assert.Equal(t, "configured-model-a", report.TestSuites[0].Properties[1].Value)
	assert.Equal(t, "configured-model-b", report.TestSuites[1].Properties[1].Value)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=task-1;suite=1",
		report.TestSuites[0].TestCases[0].Name)
	assert.Equal(t, "eval=Code+Explainer+Eval;skill=code-explainer;task=task-1;suite=2",
		report.TestSuites[1].TestCases[0].Name)
	assert.NotContains(t, report.TestSuites[0].TestCases[0].Name, "model=")
	assert.NotContains(t, report.TestSuites[1].TestCases[0].Name, "model=")
}

func TestConvertToJUnitOutcomes_ClassnameAndIdentityScope(t *testing.T) {
	skill := newTestOutcome()
	scenario := newTestOutcome()
	scenario.SkillTested = ""
	scenario.BenchName = "Scenario Eval"
	legacy := newTestOutcome()
	legacy.SkillTested = ""
	legacy.BenchName = ""

	report, _ := ConvertToJUnitOutcomes([]JUnitOutcome{{Outcome: skill}, {Outcome: scenario}, {Outcome: legacy}})

	assert.Equal(t, "code-explainer", report.TestSuites[0].TestCases[0].Classname)
	assert.Equal(t, "Scenario Eval", report.TestSuites[1].TestCases[0].Classname)
	assert.Equal(t, "waza", report.TestSuites[2].TestCases[0].Classname)
	assert.NotEqual(t, report.TestSuites[0].TestCases[0].Name, report.TestSuites[1].TestCases[0].Name)
}

func TestConvertToJUnitOutcomes_QueryEscapesIdentityDelimiters(t *testing.T) {
	outcome := newTestOutcome()
	outcome.BenchName = "eval;task=fake"
	outcome.SkillTested = "skill;model=fake"
	outcome.Setup.ModelID = "model;task=fake"
	outcome.TestOutcomes = outcome.TestOutcomes[:1]
	outcome.TestOutcomes[0].TestID = "task;occurrence=9 & 雪"
	outcome.Digest.TotalTests = 1
	outcome.Digest.Failed = 0
	outcome.Digest.Succeeded = 1

	report, usedFallback := ConvertToJUnitOutcomes([]JUnitOutcome{{
		Outcome:             outcome,
		RequestedModelCount: 2,
	}})
	require.Len(t, report.TestSuites, 1)
	name := report.TestSuites[0].TestCases[0].Name
	assert.False(t, usedFallback)
	assert.Equal(t, "eval=eval%3Btask%3Dfake;skill=skill%3Bmodel%3Dfake;model=model%3Btask%3Dfake;task=task%3Boccurrence%3D9+%26+%E9%9B%AA", name)
	assert.NotContains(t, name, ";occurrence=")
	assert.NotContains(t, name, ";suite=")
}

func TestConvertToJUnit_SingleOutcomePreservesNonIdentityContract(t *testing.T) {
	outcome := newTestOutcome()
	report := ConvertToJUnit(outcome)
	require.Len(t, report.TestSuites, 1)
	suite := report.TestSuites[0]

	assert.Equal(t, 3, report.Tests)
	assert.Equal(t, 1, report.Failures)
	assert.Zero(t, report.Errors)
	assert.InDelta(t, 3.5, report.Time, 0.001)
	assert.Equal(t, "Code Explainer Eval", suite.Name)
	assert.Equal(t, 3, suite.Tests)
	assert.Equal(t, 1, suite.Failures)
	assert.Zero(t, suite.Errors)
	assert.Zero(t, suite.Skipped)
	assert.InDelta(t, 3.5, suite.Time, 0.001)
	assert.Equal(t, "2025-06-15T12:00:00Z", suite.Timestamp)
	assert.Equal(t, []JUnitProperty{
		{Name: "skill", Value: "code-explainer"},
		{Name: "model", Value: "gpt-4o"},
		{Name: "engine", Value: "mock"},
		{Name: "score", Value: "0.7500"},
	}, suite.Properties)
	require.Len(t, suite.TestCases, 3)
	assert.Equal(t, []float64{1, 1.5, 1}, []float64{
		suite.TestCases[0].Time,
		suite.TestCases[1].Time,
		suite.TestCases[2].Time,
	})
	assert.Equal(t, "explain-class: score=0.40", suite.TestCases[1].Failure.Message)
	assert.Equal(t, "[FAIL] text (text): score=0.00 — pattern not found\n", suite.TestCases[1].Failure.Body)
	assert.Equal(t, []models.TestOutcome{
		outcome.TestOutcomes[0],
		outcome.TestOutcomes[1],
		outcome.TestOutcomes[2],
	}, outcome.TestOutcomes)
}
