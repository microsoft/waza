package orchestration

import (
	"context"
	"errors"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

type commandMockFinalizerTestEngine struct {
	response    *execution.ExecutionResponse
	finalizeErr error
	executeErr  error
	finalized   bool
}

func (e *commandMockFinalizerTestEngine) Initialize(context.Context) error { return nil }
func (e *commandMockFinalizerTestEngine) Shutdown(context.Context) error   { return nil }
func (e *commandMockFinalizerTestEngine) SessionUsage(string) *models.UsageStats {
	return nil
}
func (e *commandMockFinalizerTestEngine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	if e.response == nil {
		e.response = &execution.ExecutionResponse{
			Success:      true,
			WorkspaceDir: "/workspace",
		}
	}
	return e.response, e.executeErr
}
func (e *commandMockFinalizerTestEngine) FinalizeCommandMocks(string) ([]models.CommandInvocation, error) {
	e.finalized = true
	return nil, e.finalizeErr
}

func TestCommandMockFinalizationErrorFailsRun(t *testing.T) {
	engine := &commandMockFinalizerTestEngine{finalizeErr: errors.New("command mock expected 2 call(s), got 1")}
	runner := NewEvalRunner(
		config.NewEvalConfig(&models.EvalSpec{Config: models.Config{TimeoutSec: 30}}),
		engine,
		WithSkipGraders(),
	)

	run := runner.executeRun(context.Background(), &models.TestCase{
		Stimulus: models.TaskStimulus{Message: "run az"},
	}, 1)

	require.False(t, engine.response.Success)
	require.Equal(t, models.StatusError, run.Status)
	require.Equal(t, engine.finalizeErr.Error(), run.ErrorMsg)
}

func TestCommandMockFinalizationRetainsExecutionFailure(t *testing.T) {
	executionErr := errors.New("model unavailable")
	finalizeErr := errors.New("command mock finalization failed")
	engine := &commandMockFinalizerTestEngine{
		finalizeErr: finalizeErr,
		response: &execution.ExecutionResponse{
			Success: false, ErrorMsg: "model unavailable; run waza models",
			ExecutionCause: executionErr, WorkspaceDir: t.TempDir(),
		},
	}
	runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{Config: models.Config{TimeoutSec: 30}}),
		engine, WithSkipGraders())
	result := runner.executeAttemptWithRequest(t.Context(), &models.TestCase{
		Stimulus: models.TaskStimulus{Message: "run"},
	}, 1, 1, nil, false)
	require.Equal(t, models.StatusError, result.run.Status)
	require.Contains(t, result.run.ErrorMsg, "model unavailable; run waza models")
	require.Contains(t, result.run.ErrorMsg, finalizeErr.Error())
	require.ErrorIs(t, result.cause, executionErr)
	require.ErrorIs(t, result.cause, finalizeErr)
}

func TestWorkspaceCaptureFailureFinalizesCommandMocks(t *testing.T) {
	captureErr := "workspace capture incomplete: file exceeds per-file limit"
	engine := &commandMockFinalizerTestEngine{
		finalizeErr: errors.New("command mock expected 2 call(s), got 1"),
		response: &execution.ExecutionResponse{
			Success:               false,
			ErrorMsg:              captureErr,
			WorkspaceCaptureError: captureErr,
			WorkspaceDir:          "/workspace",
		},
	}

	runner := NewEvalRunner(
		config.NewEvalConfig(&models.EvalSpec{Config: models.Config{TimeoutSec: 30}}),
		engine,
		WithSkipGraders(),
	)
	run := runner.executeRun(context.Background(), &models.TestCase{
		Stimulus: models.TaskStimulus{Message: "run az"},
	}, 1)

	require.True(t, engine.finalized)
	require.Equal(t, models.StatusError, run.Status)
	require.Contains(t, run.ErrorMsg, captureErr)
	require.Contains(t, run.ErrorMsg, engine.finalizeErr.Error())
	require.NotNil(t, run.InfrastructureDiagnostic)
	require.True(t, run.InfrastructureDiagnostic.AdditionalFailure)
}

func TestWorkspaceCaptureAndExecutionFailuresAreDistinct(t *testing.T) {
	for _, tc := range []struct {
		name       string
		executed   bool
		executeErr error
		additional bool
		precheck   bool
		cleanup    bool
	}{
		{name: "capture only", executed: true},
		{name: "execution and capture", additional: true},
		{name: "go error and capture", executed: true, executeErr: errors.New("private execution error"), additional: true},
		{name: "precheck without actor", precheck: true},
		{name: "precheck and cleanup failure", precheck: true, cleanup: true, additional: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captureErr := errors.New("capture /private/secret")
			message := captureErr.Error()
			if tc.cleanup {
				message += "; staged workspace cleanup failed; see workspace_dir"
			}
			engine := &commandMockFinalizerTestEngine{
				executeErr: tc.executeErr,
				response: &execution.ExecutionResponse{
					ExecutionSucceeded: tc.executed, WorkspaceCaptureError: captureErr.Error(),
					WorkspaceCaptureCause: captureErr, ErrorMsg: message, WorkspaceDir: t.TempDir(),
					WorkspaceCapturePrecheckFailed: tc.precheck, AdditionalInfrastructureFailure: tc.cleanup,
				},
			}
			runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{Config: models.Config{TimeoutSec: 30}}),
				engine, WithSkipGraders())
			run := runner.executeRun(t.Context(), &models.TestCase{Stimulus: models.TaskStimulus{Message: "run"}}, 1)
			require.NotNil(t, run.InfrastructureDiagnostic)
			require.Equal(t, tc.additional, run.InfrastructureDiagnostic.AdditionalFailure)
			require.Equal(t, models.CaptureFailed, run.InfrastructureDiagnostic.Code)
			if tc.cleanup {
				require.Contains(t, run.ErrorMsg, "staged workspace cleanup failed")
			}
		})
	}
}
