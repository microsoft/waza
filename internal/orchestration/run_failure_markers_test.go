package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/hooks"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestStartRunSetupMarksHookFailureWithUnchangedText(t *testing.T) {
	dir := t.TempDir()
	spec := &models.EvalSpec{Name: "hooks"}
	spec.Hooks.BeforeRun = []hooks.HookConfig{{Command: hookCommand(t, "fail-first", filepath.Join(dir, "marker")), ErrorOnFail: true}}
	_, err := StartRunSetup(t.Context(), config.NewEvalConfig(spec, config.WithSpecDir(dir)), false)
	require.ErrorContains(t, err, "before_run hook failed: ")
	_, marked := errors.AsType[*SetupHookError](err)
	require.True(t, marked)
}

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

func TestRunBenchmarkReportsNoTestCasesSentinel(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte("id: only\ninputs:\n  prompt: hi\n"), 0o600))
	spec := &models.EvalSpec{Name: "filtered", SkillName: "filtered", Tasks: []string{"task.yaml"}}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), execution.NewMockEngine("mock"), WithTaskFilters("no-such-task"))
	_, err := runner.RunBenchmark(t.Context())
	require.EqualError(t, err, "no test cases found")
	require.ErrorIs(t, err, ErrNoTestCases)
}
