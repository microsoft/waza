package execution

import (
	"context"
	"errors"
	"fmt"
)

// CopilotFailure marks a Copilot initialization or session-creation failure
// with its typed diagnostic code, so usage telemetry can classify it without
// reading text. It never changes the error text or what the error wraps.
type CopilotFailure struct {
	Code DiagnosticCode
	Err  error
}

func (e *CopilotFailure) Error() string { return e.Err.Error() }
func (e *CopilotFailure) Unwrap() error { return e.Err }

// copilotFailure marks err with code unless the operation was canceled or
// timed out, which must never be classified as a Copilot failure.
func copilotFailure(ctx context.Context, code DiagnosticCode, err error) error {
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &CopilotFailure{Code: code, Err: err}
}

// copilotStartFailure marks a Start failure unless it joins several causes,
// such as a startup failure and a failed cleanup.
func copilotStartFailure(ctx context.Context, err error) error {
	return copilotSingleFailure(ctx, CodeStart, fmt.Errorf("copilot failed to start: %w", err))
}

// copilotSingleFailure marks err with code only when it has a single cause.
func copilotSingleFailure(ctx context.Context, code DiagnosticCode, err error) error {
	if independent, canceled := splitLeaves(err); len(independent) != 1 || canceled {
		return err
	}
	return copilotFailure(ctx, code, err)
}

// FirstEventTimeoutError marks a turn that produced no event within the
// first-event timeout while the caller's context was still live. Its text is
// the wrapped text.
type FirstEventTimeoutError struct{ Err error }

func (e *FirstEventTimeoutError) Error() string { return e.Err.Error() }
func (e *FirstEventTimeoutError) Unwrap() error { return e.Err }

// ToolPolicyViolationError marks tool calls the agent's tool policy denied.
// Its text is ToolPolicyViolationMessage.
type ToolPolicyViolationError struct{ Count int }

func (e *ToolPolicyViolationError) Error() string { return ToolPolicyViolationMessage(e.Count) }
