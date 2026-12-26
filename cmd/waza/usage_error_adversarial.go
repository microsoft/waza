package main

import (
	"errors"
	"io/fs"
	"syscall"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/usagetelemetry"
)

var (
	errAdversarialConfigInvalid    = errors.New("adversarial configuration invalid")
	errAdversarialSkillUnavailable = errors.New("adversarial skill unavailable")
)

var adversarialSentinelCodes = map[error]usagetelemetry.ErrorCode{
	errAdversarialConfigInvalid:    usagetelemetry.ErrorAdversarialConfigInvalid,
	errAdversarialSkillUnavailable: usagetelemetry.ErrorAdversarialSkillUnavailable,
}

// adversarialCopilotCodes admits only these Copilot failures forwarded from
// the adversarial run engine.
var adversarialCopilotCodes = map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
	execution.CodeProvider: usagetelemetry.ErrorAdversarialCopilotProviderFailed,
	execution.CodeStart:    usagetelemetry.ErrorAdversarialCopilotStartFailed,
	execution.CodeAuth:     usagetelemetry.ErrorAdversarialCopilotAuthFailed,
	execution.CodeCreate:   usagetelemetry.ErrorAdversarialCopilotSessionCreateFailed,
}

// adversarialSpecLoadError marks the --spec load boundary.
type adversarialSpecLoadError struct {
	path string
	err  error
}

func (e *adversarialSpecLoadError) Error() string { return e.err.Error() }
func (e *adversarialSpecLoadError) Unwrap() error { return e.err }

// adversarialOutputError marks a write into the user's --artifacts-dir.
type adversarialOutputError struct{ err error }

func (e *adversarialOutputError) Error() string { return e.err.Error() }
func (e *adversarialOutputError) Unwrap() error { return e.err }

// artifactsWriteError marks err only when the user chose the artifacts
// directory; a failure in waza's own temporary directory stays unclassified.
func artifactsWriteError(chosen bool, err error) error {
	if !chosen {
		return err
	}
	return &adversarialOutputError{err: err}
}

func classifyAdversarialError(err error) usagetelemetry.ErrorCode {
	return classifyErrorTree(err, func(err error) (usagetelemetry.ErrorCode, bool) {
		switch node := err.(type) { //nolint:errorlint // Exact per-node inspection; see classifyErrorTree.
		case *sentinelError:
			return adversarialSentinelCodes[node.sentinel], true
		case *adversarialSpecLoadError:
			return specLoadCode(node.path, node.err, usagetelemetry.ErrorAdversarialSpecNotFound, usagetelemetry.ErrorAdversarialSpecInvalid), true
		case *adversarialOutputError:
			return adversarialOutputCode(node.err), true
		case *orchestration.IncompleteOperationalCause:
			// Some errored tasks retained no cause, so a retained Copilot
			// failure cannot speak for the whole run.
			return usagetelemetry.NoErrorCode, true
		case *runCodedError:
			// The reused run pipeline writes --output; its other run codes
			// describe the synthesized spec, which is waza's.
			if node.code == usagetelemetry.ErrorRunOutputWriteFailed {
				return usagetelemetry.ErrorAdversarialOutputWriteFailed, true
			}
			return usagetelemetry.NoErrorCode, true
		}
		return copilotFailureNode(err, adversarialCopilotCodes)
	})
}

// adversarialOutputCode admits a write to the user's chosen location only
// when every leaf cause is a denied, missing or already-taken path, or a file
// and directory collision, which the user fixes by choosing another location. A
// full disk, other I/O failures and any mix with them stay unclassified, as in
// resultWriteError. The same collision with an existing file is ENOTDIR on
// Linux and ERROR_PATH_NOT_FOUND on Windows.
func adversarialOutputCode(err error) usagetelemetry.ErrorCode {
	if _, ok := errors.AsType[*fs.PathError](err); ok && everyLeaf(err, func(leaf error) bool {
		return errors.Is(leaf, fs.ErrPermission) || errors.Is(leaf, fs.ErrNotExist) ||
			errors.Is(leaf, fs.ErrExist) || errors.Is(leaf, syscall.ENOTDIR) || errors.Is(leaf, syscall.EISDIR)
	}) {
		return usagetelemetry.ErrorAdversarialOutputWriteFailed
	}
	return usagetelemetry.NoErrorCode
}
