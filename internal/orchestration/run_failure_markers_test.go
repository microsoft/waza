package orchestration

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestSetupHookFailureNeverMarksCancellation(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cause := errors.New("hook failed")
	for name, tc := range map[string]struct {
		ctx context.Context
		err error
	}{
		"canceled context": {canceled, cause},
		"canceled cause":   {t.Context(), fmt.Errorf("hook: %w", context.Canceled)},
		"deadline cause":   {t.Context(), fmt.Errorf("hook: %w", context.DeadlineExceeded)},
	} {
		_, marked := errors.AsType[*SetupHookError](setupHookFailure(tc.ctx, tc.err))
		require.False(t, marked, name)
	}
}

// A new benchmark pass forgets an earlier pass's uncaused errored run.
func TestRunBenchmarkResetsIncompleteOperationalCause(t *testing.T) {
	runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{Name: "reuse"}, config.WithSpecDir(t.TempDir())), execution.NewMockEngine("mock"))
	cause := errors.New("typed")
	runner.recordOperationalCause(nil)
	runner.recordOperationalCause(cause)
	_, incomplete := errors.AsType[*IncompleteOperationalCause](runner.OperationalCause())
	require.True(t, incomplete)
	_, _ = runner.RunBenchmark(t.Context())
	runner.recordOperationalCause(cause)
	_, incomplete = errors.AsType[*IncompleteOperationalCause](runner.OperationalCause())
	require.False(t, incomplete)
}
