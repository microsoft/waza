package orchestration

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadTasks_ValidatesJudgeReasoningEffortExecutor(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(`id: task
inputs:
  prompt: hello
graders:
  - type: prompt
    name: judge
    config:
      prompt: grade
      reasoning_effort: high
`), 0o600))
	spec := &models.EvalSpec{Tasks: []string{"task.yaml"}, Config: models.Config{EngineType: "mock"}}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), nil)
	_, err := runner.loadTestCases()
	require.ErrorContains(t, err, "reasoning_effort requires executor copilot-sdk")
	spec.Config.EngineType = "copilot-sdk"
	tasks, err := runner.loadTestCases()
	require.NoError(t, err)
	require.Len(t, tasks, 1)
}

func TestLoadTasks_RequiresCommandMockSchemaVersion(t *testing.T) {
	for _, commandMocks := range []string{
		`command_mocks:
  - name: az
    responses:
      - args: []`,
		"command_mocks: []",
	} {
		dir := t.TempDir()
		task := `id: cli-task
name: CLI task
inputs:
  prompt: Use az.
` + commandMocks + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0600))
		spec := &models.EvalSpec{
			SchemaVersion: "1.2",
			Tasks:         []string{"task.yaml"},
			Config:        models.Config{EngineType: "copilot-sdk"},
		}
		runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(dir)), nil)
		_, err := runner.loadTestCases()
		require.ErrorContains(t, err, "command_mocks requires schemaVersion 1.3 or newer")

		spec.SchemaVersion = "1.3"
		tasks, err := runner.loadTestCases()
		require.NoError(t, err)
		require.Len(t, tasks, 1)
	}
}

func TestBuildExecutionRequest_SkillPaths(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "home", "user", "evals")
	abs1 := filepath.Join(root, "absolute", "path", "one")
	abs2 := filepath.Join(root, "absolute", "path", "two")
	absSkills := filepath.Join(root, "absolute", "skills")

	tests := []struct {
		name          string
		specDir       string
		skillPaths    []string
		expectedPaths []string
		description   string
	}{
		{
			name:          "no skill paths",
			specDir:       specDir,
			skillPaths:    nil,
			expectedPaths: []string{},
			description:   "empty skill paths should result in empty list",
		},
		{
			name:          "absolute paths",
			specDir:       specDir,
			skillPaths:    []string{abs1, abs2},
			expectedPaths: []string{abs1, abs2},
			description:   "absolute paths should be passed through unchanged",
		},
		{
			name:          "relative paths",
			specDir:       specDir,
			skillPaths:    []string{"skills", "../shared-skills"},
			expectedPaths: []string{filepath.Join(specDir, "skills"), filepath.Join(root, "home", "user", "shared-skills")},
			description:   "relative paths should be resolved relative to spec directory",
		},
		{
			name:          "mixed paths",
			specDir:       specDir,
			skillPaths:    []string{absSkills, "relative/skills"},
			expectedPaths: []string{absSkills, filepath.Join(specDir, "relative", "skills")},
			description:   "mixed absolute and relative paths should be handled correctly",
		},
		{
			name:          "trimmed paths",
			specDir:       specDir,
			skillPaths:    []string{" skills ", "\t", absSkills + " "},
			expectedPaths: []string{filepath.Join(specDir, "skills"), absSkills},
			description:   "skill paths should match the SDK-trimmed effective values",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a minimal spec
			spec := &models.EvalSpec{
				SpecIdentity: models.SpecIdentity{
					Name: "test-benchmark",
				},
				SkillName: "test-skill",
				Config: models.Config{
					EngineType: "mock",
					ModelID:    "gpt-4",
					SkillPaths: tt.skillPaths,
					TimeoutSec: 60,
				},
			}

			// Create config
			cfg := config.NewEvalConfig(
				spec,
				config.WithSpecDir(tt.specDir),
			)

			// Create a test case
			tc := &models.TestCase{
				TestID:      "test-001",
				DisplayName: "Test Case",
				Stimulus: models.TaskStimulus{
					Message: "Test message",
				},
			}

			// Create runner (engine can be nil for this test)
			runner := NewEvalRunner(cfg, nil)

			// Build execution request
			req, err := runner.buildExecutionRequest(tc)
			require.NoError(t, err)

			// Verify skill paths
			require.NotNil(t, req, "execution request should not be nil")
			assert.Equal(t, len(tt.expectedPaths), len(req.SkillPaths), tt.description)

			// Clean paths for comparison (handle different path separators)
			for i, expectedPath := range tt.expectedPaths {
				if i < len(req.SkillPaths) {
					expected := filepath.Clean(expectedPath)
					actual := filepath.Clean(req.SkillPaths[i])
					assert.Equal(t, expected, actual, "path at index %d: %s", i, tt.description)
				}
			}
		})
	}
}

func TestBuildExecutionRequest_BasicFields(t *testing.T) {
	// Create a spec
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{
			Name: "test-benchmark",
		},
		SkillName: "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 120,
		},
	}

	cfg := config.NewEvalConfig(spec)

	// Create a test case
	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus: models.TaskStimulus{
			Message: "Hello world",
			Metadata: map[string]any{
				"key": "value",
			},
		},
	}

	runner := NewEvalRunner(cfg, nil)
	req, err := runner.buildExecutionRequest(tc)
	require.NoError(t, err)

	// Verify basic fields
	assert.Equal(t, "Hello world", req.Message)
	assert.Equal(t, "my-skill", req.SkillName)
	assert.Equal(t, "value", req.Context["key"])
	assert.False(t, req.SuppressSkillBody)
}

func TestBuildExecutionRequest_MCPMocks(t *testing.T) {
	specDir := t.TempDir()
	spec := &models.EvalSpec{
		SchemaVersion: "1.1",
		SpecIdentity:  models.SpecIdentity{Name: "test-benchmark"},
		SkillName:     "my-skill",
		Config: models.Config{
			EngineType:    "mock",
			ModelID:       "gpt-4",
			TimeoutSec:    120,
			TrialsPerTask: 1,
		},
		MCPMocks: []models.MCPMockConfig{{
			Name: "github",
			Tools: map[string]models.MCPMockTool{
				"list_issues": {
					Responses: []models.MCPMockResponse{{Match: map[string]any{"owner": "octocat"}, Return: map[string]any{"issues": []any{}}}},
				},
			},
		}},
	}
	cfg := config.NewEvalConfig(spec, config.WithSpecDir(specDir))
	runner := NewEvalRunner(cfg, nil)
	req, err := runner.buildExecutionRequest(&models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus:    models.TaskStimulus{Message: "Hello world"},
	})
	require.NoError(t, err)
	require.Contains(t, req.MCPServers, "github")
}

func TestBuildExecutionRequest_CommandMocksTaskOverrides(t *testing.T) {
	specDir := t.TempDir()
	evalMocks := []models.CommandMockConfig{{
		Name:      "az",
		Responses: []models.CommandMockResponse{{Args: []string{"account", "show"}}},
	}}
	taskMocks := []models.CommandMockConfig{{
		Name:      "gh",
		Responses: []models.CommandMockResponse{{ArgsRegex: []string{"repo", ".+"}}},
	}}
	spec := &models.EvalSpec{
		SchemaVersion: "1.3",
		SpecIdentity:  models.SpecIdentity{Name: "command mocks"},
		SkillName:     "cli-skill",
		Config: models.Config{
			EngineType:    "copilot-sdk",
			ModelID:       "test-model",
			TimeoutSec:    60,
			TrialsPerTask: 1,
		},
		CommandMocks: evalMocks,
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(specDir)), nil)

	tests := []struct {
		name string
		task *[]models.CommandMockConfig
		want []string
	}{
		{name: "inherits eval mocks", want: []string{"az"}},
		{name: "task replaces eval mocks", task: &taskMocks, want: []string{"gh"}},
		{name: "empty task list disables eval mocks", task: &[]models.CommandMockConfig{}, want: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req, err := runner.buildExecutionRequest(&models.TestCase{
				TestID:       "command-task",
				DisplayName:  "Command task",
				CommandMocks: test.task,
				Stimulus:     models.TaskStimulus{Message: "Use the CLI"},
			})
			require.NoError(t, err)
			require.Equal(t, specDir, req.CommandMocksBaseDir)
			var got []string
			for _, mock := range req.CommandMocks {
				got = append(got, mock.Name)
			}
			assert.Equal(t, test.want, got)
		})
	}
}

func TestBuildExecutionRequest_SuppressSkillBody(t *testing.T) {
	injectSkillBody := false
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType:      "mock",
			ModelID:         "gpt-4",
			TimeoutSec:      120,
			InjectSkillBody: &injectSkillBody,
		},
	}

	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, nil)
	req, err := runner.buildExecutionRequest(&models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus:    models.TaskStimulus{Message: "Hello world"},
	})

	require.NoError(t, err)
	assert.Equal(t, "my-skill", req.SkillName)
	assert.True(t, req.SuppressSkillBody)
}

func TestBuildExecutionRequest_TriggerSkillRoutingRequiresSuppressedBody(t *testing.T) {
	injectSkillBody := false
	skillDir := filepath.Join(t.TempDir(), "custom-directory-name")
	require.NoError(t, os.MkdirAll(skillDir, 0755))
	require.NoError(t, os.WriteFile(
		filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: my-skill\ndescription: test\n---\n"),
		0644,
	))
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType:          "mock",
			ModelID:             "gpt-4",
			TimeoutSec:          120,
			SkillPaths:          []string{skillDir},
			InjectSkillBody:     &injectSkillBody,
			TriggerSkillRouting: true,
		},
	}

	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, nil)
	req, err := runner.buildExecutionRequest(&models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus:    models.TaskStimulus{Message: "Hello world"},
	})

	require.NoError(t, err)
	assert.True(t, req.SuppressSkillBody)
	assert.True(t, req.TriggerSkillRouting)

	injectSkillBody = true
	req, err = runner.buildExecutionRequest(&models.TestCase{
		TestID:      "test-002",
		DisplayName: "Test Case 2",
		Stimulus:    models.TaskStimulus{Message: "Hello again"},
	})

	require.NoError(t, err)
	assert.False(t, req.SuppressSkillBody)
	assert.False(t, req.TriggerSkillRouting)

	injectSkillBody = false
	spec.Config.DisabledSkills = []string{skillDir}
	req, err = runner.buildExecutionRequest(&models.TestCase{
		TestID:      "test-003",
		DisplayName: "Test Case 3",
		Stimulus:    models.TaskStimulus{Message: "Hello disabled skill"},
	})

	require.NoError(t, err)
	assert.True(t, req.SuppressSkillBody)
	assert.False(t, req.TriggerSkillRouting)
}

func TestBuildExecutionRequest_RejectsRelativePathPromptWithEmptySandbox(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 60,
		},
	}

	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, nil)

	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus: models.TaskStimulus{
			Message: "Explore the repository at ./my-repo and describe its architecture.",
		},
	}

	req, err := runner.buildExecutionRequest(tc)
	require.Error(t, err)
	assert.Nil(t, req)
	assert.Contains(t, err.Error(), "no workspace files were loaded")
}

func TestBuildExecutionRequest_ContextFixtureMaterializesDirectory(t *testing.T) {
	specDir := t.TempDir()
	fixtureDir := filepath.Join(specDir, "fixtures", "demo")
	require.NoError(t, os.MkdirAll(filepath.Join(fixtureDir, "nested"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "README.md"), []byte("demo docs"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "nested", "app.py"), []byte("print('hi')"), 0o644))

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 60,
		},
	}
	cfg := config.NewEvalConfig(spec, config.WithSpecDir(specDir))
	runner := NewEvalRunner(cfg, nil)

	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus: models.TaskStimulus{
			Message: "Inspect ./ files.",
			Metadata: map[string]any{
				"fixture": "fixtures/demo",
			},
		},
	}

	req, err := runner.buildExecutionRequest(tc)
	require.NoError(t, err)
	require.Len(t, req.Resources, 2)
	assert.Equal(t, "README.md", req.Resources[0].Path)
	assert.Equal(t, []byte("demo docs"), req.Resources[0].Content)
	assert.Equal(t, "nested/app.py", req.Resources[1].Path)
	assert.Equal(t, []byte("print('hi')"), req.Resources[1].Content)
	assert.Equal(t, "fixtures/demo", req.Context["fixture"])
}

func TestBuildExecutionRequest_ContextFixtureRejectsTraversal(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 60,
		},
	}
	cfg := config.NewEvalConfig(spec, config.WithSpecDir(t.TempDir()))
	runner := NewEvalRunner(cfg, nil)

	for _, fixture := range []string{"../outside", "fixtures/../demo"} {
		t.Run(fixture, func(t *testing.T) {
			tc := &models.TestCase{
				TestID:      "test-001",
				DisplayName: "Test Case",
				Stimulus: models.TaskStimulus{
					Message: "Inspect files.",
					Metadata: map[string]any{
						"fixture": fixture,
					},
				},
			}

			req, err := runner.buildExecutionRequest(tc)
			require.Error(t, err)
			assert.Nil(t, req)
			assert.Contains(t, err.Error(), "must not contain path traversal")
		})
	}
}

func TestBuildExecutionRequest_TimeoutOverride(t *testing.T) {
	// Create a spec with default timeout
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{
			Name: "test-benchmark",
		},
		SkillName: "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 120,
		},
	}

	cfg := config.NewEvalConfig(spec)

	// Create a test case with custom timeout
	customTimeout := 300
	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus: models.TaskStimulus{
			Message: "Hello world",
		},
		TimeoutSec: &customTimeout,
	}

	runner := NewEvalRunner(cfg, nil)
	timeout, err := runner.executionTimeout(tc)
	require.NoError(t, err)
	assert.Equal(t, 300*time.Second, timeout, "test case timeout should override spec timeout")
}

func TestExecutionTimeout_InvalidTaskOverride(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 120,
		},
	}
	cfg := config.NewEvalConfig(spec)

	invalidTimeout := 0
	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus:    models.TaskStimulus{Message: "Hello world"},
		TimeoutSec:  &invalidTimeout,
	}

	runner := NewEvalRunner(cfg, nil)
	timeout, err := runner.executionTimeout(tc)
	require.Error(t, err)
	assert.Zero(t, timeout)
	assert.Contains(t, err.Error(), `test case "test-001" timeout_seconds must be at least 1, got 0`)
}

func TestFirstEventTimeout_Resolution(t *testing.T) {
	mkRunner := func(specSec int) *EvalRunner {
		spec := &models.EvalSpec{
			SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
			SkillName:    "my-skill",
			Config: models.Config{
				EngineType:           "mock",
				ModelID:              "gpt-4",
				TimeoutSec:           120,
				FirstEventTimeoutSec: specSec,
			},
		}
		return NewEvalRunner(config.NewEvalConfig(spec), nil)
	}
	mkTask := func(override *int) *models.TestCase {
		return &models.TestCase{
			TestID:               "test-001",
			DisplayName:          "Test Case",
			Stimulus:             models.TaskStimulus{Message: "Hello world"},
			FirstEventTimeoutSec: override,
		}
	}

	// Spec-level default applies when the task carries no override.
	assert.Equal(t, 90*time.Second, mkRunner(90).firstEventTimeout(mkTask(nil)))

	// Disabled by default: spec 0 + no override → zero duration (watchdog off).
	assert.Equal(t, time.Duration(0), mkRunner(0).firstEventTimeout(mkTask(nil)))

	// Task override wins over the spec default.
	override := 30
	assert.Equal(t, 30*time.Second, mkRunner(90).firstEventTimeout(mkTask(&override)))

	// A task can explicitly disable the watchdog even when the spec enables it.
	disabled := 0
	assert.Equal(t, time.Duration(0), mkRunner(90).firstEventTimeout(mkTask(&disabled)))
}

func TestExecuteRun_InvalidTaskTimeoutReturnsConfigError(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 120,
		},
	}
	cfg := config.NewEvalConfig(spec)
	engine := &deadlineCaptureEngine{}
	runner := NewEvalRunner(cfg, engine, WithSkipGraders())

	invalidTimeout := -1
	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus:    models.TaskStimulus{Message: "Hello world"},
		TimeoutSec:  &invalidTimeout,
	}

	run := runner.executeRun(context.Background(), tc, 1)
	assert.Equal(t, models.StatusError, run.Status)
	assert.Contains(t, run.ErrorMsg, `test case "test-001" timeout_seconds must be at least 1, got -1`)
	require.NotNil(t, run.FailureArtifacts)
	assert.Equal(t, 2, run.FailureArtifacts.ExitCode)
	assert.Contains(t, run.FailureArtifacts.TriageSummary, "**Status:** Error")
	assert.False(t, engine.hasDeadline, "engine should not execute with an invalid timeout")
}

func TestExecuteRun_AppliesTimeoutContext(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 120,
		},
	}
	cfg := config.NewEvalConfig(spec)
	engine := &deadlineCaptureEngine{}
	runner := NewEvalRunner(cfg, engine, WithSkipGraders())

	customTimeout := 300
	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus:    models.TaskStimulus{Message: "Hello world"},
		TimeoutSec:  &customTimeout,
	}

	start := time.Now()
	run := runner.executeRun(context.Background(), tc, 1)
	require.Empty(t, run.ErrorMsg)
	assert.Nil(t, run.FailureArtifacts)
	deadline, ok := engine.deadline, engine.hasDeadline
	require.True(t, ok, "expected eval timeout to be applied to Execute context")
	require.WithinDuration(t, start.Add(300*time.Second), deadline, time.Second)
}

func TestCaptureFailureArtifacts_StatusMapping(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test-benchmark"},
		SkillName:    "my-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 120,
		},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec), nil)

	failed := models.RunResult{
		Status:      models.StatusFailed,
		ErrorMsg:    "grader mismatch",
		FinalOutput: "model output",
		Validations: map[string]models.GraderResults{
			"correctness": {Passed: false, Name: "correctness"},
		},
	}
	runner.captureFailureArtifacts(&failed)
	require.NotNil(t, failed.FailureArtifacts)
	assert.Equal(t, 1, failed.FailureArtifacts.ExitCode)
	assert.Contains(t, failed.FailureArtifacts.TriageSummary, "**Status:** Failed")

	errored := models.RunResult{
		Status:      models.StatusError,
		ErrorMsg:    "timeout exceeded",
		FinalOutput: "partial output",
	}
	runner.captureFailureArtifacts(&errored)
	require.NotNil(t, errored.FailureArtifacts)
	assert.Equal(t, 2, errored.FailureArtifacts.ExitCode)
	assert.Contains(t, errored.FailureArtifacts.TriageSummary, "**Status:** Error")

	passed := models.RunResult{Status: models.StatusPassed}
	runner.captureFailureArtifacts(&passed)
	assert.Nil(t, passed.FailureArtifacts)
}

type deadlineCaptureEngine struct {
	deadline    time.Time
	hasDeadline bool
}

func (e *deadlineCaptureEngine) Initialize(context.Context) error { return nil }
func (e *deadlineCaptureEngine) Shutdown(context.Context) error   { return nil }
func (e *deadlineCaptureEngine) SessionUsage(string) *models.UsageStats {
	return nil
}

func (e *deadlineCaptureEngine) Execute(ctx context.Context, _ *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	e.deadline, e.hasDeadline = ctx.Deadline()
	return &execution.ExecutionResponse{
		FinalOutput: "ok",
		Success:     true,
		SessionID:   "session-1",
	}, nil
}

func TestBuildExecutionRequest_TaskLevelSkillPaths(t *testing.T) {
	specDir := t.TempDir()

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{
			Name: "test-benchmark",
		},
		SkillName: "test-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			SkillPaths: []string{"./eval-skills"},
			TimeoutSec: 60,
		},
	}

	cfg := config.NewEvalConfig(spec, config.WithSpecDir(specDir))
	runner := NewEvalRunner(cfg, nil)

	// Task with its own skill_directories should override eval-level
	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		Stimulus:    models.TaskStimulus{Message: "test"},
		SkillPaths:  []string{"./task-skills", "./more-skills"},
	}
	req, err := runner.buildExecutionRequest(tc)
	require.NoError(t, err)
	require.NotNil(t, req)
	assert.Equal(t, 2, len(req.SkillPaths), "task-level skill paths should override eval-level")
	assert.Equal(t, filepath.Join(specDir, "task-skills"), req.SkillPaths[0])
	assert.Equal(t, filepath.Join(specDir, "more-skills"), req.SkillPaths[1])

	// Task without skill_directories should fall back to eval-level
	tc2 := &models.TestCase{
		TestID:      "test-002",
		DisplayName: "Test Case 2",
		Stimulus:    models.TaskStimulus{Message: "test"},
	}
	req2, err := runner.buildExecutionRequest(tc2)
	require.NoError(t, err)
	require.NotNil(t, req2)
	assert.Equal(t, 1, len(req2.SkillPaths), "should fall back to eval-level skill paths")
	assert.Equal(t, filepath.Join(specDir, "eval-skills"), req2.SkillPaths[0])
}

func TestBuildExecutionRequestAgentPaths(t *testing.T) {
	specDir := t.TempDir()
	spec := &models.EvalSpec{
		Baseline: true,
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "model",
			TimeoutSec: 30,
			AgentPaths: models.AgentPathList{"eval-agents"},
		},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(specDir)), nil)
	empty := models.AgentPathList{}
	taskOverride := models.AgentPathList{"task-agents"}
	for _, tt := range []struct {
		name  string
		paths *models.AgentPathList
		want  []string
	}{
		{name: "inherit", want: []string{filepath.Join(specDir, "eval-agents")}},
		{name: "clear", paths: &empty, want: []string{}},
		{name: "override", paths: &taskOverride, want: []string{filepath.Join(specDir, "task-agents")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			task := &models.TestCase{
				TestID: tt.name, Stimulus: models.TaskStimulus{Message: "hello"},
				AgentPaths: tt.paths,
			}
			initial, err := runner.buildExecutionRequest(task)
			require.NoError(t, err)
			require.Equal(t, tt.want, initial.AgentPaths)

			followUp, err := runner.buildTurnExecutionRequest(task, initial)
			require.NoError(t, err)
			require.Equal(t, tt.want, followUp.AgentPaths)
		})
	}
}

func TestBuildExecutionRequestAgentPathsMakeRelativeSpecDirAbsolute(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	spec := &models.EvalSpec{
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "model",
			TimeoutSec: 30,
			AgentPaths: models.AgentPathList{"agents"},
		},
	}
	runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir("suite")), nil)

	request, err := runner.buildExecutionRequest(&models.TestCase{
		TestID: "relative-spec", Stimulus: models.TaskStimulus{Message: "hello"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(root, "suite", "agents")}, request.AgentPaths)
}

func TestBuildExecutionRequest_InstructionFilesAreAdditive(t *testing.T) {
	fixtureDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(fixtureDir, ".github", "instructions"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(fixtureDir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, ".github", "instructions", "project.instructions.md"), []byte("Use project rules."), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(fixtureDir, "docs", "task.instructions.md"), []byte("Use task rules."), 0o644))

	spec := &models.EvalSpec{
		SkillName: "test-skill",
		Config: models.Config{
			EngineType:       "mock",
			ModelID:          "gpt-4",
			TimeoutSec:       60,
			InstructionFiles: []string{".github/instructions/project.instructions.md"},
		},
	}
	cfg := config.NewEvalConfig(spec, config.WithFixtureDir(fixtureDir))
	runner := NewEvalRunner(cfg, nil)

	tc := &models.TestCase{
		TestID:           "test-001",
		DisplayName:      "Test Case",
		Stimulus:         models.TaskStimulus{Message: "test"},
		InstructionFiles: []string{"docs/task.instructions.md"},
	}

	req, err := runner.buildExecutionRequest(tc)
	require.NoError(t, err)
	require.Len(t, req.Instructions, 2)
	assert.Equal(t, ".github/instructions/project.instructions.md", req.Instructions[0].Path)
	assert.Equal(t, "Use project rules.", string(req.Instructions[0].Content))
	assert.Equal(t, "docs/task.instructions.md", req.Instructions[1].Path)
	assert.Equal(t, "Use task rules.", string(req.Instructions[1].Content))

	require.Len(t, req.Resources, 2)
	assert.Equal(t, ".github/instructions/project.instructions.md", req.Resources[0].Path)
	assert.Equal(t, "docs/task.instructions.md", req.Resources[1].Path)
}

func TestBuildExecutionRequest_InstructionFilesUseTaskContextRoot(t *testing.T) {
	evalFixtureDir := t.TempDir()
	taskFixtureDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(taskFixtureDir, ".github", "instructions"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(taskFixtureDir, ".github", "instructions", "task.instructions.md"), []byte("Task context rules."), 0o644))

	spec := &models.EvalSpec{
		SkillName: "test-skill",
		Config: models.Config{
			EngineType:       "mock",
			ModelID:          "gpt-4",
			TimeoutSec:       60,
			InstructionFiles: []string{".github/instructions/task.instructions.md"},
		},
	}
	cfg := config.NewEvalConfig(spec, config.WithFixtureDir(evalFixtureDir))
	runner := NewEvalRunner(cfg, nil)

	tc := &models.TestCase{
		TestID:      "test-001",
		DisplayName: "Test Case",
		ContextRoot: taskFixtureDir,
		Stimulus:    models.TaskStimulus{Message: "test"},
	}

	req, err := runner.buildExecutionRequest(tc)
	require.NoError(t, err)
	require.Len(t, req.Instructions, 1)
	assert.Equal(t, "Task context rules.", string(req.Instructions[0].Content))
}

func TestBuildExecutionRequest_InstructionFileErrors(t *testing.T) {
	fixtureDir := t.TempDir()
	spec := &models.EvalSpec{
		SkillName: "test-skill",
		Config: models.Config{
			EngineType: "mock",
			ModelID:    "gpt-4",
			TimeoutSec: 60,
		},
	}
	cfg := config.NewEvalConfig(spec, config.WithFixtureDir(fixtureDir))
	runner := NewEvalRunner(cfg, nil)

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "missing", path: "missing.instructions.md", want: "reading instruction file"},
		{name: "absolute", path: filepath.Join(fixtureDir, "absolute.instructions.md"), want: "must be relative"},
		{name: "traversal", path: "../escape.instructions.md", want: "must not contain path traversal"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := &models.TestCase{
				TestID:           "test-001",
				DisplayName:      "Test Case",
				Stimulus:         models.TaskStimulus{Message: "test"},
				InstructionFiles: []string{tt.path},
			}
			_, err := runner.buildExecutionRequest(tc)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestComputeTestStats_ErrorRunsAreSeparateFromFailed(t *testing.T) {
	runs := []models.RunResult{
		{
			Status: models.StatusPassed,
			Validations: map[string]models.GraderResults{
				"g": {Passed: true, Score: 1.0},
			},
		},
		{
			Status:      models.StatusError,
			Validations: nil,
		},
	}

	stats := ComputeTestStats(runs)
	require.NotNil(t, stats)
	assert.Equal(t, 1, stats.PassedRuns)
	assert.Equal(t, 0, stats.FailedRuns, "Error runs should not count as FailedRuns")
	assert.Equal(t, 1, stats.ErrorRuns)
	assert.Equal(t, 0.5, stats.PassRate)
}

func TestValidateRequiredSkills_Integration(t *testing.T) {
	// Create temporary directories for testing
	tmpDir := t.TempDir()

	// Create skill directories
	skill1Dir := filepath.Join(tmpDir, "skill1")
	skill2Dir := filepath.Join(tmpDir, "skill2")
	skill3Dir := filepath.Join(tmpDir, "skill3")
	require.NoError(t, os.MkdirAll(skill1Dir, 0755))
	require.NoError(t, os.MkdirAll(skill2Dir, 0755))
	require.NoError(t, os.MkdirAll(skill3Dir, 0755))

	// Write SKILL.md files
	skill1Content := `---
name: azure-deploy
description: Deploy to Azure
---
`
	skill2Content := `---
name: azure-prepare
description: Prepare for Azure
---
`
	skill3Content := `---
name: azure-validate
description: Validate Azure config
---
`
	require.NoError(t, os.WriteFile(filepath.Join(skill1Dir, "SKILL.md"), []byte(skill1Content), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(skill2Dir, "SKILL.md"), []byte(skill2Content), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(skill3Dir, "SKILL.md"), []byte(skill3Content), 0644))

	t.Run("all required skills found", func(t *testing.T) {
		spec := &models.EvalSpec{
			SpecIdentity: models.SpecIdentity{
				Name: "test-benchmark",
			},
			SkillName: "azure-deploy",
			Config: models.Config{
				EngineType:     "mock",
				ModelID:        "gpt-4",
				TimeoutSec:     60,
				TrialsPerTask:  1,
				SkillPaths:     []string{skill1Dir, skill2Dir, skill3Dir},
				RequiredSkills: []string{"azure-deploy", "azure-prepare", "azure-validate"},
			},
		}

		cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
		runner := NewEvalRunner(cfg, nil)

		err := runner.validateRequiredSkills()
		assert.NoError(t, err)
	})

	t.Run("some required skills missing", func(t *testing.T) {
		spec := &models.EvalSpec{
			SpecIdentity: models.SpecIdentity{
				Name: "test-benchmark",
			},
			SkillName: "azure-deploy",
			Config: models.Config{
				EngineType:     "mock",
				ModelID:        "gpt-4",
				TimeoutSec:     60,
				TrialsPerTask:  1,
				SkillPaths:     []string{skill1Dir}, // Only has azure-deploy
				RequiredSkills: []string{"azure-deploy", "azure-prepare", "azure-validate"},
			},
		}

		cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
		runner := NewEvalRunner(cfg, nil)

		err := runner.validateRequiredSkills()
		require.Error(t, err)
		errMsg := err.Error()
		assert.Contains(t, errMsg, "skill validation failed")
		assert.Contains(t, errMsg, "azure-prepare")
		assert.Contains(t, errMsg, "azure-validate")
	})

	t.Run("empty required_skills list skips validation", func(t *testing.T) {
		spec := &models.EvalSpec{
			SpecIdentity: models.SpecIdentity{
				Name: "test-benchmark",
			},
			SkillName: "azure-deploy",
			Config: models.Config{
				EngineType:     "mock",
				ModelID:        "gpt-4",
				TimeoutSec:     60,
				TrialsPerTask:  1,
				SkillPaths:     []string{skill1Dir},
				RequiredSkills: []string{}, // Empty list
			},
		}

		cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
		runner := NewEvalRunner(cfg, nil)

		err := runner.validateRequiredSkills()
		assert.NoError(t, err)
	})

	t.Run("nil required_skills skips validation", func(t *testing.T) {
		spec := &models.EvalSpec{
			SpecIdentity: models.SpecIdentity{
				Name: "test-benchmark",
			},
			SkillName: "azure-deploy",
			Config: models.Config{
				EngineType:    "mock",
				ModelID:       "gpt-4",
				TimeoutSec:    60,
				TrialsPerTask: 1,
				SkillPaths:    []string{skill1Dir},
				// RequiredSkills not set (nil)
			},
		}

		cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
		runner := NewEvalRunner(cfg, nil)

		err := runner.validateRequiredSkills()
		assert.NoError(t, err)
	})

	t.Run("empty skill_directories with required_skills returns error", func(t *testing.T) {
		spec := &models.EvalSpec{
			SpecIdentity: models.SpecIdentity{
				Name: "test-benchmark",
			},
			SkillName: "azure-deploy",
			Config: models.Config{
				EngineType:     "mock",
				ModelID:        "gpt-4",
				TimeoutSec:     60,
				TrialsPerTask:  1,
				SkillPaths:     []string{}, // Empty
				RequiredSkills: []string{"azure-deploy"},
			},
		}

		cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
		runner := NewEvalRunner(cfg, nil)

		err := runner.validateRequiredSkills()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "required_skills specified but no skill_directories configured")
	})

	t.Run("relative skill paths are resolved correctly", func(t *testing.T) {
		spec := &models.EvalSpec{
			SpecIdentity: models.SpecIdentity{
				Name: "test-benchmark",
			},
			SkillName: "azure-deploy",
			Config: models.Config{
				EngineType:     "mock",
				ModelID:        "gpt-4",
				TimeoutSec:     60,
				TrialsPerTask:  1,
				SkillPaths:     []string{"skill1", "skill2"}, // Relative paths
				RequiredSkills: []string{"azure-deploy", "azure-prepare"},
			},
		}

		cfg := config.NewEvalConfig(spec, config.WithSpecDir(tmpDir))
		runner := NewEvalRunner(cfg, nil)

		err := runner.validateRequiredSkills()
		assert.NoError(t, err)
	})
}

func TestComputeGroupStats_MixedGroups(t *testing.T) {
	outcomes := []models.TestOutcome{
		{TestID: "t1", Group: "gpt-4o", Status: models.StatusPassed, Stats: &models.TestStats{AvgScore: 0.9}},
		{TestID: "t2", Group: "gpt-4o", Status: models.StatusFailed, Stats: &models.TestStats{AvgScore: 0.4}},
		{TestID: "t3", Group: "claude", Status: models.StatusPassed, Stats: &models.TestStats{AvgScore: 1.0}},
	}

	stats := computeGroupStats(outcomes)
	require.Len(t, stats, 2)

	assert.Equal(t, "gpt-4o", stats[0].Name)
	assert.Equal(t, 1, stats[0].Passed)
	assert.Equal(t, 2, stats[0].Total)
	assert.InDelta(t, 0.65, stats[0].AvgScore, 0.001)

	assert.Equal(t, "claude", stats[1].Name)
	assert.Equal(t, 1, stats[1].Passed)
	assert.Equal(t, 1, stats[1].Total)
	assert.InDelta(t, 1.0, stats[1].AvgScore, 0.001)
}

func TestComputeGroupStats_SingleGroup(t *testing.T) {
	outcomes := []models.TestOutcome{
		{TestID: "t1", Group: "alpha", Status: models.StatusPassed},
		{TestID: "t2", Group: "alpha", Status: models.StatusPassed},
	}

	stats := computeGroupStats(outcomes)
	require.Len(t, stats, 1)
	assert.Equal(t, "alpha", stats[0].Name)
	assert.Equal(t, 2, stats[0].Passed)
	assert.Equal(t, 2, stats[0].Total)
	assert.Equal(t, 0.0, stats[0].AvgScore)
}

func TestComputeGroupStats_EmptyOutcomes(t *testing.T) {
	stats := computeGroupStats(nil)
	assert.Nil(t, stats)

	stats = computeGroupStats([]models.TestOutcome{})
	assert.Nil(t, stats)
}

func TestComputeGroupStats_NoGroupSet(t *testing.T) {
	outcomes := []models.TestOutcome{
		{TestID: "t1", Group: "", Status: models.StatusPassed},
	}
	stats := computeGroupStats(outcomes)
	assert.Nil(t, stats)
}

func TestResolveGroup_Model(t *testing.T) {
	spec := &models.EvalSpec{
		Config: models.Config{
			ModelID: "gpt-4o",
			GroupBy: "model",
		},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, nil)

	assert.Equal(t, "gpt-4o", runner.resolveGroup(&models.TestCase{}))
}

func TestResolveGroup_Tags(t *testing.T) {
	spec := &models.EvalSpec{
		Config: models.Config{
			GroupBy: "tags",
		},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, nil)

	multipleTags := runner.resolveGroup(&models.TestCase{
		Tags: []string{"smoke", "regression"},
	})
	singleCommaTag := runner.resolveGroup(&models.TestCase{
		Tags: []string{"smoke, regression"},
	})
	assert.Equal(t, "smoke, regression", multipleTags)
	assert.Equal(t, `smoke\, regression`, singleCommaTag)
	assert.Len(t, computeGroupStats([]models.TestOutcome{
		{Group: multipleTags},
		{Group: singleCommaTag},
	}), 2)
	emptyTag := runner.resolveGroup(&models.TestCase{Tags: []string{""}})
	assert.Equal(t, `\0`, emptyTag)
	assert.Len(t, computeGroupStats([]models.TestOutcome{{Group: emptyTag}}), 1)
	assert.Equal(t, "", runner.resolveGroup(&models.TestCase{}))
}

func TestResolveGroup_Empty(t *testing.T) {
	spec := &models.EvalSpec{
		Config: models.Config{
			ModelID: "gpt-4o",
			GroupBy: "",
		},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, nil)

	assert.Equal(t, "", runner.resolveGroup(&models.TestCase{}))
}

func TestResolveGroup_Unknown(t *testing.T) {
	spec := &models.EvalSpec{
		Config: models.Config{
			ModelID: "gpt-4o",
			GroupBy: "region",
		},
	}
	cfg := config.NewEvalConfig(spec)
	runner := NewEvalRunner(cfg, nil)

	assert.Equal(t, "", runner.resolveGroup(&models.TestCase{}))
}
