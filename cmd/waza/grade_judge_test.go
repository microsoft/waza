package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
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
}

func (e *gradeJudgeTestEngine) Initialize(context.Context) error {
	e.inits++
	return e.initErr
}

func (e *gradeJudgeTestEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.messages = append(e.messages, req.Message)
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

			err := runGrade(t.Context(), io.Discard, io.Discard, spec, "task-003", results, workspace, "", "", false)
			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, tc.text)
			require.NotContains(t, err.Error(), "requires an execution engine")
			require.Equal(t, 1, tc.engine.inits)
			require.Equal(t, 1, tc.engine.shutdowns)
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
