package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

const taskWithLegacyPromptGrader = `id: task-003
name: Task Three
inputs:
  prompt: "Say hello"
graders:
  - name: judge
    type: prompt
    config:
      prompt: Check whether the answer says hello.
`

type gradeJudgeTestEngine struct {
	initErr, shutdownErr error
	inits, shutdowns     int
	messages             []string
	models               []string
}

func (e *gradeJudgeTestEngine) Initialize(context.Context) error {
	e.inits++
	return e.initErr
}

func (e *gradeJudgeTestEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.messages = append(e.messages, req.Message)
	e.models = append(e.models, req.ModelID)
	for _, tool := range req.Tools {
		if tool.Name == "set_waza_grade_pass" {
			if _, err := tool.Handler(copilot.ToolInvocation{ToolName: tool.Name,
				Arguments: map[string]any{"description": "greeting", "reason": "says hello"}}); err != nil {
				return nil, err
			}
		}
	}
	return &execution.ExecutionResponse{FinalOutput: "graded", Success: true}, nil
}

func (e *gradeJudgeTestEngine) Shutdown(context.Context) error {
	e.shutdowns++
	return e.shutdownErr
}

func (e *gradeJudgeTestEngine) SessionUsage(string) *models.UsageStats { return nil }

func injectGradeJudge(t *testing.T, factory func(string) execution.AgentEngine) {
	t.Helper()
	original := newGradeJudgeEngine
	newGradeJudgeEngine = factory
	t.Cleanup(func() { newGradeJudgeEngine = original })
}

func setupLegacyJudgeGrade(t *testing.T, task string) (spec, results, workspace string) {
	t.Helper()
	dir := t.TempDir()
	spec = gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", task)
	results = gradeResultsFile(t, dir, outcomeWithTasks(taskOutcome("task-003", "hello from the saved run"), taskOutcome("task-002", "hello")))
	return spec, results, dir
}

func TestGradeLegacyPromptGraderUsesLazyJudge(t *testing.T) {
	spec, results, workspace := setupLegacyJudgeGrade(t, taskWithLegacyPromptGrader)
	engine := &gradeJudgeTestEngine{}
	var requested []string
	injectGradeJudge(t, func(model string) execution.AgentEngine {
		requested = append(requested, model)
		return engine
	})

	err := runGrade(t.Context(), io.Discard, io.Discard, spec, "task-003", results, workspace, "judge-model", "", false)
	require.NoError(t, err)
	require.Equal(t, []string{"judge-model"}, requested)
	require.Equal(t, 1, engine.inits)
	require.Equal(t, 1, engine.shutdowns)
	require.Len(t, engine.messages, 1)
	require.Contains(t, engine.messages[0], "hello from the saved run", "the judge must receive the saved candidate output")
}

func TestGradeDeterministicGradersNeverStartJudge(t *testing.T) {
	spec, results, workspace := setupLegacyJudgeGrade(t, taskWithTextGrader)
	injectGradeJudge(t, func(string) execution.AgentEngine {
		t.Fatal("deterministic regrading must not create a judge runtime")
		return nil
	})

	require.NoError(t, runGrade(t.Context(), io.Discard, io.Discard, spec, "task-002", results, workspace, "", "", false))
}

func TestGradeLegacyJudgeLifecycleFailures(t *testing.T) {
	startFailed, stopFailed := errors.New("injected start failure"), errors.New("injected stop failure")
	for _, tc := range []struct {
		name   string
		engine *gradeJudgeTestEngine
		want   error
		text   string
	}{
		{"initialize", &gradeJudgeTestEngine{initErr: startFailed}, startFailed, "starting prompt grader judge"},
		{"shutdown", &gradeJudgeTestEngine{shutdownErr: stopFailed}, stopFailed, "shutting down prompt grader judge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, results, workspace := setupLegacyJudgeGrade(t, taskWithLegacyPromptGrader)
			injectGradeJudge(t, func(string) execution.AgentEngine { return tc.engine })
			output := filepath.Join(t.TempDir(), "graded.json")
			var stdout bytes.Buffer

			err := runGrade(t.Context(), &stdout, io.Discard, spec, "task-003", results, workspace, "", output, false)
			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, tc.text)
			require.NotContains(t, err.Error(), "requires an execution engine")
			require.Equal(t, 1, tc.engine.inits)
			require.Equal(t, 1, tc.engine.shutdowns)

			var summary models.GradeOutcome
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &summary), "the summary must be published after the judge is finalized")
			require.Equal(t, models.StatusError, summary.Status)
			require.Equal(t, models.StatusError, summary.Tasks["task-003"].Status)
			require.False(t, summary.Tasks["task-003"].Passed, "an unconfirmed judgment must not report a passing verdict")

			graded, loadErr := models.LoadEvaluationOutcome(output)
			require.NoError(t, loadErr, "--output must keep the failed regrade's diagnostics")
			idx := slices.IndexFunc(graded.TestOutcomes, func(o models.TestOutcome) bool { return o.TestID == "task-003" })
			require.GreaterOrEqual(t, idx, 0)
			require.Equal(t, models.StatusError, graded.TestOutcomes[idx].Status)
			require.NotEmpty(t, graded.TestOutcomes[idx].Runs)
			for _, run := range graded.TestOutcomes[idx].Runs {
				require.Equal(t, models.StatusError, run.Status)
				require.Empty(t, run.Validations, "no scored verdict may survive a failed judge")
			}
		})
	}
}

func TestGradeRejectsContinueSessionPromptGrader(t *testing.T) {
	spec, results, workspace := setupLegacyJudgeGrade(t, `id: task-003
name: Task Three
inputs:
  prompt: "Say hello"
graders:
  - name: resumed
    type: prompt
    config:
      prompt: Check the conversation.
      continue_session: true
`)
	injectGradeJudge(t, func(string) execution.AgentEngine {
		t.Fatal("an unsupported continue_session regrade must not start a judge")
		return nil
	})

	err := runGrade(t.Context(), io.Discard, io.Discard, spec, "task-003", results, workspace, "", "", false)
	require.ErrorContains(t, err, `prompt grader "resumed" uses continue_session`)
}

func TestGradeLegacyRegradeUsageOnlyWhenJudged(t *testing.T) {
	for _, judged := range []bool{true, false} {
		t.Run(fmt.Sprintf("judged=%t", judged), func(t *testing.T) {
			spec, results, workspace := setupLegacyJudgeGrade(t, taskWithLegacyPromptGrader)
			if !judged {
				results = gradeResultsFile(t, filepath.Dir(results), outcomeWithTasks(models.TestOutcome{
					TestID: "task-003",
					Runs:   []models.RunResult{{Status: models.StatusError, ErrorMsg: "recorded failure", FinalOutput: "hello"}},
				}))
			}
			engine := &gradeJudgeTestEngine{}
			injectGradeJudge(t, func(string) execution.AgentEngine { return engine })
			output := filepath.Join(t.TempDir(), "graded.json")

			_ = runGrade(t.Context(), io.Discard, io.Discard, spec, "task-003", results, workspace, "", output, false)
			graded, err := models.LoadEvaluationOutcome(output)
			require.NoError(t, err)
			require.Equal(t, judged, engine.inits == 1)
			require.Equal(t, judged, graded.RegradeUsage != nil, "regrade_usage is present only when a judge session ran")
		})
	}
}

func TestWithdrawnVerdictsKeepsPriorDiagnostics(t *testing.T) {
	shutdown := errors.New("injected stop failure")
	runs := []models.RunResult{{
		Status:             models.StatusError,
		ErrorMsg:           "grader b failed",
		PartialValidations: map[string]models.GraderResults{"a": {Name: "a", Passed: true}},
	}, {
		Status:      models.StatusPassed,
		Validations: map[string]models.GraderResults{"judge": {Name: "judge", Passed: true}},
	}}

	got := withdrawnVerdicts(runs, shutdown)
	require.Equal(t, "grader b failed\ninjected stop failure", got[0].ErrorMsg)
	require.Contains(t, got[0].PartialValidations, "a")
	require.Equal(t, "injected stop failure", got[1].ErrorMsg)
	require.Contains(t, got[1].PartialValidations, "judge")
	for _, run := range got {
		require.Equal(t, models.StatusError, run.Status)
		require.Empty(t, run.Validations)
	}
	require.Contains(t, runs[1].Validations, "judge", "the caller's runs must not be mutated")
}

func TestGradeLegacyPromptGradersUseTheirOwnModel(t *testing.T) {
	spec, results, workspace := setupLegacyJudgeGrade(t, `id: task-003
name: Task Three
inputs:
  prompt: "Say hello"
graders:
  - name: pinned
    type: prompt
    config:
      prompt: Check whether the answer says hello.
      model: grader-model
  - name: defaulted
    type: prompt
    config:
      prompt: Check whether the answer says hello.
`)
	engine := &gradeJudgeTestEngine{}
	injectGradeJudge(t, func(string) execution.AgentEngine { return engine })

	require.NoError(t, runGrade(t.Context(), io.Discard, io.Discard, spec, "task-003", results, workspace, "judge-model", "", false))
	slices.Sort(engine.models)
	require.Equal(t, []string{"grader-model", "judge-model"}, engine.models,
		"each request names its grader's model, which CopilotEngine uses for that session")
	require.Equal(t, 1, engine.inits, "one lazy judge serves every legacy grader")
}

func TestGradeMixedEvidenceAndLegacyPromptGraders(t *testing.T) {
	spec, results, original := savedEvidenceFixture(t)
	source, err := os.ReadFile(spec)
	require.NoError(t, err)
	source = append(source, []byte(`  - name: legacy
    type: prompt
    config:
      prompt: Check whether the answer says hello.
`)...)
	require.NoError(t, os.WriteFile(spec, source, 0600))
	original.TestOutcomes[0].Runs[0].FinalOutput = "MIXED_SAVED_OUTPUT_CANARY"
	data, err := json.Marshal(original)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(results, data, 0600))
	legacy := &gradeJudgeTestEngine{}
	injectGradeJudge(t, func(string) execution.AgentEngine { return legacy })
	evidenceCalls := 0
	output := filepath.Join(t.TempDir(), "graded.json")

	err = runGradeWithJudge(t.Context(), io.Discard, io.Discard, spec, "task", results, filepath.Dir(spec), "", output, false, "",
		successfulSavedEvidenceJudge(t, &evidenceCalls))
	require.NoError(t, err)
	require.Equal(t, 1, evidenceCalls)
	require.Len(t, legacy.messages, 1)
	require.Contains(t, legacy.messages[0], "MIXED_SAVED_OUTPUT_CANARY", "the legacy grader judges the saved output")
	graded, err := models.LoadEvaluationOutcome(output)
	require.NoError(t, err)
	validations := graded.TestOutcomes[0].Runs[0].Validations
	require.Contains(t, validations, "judge")
	require.Contains(t, validations, "legacy")
	require.True(t, validations["legacy"].Passed)
}

func TestGradeMixedPromptGradersKeepRecordedRunError(t *testing.T) {
	spec, results, original := savedEvidenceFixture(t)
	source, err := os.ReadFile(spec)
	require.NoError(t, err)
	source = append(source, []byte(`  - name: legacy
    type: prompt
    config:
      prompt: Check whether the answer says hello.
`)...)
	require.NoError(t, os.WriteFile(spec, source, 0600))
	run := &original.TestOutcomes[0].Runs[0]
	run.Status, run.ErrorMsg, run.FinalOutput = models.StatusError, "recorded actor failure", "partial"
	original.TestOutcomes[0].Status = models.StatusError
	data, err := json.Marshal(original)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(results, data, 0600))
	injectGradeJudge(t, func(string) execution.AgentEngine {
		t.Fatal("a legacy grader must not judge a run without a complete candidate output")
		return nil
	})
	evidenceCalls := 0
	output := filepath.Join(t.TempDir(), "graded.json")

	err = runGradeWithJudge(t.Context(), io.Discard, io.Discard, spec, "task", results, filepath.Dir(spec), "", output, false, "",
		successfulSavedEvidenceJudge(t, &evidenceCalls))
	require.ErrorContains(t, err, "recorded execution errors remain")
	require.Zero(t, evidenceCalls)
	graded, err := models.LoadEvaluationOutcome(output)
	require.NoError(t, err)
	saved := graded.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusError, saved.Status)
	require.Equal(t, "recorded actor failure", saved.ErrorMsg)
	require.Empty(t, saved.Validations)
}
