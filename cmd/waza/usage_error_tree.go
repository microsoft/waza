package main

import (
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/workspace"
)

// codedError marks a failure that its producer proved to be one typed cause.
// It never changes the error text or what the error wraps.
type codedError struct {
	code usagetelemetry.ErrorCode
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

func withErrorCode(code usagetelemetry.ErrorCode, err error) error {
	return &codedError{code: code, err: err}
}

// sentinelError attaches a failure-kind sentinel without changing the text.
type sentinelError struct{ sentinel, err error }

func (e *sentinelError) Error() string        { return e.err.Error() }
func (e *sentinelError) Unwrap() error        { return e.err }
func (e *sentinelError) Is(target error) bool { return target == e.sentinel }

func withSentinel(sentinel, err error) error {
	return &sentinelError{sentinel: sentinel, err: err}
}

// errorNodeClassifier classifies one node of an error tree. terminal reports
// that the node decides its subtree, even when code is NoErrorCode.
type errorNodeClassifier func(err error) (code usagetelemetry.ErrorCode, terminal bool)

// classifyErrorTree returns a code only when every leaf cause maps to the same
// code and none is unrecognized, so a mixed failure never joins a group it
// only partly explains. Repeated causes of one kind, such as several tasks
// failing authentication, share that code. A codedError is always terminal.
// It never reads text.
func classifyErrorTree(err error, node errorNodeClassifier) usagetelemetry.ErrorCode {
	causes := map[usagetelemetry.ErrorCode]bool{}
	var walk func(error)
	walk = func(err error) {
		if coded, ok := err.(*codedError); ok { //nolint:errorlint // Exact per-node inspection.
			causes[coded.code] = true
			return
		}
		if code, terminal := node(err); terminal {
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

// workspaceNodeCode admits a workspace sentinel only by the node's own Is
// method, through a per-command table; other sentinels stay unclassified.
func workspaceNodeCode(err error, codes map[error]usagetelemetry.ErrorCode) (usagetelemetry.ErrorCode, bool) {
	marker, ok := err.(interface{ Is(error) bool })
	if !ok {
		return usagetelemetry.NoErrorCode, false
	}
	for _, sentinel := range []error{workspace.ErrSkillNotFound, workspace.ErrCwdUnavailable} {
		if marker.Is(sentinel) {
			code, admitted := codes[sentinel]
			return code, admitted
		}
	}
	return usagetelemetry.NoErrorCode, false
}

// copilotFailureNode admits a typed Copilot failure through a per-command
// table; a diagnostic code missing from the table stays unclassified.
func copilotFailureNode(err error, codes map[execution.DiagnosticCode]usagetelemetry.ErrorCode) (usagetelemetry.ErrorCode, bool) {
	if failure, ok := err.(*execution.CopilotFailure); ok { //nolint:errorlint // Exact per-node inspection.
		return codes[failure.Code], true
	}
	return usagetelemetry.NoErrorCode, false
}
