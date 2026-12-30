package main

import (
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/specverify"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/workspace"
)

// waza spec verify failure kinds proved at their producer. Each keeps the
// diagnostic text it wraps.
var (
	errSpecInvalidOptions    = errors.New("spec verify options invalid")
	errSpecSkillAmbiguous    = errors.New("spec verify skill ambiguous")
	errSpecEvalNotFound      = errors.New("spec verify eval not found")
	errSpecJudgeModelMissing = errors.New("--semantic requires --judge-model or config.judge_model/config.model in eval.yaml")
)

var specSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errSpecInvalidOptions: usagetelemetry.ErrorSpecInvalidOptions,
	errSpecSkillAmbiguous: usagetelemetry.ErrorSpecSkillAmbiguous,
	errSpecEvalNotFound:   usagetelemetry.ErrorSpecEvalNotFound,
}

func specInvalidOptionsError(err error) error {
	return withSentinel(errSpecInvalidOptions, err)
}

func specSkillAmbiguousError(err error) error {
	return withSentinel(errSpecSkillAmbiguous, err)
}

func specEvalNotFoundError(err error) error {
	return withSentinel(errSpecEvalNotFound, err)
}

// specSkillPathError marks a skill argument or directory that holds no
// SKILL.md.
type specSkillPathError struct{ err error }

func (e *specSkillPathError) Error() string { return e.err.Error() }
func (e *specSkillPathError) Unwrap() error { return e.err }

func specSkillNotFoundError(err error) error {
	return &specSkillPathError{err: err}
}

// specSkillStatError codes a skill path stat failure only when the path does
// not exist; other stat failures stay unclassified.
func specSkillStatError(cause, err error) error {
	if errors.Is(cause, fs.ErrNotExist) {
		return specSkillNotFoundError(err)
	}
	return err
}

// specEvalPathError codes an explicit --eval stat failure only when the path
// does not exist; other stat failures stay unclassified.
func specEvalPathError(cause, err error) error {
	if errors.Is(cause, fs.ErrNotExist) {
		return specEvalNotFoundError(err)
	}
	return err
}

// specEvalDecodeError marks the --semantic judge-model read of an eval.yaml
// that is not valid YAML as models.ErrInvalidEvalSpec, without changing text.
type specEvalDecodeError struct{ err error }

func (e *specEvalDecodeError) Error() string   { return e.err.Error() }
func (e *specEvalDecodeError) Unwrap() []error { return []error{e.err, models.ErrInvalidEvalSpec} }

// specOutputError marks a failed or short write of the rendered report.
type specOutputError struct{ err error }

func (e *specOutputError) Error() string { return e.err.Error() }
func (e *specOutputError) Unwrap() error { return e.err }

// specOutputWriter marks failed writes of the rendered report, so an encoding
// failure, which never reaches the writer, stays unclassified. A short write
// counts as a failure.
type specOutputWriter struct{ w io.Writer }

func (o specOutputWriter) Write(p []byte) (int, error) {
	n, err := o.w.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return n, &specOutputError{err: err}
	}
	return n, nil
}

// classifySpecError admits only spec_* codes, so a code another command's
// producer attached never classifies waza spec verify.
func classifySpecError(err error) usagetelemetry.ErrorCode {
	code := classifyErrorTree(err, specErrorNodeCode)
	if !strings.HasPrefix(string(code), "spec_") {
		return usagetelemetry.NoErrorCode
	}
	return code
}

// specErrorNodeCode admits a node only by its exact type or identity, so a
// wrapper never classifies a cause it merely carries.
func specErrorNodeCode(err error) (usagetelemetry.ErrorCode, bool) {
	switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
	case *sentinelError:
		return specSentinelCodes[node.sentinel], true
	case *specSkillPathError:
		return usagetelemetry.ErrorSpecSkillNotFound, true
	case *specOutputError:
		return usagetelemetry.ErrorSpecOutputWriteFailed, true
	case *execution.CopilotFailure:
		return specCopilotFailureCodes[node.Code], true
	case *specverify.InputError:
		return specInputCode(node.Err), true
	}
	if code, ok := workspaceNodeCode(err, map[error]usagetelemetry.ErrorCode{
		workspace.ErrCwdUnavailable: usagetelemetry.ErrorSpecCwdUnavailable,
	}); ok {
		return code, true
	}
	if err == errSpecJudgeModelMissing { //nolint:errorlint // Exact per-node identity; see classifyErrorTree.
		return usagetelemetry.ErrorSpecJudgeModelMissing, true
	}
	return usagetelemetry.NoErrorCode, false
}

// specInputCode codes a specverify input failure by the typed cause its
// boundary marked; any other cause stays unclassified.
func specInputCode(err error) usagetelemetry.ErrorCode {
	// A denied read is unreadable even when a loader also marks it invalid.
	switch {
	case errors.Is(err, fs.ErrPermission):
		return usagetelemetry.ErrorSpecInputUnreadable
	case errors.Is(err, specverify.ErrNoTasks), errors.Is(err, filepath.ErrBadPattern):
		return usagetelemetry.ErrorSpecTasksMissing
	case errors.Is(err, specverify.ErrDatasetInvalid):
		return usagetelemetry.ErrorSpecDatasetInvalid
	case errors.Is(err, skill.ErrInvalidSkill):
		return usagetelemetry.ErrorSpecSkillInvalid
	case errors.Is(err, models.ErrInvalidEvalSpec):
		return usagetelemetry.ErrorSpecEvalInvalid
	case errors.Is(err, models.ErrInvalidTestCase):
		return usagetelemetry.ErrorSpecTaskInvalid
	}
	return usagetelemetry.NoErrorCode
}

// specCopilotFailureCodes admits only these typed Copilot failures; any other
// code stays unclassified.
var specCopilotFailureCodes = map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
	execution.CodeProvider: usagetelemetry.ErrorSpecCopilotProviderFailed,
	execution.CodeStart:    usagetelemetry.ErrorSpecCopilotStartFailed,
	execution.CodeAuth:     usagetelemetry.ErrorSpecCopilotAuthFailed,
	execution.CodeCreate:   usagetelemetry.ErrorSpecCopilotSessionCreateFailed,
}
