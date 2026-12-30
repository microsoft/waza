package main

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/generate"
	"github.com/microsoft/waza/internal/quality"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

// errQualityInvalidOptions marks a rejected waza quality flag.
var errQualityInvalidOptions = errors.New("quality options invalid")

var qualitySentinelCodes = map[error]usagetelemetry.ErrorCode{
	errQualityInvalidOptions: usagetelemetry.ErrorQualityInvalidOptions,
}

// qualityAuthError keeps the short sign-in message for a typed Copilot
// authentication failure while classification still sees that failure.
type qualityAuthError struct{ err error }

func (e *qualityAuthError) Error() string { return `not authenticated — run "copilot login" first` }
func (e *qualityAuthError) Unwrap() error { return e.err }

// qualityCopilotCodes admits only these typed judge runtime failures.
var qualityCopilotCodes = map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
	execution.CodeProvider: usagetelemetry.ErrorQualityJudgeProviderFailed,
	execution.CodeStart:    usagetelemetry.ErrorQualityJudgeStartFailed,
	execution.CodeAuth:     usagetelemetry.ErrorQualityJudgeAuthFailed,
	execution.CodeCreate:   usagetelemetry.ErrorQualityJudgeSessionCreateFailed,
}

func classifyQualityError(err error) usagetelemetry.ErrorCode {
	return classifyErrorTree(err, func(err error) (usagetelemetry.ErrorCode, bool) {
		switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
		case *sentinelError:
			return qualitySentinelCodes[node.sentinel], true
		case *quality.SkillError:
			if errors.Is(node, quality.ErrSkillInvalid) {
				return usagetelemetry.ErrorQualitySkillInvalid, true
			}
			return usagetelemetry.ErrorQualitySkillUnavailable, true
		case *quality.JudgeResponseError:
			return usagetelemetry.ErrorQualityJudgeResponseInvalid, true
		}
		return copilotFailureNode(err, qualityCopilotCodes)
	})
}

// waza new eval failure kinds proved at their producer.
var (
	errNewEvalInvalidOptions = errors.New("new eval options invalid")
	errNewEvalSkillInvalid   = errors.New("new eval skill invalid")
)

var newEvalSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errNewEvalInvalidOptions: usagetelemetry.ErrorNewEvalInvalidOptions,
	errNewEvalSkillInvalid:   usagetelemetry.ErrorNewEvalSkillInvalid,
}

// newEvalSkillLookupError reports that no SKILL.md exists for the named
// skill. It keeps the lookup text and also matches fs.ErrNotExist.
type newEvalSkillLookupError struct{ err error }

func (e *newEvalSkillLookupError) Error() string   { return e.err.Error() }
func (e *newEvalSkillLookupError) Unwrap() []error { return []error{e.err, fs.ErrNotExist} }

// scaffoldWriteError marks the new eval scaffold-writing boundary, so a file
// system error is classified as an output failure only here.
type scaffoldWriteError struct{ err error }

func (e *scaffoldWriteError) Error() string { return e.err.Error() }
func (e *scaffoldWriteError) Unwrap() error { return e.err }

// scaffoldExistsError refuses to overwrite an existing scaffold file.
type scaffoldExistsError struct{ path string }

func (e *scaffoldExistsError) Error() string { return "refusing to overwrite existing file: " + e.path }
func (e *scaffoldExistsError) Unwrap() error { return fs.ErrExist }

// scaffoldCleanupFailure keeps a failed close or rollback unclassified: it may
// leave files behind, which is not the user's output problem. nil stays nil.
func scaffoldCleanupFailure(err error) error {
	if err == nil {
		return nil
	}
	return withErrorCode(usagetelemetry.NoErrorCode, err)
}

// skillParseError separates invalid frontmatter from a SKILL.md that
// disappeared after lookup; any other read failure stays unclassified.
func skillParseError(path string, err error) error {
	wrapped := fmt.Errorf("parsing %s: %w", path, err)
	if errors.Is(err, generate.ErrInvalidFrontmatter) {
		return withSentinel(errNewEvalSkillInvalid, wrapped)
	}
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok && errors.Is(pathErr, fs.ErrNotExist) {
		return &newEvalSkillLookupError{err: wrapped}
	}
	return wrapped
}

func classifyNewEvalError(err error) usagetelemetry.ErrorCode {
	return classifyErrorTree(err, func(err error) (usagetelemetry.ErrorCode, bool) {
		switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
		case *sentinelError:
			return newEvalSentinelCodes[node.sentinel], true
		case *newEvalSkillLookupError:
			return usagetelemetry.ErrorNewEvalSkillUnavailable, true
		case *scaffoldWriteError:
			return classifyErrorTree(node.err, scaffoldOutputNode), true
		}
		return usagetelemetry.NoErrorCode, false
	})
}

func scaffoldOutputNode(err error) (usagetelemetry.ErrorCode, bool) {
	switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
	case *scaffoldExistsError:
		return usagetelemetry.ErrorNewEvalOutputExists, true
	case *scaffoldParentKindError:
		return usagetelemetry.ErrorNewEvalOutputWriteFailed, true
	case *fs.PathError:
		if errors.Is(node, fs.ErrExist) {
			return usagetelemetry.ErrorNewEvalOutputExists, true
		}
		return usagetelemetry.ErrorNewEvalOutputWriteFailed, true
	}
	return usagetelemetry.NoErrorCode, false
}
