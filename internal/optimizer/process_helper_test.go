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

func writeCustomProcessSuite(t *testing.T, processBlock string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755))

	evalYAML := `name: process-pin
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: process
  model: external-model
  process:
` + processBlock + `
metrics:
  - name: pass_rate
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(evalYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t1.yaml"), []byte("id: t1\nname: T1\ntags: [optimization]\ninputs:\n  prompt: hi\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t2.yaml"), []byte("id: t2\nname: T2\ntags: [qualification]\ninputs:\n  prompt: hi\n"), 0o600))
	return dir, specPath
}

func TestPinSuite_ProcessConfigAdmissionAndDrift(t *testing.T) {
	outsideDir := t.TempDir()
	outsideAdapter := filepath.Join(outsideDir, "adapter.py")
	require.NoError(t, os.WriteFile(outsideAdapter, []byte("#!/usr/bin/env python3\n"), 0o600))

	pinSuite := func(specPath string) (*SuitePin, error) {
		return PinSuite(SuiteOptions{
			SpecPath:          specPath,
			Target:            TargetContextOverlay,
			OptimizationTags:  []string{"optimization"},
			QualificationTags: []string{"qualification"},
			WazaVersion:       "test",
		})
	}

	// Out-of-root absolute command is rejected.
	_, specPath := writeCustomProcessSuite(t, "    command: '"+outsideAdapter+"'\n")
	_, err := pinSuite(specPath)
	require.ErrorContains(t, err, "outside the pinned")

	// Out-of-root absolute script arg (positional and flag=value) is rejected.
	_, specPath = writeCustomProcessSuite(t, "    command: python3\n    args: ['"+outsideAdapter+"']\n")
	_, err = pinSuite(specPath)
	require.ErrorContains(t, err, "outside the pinned")

	_, specPath = writeCustomProcessSuite(t, "    command: python3\n    args: ['--script="+outsideAdapter+"']\n")
	_, err = pinSuite(specPath)
	require.ErrorContains(t, err, "outside the pinned")

	// Relative command path and relative script arg are rejected.
	_, specPath = writeCustomProcessSuite(t, "    command: ./adapter.sh\n")
	_, err = pinSuite(specPath)
	require.ErrorContains(t, err, "relative to the working directory")

	_, specPath = writeCustomProcessSuite(t, "    command: python3\n    args: [adapter.py]\n")
	_, err = pinSuite(specPath)
	require.ErrorContains(t, err, "relative to the working directory")

	// In-suite absolute adapter script is admitted and drift fails Pin.Verify with CategorySuiteChanged.
	suiteDir, specPath := writeCustomProcessSuite(t, "    command: python3\n")
	inSuiteAdapter := filepath.Join(suiteDir, "adapter.py")
	require.NoError(t, os.WriteFile(inSuiteAdapter, []byte("print('v1')\n"), 0o600))
	require.NoError(t, os.WriteFile(specPath, []byte(`name: process-pin
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: process
  model: external-model
  process:
    command: python3
    args: ['`+inSuiteAdapter+`']
metrics:
  - name: pass_rate
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`), 0o600))

	pin, err := pinSuite(specPath)
	require.NoError(t, err)
	require.NoError(t, pin.Verify(nil))

	require.NoError(t, os.WriteFile(inSuiteAdapter, []byte("print('v2')\n"), 0o600))
	verifyErr := pin.Verify(nil)
	require.Error(t, verifyErr)
	var optErr *Error
	require.ErrorAs(t, verifyErr, &optErr)
	require.Equal(t, CategorySuiteChanged, optErr.Category)

	// URL flags on process adapters and program graders are admitted (not misclassified as relative files).
	_, urlProcSpec := writeCustomProcessSuite(t, "    command: my-adapter\n    args: ['--endpoint=https://api.example.com/v1', 'https://status.example.com/health']\n")
	_, err = pinSuite(urlProcSpec)
	require.NoError(t, err)

	_, urlProgSpec := writeCustomProcessSuite(t, "    command: my-adapter\n")
	require.NoError(t, os.WriteFile(urlProgSpec, []byte(`name: prog-url-pin
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: mock
graders:
  - name: check-url
    type: program
    config:
      command: curl
      args: ['--url=https://api.example.com/v1', '-s']
      timeout: 15
metrics:
  - name: pass_rate
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`), 0o600))
	_, err = pinSuite(urlProgSpec)
	require.NoError(t, err)
}

func TestOutcomeSpend_TokensUnavailableDoesNotReportMeasuredZero(t *testing.T) {
	// Turns-only usage (TokensUnavailable=true) must report SpendUnavailable, not SpendMeasured with 0 tokens.
	turnsOnly := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			Usage: &models.UsageStats{Turns: 2, TokensUnavailable: true, Provider: models.UsageProviderCustom},
		},
	}
	sp := outcomeSpend(turnsOnly)
	require.Equal(t, SpendUnavailable, sp.Status)
	require.Zero(t, sp.InputTokens)
	require.Zero(t, sp.OutputTokens)

	// Explicitly measured zero tokens (even with turns=0) survives AggregateUsageStats and reports SpendMeasured.
	measuredZeroAgg := models.AggregateUsageStats([]*models.UsageStats{
		{InputTokens: 0, OutputTokens: 0, Turns: 0, Provider: models.UsageProviderCustom},
	})
	require.NotNil(t, measuredZeroAgg)
	measuredZero := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{Usage: measuredZeroAgg},
	}
	spZero := outcomeSpend(measuredZero)
	require.Equal(t, SpendMeasured, spZero.Status)
}
