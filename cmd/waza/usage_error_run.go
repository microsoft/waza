package main

import (
	"errors"
	"io/fs"

	"github.com/microsoft/waza/internal/models"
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

// classifyRunError walks every node of the error tree and returns a code only
// when exactly one distinct admitted cause is present. It never reads text.
func classifyRunError(err error) usagetelemetry.ErrorCode {
	found := usagetelemetry.NoErrorCode
	ambiguous := false
	var walk func(error)
	walk = func(err error) {
		if err == nil || ambiguous {
			return
		}
		if code, terminal := runErrorNodeCode(err); code != usagetelemetry.NoErrorCode || terminal {
			if code != usagetelemetry.NoErrorCode {
				if found != usagetelemetry.NoErrorCode && found != code {
					ambiguous = true
					return
				}
				found = code
			}
			return
		}
		switch wrapped := err.(type) { //nolint:errorlint // Exact per-node walk; errors.As would hide joined siblings.
		case interface{ Unwrap() []error }:
			for _, child := range wrapped.Unwrap() {
				walk(child)
			}
		case interface{ Unwrap() error }:
			walk(wrapped.Unwrap())
		}
	}
	walk(err)
	if ambiguous {
		return usagetelemetry.NoErrorCode
	}
	return found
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
	}
	return usagetelemetry.NoErrorCode, false
}
