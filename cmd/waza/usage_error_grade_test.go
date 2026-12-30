package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyGradeErrorUsesOnlyTypedCauses(t *testing.T) {
	const spec = "eval.yaml"
	missing := &gradeSpecLoadError{path: spec, err: fmt.Errorf("failed to load spec: %w", &fs.PathError{Op: "open", Path: spec, Err: fs.ErrNotExist})}
	noRuns := withSentinel(errGradeNoMatchingRuns, errors.New("task \"t\" has no runs in results file"))

	for name, tc := range map[string]struct {
		err  error
		want usagetelemetry.ErrorCode
	}{
		"spec missing":         {missing, usagetelemetry.ErrorGradeSpecNotFound},
		"spec invalid":         {&gradeSpecLoadError{path: spec, err: fmt.Errorf("load: %w", models.ErrInvalidEvalSpec)}, usagetelemetry.ErrorGradeSpecInvalid},
		"included file absent": {&gradeSpecLoadError{path: spec, err: &fs.PathError{Op: "open", Path: "schema.json", Err: fs.ErrNotExist}}, usagetelemetry.NoErrorCode},
		"spec permission":      {&gradeSpecLoadError{path: spec, err: &fs.PathError{Op: "open", Path: spec, Err: fs.ErrPermission}}, usagetelemetry.NoErrorCode},
		"no runs":              {noRuns, usagetelemetry.ErrorGradeResultsNoMatchingRuns},
		"workspace":            {&gradeWorkspaceError{err: errors.New("not a directory")}, usagetelemetry.ErrorGradeWorkspaceInvalid},
		"results unreadable":   {&gradeResultsReadError{err: errors.New("denied")}, usagetelemetry.ErrorGradeResultsUnreadable},
		"evidence":             {fmt.Errorf("grading: %w", &gradeEvidenceError{err: errors.New("bad origin")}), usagetelemetry.ErrorGradeEvidenceInvalid},
		"same cause joined":    {errors.Join(noRuns, noRuns), usagetelemetry.ErrorGradeResultsNoMatchingRuns},
		"distinct causes":      {errors.Join(missing, noRuns), usagetelemetry.NoErrorCode},
		"unknown sibling":      {errors.Join(noRuns, errors.New("recorded execution errors remain")), usagetelemetry.NoErrorCode},
		"bare sentinel":        {errGradeNoMatchingRuns, usagetelemetry.NoErrorCode},
		"text only":            {errors.New(noRuns.Error()), usagetelemetry.NoErrorCode},
		"invalid outside":      {fmt.Errorf("later: %w", models.ErrInvalidEvalSpec), usagetelemetry.NoErrorCode},
	} {
		assert.Equal(t, tc.want, classifyGradeError(tc.err), name)
	}
	assert.ErrorIs(t, noRuns, errGradeNoMatchingRuns)
	assert.Equal(t, "task \"t\" has no runs in results file", noRuns.Error())
}

func TestGradeCommandFailuresAreClassified(t *testing.T) {
	dir := t.TempDir()
	specPath := gradeSpec(t, dir, minimalSpec)
	writeTaskFile(t, dir, "task.yaml", taskWithCodeGrader)
	writeResults := func(name string, tasks ...models.TestOutcome) string {
		data, err := json.Marshal(outcomeWithTasks(tasks...))
		require.NoError(t, err)
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, data, 0o644))
		return path
	}
	results := writeResults("results.json", taskOutcome("task-001", "some output"))
	other := writeResults("other.json", taskOutcome("other-task", "output"))
	duplicate := writeResults("duplicate.json", taskOutcome("task-001", "a"), taskOutcome("task-001", "b"))
	badJSON := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(badJSON, []byte("{invalid"), 0o644))
	badSpec := filepath.Join(dir, "bad.yaml")
	require.NoError(t, os.WriteFile(badSpec, []byte("name: [unterminated\n"), 0o644))

	for name, tc := range map[string]struct {
		args []string
		want usagetelemetry.ErrorCode
	}{
		"spec missing":       {[]string{filepath.Join(dir, "missing.yaml"), "--results", results}, usagetelemetry.ErrorGradeSpecNotFound},
		"spec invalid":       {[]string{badSpec, "--results", results}, usagetelemetry.ErrorGradeSpecInvalid},
		"task unavailable":   {[]string{specPath, "--task", "nope", "--results", results}, usagetelemetry.ErrorGradeTaskUnavailable},
		"snapshot sans task": {[]string{specPath, "--evidence-snapshot", "s.json", "--results", results}, usagetelemetry.ErrorGradeUnsupportedMode},
		"workspace missing":  {[]string{specPath, "--workspace", filepath.Join(dir, "gone"), "--results", results}, usagetelemetry.ErrorGradeWorkspaceInvalid},
		"workspace file":     {[]string{specPath, "--workspace", results, "--results", results}, usagetelemetry.ErrorGradeWorkspaceInvalid},
		"results missing":    {[]string{specPath, "--results", filepath.Join(dir, "none.json")}, usagetelemetry.ErrorGradeResultsUnreadable},
		"results not json":   {[]string{specPath, "--results", badJSON}, usagetelemetry.ErrorGradeResultsInvalid},
		"duplicate task":     {[]string{specPath, "--results", duplicate}, usagetelemetry.ErrorGradeResultsInvalid},
		"task not in result": {[]string{specPath, "--task", "task-001", "--results", other}, usagetelemetry.ErrorGradeResultsNoMatchingRuns},
		"nothing graded":     {[]string{specPath, "--results", other}, usagetelemetry.ErrorGradeResultsNoMatchingRuns},
	} {
		_, err := executeGrade(t, tc.args...)
		require.Error(t, err, name)
		assert.Equal(t, tc.want, commandErrorCode("grade", err, true), "%s: %v", name, err)
		spec, ok := usagetelemetry.LookupError(tc.want)
		require.True(t, ok, name)
		assert.Equal(t, usagetelemetry.FaultUser, spec.Fault, name)
		assert.Contains(t, faultLine(tc.want), "not a waza bug. "+spec.Hint, name)
	}
}

func TestGradeJudgeAndEvidenceFailuresAreClassified(t *testing.T) {
	judgeFailure := func(stage execution.DiagnosticStage, code execution.DiagnosticCode) error {
		return &execution.EvidenceJudgeFailure{Diagnostic: execution.ExecutionDiagnostic{Stage: stage, Code: code}, Err: errors.New("judge failed")}
	}
	for name, tc := range map[string]struct {
		change   func(*models.EvaluationOutcome)
		judgeErr error
		want     usagetelemetry.ErrorCode
	}{
		"unbound evidence": {change: func(o *models.EvaluationOutcome) { o.RunID = "other" }, want: usagetelemetry.ErrorGradeEvidenceInvalid},
		"cached source":    {change: func(o *models.EvaluationOutcome) { o.TestOutcomes[0].Cached = true }, want: usagetelemetry.ErrorGradeEvidenceInvalid},
		"missing bundle":   {change: func(o *models.EvaluationOutcome) { o.TestOutcomes[0].Runs[0].JudgeEvidence = nil }, want: usagetelemetry.ErrorGradeEvidenceInvalid},
		"judge provider":   {judgeErr: judgeFailure(execution.StageInitialize, execution.CodeProvider), want: usagetelemetry.ErrorGradeJudgeProviderFailed},
		"judge start":      {judgeErr: judgeFailure(execution.StageInitialize, execution.CodeStart), want: usagetelemetry.ErrorGradeJudgeStartFailed},
		"judge create":     {judgeErr: judgeFailure(execution.StageExecute, execution.CodeCreate), want: usagetelemetry.ErrorGradeJudgeSessionCreateFailed},
		"judge send":       {judgeErr: judgeFailure(execution.StageExecute, execution.CodeSend), want: usagetelemetry.ErrorGradeJudgeSessionSendFailed},
		"unadmitted code":  {judgeErr: judgeFailure(execution.StageExecute, execution.CodeExecute), want: usagetelemetry.NoErrorCode},
		"provider late":    {judgeErr: judgeFailure(execution.StageExecute, execution.CodeProvider), want: usagetelemetry.NoErrorCode},
		"send early":       {judgeErr: judgeFailure(execution.StageInitialize, execution.CodeSend), want: usagetelemetry.NoErrorCode},
		"bare diagnostic":  {judgeErr: &execution.DiagnosticError{Diagnostic: execution.ExecutionDiagnostic{Stage: execution.StageExecute, Code: execution.CodeSend}}, want: usagetelemetry.NoErrorCode},
		"untyped judge":    {judgeErr: errors.New("judge failed"), want: usagetelemetry.NoErrorCode},
	} {
		t.Run(name, func(t *testing.T) {
			spec, results, original := savedEvidenceFixture(t)
			if tc.change != nil {
				tc.change(original)
			}
			data, err := json.Marshal(original)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(results, data, 0o600))
			judge := savedEvidenceJudge(func(*execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
				if tc.judgeErr == nil {
					t.Fatal("invalid evidence must be rejected before the judge runs")
				}
				return &execution.ExecutionResponse{SessionID: "failed-judge"}, tc.judgeErr
			})
			err = runGradeWithJudge(t.Context(), io.Discard, io.Discard, spec, "task", results, "", "", "", false, "", judge)
			require.Error(t, err)
			assert.Equal(t, tc.want, commandErrorCode("grade", err, true), err.Error())
			if tc.want != usagetelemetry.NoErrorCode {
				spec, ok := usagetelemetry.LookupError(tc.want)
				require.True(t, ok)
				assert.Contains(t, faultLine(tc.want), "not a waza bug. "+spec.Hint)
			}
		})
	}
	spec, _ := usagetelemetry.LookupError(usagetelemetry.ErrorGradeJudgeSessionSendFailed)
	assert.Equal(t, usagetelemetry.FaultExternal, spec.Fault)
	assert.Equal(t, "GitHub Copilot", spec.Service)
}
