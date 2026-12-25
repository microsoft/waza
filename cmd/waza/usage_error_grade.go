package main

import (
	"errors"
	"io/fs"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/snapshot"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// waza grade failure kinds proved at their producer. Each is attached with
// withSentinel, which keeps the original error text.
var (
	errGradeTaskUnavailable = errors.New("grade task unavailable")
	errGradeUnsupportedMode = errors.New("grade mode unsupported")
	errGradeResultsInvalid  = errors.New("grade results invalid")
	errGradeNoMatchingRuns  = errors.New("grade results have no matching runs")
)

var gradeSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errGradeTaskUnavailable: usagetelemetry.ErrorGradeTaskUnavailable,
	errGradeUnsupportedMode: usagetelemetry.ErrorGradeUnsupportedMode,
	errGradeResultsInvalid:  usagetelemetry.ErrorGradeResultsInvalid,
	errGradeNoMatchingRuns:  usagetelemetry.ErrorGradeResultsNoMatchingRuns,
}

// gradeSpecLoadError marks the waza grade spec-load boundary.
type gradeSpecLoadError struct {
	path string
	err  error
}

func (e *gradeSpecLoadError) Error() string { return e.err.Error() }
func (e *gradeSpecLoadError) Unwrap() error { return e.err }

// gradeWorkspaceError, gradeResultsReadError and gradeEvidenceError mark the
// --workspace, results-read and evidence-binding boundaries; every error at
// these boundaries is the user's input.
type gradeWorkspaceError struct{ err error }

func (e *gradeWorkspaceError) Error() string { return e.err.Error() }
func (e *gradeWorkspaceError) Unwrap() error { return e.err }

type gradeResultsReadError struct{ err error }

func (e *gradeResultsReadError) Error() string { return e.err.Error() }
func (e *gradeResultsReadError) Unwrap() error { return e.err }

type gradeEvidenceError struct{ err error }

func (e *gradeEvidenceError) Error() string { return e.err.Error() }
func (e *gradeEvidenceError) Unwrap() error { return e.err }

// snapshotMaterializeError marks rejected --evidence-snapshot content as
// invalid evidence; a failure to restore verified files stays unclassified.
func snapshotMaterializeError(err error) error {
	if _, rejected := errors.AsType[*snapshot.WorkspaceVerificationError](err); rejected {
		return &gradeEvidenceError{err: err}
	}
	return err
}

// gradeJudgeStep is the stage and code pair of an evidence judge failure.
type gradeJudgeStep struct {
	stage execution.DiagnosticStage
	code  execution.DiagnosticCode
}

// gradeJudgeCodes admits only the evidence judge's own runtime failures, each
// at the stage where it occurs.
var gradeJudgeCodes = map[gradeJudgeStep]usagetelemetry.ErrorCode{
	{execution.StageInitialize, execution.CodeProvider}: usagetelemetry.ErrorGradeJudgeProviderFailed,
	{execution.StageInitialize, execution.CodeStart}:    usagetelemetry.ErrorGradeJudgeStartFailed,
	{execution.StageExecute, execution.CodeCreate}:      usagetelemetry.ErrorGradeJudgeSessionCreateFailed,
	{execution.StageExecute, execution.CodeSend}:        usagetelemetry.ErrorGradeJudgeSessionSendFailed,
}

func classifyGradeError(err error) usagetelemetry.ErrorCode {
	return classifyErrorTree(err, func(err error) (usagetelemetry.ErrorCode, bool) {
		switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
		case *sentinelError:
			return gradeSentinelCodes[node.sentinel], true
		case *gradeWorkspaceError:
			return usagetelemetry.ErrorGradeWorkspaceInvalid, true
		case *gradeResultsReadError:
			return usagetelemetry.ErrorGradeResultsUnreadable, true
		case *gradeEvidenceError:
			return usagetelemetry.ErrorGradeEvidenceInvalid, true
		case *gradeSpecLoadError:
			return specLoadCode(node.path, node.err, usagetelemetry.ErrorGradeSpecNotFound, usagetelemetry.ErrorGradeSpecInvalid), true
		case *execution.EvidenceJudgeFailure:
			return gradeJudgeCodes[gradeJudgeStep{node.Diagnostic.Stage, node.Diagnostic.Code}], true
		}
		return usagetelemetry.NoErrorCode, false
	})
}

// specLoadCode admits only a missing spec file itself or an invalid spec; a
// missing schema or included file stays unclassified.
func specLoadCode(path string, err error, notFound, invalid usagetelemetry.ErrorCode) usagetelemetry.ErrorCode {
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok && pathErr.Path == path && errors.Is(pathErr, fs.ErrNotExist) {
		return notFound
	}
	if errors.Is(err, models.ErrInvalidEvalSpec) {
		return invalid
	}
	return usagetelemetry.NoErrorCode
}
