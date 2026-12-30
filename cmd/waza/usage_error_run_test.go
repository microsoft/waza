package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/registry"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyRunErrorUsesOnlyTypedCauses(t *testing.T) {
	const spec = `C:\Users\alice\secret\eval.yaml`
	missing := &runSpecLoadError{path: spec, err: fmt.Errorf("failed to load spec: %w", &fs.PathError{Op: "open", Path: spec, Err: fs.ErrNotExist})}
	invalid := &runSpecLoadError{path: spec, err: fmt.Errorf("failed to load spec: %w",
		errors.Join(errors.New("ghp_secret at line 3"), models.ErrInvalidEvalSpec))}
	offline := &registry.OfflineCacheUnavailableError{Ref: "github.com/private/repo@v1", Path: "/home/alice/cache"}
	untrusted := &registry.ProgramGraderTrustError{Path: "/home/alice/grader.sh"}
	auth := &execution.CopilotFailure{Code: execution.CodeAuth, Err: errors.New("copilot is not authenticated")}
	create := &execution.CopilotFailure{Code: execution.CodeCreate, Err: errors.New("model gpt-private unavailable")}
	send := &execution.CopilotFailure{Code: execution.CodeSend, Err: errors.New("session error: boom")}
	resume := &execution.CopilotFailure{Code: execution.CodeResume, Err: errors.New("failed to resume session")}

	for name, tc := range map[string]struct {
		err  error
		want usagetelemetry.ErrorCode
	}{
		"missing spec":             {missing, usagetelemetry.ErrorRunSpecNotFound},
		"invalid spec":             {invalid, usagetelemetry.ErrorRunSpecInvalid},
		"aborted invalid spec":     {&runAbortError{err: invalid}, usagetelemetry.ErrorRunSpecInvalid},
		"offline module":           {fmt.Errorf("resolve: %w", offline), usagetelemetry.ErrorRunModuleOfflineMissing},
		"untrusted grader":         {&runAbortError{err: untrusted}, usagetelemetry.ErrorRunProgramGraderUntrusted},
		"same cause joined":        {errors.Join(offline, fmt.Errorf("again: %w", offline)), usagetelemetry.ErrorRunModuleOfflineMissing},
		"distinct causes joined":   {errors.Join(missing, untrusted), usagetelemetry.NoErrorCode},
		"unknown sibling":          {errors.Join(missing, errors.New("cleanup")), usagetelemetry.NoErrorCode},
		"canceled sibling":         {errors.Join(&runAbortError{err: invalid}, context.Canceled), usagetelemetry.NoErrorCode},
		"deadline sibling":         {errors.Join(missing, context.DeadlineExceeded), usagetelemetry.NoErrorCode},
		"childless wrapper":        {errors.Join(missing, fmt.Errorf("%w %w", nil, nil)), usagetelemetry.NoErrorCode},
		"other file missing":       {&runSpecLoadError{path: spec, err: &fs.PathError{Op: "open", Path: "schema.json", Err: fs.ErrNotExist}}, usagetelemetry.NoErrorCode},
		"permission denied":        {&runSpecLoadError{path: spec, err: &fs.PathError{Op: "open", Path: spec, Err: fs.ErrPermission}}, usagetelemetry.NoErrorCode},
		"invalid outside boundary": {fmt.Errorf("later: %w", models.ErrInvalidEvalSpec), usagetelemetry.NoErrorCode},
		"missing outside boundary": {&fs.PathError{Op: "open", Path: spec, Err: fs.ErrNotExist}, usagetelemetry.NoErrorCode},
		"text only":                {errors.New(offline.Error()), usagetelemetry.NoErrorCode},
		"nil":                      {nil, usagetelemetry.NoErrorCode},
		"copilot auth":             {fmt.Errorf("failed to initialize agent: %w", auth), usagetelemetry.ErrorRunCopilotAuthFailed},
		"auth with cleanup error":  {fmt.Errorf("failed to initialize agent: %w", errors.Join(auth, errors.New("stop failed"))), usagetelemetry.NoErrorCode},
		"every task create failed": {&BenchmarkError{Message: "m", Cause: errors.Join(create, create)}, usagetelemetry.ErrorRunCopilotSessionCreateFailed},
		"create mixed with other":  {&BenchmarkError{Message: "m", Cause: errors.Join(create, errors.New("send"))}, usagetelemetry.NoErrorCode},
		"unadmitted copilot code":  {&execution.CopilotFailure{Code: execution.CodeExecute, Err: errors.New("x")}, usagetelemetry.NoErrorCode},
		"every task send failed":   {&BenchmarkError{Message: "m", Cause: errors.Join(send, send)}, usagetelemetry.ErrorRunCopilotSendFailed},
		"send mixed with resume":   {&BenchmarkError{Message: "m", Cause: errors.Join(send, resume)}, usagetelemetry.NoErrorCode},
		"resume failed":            {fmt.Errorf("benchmark failed: %w", resume), usagetelemetry.ErrorRunCopilotResumeFailed},
		"task timed out":           {&BenchmarkError{Message: "m", Cause: &orchestration.TrialTimeoutError{Err: context.DeadlineExceeded}}, usagetelemetry.ErrorRunTaskTimedOut},
		"first event timeout":      {&BenchmarkError{Message: "m", Cause: &execution.FirstEventTimeoutError{Err: errors.New("x")}}, usagetelemetry.ErrorRunCopilotFirstEventTimeout},
		"tool policy denied":       {&BenchmarkError{Message: "m", Cause: &execution.ToolPolicyViolationError{Count: 1}}, usagetelemetry.ErrorRunToolPolicyDenied},
		"denial with send failure": {&BenchmarkError{Message: "m", Cause: errors.Join(send, &execution.ToolPolicyViolationError{Count: 1})}, usagetelemetry.NoErrorCode},
		"discovery incomplete":     {discoveryIncompleteError(errors.New("some")), usagetelemetry.ErrorRunDiscoveryIncomplete},
		"setup hook":               {fmt.Errorf("benchmark failed: %w", &orchestration.SetupHookError{Err: errors.New("exit status 1")}), usagetelemetry.ErrorRunSetupHookFailed},
		"no tasks":                 {fmt.Errorf("benchmark failed: %w", orchestration.ErrNoTestCases), usagetelemetry.ErrorRunNoTasksSelected},
		"no tasks as text":         {errors.New(orchestration.ErrNoTestCases.Error()), usagetelemetry.NoErrorCode},
		"duplicate model":          {&runAbortError{err: duplicateModelError(errors.New("m"))}, usagetelemetry.ErrorRunDuplicateModel},
		"invalid options":          {runOptionError(errors.New("--trials")), usagetelemetry.ErrorRunInvalidOptions},
		"discovery empty":          {discoveryEmptyError(errors.New("none")), usagetelemetry.ErrorRunDiscoveryEmpty},
		"workspace no eval":        {workspaceNoEvalError(errNoSkillsDetected), usagetelemetry.ErrorRunWorkspaceNoEval},
		"workspace as text":        {errors.New(errNoSkillsDetected.Error()), usagetelemetry.NoErrorCode},
		"output denied":            {&finalizedOutcomeError{err: resultWriteError(fmt.Errorf("save: %w", &fs.PathError{Op: "open", Path: spec, Err: fs.ErrPermission}))}, usagetelemetry.ErrorRunOutputWriteFailed},
		"output dir missing":       {resultWriteError(&fs.PathError{Op: "open", Path: spec, Err: fs.ErrNotExist}), usagetelemetry.ErrorRunOutputWriteFailed},
		"output other io":          {resultWriteError(errors.New("no space left on device")), usagetelemetry.NoErrorCode},
		"output denied and eio":    {resultWriteError(errors.Join(fs.ErrPermission, errors.New("input/output error"))), usagetelemetry.NoErrorCode},
		"output denied joined":     {resultWriteError(errors.Join(&fs.PathError{Op: "chmod", Path: spec, Err: fs.ErrPermission}, fs.ErrNotExist)), usagetelemetry.ErrorRunOutputWriteFailed},
		"output denied canceled":   {errors.Join(resultWriteError(fs.ErrPermission), context.Canceled), usagetelemetry.NoErrorCode},
		"partial write denied":     {&BenchmarkError{Message: "m", Cause: errors.Join(resultWriteError(fs.ErrPermission), resultWriteError(fs.ErrPermission))}, usagetelemetry.ErrorRunOutputWriteFailed},
		"option and output":        {errors.Join(runOptionError(errors.New("x")), resultWriteError(fs.ErrPermission)), usagetelemetry.NoErrorCode}} {
		assert.Equal(t, tc.want, classifyRunError(tc.err), name)
	}
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("run", errors.Join(missing, context.Canceled), true))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("aggregate", missing, true))
}

// Taxonomy 1.1 ships on: a waza run spec failure is sent as schema 1.3
// without changing output or exit status. With the gate off it keeps the
// unchanged 1.0 event.
func TestUsageTelemetry_RunSpecErrorsUseSchema13(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	dir := t.TempDir()
	missing := filepath.Join(dir, "secret-missing", "eval.yaml")
	invalid := filepath.Join(dir, "invalid.yaml")
	require.NoError(t, os.WriteFile(invalid, []byte("name: [unterminated\n"), 0o600))
	badConfig := filepath.Join(dir, "bad-config.yaml")
	require.NoError(t, os.WriteFile(badConfig, []byte("name: x\nconfig:\n  workspace_capture: bogus\ntasks:\n  - t.yaml\n"), 0o600))
	badField := filepath.Join(dir, "bad-field.yaml")
	require.NoError(t, os.WriteFile(badField, []byte("name: x\ntasks: {path: task.yaml}\n"), 0o600))

	for name, tc := range map[string]struct {
		args []string
		code string
	}{
		"missing":                  {[]string{missing}, "run_spec_not_found"},
		"invalid":                  {[]string{invalid}, "run_spec_invalid"},
		"runner-compat syntax":     {[]string{"--runner-compat", invalid}, "run_spec_invalid"},
		"runner-compat config":     {[]string{"--runner-compat", badConfig}, "run_spec_invalid"},
		"runner-compat field type": {[]string{"--runner-compat", badField}, "run_spec_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--no-update-check", "run"}, tc.args...)
			off := invokeCLI(t, args...)
			restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
			defer restore()

			inert := func() invocation {
				defer usagetelemetry.OverrideErrorTaxonomy11ForTesting(false)()
				return invokeCLI(t, args...)
			}()
			assert.Equal(t, off, inert)
			for _, event := range collector.take() {
				assert.Equal(t, "1.0", event["schema_version"], "taxonomy 1.1 is inert when its gate is off")
				assert.NotContains(t, event, "error_code")
			}

			on := invokeCLI(t, args...)
			assert.Equal(t, off, on)
			assert.NotEqual(t, ExitSuccess, on.code)
			var command map[string]any
			for _, event := range collector.take() {
				if event["event"] == "command_completed" {
					command = event
				}
			}
			require.NotNil(t, command)
			assert.Equal(t, "1.3", command["schema_version"])
			assert.Equal(t, "1.1", command["taxonomy_version"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
			assert.NotContains(t, string(body), "yaml")
		})
	}
}

type mixedCauseEngine struct{ *execution.MockEngine }

func (e *mixedCauseEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	resp := &execution.ExecutionResponse{ErrorMsg: "tool denied by policy", WorkspaceDir: req.WorkspaceDir}
	if req.Message == "create" {
		resp.ErrorMsg, resp.ExecutionCause = "failed to create session", &execution.CopilotFailure{Code: execution.CodeCreate, Err: errors.New("x")}
	}
	return resp, nil
}

// A run whose other errored task retained no cause, such as a tool-policy
// denial, must not be classified by the one typed cause that was retained.
func TestClassifyRunErrorWithholdsCodeWhenAnErroredRunHasNoCause(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"create", "deny"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, id+".yaml"), []byte("id: "+id+"\ninputs:\n  prompt: "+id+"\n"), 0o600))
	}
	spec := &models.EvalSpec{Name: "m", SkillName: "m", Tasks: []string{"*.yaml"}, Config: models.Config{TimeoutSec: 30, TrialsPerTask: 1}}
	runner := orchestration.NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), &mixedCauseEngine{execution.NewMockEngine("m")}, orchestration.WithSkipGraders())
	outcome, err := runner.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Equal(t, 2, outcome.Digest.Errors)
	cause := runnerOperationalCause(runner)
	require.ErrorContains(t, cause, "failed to create session")
	assert.Equal(t, usagetelemetry.NoErrorCode, classifyRunError(benchmarkErrorWithDetails("benchmark completed", outcome, cause)))
}

type timeoutEngine struct{ *execution.MockEngine }

func (e *timeoutEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	<-ctx.Done()
	err := fmt.Errorf("trial timed out: %w", ctx.Err())
	req.Causes.Observe(ctx.Err(), err, nil)
	return &execution.ExecutionResponse{ErrorMsg: err.Error(), ExecutionCause: req.Causes.Cause(), WorkspaceDir: req.WorkspaceDir}, nil
}

// followUpTimeoutEngine completes the first turn and times out on the next.
type followUpTimeoutEngine struct{ *execution.MockEngine }

func (e *followUpTimeoutEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	if req.Message == "slow" {
		return e.MockEngine.Execute(ctx, req)
	}
	return (&timeoutEngine{e.MockEngine}).Execute(ctx, req)
}

// A trial that exhausts its own timeout, in its first turn or a follow-up, is
// classified through the runner's retained cause.
func TestClassifyRunErrorCodesATrialTimeout(t *testing.T) {
	for name, engine := range map[string]execution.AgentEngine{
		"first turn": &timeoutEngine{execution.NewMockEngine("m")},
		"follow-up":  &followUpTimeoutEngine{execution.NewMockEngine("m")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "slow.yaml"), []byte("id: slow\ninputs:\n  prompt: slow\n  follow_up_prompts: [more]\n"), 0o600))
			spec := &models.EvalSpec{Name: "m", SkillName: "m", Tasks: []string{"*.yaml"}, Config: models.Config{TimeoutSec: 1, TrialsPerTask: 1}}
			runner := orchestration.NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), engine, orchestration.WithSkipGraders())
			outcome, err := runner.RunBenchmark(t.Context())
			require.NoError(t, err)
			require.Equal(t, 1, outcome.Digest.Errors)
			cause := runnerOperationalCause(runner)
			require.ErrorContains(t, cause, "trial timed out")
			benchErr := benchmarkErrorWithDetails("benchmark completed", outcome, cause)
			code := classifyRunError(benchErr)
			assert.Equal(t, usagetelemetry.ErrorRunTaskTimedOut, code)
			var stderr bytes.Buffer
			reportExitWith(&stderr, benchErr, failureContext{code: code, annotate: true})
			assert.Contains(t, stderr.String(), "(run_task_timed_out)", "a task timeout prints its fault line")
		})
	}
}
