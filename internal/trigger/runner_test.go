package trigger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/mcpmock"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/stretchr/testify/require"
)

func TestTriggerCaptureFailureRetainsRuntimeCause(t *testing.T) {
	cause := errors.New("safe capture diagnostic")
	for _, executionErr := range []error{nil, errors.New("send failed")} {
		response := &execution.ExecutionResponse{
			WorkspaceCaptureError: cause.Error(),
			WorkspaceCaptureCause: cause,
		}
		runner := NewRunner(&TestSpec{Skill: "my-skill"}, &responseEngine{response: response, err: executionErr},
			config.NewEvalConfig(&models.EvalSpec{}, config.WithSpecDir(t.TempDir())), nil)
		_, err := runner.testTrigger(t.Context(), "harmless prompt")
		require.ErrorIs(t, err, cause)
		if executionErr == nil {
			require.EqualError(t, err, "trigger workspace capture failed: safe capture diagnostic")
		} else {
			require.ErrorIs(t, err, executionErr)
		}
	}
}

func TestDiscover(t *testing.T) {
	t.Run("finds trigger_tests.yaml", func(t *testing.T) {
		dir := t.TempDir()
		content := []byte("skill: test-skill\nshould_trigger_prompts:\n  - prompt: hello\n")
		if err := os.WriteFile(filepath.Join(dir, "trigger_tests.yaml"), content, 0644); err != nil {
			t.Fatal(err)
		}
		spec, err := Discover(dir)
		if err != nil {
			t.Fatal(err)
		}
		require.NotNil(t, spec, "expected spec, got nil")
		if spec.Skill != "test-skill" {
			t.Errorf("skill = %q, want %q", spec.Skill, "test-skill")
		}
		if len(spec.ShouldTriggerPrompts) != 1 {
			t.Errorf("should_trigger_prompts len = %d, want 1", len(spec.ShouldTriggerPrompts))
		}
	})

	t.Run("returns nil when no file exists", func(t *testing.T) {
		dir := t.TempDir()
		spec, err := Discover(dir)
		if err != nil {
			t.Fatal(err)
		}
		if spec != nil {
			t.Errorf("expected nil, got %+v", spec)
		}
	})

	t.Run("returns error for invalid YAML", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "trigger_tests.yaml"), []byte("not: valid: yaml: ["), 0644); err != nil {
			t.Fatal(err)
		}
		_, err := Discover(dir)
		if err == nil {
			t.Fatal("expected error for invalid YAML")
		}
	})

	t.Run("returns error when skill field missing", func(t *testing.T) {
		dir := t.TempDir()
		content := []byte("should_trigger_prompts:\n  - prompt: hello\n")
		if err := os.WriteFile(filepath.Join(dir, "trigger_tests.yaml"), content, 0644); err != nil {
			t.Fatal(err)
		}
		_, err := Discover(dir)
		if err == nil {
			t.Fatal("expected error for missing skill field")
		}
	})
}

func TestDiscoverExampleFixture(t *testing.T) {
	// Verify the example trigger_tests.yaml in the repo can be discovered and parsed.
	dir := filepath.Join("..", "..", "examples", "code-explainer")
	spec, err := Discover(dir)
	if err != nil {
		t.Fatalf("Discover(%q) error: %v", dir, err)
	}
	require.NotNil(t, spec, "examples/code-explainer/trigger_tests.yaml not found")
	if spec.Skill == "" {
		t.Error("spec.Skill is empty")
	}
	if len(spec.ShouldTriggerPrompts)+len(spec.ShouldNotTriggerPrompts) == 0 {
		t.Error("expected at least one prompt")
	}
	_ = spec // ensure it parses without error
}

func TestEvalRunnerWithMockEngine(t *testing.T) {
	spec := &TestSpec{
		Skill: "mock-skill",
		ShouldTriggerPrompts: []TestPrompt{
			{Prompt: "hello"},
		},
		ShouldNotTriggerPrompts: []TestPrompt{
			{Prompt: "goodbye"},
		},
	}

	engine := &stubEngine{skill: "mock-skill"}
	cfg := config.NewEvalConfig(&models.EvalSpec{SkillName: "mock-skill"})
	r := NewRunner(spec, engine, cfg, nil)
	m, err := r.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// stubEngine always invokes the skill, so:
	// "hello" (should trigger, did trigger) → correct
	// "goodbye" (should NOT trigger, did trigger) → incorrect
	total := m.TP + m.FP + m.TN + m.FN
	if total != 2 {
		t.Errorf("Total = %d, want 2", total)
	}
	if m.TP != 1 {
		t.Errorf("TP = %d, want 1", m.TP)
	}
}

// stubEngine always returns a response with a SkillInvocation matching the given skill name.
type stubEngine struct {
	skill string
}

func (e *stubEngine) Initialize(_ context.Context) error     { return nil }
func (e *stubEngine) Shutdown(_ context.Context) error       { return nil }
func (e *stubEngine) SessionUsage(string) *models.UsageStats { return nil }

func (e *stubEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	return &execution.ExecutionResponse{
		FinalOutput: "stub response",
		SkillInvocations: []execution.SkillInvocation{
			{Name: e.skill},
		},
		Success: true,
	}, nil
}

func TestEvalRunnerRunConfig(t *testing.T) {
	injectSkillBody := false
	specDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(specDir, "SKILL.md"),
		[]byte("---\nname: my-skill\ndescription: test\n---\n"),
		0644,
	))
	spec := &TestSpec{
		Skill: "my-skill",
		ShouldTriggerPrompts: []TestPrompt{
			{Prompt: "hello"},
		},
	}

	engine := &capturingEngine{}
	cfg := config.NewEvalConfig(
		&models.EvalSpec{
			SkillName: "my-skill",
			Config: models.Config{
				TimeoutSec:          120,
				SkillPaths:          []string{"skills/a", "skills/b"},
				AgentPaths:          models.AgentPathList{"agents"},
				InjectSkillBody:     &injectSkillBody,
				TriggerSkillRouting: true,
			},
		},
		config.WithSpecDir(specDir),
	)
	r := NewRunner(spec, engine, cfg, nil)
	start := time.Now()
	if _, err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	require.NotNil(t, engine.LastReq(), "expected a captured request")
	deadline, ok := engine.LastDeadline()
	require.True(t, ok, "expected trigger timeout as context deadline")
	require.WithinDuration(t, start.Add(120*time.Second), deadline, time.Second)
	if len(engine.LastReq().SkillPaths) != 2 {
		t.Errorf("SkillPaths = %v, want 2 entries", engine.LastReq().SkillPaths)
	}
	require.True(t, engine.LastReq().SuppressSkillBody)
	require.True(t, engine.LastReq().TriggerSkillRouting)
	require.Equal(t, []string{filepath.Join(specDir, "agents")}, engine.LastReq().AgentPaths)
}

func TestEvalRunnerRunConfigMakesAgentDirectoriesAbsoluteBeforeSDKHandoff(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "suite", "agents"), 0o755))

	client := &agentDirectoryCapturingClient{session: &agentDirectoryCapturingSession{}}
	engine := execution.NewCopilotEngineBuilder("model", &execution.CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	defer func() { require.NoError(t, engine.Shutdown(context.Background())) }()

	runner := NewRunner(
		&TestSpec{Skill: "my-skill", ShouldTriggerPrompts: []TestPrompt{{Prompt: "hello"}}},
		engine,
		config.NewEvalConfig(&models.EvalSpec{Config: models.Config{
			TimeoutSec:       30,
			AgentPaths:       models.AgentPathList{"agents"},
			WorkspaceCapture: "none",
		}}, config.WithSpecDir("suite")),
		nil,
	)
	_, err := runner.testTrigger(t.Context(), "hello")
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(root, "suite", "agents")}, client.agentDirectories)
}

func TestEvalRunnerRejectsProgrammaticAgentDirectoryWhitespaceBeforeExecution(t *testing.T) {
	engine := &capturingEngine{}
	runner := NewRunner(
		&TestSpec{Skill: "my-skill", ShouldTriggerPrompts: []TestPrompt{{Prompt: "hello"}}},
		engine,
		config.NewEvalConfig(&models.EvalSpec{Config: models.Config{
			TimeoutSec:       30,
			AgentPaths:       models.AgentPathList{" agents"},
			WorkspaceCapture: "none",
		}}, config.WithSpecDir(t.TempDir())),
		nil,
	)

	_, _, err := runner.RunDetailed(t.Context())
	require.ErrorContains(t, err, "leading or trailing whitespace")
	require.Nil(t, engine.LastReq())
}

// agentDirectoryCapturingClient records the public SDK session options after
// the trigger runner and Copilot engine have completed path resolution.
type agentDirectoryCapturingClient struct {
	session          *agentDirectoryCapturingSession
	agentDirectories []string
}

func (c *agentDirectoryCapturingClient) CreateSession(_ context.Context, options *copilot.CreateSessionOptions) (execution.CopilotSession, error) {
	c.agentDirectories = append([]string{}, options.Agents.Directories...)
	return c.session, nil
}

func (c *agentDirectoryCapturingClient) GetAuthStatus(context.Context) (*copilot.GetAuthStatusResponse, error) {
	return &copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil
}

func (c *agentDirectoryCapturingClient) Start(context.Context) error { return nil }
func (c *agentDirectoryCapturingClient) Stop() error                 { return nil }

func (c *agentDirectoryCapturingClient) ResumeSessionWithOptions(context.Context, string, *copilot.ResumeSessionOptions) (execution.CopilotSession, error) {
	return c.session, nil
}

func (c *agentDirectoryCapturingClient) DeleteSession(context.Context, string) error { return nil }
func (c *agentDirectoryCapturingClient) ListModels(context.Context) ([]copilot.Model, error) {
	return nil, nil
}

// agentDirectoryCapturingSession supplies a completed SDK turn without an
// external runtime, allowing the test to inspect CreateSession options.
type agentDirectoryCapturingSession struct{}

func (*agentDirectoryCapturingSession) Disconnect() error                     { return nil }
func (*agentDirectoryCapturingSession) On(copilot.SessionEventHandler) func() { return func() {} }
func (*agentDirectoryCapturingSession) SendAndWait(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
	return &copilot.SessionEvent{}, nil
}
func (*agentDirectoryCapturingSession) SessionID() string { return "trigger-path-session" }
func (*agentDirectoryCapturingSession) UsageMetrics(context.Context) (*rpc.UsageGetMetricsResult, error) {
	return nil, nil
}
func (*agentDirectoryCapturingSession) ShutdownUsage(context.Context) (*copilot.SessionShutdownData, error) {
	return nil, nil
}

func TestEvalRunnerRunConfig_DisabledTargetDoesNotRoute(t *testing.T) {
	injectSkillBody := false
	specDir := t.TempDir()
	skillDir := filepath.Join(t.TempDir(), "custom-directory-name")
	otherDir := filepath.Join(t.TempDir(), "other")
	require.NoError(t, os.MkdirAll(skillDir, 0755))
	require.NoError(t, os.MkdirAll(otherDir, 0755))
	require.NoError(t, os.WriteFile(
		filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: my-skill\ndescription: test\n---\n"),
		0644,
	))
	spec := &TestSpec{
		Skill: "my-skill",
		ShouldTriggerPrompts: []TestPrompt{
			{Prompt: "hello"},
		},
	}

	engine := &capturingEngine{}
	cfg := config.NewEvalConfig(&models.EvalSpec{
		SkillName: "my-skill",
		Config: models.Config{
			TimeoutSec:          120,
			SkillPaths:          []string{skillDir, otherDir},
			InjectSkillBody:     &injectSkillBody,
			TriggerSkillRouting: true,
			DisabledSkills:      []string{skillDir},
		},
	}, config.WithSpecDir(specDir))
	r := NewRunner(spec, engine, cfg, nil)

	if _, err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}

	require.NotNil(t, engine.LastReq(), "expected a captured request")
	require.False(t, engine.LastReq().TriggerSkillRouting)
	require.Len(t, engine.LastReq().SkillPaths, 1)
	require.Equal(t, otherDir, engine.LastReq().SkillPaths[0])
}

// #1688: an agent-only target never receives the skill-tool routing instruction.
func TestEvalRunnerRunConfig_AgentOnlyTargetDoesNotRoute(t *testing.T) {
	injectSkillBody := false
	specDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(specDir, "my-skill.agent.md"), []byte("---\nname: my-skill\ndescription: test\n---\n"), 0644))
	engine := &capturingEngine{}
	cfg := config.NewEvalConfig(&models.EvalSpec{SkillName: "my-skill", Config: models.Config{
		TimeoutSec: 120, InjectSkillBody: &injectSkillBody, TriggerSkillRouting: true,
	}}, config.WithSpecDir(specDir))
	_, err := NewRunner(&TestSpec{Skill: "my-skill", ShouldTriggerPrompts: []TestPrompt{{Prompt: "hello"}}}, engine, cfg, nil).Run(t.Context())
	require.NoError(t, err)
	require.False(t, engine.LastReq().TriggerSkillRouting)
}

type capturingEngine struct {
	mu           sync.Mutex
	lastReq      *execution.ExecutionRequest
	lastDeadline time.Time
	hasDeadline  bool
}

func (e *capturingEngine) Initialize(context.Context) error       { return nil }
func (e *capturingEngine) Shutdown(context.Context) error         { return nil }
func (e *capturingEngine) SessionUsage(string) *models.UsageStats { return nil }

func (e *capturingEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.mu.Lock()
	e.lastReq = req
	e.lastDeadline, e.hasDeadline = ctx.Deadline()
	e.mu.Unlock()
	return &execution.ExecutionResponse{FinalOutput: "ok", Success: true}, nil
}

func (e *capturingEngine) LastReq() *execution.ExecutionRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastReq
}

func (e *capturingEngine) LastDeadline() (time.Time, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastDeadline, e.hasDeadline
}

func TestEvalRunnerNeverTriggers(t *testing.T) {
	spec := &TestSpec{
		Skill: "my-skill",
		ShouldTriggerPrompts: []TestPrompt{
			{Prompt: "hello"},
		},
		ShouldNotTriggerPrompts: []TestPrompt{
			{Prompt: "goodbye"},
		},
	}

	engine := &noTriggerEngine{}
	cfg := config.NewEvalConfig(&models.EvalSpec{SkillName: "my-skill"})
	r := NewRunner(spec, engine, cfg, nil)
	m, err := r.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// "hello" should trigger but didn't → FN
	// "goodbye" should not trigger and didn't → TN
	if m.FN != 1 {
		t.Errorf("FN = %d, want 1", m.FN)
	}
	if m.TN != 1 {
		t.Errorf("TN = %d, want 1", m.TN)
	}
	if m.TP != 0 {
		t.Errorf("TP = %d, want 0", m.TP)
	}
	if m.FP != 0 {
		t.Errorf("FP = %d, want 0", m.FP)
	}
}

func TestEvalRunnerPartialErrors(t *testing.T) {
	spec := &TestSpec{
		Skill: "my-skill",
		ShouldTriggerPrompts: []TestPrompt{
			{Prompt: "good"},
			{Prompt: "bad"},
		},
	}

	engine := &errorOnPromptEngine{errorPrompt: "bad", skill: "my-skill"}
	cfg := config.NewEvalConfig(&models.EvalSpec{SkillName: "my-skill"})
	r := NewRunner(spec, engine, cfg, nil)
	m, err := r.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// "good" → TP, "bad" → error counted as incorrect (FN for should-trigger)
	total := m.TP + m.FP + m.TN + m.FN
	if total != 2 {
		t.Errorf("Total = %d, want 2", total)
	}
	if m.TP != 1 {
		t.Errorf("TP = %d, want 1", m.TP)
	}
	if m.FN != 1 {
		t.Errorf("FN = %d, want 1", m.FN)
	}
	if m.Errors != 1 {
		t.Errorf("Errors = %d, want 1", m.Errors)
	}
}

func TestEvalRunnerAllErrors(t *testing.T) {
	spec := &TestSpec{
		Skill: "my-skill",
		ShouldTriggerPrompts: []TestPrompt{
			{Prompt: "bad"},
		},
	}

	engine := &errorOnPromptEngine{errorPrompt: "bad", skill: "my-skill"}
	cfg := config.NewEvalConfig(&models.EvalSpec{SkillName: "my-skill"})
	r := NewRunner(spec, engine, cfg, nil)
	m, err := r.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// error is counted as incorrect (FN for should-trigger)
	if m.FN != 1 {
		t.Errorf("FN = %d, want 1", m.FN)
	}
	if m.Errors != 1 {
		t.Errorf("Errors = %d, want 1", m.Errors)
	}
}

type responseEngine struct {
	response *execution.ExecutionResponse
	err      error
}

func (e *responseEngine) Initialize(context.Context) error       { return nil }
func (e *responseEngine) Shutdown(context.Context) error         { return nil }
func (e *responseEngine) SessionUsage(string) *models.UsageStats { return nil }
func (e *responseEngine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	return e.response, e.err
}

func TestRunDetailedCaptureFailureIsExecutionError(t *testing.T) {
	captureError := "workspace capture incomplete: file exceeds per-file limit"
	executionError := fmt.Errorf("synthetic execution error")
	for _, test := range []struct {
		name          string
		shouldTrigger bool
		invoked       bool
		success       bool
		captureError  string
		responseError string
		executionErr  error
		wantError     string
		wantAlso      string
	}{
		{name: "negative_control", success: true},
		{name: "positive_control", shouldTrigger: true, invoked: true, success: true},
		{name: "capture_failure", captureError: captureError, responseError: captureError, wantError: captureError},
		{name: "capture_failure_without_error_message", captureError: captureError, wantError: captureError},
		{name: "capture_failure_after_invocation", shouldTrigger: true, invoked: true, captureError: captureError, wantError: captureError},
		{name: "capture_failure_despite_success_flag", success: true, captureError: captureError, wantError: captureError},
		{name: "execution_error_preserved", captureError: captureError, executionErr: executionError, wantError: executionError.Error()},
		{name: "execution_and_capture_failure", captureError: captureError, responseError: "send failed", wantError: "trigger execution failed: send failed", wantAlso: captureError},
		{name: "combined_response_and_capture_failure", captureError: captureError, responseError: "send failed; " + captureError, wantError: "trigger execution failed: send failed", wantAlso: captureError},
		{name: "go_error_and_capture_failure", captureError: captureError, executionErr: executionError, wantError: executionError.Error(), wantAlso: captureError},
		// #1133: a failed response with a nil Go error observed nothing and is
		// an operational error, not a true negative or a true positive.
		{name: "failed_response_negative", responseError: "send failed", wantError: "trigger execution failed: send failed"},
		{name: "failed_response_positive", shouldTrigger: true, responseError: "send failed", wantError: "trigger execution failed: send failed"},
		{name: "failed_response_after_invocation", shouldTrigger: true, invoked: true, responseError: "send failed", wantError: "send failed"},
		{name: "failed_response_without_diagnostic", wantError: errFailedResponseWithoutDiagnostic},
	} {
		t.Run(test.name, func(t *testing.T) {
			resp := &execution.ExecutionResponse{
				Success: test.success, ErrorMsg: test.responseError, WorkspaceCaptureError: test.captureError,
				FinalOutput: "observed output", SessionID: "observed-session",
			}
			if test.invoked {
				resp.SkillInvocations = []execution.SkillInvocation{{Name: "my-skill"}}
			}
			spec := &TestSpec{Skill: "my-skill"}
			if test.shouldTrigger {
				spec.ShouldTriggerPrompts = []TestPrompt{{Prompt: "synthetic positive"}}
			} else {
				spec.ShouldNotTriggerPrompts = []TestPrompt{{Prompt: "synthetic negative"}}
			}
			runner := NewRunner(spec, &responseEngine{response: resp, err: test.executionErr},
				config.NewEvalConfig(&models.EvalSpec{}, config.WithSpecDir(t.TempDir())), nil)
			results, metrics, err := runner.RunDetailed(t.Context())
			require.NoError(t, err)
			raw, err := json.Marshal(results)
			require.NoError(t, err)
			var saved []models.TriggerResult
			require.NoError(t, json.Unmarshal(raw, &saved))
			require.Len(t, saved, 1)
			if test.wantError != "" {
				require.Equal(t, 1, metrics.Errors)
				require.Zero(t, metrics.TN)
				require.Zero(t, metrics.TP)
				require.Zero(t, metrics.Accuracy)
				require.Contains(t, saved[0].ErrorMsg, test.wantError)
				if test.wantAlso != "" {
					require.Contains(t, saved[0].ErrorMsg, test.wantAlso)
					require.Equal(t, 1, strings.Count(saved[0].ErrorMsg, test.wantAlso))
				}
				require.NotEqual(t, saved[0].ShouldTrigger, saved[0].DidTrigger)
				require.Equal(t, "observed output", saved[0].FinalOutput, "observed evidence is retained on error")
				require.Equal(t, "observed-session", saved[0].SessionID)
				if test.executionErr != nil {
					_, err := runner.testTrigger(t.Context(), "synthetic negative")
					require.ErrorIs(t, err, test.executionErr)
				}
			} else {
				require.Zero(t, metrics.Errors)
				require.Equal(t, float64(1), metrics.Accuracy)
				require.Empty(t, saved[0].ErrorMsg)
				require.Equal(t, saved[0].ShouldTrigger, saved[0].DidTrigger)
			}
		})
	}
}

type noTriggerEngine struct{}

func (e *noTriggerEngine) Initialize(context.Context) error       { return nil }
func (e *noTriggerEngine) Shutdown(context.Context) error         { return nil }
func (e *noTriggerEngine) SessionUsage(string) *models.UsageStats { return nil }

type retargetingTriggerEngine struct {
	aliasPath     string
	workspaceRoot string
	calls         int
}

func (e *retargetingTriggerEngine) Initialize(context.Context) error       { return nil }
func (e *retargetingTriggerEngine) Shutdown(context.Context) error         { return nil }
func (e *retargetingTriggerEngine) SessionUsage(string) *models.UsageStats { return nil }
func (e *retargetingTriggerEngine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.calls++
	if e.calls == 1 {
		if err := os.Symlink(e.workspaceRoot, e.aliasPath); err != nil {
			return nil, err
		}
	}
	return &execution.ExecutionResponse{Success: true}, nil
}

func TestRunDetailedRechecksDiscoveryAliasBetweenPrompts(t *testing.T) {
	specDir := t.TempDir()
	workspaceRoot := t.TempDir()
	aliasPath := filepath.Join(specDir, "generated")
	if err := os.Symlink(t.TempDir(), aliasPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Remove(aliasPath))

	eng := &retargetingTriggerEngine{
		aliasPath:     aliasPath,
		workspaceRoot: workspaceRoot,
	}
	spec := &TestSpec{
		Skill: "my-skill",
		ShouldTriggerPrompts: []TestPrompt{
			{Prompt: "first prompt"},
			{Prompt: "second prompt"},
		},
	}
	cfg := config.NewEvalConfig(
		&models.EvalSpec{Config: models.Config{Workers: 1}},
		config.WithSpecDir(specDir),
		config.WithWorkspaceRoot(workspaceRoot),
	)
	runner := NewRunner(spec, eng, cfg, nil)
	runner.SetPlacementValidator(func() error {
		return orchestration.ValidateTriggerWorkspacePlacements(
			cfg.WorkspaceRoot(),
			cfg.FixtureDir(),
			cfg.SpecDir(),
			cfg.Spec(),
		)
	})
	results, metrics, err := runner.RunDetailed(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, eng.calls, "second prompt must not reach engine after alias retarget")
	require.Len(t, results, 2)
	require.Equal(t, 1, metrics.Errors)
	require.Contains(t, results[1].ErrorMsg, "workspace root")
}

func (e *noTriggerEngine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	return &execution.ExecutionResponse{
		FinalOutput: "no skill invoked",
		Success:     true,
	}, nil
}

type errorOnPromptEngine struct {
	errorPrompt string
	skill       string
}

func (e *errorOnPromptEngine) Initialize(context.Context) error       { return nil }
func (e *errorOnPromptEngine) Shutdown(context.Context) error         { return nil }
func (e *errorOnPromptEngine) SessionUsage(string) *models.UsageStats { return nil }

func (e *errorOnPromptEngine) Execute(_ context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	if req.Message == e.errorPrompt {
		return nil, fmt.Errorf("simulated error")
	}
	return &execution.ExecutionResponse{
		FinalOutput: "ok",
		SkillInvocations: []execution.SkillInvocation{
			{Name: e.skill},
		},
		Success: true,
	}, nil
}

func TestEvalRunnerPassesFixturesToExecutionRequest(t *testing.T) {
	// Create a fixture directory with files
	fixtureDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "main.go"), []byte("package main"), 0644))

	subDir := filepath.Join(fixtureDir, "sub")
	require.NoError(t, os.MkdirAll(subDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "helper.go"), []byte("package sub"), 0644))

	spec := &TestSpec{
		Skill:                "my-skill",
		ShouldTriggerPrompts: []TestPrompt{{Prompt: "hello"}},
	}

	engine := &capturingEngine{}
	cfg := config.NewEvalConfig(
		&models.EvalSpec{SkillName: "my-skill"},
		config.WithFixtureDir(fixtureDir),
		config.WithSpecDir("/some/spec/dir"),
	)
	r := NewRunner(spec, engine, cfg, nil)

	_, err := r.Run(t.Context())
	require.NoError(t, err)
	require.NotNil(t, engine.LastReq())

	// Should have loaded 2 fixture files
	require.Len(t, engine.LastReq().Resources, 2, "expected 2 fixture files")

	// Check paths are relative
	paths := make(map[string]bool)
	for _, res := range engine.LastReq().Resources {
		paths[res.Path] = true
	}
	require.True(t, paths["main.go"], "expected main.go in resources")
	require.True(t, paths[filepath.Join("sub", "helper.go")], "expected sub/helper.go in resources")

	// Should have SourceDir set
	require.Equal(t, "/some/spec/dir", engine.LastReq().SourceDir)
}

func TestEvalRunnerSkipsHiddenAndVendorInFixtures(t *testing.T) {
	fixtureDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "visible.txt"), []byte("ok"), 0644))

	// Hidden dir should be skipped
	hidden := filepath.Join(fixtureDir, ".hidden")
	require.NoError(t, os.MkdirAll(hidden, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(hidden, "secret.txt"), []byte("skip"), 0644))

	// vendor dir should be skipped
	vendor := filepath.Join(fixtureDir, "vendor")
	require.NoError(t, os.MkdirAll(vendor, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(vendor, "dep.go"), []byte("skip"), 0644))

	resources := loadFixtureDir(fixtureDir)
	require.Len(t, resources, 1)
	require.Equal(t, "visible.txt", resources[0].Path)
}

func TestEvalRunnerPassesMCPServers(t *testing.T) {
	spec := &TestSpec{
		Skill:                "my-skill",
		ShouldTriggerPrompts: []TestPrompt{{Prompt: "hello"}},
	}

	engine := &capturingEngine{}
	cfg := config.NewEvalConfig(
		&models.EvalSpec{
			SkillName: "my-skill",
			Config: models.Config{
				ServerConfigs: map[string]any{
					"test-mcp": map[string]any{
						"type":    "stdio",
						"command": "echo",
					},
				},
			},
		},
	)
	r := NewRunner(spec, engine, cfg, nil)

	_, err := r.Run(t.Context())
	require.NoError(t, err)
	require.NotNil(t, engine.LastReq())
	require.Len(t, engine.LastReq().MCPServers, 1, "expected 1 MCP server")
	require.Contains(t, engine.LastReq().MCPServers, "test-mcp")
	stdio, ok := engine.LastReq().MCPServers["test-mcp"].(copilot.MCPStdioServerConfig)
	require.True(t, ok)
	require.Equal(t, []string{"*"}, stdio.Tools)
}

func TestTriggerRejectsInvalidExternalMCPBeforeExecution(t *testing.T) {
	for _, response := range []string{`{"sequence":[]}`, `{"sequence":[{"return":"ready","delay_ms":300001}]}`} {
		t.Run(response, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "mocks"), 0700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "mocks", "request.json"), []byte(`{"responses":[`+response+`]}`), 0600))
			cfg := config.NewEvalConfig(&models.EvalSpec{
				SchemaVersion: models.ScenarioSchemaVersion,
				Scenario:      "recovery",
				MCPMocks:      []models.MCPMockConfig{{Name: "dependency", Fixtures: "mocks"}},
			}, config.WithSpecDir(dir))
			engine := &capturingEngine{}
			runner := NewRunner(&TestSpec{ShouldTriggerPrompts: []TestPrompt{{Prompt: "inspect"}}}, engine, cfg, nil)
			results, metrics, err := runner.RunDetailed(t.Context())
			require.ErrorContains(t, err, "MCP mock admission")
			require.Nil(t, results)
			require.Nil(t, metrics)
			require.Nil(t, engine.LastReq(), "invalid dependencies must not reach the engine")
		})
	}
}

func TestNewRunnerPassesScenarioVersionForFiniteMCPMocks(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	spec := &models.EvalSpec{
		SchemaVersion: models.ScenarioSchemaVersion,
		Scenario:      "recovery",
		MCPMocks: []models.MCPMockConfig{{
			Name: "dependency",
			Tools: map[string]models.MCPMockTool{
				"request": {Responses: []models.MCPMockResponse{{Sequence: []models.MCPMockStep{{Error: "temporary"}, {Return: "ready"}}}}},
			},
		}},
	}
	cfg := config.NewEvalConfig(spec, config.WithSpecDir(tempDir))

	engine := &capturingEngine{}
	runner := NewRunner(&TestSpec{ShouldTriggerPrompts: []TestPrompt{{Prompt: "Recover from a dependency failure."}}}, engine, cfg, nil)
	_, err := runner.Run(t.Context())
	require.NoError(t, err)
	require.NotNil(t, engine.LastReq())
	require.Contains(t, engine.LastReq().MCPServers, "dependency")
	dependency, ok := engine.LastReq().MCPServers["dependency"].(copilot.MCPStdioServerConfig)
	require.True(t, ok)
	require.Len(t, dependency.Args, 3)
	require.Equal(t, []string{"__mcp-mock", "--config-file"}, dependency.Args[:2])
	data, err := os.ReadFile(dependency.Args[2])
	require.NoError(t, err)
	var captured mcpmock.Config
	require.NoError(t, json.Unmarshal(data, &captured))
	require.Len(t, captured.Tools["request"].Responses, 1)
	require.Len(t, captured.Tools["request"].Responses[0].Sequence, 2)
	require.Equal(t, "temporary", captured.Tools["request"].Responses[0].Sequence[0].Error)
	require.Equal(t, "ready", captured.Tools["request"].Responses[0].Sequence[1].Return)
}

func TestLoadFixtureDir_EmptyDir(t *testing.T) {
	require.Nil(t, loadFixtureDir(""))
	require.Nil(t, loadFixtureDir("/nonexistent/path"))
	require.Nil(t, loadFixtureDir(t.TempDir())) // empty dir
}

func TestConvertMCPServers_SkipsNonMapEntries(t *testing.T) {
	result := convertMCPServers(map[string]any{
		"good":  map[string]any{"type": "stdio"},
		"bad":   "not-a-map",
		"good2": map[string]any{"type": "sse"},
	}, nil, "", "")
	require.Len(t, result, 2)
	require.Contains(t, result, "good")
	require.Contains(t, result, "good2")
}

func TestEvalRunnerSetsCancelOnSkillInvocation(t *testing.T) {
	spec := &TestSpec{
		Skill:                   "my-skill",
		ShouldTriggerPrompts:    []TestPrompt{{Prompt: "trigger me"}},
		ShouldNotTriggerPrompts: []TestPrompt{{Prompt: "don't trigger"}},
	}

	engine := &capturingEngine{}
	cfg := config.NewEvalConfig(&models.EvalSpec{
		SkillName: "my-skill",
		Config:    models.Config{TimeoutSec: 10},
	})

	r := NewRunner(spec, engine, cfg, nil)
	_, err := r.Run(t.Context())
	require.NoError(t, err)

	require.NotNil(t, engine.LastReq(), "engine should have received a request")
	require.True(t, engine.LastReq().CancelOnSkillInvocation,
		"trigger runner must set CancelOnSkillInvocation=true")
	require.Equal(t, "my-skill", engine.LastReq().CancelOnSkillName,
		"trigger runner must restrict early cancellation to the target skill")
}
