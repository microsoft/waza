package optimizer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

type spyOptimizerHelper struct {
	initErr       error
	shutdownErr   error
	initCalls     atomic.Int32
	executeCalls  atomic.Int32
	shutdownCalls atomic.Int32
}

func (s *spyOptimizerHelper) Initialize(context.Context) error {
	s.initCalls.Add(1)
	return s.initErr
}

func (s *spyOptimizerHelper) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	s.executeCalls.Add(1)
	for _, tool := range req.Tools {
		if tool.Name == "set_waza_grade_pass" {
			_, _ = tool.Handler(copilot.ToolInvocation{
				ToolName:  "set_waza_grade_pass",
				Arguments: map[string]any{"description": "ok", "reason": "verified by helper"},
			})
		}
	}
	return &execution.ExecutionResponse{SessionID: "opt-helper-1", Success: true, FinalOutput: "graded"}, nil
}

func (s *spyOptimizerHelper) Shutdown(context.Context) error {
	s.shutdownCalls.Add(1)
	return s.shutdownErr
}

func (s *spyOptimizerHelper) SessionUsage(string) *models.UsageStats { return nil }

func writeProcessPromptSuite(t *testing.T) *SuitePin {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755))

	evalYAML := `name: process-opt
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: process
  model: external-model
  judge_model: copilot-judge
  process:
    command: my-adapter
graders:
  - name: quality
    type: prompt
    config:
      prompt: Verify quality.
metrics:
  - name: pass_rate
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`
	taskYAML := `id: t1
name: Task 1
tags: [optimization]
inputs:
  prompt: hello
`
	qualYAML := `id: t2
name: Task 2
tags: [qualification]
inputs:
  prompt: world
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(evalYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t1.yaml"), []byte(taskYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t2.yaml"), []byte(qualYAML), 0o600))

	pin, err := PinSuite(SuiteOptions{
		SpecPath:          specPath,
		Target:            TargetContextOverlay,
		OptimizationTags:  []string{"optimization"},
		QualificationTags: []string{"qualification"},
		WazaVersion:       "test",
	})
	require.NoError(t, err)
	return pin
}

func TestHarnessEvaluator_ProcessHelperLifecycleAndValidation(t *testing.T) {
	pin := writeProcessPromptSuite(t)
	req := EvaluateRequest{
		Index:       0,
		CandidateID: "cand-0",
		Split:       Split{Name: "optimization", TestIDs: []string{"t1"}},
	}

	// 1) Without HelperEngineFactory, a process suite with a prompt grader fails fast with CategoryInvalidConfig.
	actorCalls := 0
	noHelperEval := &HarnessEvaluator{
		Pin:    pin,
		Target: TargetContextOverlay,
		EngineFactory: func(cfg models.Config) (execution.AgentEngine, error) {
			actorCalls++
			return execution.NewMockEngine(cfg.ModelID), nil
		},
		OutputDir:   filepath.Join(t.TempDir(), "out-no-helper"),
		WazaVersion: "test",
	}
	res := noHelperEval.Evaluate(t.Context(), req)
	require.Equal(t, CategoryInvalidConfig, res.State)
	require.Contains(t, res.Error, "HelperEngineFactory")
	require.Zero(t, actorCalls, "actor engine must not be constructed when helper requirement fails")

	// 2) With HelperEngineFactory, independent prompt grading routes to the helper and shuts it down.
	helper := &spyOptimizerHelper{}
	withHelperEval := &HarnessEvaluator{
		Pin:    pin,
		Target: TargetContextOverlay,
		EngineFactory: func(cfg models.Config) (execution.AgentEngine, error) {
			eng := execution.NewMockEngine(cfg.ModelID)
			_ = eng.Initialize(t.Context())
			return eng, nil
		},
		HelperEngineFactory: func(models.Config) (execution.AgentEngine, error) {
			return helper, nil
		},
		OutputDir:   filepath.Join(t.TempDir(), "out-with-helper"),
		WazaVersion: "test",
	}
	okRes := withHelperEval.Evaluate(t.Context(), req)
	require.Equal(t, StateScored, okRes.State, "error: %s", okRes.Error)
	require.Equal(t, int32(1), helper.initCalls.Load())
	require.Equal(t, int32(1), helper.executeCalls.Load())
	require.Equal(t, int32(1), helper.shutdownCalls.Load())

	// 3) If helper Initialize fails, HarnessEvaluator runs bounded Shutdown and surfaces both errors.
	failingHelper := &spyOptimizerHelper{
		initErr:     errors.New("helper init failed"),
		shutdownErr: errors.New("helper cleanup failed"),
	}
	failingEval := &HarnessEvaluator{
		Pin:    pin,
		Target: TargetContextOverlay,
		EngineFactory: func(cfg models.Config) (execution.AgentEngine, error) {
			t.Fatal("actor engine must not be constructed when helper init fails")
			return nil, nil
		},
		HelperEngineFactory: func(models.Config) (execution.AgentEngine, error) {
			return failingHelper, nil
		},
		OutputDir:   filepath.Join(t.TempDir(), "out-fail-helper"),
		WazaVersion: "test",
	}
	failRes := failingEval.Evaluate(t.Context(), req)
	require.Equal(t, CategoryInfrastructureFailure, failRes.State)
	require.Contains(t, failRes.Error, "helper init failed")
	require.Contains(t, failRes.Error, "helper cleanup failed")
	require.Equal(t, int32(1), failingHelper.initCalls.Load())
	require.Equal(t, int32(1), failingHelper.shutdownCalls.Load(), "partially initialized helper must be shut down on Initialize failure")
}
