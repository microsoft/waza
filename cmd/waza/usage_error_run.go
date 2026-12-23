package main

import (
	"errors"
	"io/fs"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/registry"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// runSpecLoadError marks a failure at the waza run spec-load boundary so
// telemetry can tell it apart from file reads elsewhere in a run. It never
// changes the diagnostic text.
type runSpecLoadError struct {
	path string
	err  error
}

func (e *runSpecLoadError) Error() string { return e.err.Error() }
func (e *runSpecLoadError) Unwrap() error { return e.err }

// classifyRunError returns a code only when the error tree holds exactly one
// distinct admitted cause and no unrecognized cause, so a mixed failure never
// joins a group it only partly explains. It never reads text.
func classifyRunError(err error) usagetelemetry.ErrorCode {
	return classifySingleCause(err, runErrorNodeCode)
}

// classifySingleCause walks every node of the error tree. nodeCode reports a
// node's code and whether the node is terminal; a leaf that no terminal node
// covers counts as an unknown cause.
func classifySingleCause(err error, nodeCode func(error) (usagetelemetry.ErrorCode, bool)) usagetelemetry.ErrorCode {
	causes := map[usagetelemetry.ErrorCode]bool{}
	var walk func(error)
	walk = func(err error) {
		if code, terminal := nodeCode(err); terminal {
			causes[code] = true
			return
		}
		var children []error
		switch wrapped := err.(type) { //nolint:errorlint // Exact per-node walk; errors.As would hide joined siblings.
		case interface{ Unwrap() []error }:
			children = wrapped.Unwrap()
		case interface{ Unwrap() error }:
			children = []error{wrapped.Unwrap()}
		}
		if len(children) == 0 {
			causes[usagetelemetry.NoErrorCode] = true
		}
		for _, child := range children {
			walk(child)
		}
	}
	walk(err)
	if len(causes) == 1 {
		for code := range causes {
			return code
		}
	}
	return usagetelemetry.NoErrorCode
}

// runErrorNodeCode classifies one node. A spec-load boundary is terminal: its
// subtree is only ever classified as a spec cause.
func runErrorNodeCode(err error) (usagetelemetry.ErrorCode, bool) {
	switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyRunError.
	case *runSpecLoadError:
		var pathErr *fs.PathError
		switch {
		case errors.As(node.err, &pathErr) && pathErr.Path == node.path && errors.Is(pathErr, fs.ErrNotExist):
			return usagetelemetry.ErrorRunSpecNotFound, true
		case errors.Is(node.err, models.ErrInvalidEvalSpec):
			return usagetelemetry.ErrorRunSpecInvalid, true
		}
		return usagetelemetry.NoErrorCode, true
	case *registry.OfflineCacheUnavailableError:
		return usagetelemetry.ErrorRunModuleOfflineMissing, true
	case *registry.ProgramGraderTrustError:
		return usagetelemetry.ErrorRunProgramGraderUntrusted, true
	case *execution.CopilotFailure:
		return copilotFailureCodes[node.Code], true
	case *orchestration.SetupHookError:
		return usagetelemetry.ErrorRunSetupHookFailed, true
	case *orchestration.IncompleteOperationalCause:
		return usagetelemetry.NoErrorCode, true
	}
	if err == orchestration.ErrNoTestCases { //nolint:errorlint // Exact per-node identity; see classifyRunError.
		return usagetelemetry.ErrorRunNoTasksSelected, true
	}
	return usagetelemetry.NoErrorCode, false
}

// copilotFailureCodes admits only these typed Copilot failures; any other
// code stays unclassified.
var copilotFailureCodes = map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
	execution.CodeProvider: usagetelemetry.ErrorRunCopilotProviderFailed,
	execution.CodeStart:    usagetelemetry.ErrorRunCopilotStartFailed,
	execution.CodeAuth:     usagetelemetry.ErrorRunCopilotAuthFailed,
	execution.CodeCreate:   usagetelemetry.ErrorRunCopilotSessionCreateFailed,
}
