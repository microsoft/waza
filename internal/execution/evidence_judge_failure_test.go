package execution

import (
	"context"
	"errors"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
)

// Only a runtime failure that nothing else accompanied carries the marker;
// cleanup, policy and cancellation failures leave the judge unclassified.
func TestEvidenceJudgeFailureMarksOnlyAnUnaccompaniedRuntimeFailure(t *testing.T) {
	private := errors.New("private failure text")
	for _, kind := range []string{"start", "create", "send", "send with shutdown", "send canceled", "create deadline", "shutdown", "stop", "no verdict", "success"} {
		t.Run(kind, func(t *testing.T) {
			evidenceJudgeTestProvider(t)
			plan := evidenceJudgeTestPlan{shutdown: &copilot.SessionShutdownData{}}
			var want *ExecutionDiagnostic
			sendFailure := func(_ context.Context, cfg *copilot.CreateSessionOptions) error {
				evidenceJudgeInvokeGrade(t, cfg)
				return private
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch kind {
			case "start":
				plan.startErr, want = private, &ExecutionDiagnostic{Stage: StageInitialize, Code: CodeStart}
			case "create":
				plan.createErr, want = private, &ExecutionDiagnostic{Stage: StageExecute, Code: CodeCreate}
			case "send":
				plan.send, want = sendFailure, &ExecutionDiagnostic{Stage: StageExecute, Code: CodeSend}
			case "send with shutdown":
				plan.send, plan.shutdownErr = sendFailure, private
			case "send canceled":
				plan.send = func(context.Context, *copilot.CreateSessionOptions) error {
					cancel()
					return private
				}
			case "create deadline":
				plan.createErr = errors.Join(context.DeadlineExceeded, private)
			case "shutdown":
				plan.shutdownErr = private
			case "stop":
				plan.stopErr = private
			case "no verdict":
				plan.send = func(context.Context, *copilot.CreateSessionOptions) error { return nil }
			}
			executor, _ := evidenceJudgeTestExecutor(t, plan)
			resp, err := executor.Execute(ctx, evidenceJudgeTestRequest())
			failure, marked := errors.AsType[*EvidenceJudgeFailure](err)
			if want == nil {
				require.False(t, marked, "%v", err)
				return
			}
			require.True(t, marked, "%v", err)
			require.Equal(t, *want, failure.Diagnostic)
			require.Equal(t, err.Error(), resp.ErrorMsg, "the marker never changes the text")
			_, diagnostic := errors.AsType[*DiagnosticError](err)
			require.True(t, diagnostic, "the wrapped diagnostic stays reachable")
		})
	}
}

func TestEvidenceJudgeFailureMarksAnInvalidProvider(t *testing.T) {
	clearCustomProviderEnv(t)
	t.Setenv("COPILOT_BASE_URL", "no-scheme")
	_, err := NewEvidenceJudgeExecutor().Execute(t.Context(), evidenceJudgeTestRequest())
	failure, marked := errors.AsType[*EvidenceJudgeFailure](err)
	require.True(t, marked, "%v", err)
	require.Equal(t, ExecutionDiagnostic{Stage: StageInitialize, Code: CodeProvider}, failure.Diagnostic)
}
