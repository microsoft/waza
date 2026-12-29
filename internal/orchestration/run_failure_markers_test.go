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

// Only a trial's own deadline, with the run still live, marks a timeout.
func TestMarkTrialTimeoutRequiresTheTrialDeadline(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cause := fmt.Errorf("trial timed out: %w", context.DeadlineExceeded)
	for name, tc := range map[string]struct {
		run        context.Context
		execErr    error
		controlled bool
		marked     bool
	}{
		"trial deadline":    {t.Context(), context.DeadlineExceeded, false, true},
		"run canceled":      {canceled, context.DeadlineExceeded, false, false},
		"trial canceled":    {t.Context(), context.Canceled, false, false},
		"no trial deadline": {t.Context(), nil, false, false},
		"controlled":        {t.Context(), context.DeadlineExceeded, true, false},
	} {
		resp := &execution.ExecutionResponse{ExecutionCause: cause}
		err := markTrialTimeout(tc.run, tc.execErr, tc.controlled, resp, cause)
		_, returned := errors.AsType[*TrialTimeoutError](err)
		_, retained := errors.AsType[*TrialTimeoutError](resp.ExecutionCause)
		require.Equal(t, tc.marked, returned, name)
		require.Equal(t, tc.marked, retained, name)
		require.EqualError(t, err, cause.Error(), name)
	}
	require.NoError(t, markTrialTimeout(t.Context(), context.DeadlineExceeded, false, nil, nil))

	mixed := errors.Join(cause, errors.New("denied"))
	resp := &execution.ExecutionResponse{ExecutionCause: mixed}
	err := markTrialTimeout(t.Context(), context.DeadlineExceeded, false, resp, mixed)
	_, returned := errors.AsType[*TrialTimeoutError](err)
	_, retained := errors.AsType[*TrialTimeoutError](resp.ExecutionCause)
	require.False(t, returned, "a timeout joined with another cause stays mixed")
	require.False(t, retained, "a timeout joined with another cause stays mixed")
}
