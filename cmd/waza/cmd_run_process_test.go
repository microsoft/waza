package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/registry"
	"github.com/stretchr/testify/require"
)

func TestRunProcessCLIHelperProcess(t *testing.T) {
	if os.Getenv("WAZA_TEST_CLI_PROCESS_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			os.Exit(2)
		}
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "0.1", "name": "cli-helper"},
			})
		case "execute":
			var params struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal(req.Params, &params)
			finalOut := "handled: " + params.Message
			if params.Message == "ask-env" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      77,
					"method":  "user_input",
					"params": map[string]any{
						"question":      "Target environment?",
						"choices":       []string{"staging", "prod"},
						"allowFreeform": false,
						"sessionId":     "cli-sess-1",
					},
				})
				if !scanner.Scan() {
					os.Exit(3)
				}
				var reply struct {
					Result struct {
						Answer string `json:"answer"`
					} `json:"result"`
				}
				_ = json.Unmarshal(scanner.Bytes(), &reply)
				finalOut = "deployed:" + reply.Result.Answer
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"sessionId":      "cli-sess-1",
					"finalOutput":    finalOut,
					"modelId":        "external-model",
					"success":        true,
					"workspaceFiles": map[string]string{"report.txt": finalOut},
				},
			})
		case "shutdown":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestRunCommand_ProcessExecutorEndToEndWithBidirectionalUserInput(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)

	// Prove deterministic-only + scripted-user-input process runs never touch Copilot SDK.
	prevClientFn := newCopilotClientFn
	t.Cleanup(func() { newCopilotClientFn = prevClientFn })
	newCopilotClientFn = func(*copilot.ClientOptions) execution.CopilotClient {
		t.Fatal("Copilot SDK helper must not initialize when no LLM responder/grader runs")
		return nil
	}

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755))

	specYAML := fmt.Sprintf(`schemaVersion: "2.0"
name: process-cli-e2e
scenario: interactive-deploy
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: process
  model: external-model
  native_user_input: true
  process:
    command: %q
    args: ["-test.run=^TestRunProcessCLIHelperProcess$"]
    env:
      WAZA_TEST_CLI_PROCESS_HELPER: "1"
graders:
  - name: deployed
    type: text
    config:
      contains: ["deployed:staging"]
  - name: report_file
    type: file
    config:
      must_exist: ["report.txt"]
metrics:
  - name: accuracy
    weight: 1.0
    threshold: 1.0
tasks:
  - tasks/*.yaml
`, os.Args[0])

	taskYAML := `id: deploy-staging
name: Deploy Staging
inputs:
  prompt: ask-env
user_input_responses:
  - question: "Target environment\\?"
    answer: staging
`
	specPath := filepath.Join(dir, "eval.yaml")
	outPath := filepath.Join(dir, "results.json")
	require.NoError(t, os.WriteFile(specPath, []byte(specYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "deploy.yaml"), []byte(taskYAML), 0o600))

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--output", outPath})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	require.NoError(t, cmd.Execute())

	raw, err := os.ReadFile(outPath)
	require.NoError(t, err)
	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(raw, &outcome))
	require.Equal(t, "process", outcome.Setup.EngineType)
	require.Equal(t, 1, outcome.Digest.Succeeded)
	require.Len(t, outcome.TestOutcomes, 1)
	require.Len(t, outcome.TestOutcomes[0].Runs, 1)
	run := outcome.TestOutcomes[0].Runs[0]
	require.Equal(t, models.StatusPassed, run.Status)
	require.NotNil(t, run.UserInputRequests)
	require.Len(t, *run.UserInputRequests, 1)
	require.Equal(t, "Target environment?", (*run.UserInputRequests)[0].Question)
	require.Equal(t, "staging", *(*run.UserInputRequests)[0].Answer)
}

type stubDeletableEngine struct {
	*execution.MockEngine
	initErr    error
	initFn     func(context.Context) error
	shutdownFn func(context.Context) error
	deleted    []string
	usage      map[string]*models.UsageStats
	obs        map[string]execution.SessionUsageObservation
	revs       map[string]uint64
}

func (s *stubDeletableEngine) Initialize(ctx context.Context) error {
	if s.initFn != nil {
		return s.initFn(ctx)
	}
	if s.initErr != nil {
		return s.initErr
	}
	return s.MockEngine.Initialize(ctx)
}

func (s *stubDeletableEngine) Shutdown(ctx context.Context) error {
	if s.shutdownFn != nil {
		return s.shutdownFn(ctx)
	}
	return s.MockEngine.Shutdown(ctx)
}

func (s *stubDeletableEngine) SessionUsage(sessionID string) *models.UsageStats {
	return s.usage[sessionID]
}

func (s *stubDeletableEngine) SessionUsageObservation(sessionID string) execution.SessionUsageObservation {
	return s.obs[sessionID]
}

func (s *stubDeletableEngine) SessionUsageRevision(sessionID string) uint64 {
	return s.revs[sessionID]
}

func (s *stubDeletableEngine) DeleteSession(_ context.Context, sessionID string) error {
	s.deleted = append(s.deleted, sessionID)
	return nil
}

func TestLazyHelperEngine_ForwardsDeleteSessionAndFinalizePropagatesError(t *testing.T) {
	stub := &stubDeletableEngine{
		MockEngine: execution.NewMockEngine("m"),
		usage:      map[string]*models.UsageStats{"sess-42": {InputTokens: 7}},
		obs: map[string]execution.SessionUsageObservation{
			"sess-42": {Source: "rpc", Complete: true, ModelAttributionComplete: true, Models: []string{"gpt-judge"}},
		},
		revs: map[string]uint64{"sess-42": 3},
	}
	helper := &lazyHelperEngine{factory: func() execution.AgentEngine { return stub }}

	require.NoError(t, helper.Initialize(t.Context()))
	require.Nil(t, helper.SessionUsage("sess-42"))
	require.Equal(t, execution.SessionUsageObservation{}, helper.SessionUsageObservation("sess-42"))
	require.Zero(t, helper.SessionUsageRevision("sess-42"))
	require.NoError(t, helper.DeleteSession(t.Context(), "unused"))
	require.Empty(t, stub.deleted)

	_, err := helper.Execute(t.Context(), &execution.ExecutionRequest{Message: "hi"})
	require.NoError(t, err)
	require.Equal(t, 7, helper.SessionUsage("sess-42").InputTokens)
	require.Equal(t, stub.obs["sess-42"], helper.SessionUsageObservation("sess-42"))
	require.Equal(t, uint64(3), helper.SessionUsageRevision("sess-42"))
	require.NoError(t, helper.DeleteSession(t.Context(), "sess-42"))
	require.Equal(t, []string{"sess-42"}, stub.deleted)
	require.NoError(t, helper.Shutdown(t.Context()))
	require.NoError(t, helper.Shutdown(t.Context()), "shutdown is idempotent")

	_, err = helper.Execute(t.Context(), &execution.ExecutionRequest{Message: "after-shutdown"})
	require.ErrorContains(t, err, "already shut down")

	// Helper init error runs bounded Shutdown before returning and preserves both init & cleanup errors.
	initBoom := errors.New("init boom")
	cleanupBoom := errors.New("cleanup boom")
	var failShutCalls atomic.Int32
	failing := &lazyHelperEngine{factory: func() execution.AgentEngine {
		return &stubDeletableEngine{
			MockEngine: execution.NewMockEngine("m"),
			initErr:    initBoom,
			shutdownFn: func(context.Context) error {
				failShutCalls.Add(1)
				return cleanupBoom
			},
		}
	}}
	_, err = failing.Execute(t.Context(), &execution.ExecutionRequest{Message: "hi"})
	require.ErrorIs(t, err, initBoom)
	require.ErrorIs(t, err, cleanupBoom)
	require.Equal(t, int32(1), failShutCalls.Load(), "failed init must shut down partially initialized helper engine")

	// Non-process spec returns a no-op helper finisher.
	var opts []orchestration.RunnerOption
	noopFinish := attachProcessHelperEngine(t.Context(), &models.EvalSpec{Config: models.Config{EngineType: "mock"}}, &opts)
	require.Empty(t, opts)
	require.NoError(t, noopFinish(&models.EvaluationOutcome{}))

	// finalizeRunEngines propagates helper shutdown error, actor shutdown error, and canceled context.
	_, scope := execution.NewUsageScope(t.Context())
	wantErr := errors.New("helper cleanup timed out")
	err = finalizeRunEngines(
		t.Context(),
		&models.EvaluationOutcome{},
		execution.NewMockEngine("m"),
		func() error { return nil },
		func(*models.EvaluationOutcome) error { return wantErr },
		scope,
	)
	require.ErrorIs(t, err, wantErr)

	actorErr := errors.New("actor shutdown failed")
	helperCalled := false
	err = finalizeRunEngines(
		t.Context(),
		&models.EvaluationOutcome{},
		execution.NewMockEngine("m"),
		func() error { return actorErr },
		func(*models.EvaluationOutcome) error { helperCalled = true; return nil },
		scope,
	)
	require.ErrorIs(t, err, actorErr)
	require.True(t, helperCalled)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	helperCalled = false
	err = finalizeRunEngines(
		canceled,
		&models.EvaluationOutcome{},
		execution.NewMockEngine("m"),
		func() error { return nil },
		func(*models.EvaluationOutcome) error { helperCalled = true; return nil },
		scope,
	)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, helperCalled)
}

func TestRunCommand_ProcessEngineOverridesBothDirections(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t1.yaml"), []byte("id: t1\nname: T1\ninputs:\n  prompt: ping\n"), 0o600))

	// 1) Process YAML overridden to --engine mock succeeds (inactive config.process cleared).
	procYAML := fmt.Sprintf(`name: override-proc-to-mock
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: process
  model: test-model
  process:
    command: %q
    args: ["-test.run=^TestRunProcessCLIHelperProcess$"]
    env:
      WAZA_TEST_CLI_PROCESS_HELPER: "1"
metrics:
  - name: accuracy
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`, os.Args[0])
	procSpec := filepath.Join(dir, "proc.yaml")
	outMock := filepath.Join(dir, "out-mock.json")
	require.NoError(t, os.WriteFile(procSpec, []byte(procYAML), 0o600))

	cmd1 := newRunCommand()
	cmd1.SetArgs([]string{procSpec, "--engine", "mock", "--output", outMock})
	cmd1.SetOut(io.Discard)
	cmd1.SetErr(io.Discard)
	require.NoError(t, cmd1.Execute())
	rawMock, err := os.ReadFile(outMock)
	require.NoError(t, err)
	var outcomeMock models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(rawMock, &outcomeMock))
	require.Equal(t, "mock", outcomeMock.Setup.EngineType)

	// 2) Mock YAML containing config.process overridden to --engine process succeeds.
	resetRunGlobals()
	mockWithProcYAML := strings.Replace(procYAML, "executor: process", "executor: mock", 1)
	mockWithProcSpec := filepath.Join(dir, "mock-with-proc.yaml")
	outProc := filepath.Join(dir, "out-proc.json")
	require.NoError(t, os.WriteFile(mockWithProcSpec, []byte(mockWithProcYAML), 0o600))

	cmd2 := newRunCommand()
	cmd2.SetArgs([]string{mockWithProcSpec, "--engine", "process", "--output", outProc})
	cmd2.SetOut(io.Discard)
	cmd2.SetErr(io.Discard)
	require.NoError(t, cmd2.Execute())
	rawProc, err := os.ReadFile(outProc)
	require.NoError(t, err)
	var outcomeProc models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(rawProc, &outcomeProc))
	require.Equal(t, "process", outcomeProc.Setup.EngineType)

	// 2b) Same --engine process override succeeds with an admitted isolation request
	// (admitIsolationSpecs must honor the effective executor override).
	resetRunGlobals()
	isoReq := filepath.Join(dir, "isolation-request.json")
	isoReport := filepath.Join(dir, "isolation-report.json")
	outProcIso := filepath.Join(dir, "out-proc-iso.json")
	require.NoError(t, os.WriteFile(isoReq, []byte(`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`), 0o600))
	cmd2Iso := newRootCommand()
	cmd2Iso.SetArgs([]string{"run", mockWithProcSpec, "--engine", "process", "--isolation-request", isoReq, "--isolation-report", isoReport, "--output", outProcIso})
	cmd2Iso.SetOut(io.Discard)
	cmd2Iso.SetErr(io.Discard)
	require.NoError(t, cmd2Iso.Execute())
	_, statErr := os.Stat(isoReport)
	require.NoError(t, statErr, "admitted isolation report must be written")

	// 3) Mock YAML without config.process overridden to --engine process fails clearly.
	resetRunGlobals()
	plainMockSpec := filepath.Join(dir, "plain-mock.yaml")
	plainMockYAML := `name: plain-mock
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test-model
metrics:
  - name: accuracy
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`
	require.NoError(t, os.WriteFile(plainMockSpec, []byte(plainMockYAML), 0o600))
	cmd3 := newRunCommand()
	cmd3.SetArgs([]string{plainMockSpec, "--engine", "process"})
	cmd3.SetOut(io.Discard)
	cmd3.SetErr(io.Discard)
	require.ErrorContains(t, cmd3.Execute(), "executor process requires config.process.command")
}

func TestLazyHelperEngine_ConcurrentCallerUnblocksOnDeadlineAndRetriesAfterInitError(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var attempts atomic.Int32

	helper := &lazyHelperEngine{factory: func() execution.AgentEngine {
		n := attempts.Add(1)
		stub := &stubDeletableEngine{MockEngine: execution.NewMockEngine("m")}
		if n == 1 {
			stub.initFn = func(context.Context) error {
				close(entered)
				<-release
				return errors.New("transient init failure")
			}
		}
		return stub
	}}

	firstDone := make(chan error, 1)
	go func() {
		_, err := helper.Execute(t.Context(), &execution.ExecutionRequest{Message: "first"})
		firstDone <- err
	}()
	<-entered

	// Concurrent caller with a short deadline must unblock promptly without waiting for first init.
	shortCtx, shortCancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer shortCancel()
	start := time.Now()
	_, err := helper.Execute(shortCtx, &execution.ExecutionRequest{Message: "waiter"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 500*time.Millisecond)

	close(release)
	require.ErrorContains(t, <-firstDone, "transient init failure")

	// After the failed init, a subsequent caller retries cleanly and succeeds.
	resp, err := helper.Execute(t.Context(), &execution.ExecutionRequest{Message: "retry"})
	require.NoError(t, err)
	require.True(t, resp.Success)
	require.Equal(t, int32(2), attempts.Load())
	require.NoError(t, helper.Shutdown(t.Context()))
}

func TestLazyHelperEngine_ShutdownRacingInitAwaitsCleanupAndReturnsError(t *testing.T) {
	initEntered := make(chan struct{})
	releaseInit := make(chan struct{})
	shutdownEntered := make(chan struct{})
	releaseShutdown := make(chan struct{})
	wantShutErr := errors.New("helper shutdown failed")
	var shutCalls atomic.Int32

	helper := &lazyHelperEngine{factory: func() execution.AgentEngine {
		return &stubDeletableEngine{
			MockEngine: execution.NewMockEngine("m"),
			initFn: func(ctx context.Context) error {
				close(initEntered)
				<-releaseInit
				return nil
			},
			shutdownFn: func(ctx context.Context) error {
				shutCalls.Add(1)
				close(shutdownEntered)
				<-releaseShutdown
				return wantShutErr
			},
		}
	}}

	execDone := make(chan error, 1)
	go func() {
		_, err := helper.Execute(t.Context(), &execution.ExecutionRequest{Message: "race"})
		execDone <- err
	}()
	<-initEntered

	shutDone := make(chan error, 1)
	go func() {
		shutDone <- helper.Shutdown(t.Context())
	}()
	// Wait until Shutdown has recorded l.shutDown=true and is parked on <-ready.
	require.Eventually(t, func() bool {
		helper.mu.Lock()
		defer helper.mu.Unlock()
		return helper.shutDown
	}, 2*time.Second, 5*time.Millisecond)

	// Let Initialize succeed; Execute must reject as shut down, while Shutdown must
	// await eng.Shutdown(ctx) and return its exact error rather than returning early.
	close(releaseInit)
	require.ErrorContains(t, <-execDone, "already shut down")

	<-shutdownEntered
	select {
	case err := <-shutDone:
		t.Fatalf("Shutdown returned before underlying eng.Shutdown completed: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	close(releaseShutdown)
	require.ErrorIs(t, <-shutDone, wantShutErr)
	require.Equal(t, int32(1), shutCalls.Load())
}

func TestLazyHelperEngine_ShutdownTimeoutStillCleansUpPublishedEngine(t *testing.T) {
	var shutCalls atomic.Int32
	wantShutErr := errors.New("bounded cleanup error")
	stub := &stubDeletableEngine{
		MockEngine: execution.NewMockEngine("m"),
		shutdownFn: func(context.Context) error {
			shutCalls.Add(1)
			return wantShutErr
		},
	}

	// Simulate the exact race where runInit published l.engine before observing
	// shutDownDone=true, while Shutdown selects case <-ctx.Done().
	helper := &lazyHelperEngine{
		engine:      stub,
		initialized: true,
		initReady:   make(chan struct{}),
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	err := helper.Shutdown(canceled)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, wantShutErr)
	require.Equal(t, int32(1), shutCalls.Load(), "published engine must be cleaned up when Shutdown takes the timeout branch")
}

func TestRunCommand_ProcessRejectsLockedContinueSessionGraderBeforeEngineStart(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)

	cacheDir := t.TempDir()
	t.Setenv("WAZA_MODULE_CACHE", cacheDir)
	ref := "github.com/example/checks/resume.yaml@v1"
	commit := strings.Repeat("d", 40)
	modDir := filepath.Join(cacheDir, "github.com", "example", "checks", commit)
	require.NoError(t, os.MkdirAll(modDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "resume.yaml"), []byte("name: resume_locked\ntype: prompt\nconfig:\n  prompt: grade\n  continue_session: true\n"), 0o600))
	digest, err := registry.DigestDirectory(modDir)
	require.NoError(t, err)

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fixtures"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t1.yaml"), []byte("id: t1\nname: T1\ninputs:\n  prompt: hi\n"), 0o600))

	specYAML := fmt.Sprintf(`name: process-locked-preset
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: process
  model: external-model
  process:
    command: nonexistent-should-never-start
graders:
  - name: resume_locked
    ref: %q
metrics:
  - name: accuracy
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`, ref)
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(specYAML), 0o600))

	lock := models.NewLockfile()
	lock.UpsertGrader(models.LockfileGrader{Ref: ref, Commit: commit, Digest: digest, URL: "https://not-fetched.invalid"})
	require.NoError(t, models.WriteLockfile(filepath.Join(dir, models.LockfileName), lock))

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	require.ErrorContains(t, cmd.Execute(), "continue_session is not supported by executor process")
}

func TestGradeCommand_PreservesToolEvidenceUnavailable(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t1.yaml"), []byte("id: t1\nname: T1\ninputs:\n  prompt: hi\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t2.yaml"), []byte("id: t2\nname: T2\ninputs:\n  prompt: hi\n"), 0o600))

	specYAML := `name: regrade-tool-evidence
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: process
  model: external-model
  process:
    command: my-adapter
graders:
  - name: output_ok
    type: text
    config:
      contains: ["done"]
  - name: no_tools
    type: tool_calls
    config:
      forbidden_tools: ["bash"]
      max_calls: 0
  - name: no_skills
    type: skill_invocation
    config:
      forbidden_skills: ["danger-skill"]
metrics:
  - name: accuracy
    weight: 1.0
    threshold: 0.5
tasks:
  - tasks/*.yaml
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(specYAML), 0o600))

	// Save results with one output-only run (tool_evidence_unavailable: true)
	// and one legacy/observed-empty run (field omitted -> defaults to false).
	srcOutcome := models.EvaluationOutcome{
		SchemaVersion: models.CurrentResultSchemaVersion,
		BenchName:     "regrade-tool-evidence",
		TestOutcomes: []models.TestOutcome{
			{
				TestID:      "t1",
				DisplayName: "T1",
				Status:      models.StatusFailed,
				Runs: []models.RunResult{{
					RunNumber:                1,
					Status:                   models.StatusFailed,
					FinalOutput:              "done",
					ToolEvidenceUnavailable:  true,
					SkillEvidenceUnavailable: true,
					SessionDigest:            models.SessionDigest{ToolCalls: []models.ToolCall{}},
					Validations:              map[string]models.GraderResults{},
				}},
			},
			{
				TestID:      "t2",
				DisplayName: "T2",
				Status:      models.StatusPassed,
				Runs: []models.RunResult{{
					RunNumber:     1,
					Status:        models.StatusPassed,
					FinalOutput:   "done",
					SessionDigest: models.SessionDigest{ToolCalls: []models.ToolCall{}},
					Validations:   map[string]models.GraderResults{},
				}},
			},
		},
	}
	rawIn, err := json.Marshal(srcOutcome)
	require.NoError(t, err)
	inPath := filepath.Join(dir, "results.json")
	outPath := filepath.Join(dir, "regraded.json")
	require.NoError(t, os.WriteFile(inPath, rawIn, 0o600))

	gradeCmd := newGradeCommand()
	gradeCmd.SetArgs([]string{specPath, "--results", inPath, "--output", outPath})
	gradeCmd.SetOut(io.Discard)
	gradeCmd.SetErr(io.Discard)
	require.NoError(t, gradeCmd.Execute())

	rawOut, err := os.ReadFile(outPath)
	require.NoError(t, err)
	var regraded models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(rawOut, &regraded))
	require.Len(t, regraded.TestOutcomes, 2)

	t1Run := regraded.TestOutcomes[0].Runs[0]
	require.True(t, t1Run.ToolEvidenceUnavailable, "tool_evidence_unavailable must survive save/regrade")
	require.True(t, t1Run.SkillEvidenceUnavailable, "skill_evidence_unavailable must survive save/regrade")
	require.True(t, t1Run.Validations["output_ok"].Passed)
	require.False(t, t1Run.Validations["no_tools"].Passed, "output-only run must still fail tool_calls grader on waza grade")
	require.Contains(t, t1Run.Validations["no_tools"].Feedback, "tool evidence unavailable")
	require.False(t, t1Run.Validations["no_skills"].Passed, "output-only run must still fail skill_invocation grader on waza grade")
	require.Contains(t, t1Run.Validations["no_skills"].Feedback, "skill evidence unavailable")

	t2Run := regraded.TestOutcomes[1].Runs[0]
	require.False(t, t2Run.ToolEvidenceUnavailable)
	require.False(t, t2Run.SkillEvidenceUnavailable)
	require.True(t, t2Run.Validations["output_ok"].Passed)
	require.True(t, t2Run.Validations["no_tools"].Passed, "legacy/observed-empty run must still pass max_calls: 0")
	require.True(t, t2Run.Validations["no_skills"].Passed, "legacy/observed-empty run must still pass forbidden_skills")

	// CLI usage summary prints "Unavailable" instead of "0" when TokensUnavailable is true.
	var buf bytes.Buffer
	printUsageSummary(&buf, &models.UsageStats{Turns: 2, TokensUnavailable: true, Provider: models.UsageProviderCustom})
	require.Contains(t, buf.String(), "Turns:                    2")
	require.Contains(t, buf.String(), "Input Tokens:             Unavailable")
	require.Contains(t, buf.String(), "Output Tokens:            Unavailable")
	require.Contains(t, buf.String(), "Total Tokens (in + out):  Unavailable")
}
