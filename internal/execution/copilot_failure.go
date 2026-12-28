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
