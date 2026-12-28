package execution

import (
	"context"
	"errors"
	"fmt"
	"time"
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
	if joinsCauses(err) {
		return err
	}
	return copilotFailure(ctx, code, err)
}

// joinsCauses reports whether err's tree has more than one leaf cause.
func joinsCauses(err error) bool {
	switch node := err.(type) { //nolint:errorlint // Exact per-node walk; errors.As would skip sibling counts.
	case interface{ Unwrap() []error }:
		causes := node.Unwrap()
		return len(causes) > 1 || len(causes) == 1 && joinsCauses(causes[0])
	case interface{ Unwrap() error }:
		return joinsCauses(node.Unwrap())
	}
	return false
}

// FirstEventTimeoutError marks a turn that produced no event within the
// first-event timeout while the caller's context was still live. Its text is
// the wrapped text.
type FirstEventTimeoutError struct{ Err error }

func (e *FirstEventTimeoutError) Error() string { return e.Err.Error() }
func (e *FirstEventTimeoutError) Unwrap() error { return e.Err }

// firstEventTimeoutFailure reports a session-start hang, marked only when ctx,
// the parent of the watchdog's send context, is still live.
func firstEventTimeoutFailure(ctx context.Context, timeout time.Duration) error {
	err := fmt.Errorf("session start timeout: no first turn within %s (no turn event arrived): %w", timeout, errFirstEventTimeout)
	if ctx.Err() != nil {
		return err
	}
	return &FirstEventTimeoutError{Err: err}
}

// ToolPolicyViolationError marks tool calls the agent's tool policy denied.
// Its text is ToolPolicyViolationMessage.
type ToolPolicyViolationError struct{ Count int }

func (e *ToolPolicyViolationError) Error() string { return ToolPolicyViolationMessage(e.Count) }

// withToolPolicyCause adds a denial to the retained execution cause, so a
// denial alongside another failure stays a mixed cause.
func withToolPolicyCause(cause error, count int) error {
	return errors.Join(cause, &ToolPolicyViolationError{Count: count})
}
