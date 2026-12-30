package orchestration

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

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

// Only a trial's own deadline, with the run still live, is the turn's owned
// preemption.
func TestTrialLedgerOwnsOnlyTheTrialDeadline(t *testing.T) {
	expired, cancelExpired := context.WithTimeout(t.Context(), 0)
	defer cancelExpired()
	canceledTurn, cancelTurn := context.WithCancel(t.Context())
	cancelTurn()
	canceledRun, cancelRun := context.WithCancel(t.Context())
	cancelRun()
	afterRunCancel, cancelAfter := context.WithTimeout(canceledRun, 0)
	defer cancelAfter()
	runDeadline, cancelRunDeadline := context.WithTimeout(t.Context(), 0)
	defer cancelRunDeadline()
	inherited, cancelInherited := context.WithTimeout(runDeadline, time.Hour)
	defer cancelInherited()
	lateRun, cancelLateRun := context.WithCancel(t.Context())
	deadlineFirst, cancelDeadlineFirst := context.WithTimeout(lateRun, 0)
	defer cancelDeadlineFirst()
	<-deadlineFirst.Done()
	cancelLateRun()
	for name, tc := range map[string]struct {
		run, turn context.Context
		marked    bool
	}{
		"trial deadline":                  {t.Context(), expired, true},
		"run canceled first":              {canceledRun, afterRunCancel, false},
		"inherited run deadline":          {runDeadline, inherited, false},
		"run canceled after the deadline": {lateRun, deadlineFirst, true},
		"turn canceled":                   {t.Context(), canceledTurn, false},
		"turn still live":                 {t.Context(), t.Context(), false},
	} {
		ledger := trialLedger(tc.run, tc.turn)
		ledger.Observe(context.DeadlineExceeded, errors.New("trial timed out: context deadline exceeded"), nil)
		_, marked := errors.AsType[*TrialTimeoutError](ledger.Cause())
		require.Equal(t, tc.marked, marked, name)
		require.EqualError(t, ledger.Cause(), "trial timed out: context deadline exceeded", name)
	}
}
