package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/executionisolation"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/reporting"
	"github.com/microsoft/waza/internal/session"
	"github.com/microsoft/waza/internal/statistics"
	"github.com/microsoft/waza/internal/webapi"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// resetRunGlobals zeroes the package-level flag vars so prior tests don't leak.
func resetRunGlobals() {
	contextDir = ""
	workspaceRoot = ""
	resolvedWorkspaceRoot = ""
	outputPath = ""
	plannedOutputFiles = nil
	outputDir = ""
	verbose = false
	transcriptDir = ""
	taskFilters = nil
	tagFilters = nil
	parallel = false
	workers = 0
	trials = 0
	interpret = false
	format = "default"
	enableCache = false
	disableCache = false
	runCacheDir = ".waza-cache"
	modelOverrides = nil
	recommendFlag = false
	baselineFlag = false
	sessionLog = false
	sessionDir = ""
	noSummary = false
	reporters = nil
	suggestFlag = false
	updateSnapshots = false
	skipGradersFlag = false
	keepWorkspace = false
	autoFileIssue = false
	isolationRequestPath = ""
	isolationHostPath = ""
	isolationReportPath = ""
	admittedIsolation = nil
	pendingIsolationReport = nil
	publishedIsolationReport = nil
	otelExporter = ""
	otelFile = ""
	isolationProviders = executionisolation.DefaultProviders
	autoIssueLookPathFn = exec.LookPath
	autoIssueRunCommandFn = func(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		return cmd.Run()
	}
	autoIssueNowFn = time.Now
	autoIssueGetenvFn = os.Getenv
	newCopilotClientFn = nil
	newBenchmarkRunner = func(cfg *config.EvalConfig, engine execution.AgentEngine, opts ...orchestration.RunnerOption) benchmarkRunner {
		return orchestration.NewEvalRunner(cfg, engine, opts...)
	}
	newSessionLogger = func(path string) (session.Logger, error) {
		return session.NewJSONLogger(path)
	}
	shutdownSharedClientForRun = execution.ShutdownSharedClient
	runSharedClientShutdownTimeout = 30 * time.Second
	resetInvocationReporter()
}

type failingSessionLogger struct {
	logErr   error
	closeErr error
}

func (l failingSessionLogger) Log(session.Event) error { return l.logErr }
func (l failingSessionLogger) Close() error            { return l.closeErr }

type sequentialFailingSessionLogger struct {
	calls atomic.Int32
}

type workspaceRootCaptureEngine struct {
	*execution.MockEngine
	root string
}

func (e *workspaceRootCaptureEngine) SetWorkspaceRoot(root string) {
	e.root = root
	e.MockEngine.SetWorkspaceRoot(root)
}

func TestRunWorkspaceRootFlagEnvironmentAndPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want func(string) string
	}{
		{
			name: "environment",
			want: func(parent string) string { return filepath.Join(parent, "environment-root") },
		},
		{
			name: "flag overrides environment",
			want: func(parent string) string { return filepath.Join(parent, "flag-root") },
		},
		{
			name: "explicit empty flag restores default",
			args: []string{"--workspace-root", ""},
			want: func(string) string { return "" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			parent := t.TempDir()
			cwd := filepath.Join(parent, "cwd")
			require.NoError(t, os.Mkdir(cwd, 0o755))
			t.Chdir(cwd)
			t.Setenv(workspaceRootEnv, filepath.Join(parent, "environment-root"))
			engine := &workspaceRootCaptureEngine{MockEngine: execution.NewMockEngine("mock")}
			previous := newRunEngine
			newRunEngine = func(models.Config) (execution.AgentEngine, error) { return engine, nil }
			t.Cleanup(func() { newRunEngine = previous })

			cmd := newRunCommand()
			args := []string{createTestSpec(t, "mock")}
			if tc.name == "flag overrides environment" {
				tc.args = []string{"--workspace-root", filepath.Join(parent, "flag-root")}
			}
			args = append(args, tc.args...)
			cmd.SetArgs(args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			require.NoError(t, cmd.Execute())
			require.Equal(t, tc.want(parent), engine.root)
		})
	}
}

func TestRunWorkspaceRootValidationAndUnsupportedModes(t *testing.T) {
	t.Run("whitespace flag", func(t *testing.T) {
		resetRunGlobals()
		cmd := newRunCommand()
		cmd.SetArgs([]string{createTestSpec(t, "mock"), "--workspace-root", "   "})
		require.ErrorContains(t, cmd.Execute(), "whitespace-only")
	})
	t.Run("whitespace environment", func(t *testing.T) {
		resetRunGlobals()
		t.Setenv(workspaceRootEnv, "   ")
		cmd := newRunCommand()
		cmd.SetArgs([]string{createTestSpec(t, "mock")})
		require.ErrorContains(t, cmd.Execute(), "whitespace-only")
	})
	t.Run("file", func(t *testing.T) {
		resetRunGlobals()
		root := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(root, nil, 0o600))
		cmd := newRunCommand()
		cmd.SetArgs([]string{createTestSpec(t, "mock"), "--workspace-root", root})
		require.ErrorContains(t, cmd.Execute(), "not a directory")
	})
	t.Run("inside fixture directory", func(t *testing.T) {
		resetRunGlobals()
		fixture := t.TempDir()
		root := filepath.Join(fixture, "waza")
		cmd := newRunCommand()
		cmd.SetArgs([]string{createTestSpec(t, "mock"), "--context-dir", fixture, "--workspace-root", root})
		require.ErrorContains(t, cmd.Execute(), "cannot be inside fixture directory")
		require.NoDirExists(t, root)
	})
	t.Run("runner compatibility", func(t *testing.T) {
		resetRunGlobals()
		cmd := newRunCommand()
		cmd.SetArgs([]string{createTestSpec(t, "mock"), "--runner-compat", "--workspace-root", t.TempDir()})
		require.ErrorContains(t, cmd.Execute(), "--workspace-root")
	})
	t.Run("harbor", func(t *testing.T) {
		resetRunGlobals()
		root := filepath.Join(t.TempDir(), "missing-workspaces")
		cmd := newRunCommand()
		cmd.SetArgs([]string{createTestSpec(t, "mock"), "--engine", "harbor", "--workspace-root", root})
		require.ErrorContains(t, cmd.Execute(), "Harbor engine")
		require.NoDirExists(t, root)
	})
	t.Run("task context directory", func(t *testing.T) {
		resetRunGlobals()
		specPath := createTestSpec(t, "mock")
		specDir := filepath.Dir(specPath)
		cwd := t.TempDir()
		t.Chdir(cwd)
		fixture := filepath.Join(cwd, "task-fixtures")
		require.NoError(t, os.Mkdir(fixture, 0o755))
		taskPath := filepath.Join(specDir, "tasks", "task.yaml")
		task, err := os.ReadFile(taskPath)
		require.NoError(t, err)
		task = append(task, []byte("context_dir: task-fixtures\n")...)
		require.NoError(t, os.WriteFile(taskPath, task, 0o644))
		root := filepath.Join(fixture, "waza")

		cmd := newRunCommand()
		cmd.SetArgs([]string{specPath, "--workspace-root", root})
		require.ErrorContains(t, cmd.Execute(), "cannot be inside fixture directory")
		require.NoDirExists(t, root)
	})
	t.Run("task context directory resolves from cwd like runtime", func(t *testing.T) {
		resetRunGlobals()
		specPath := createTestSpec(t, "mock")
		specDir := filepath.Dir(specPath)
		cwd := t.TempDir()
		t.Chdir(cwd)
		runtimeFixture := filepath.Join(cwd, "task-fixtures")
		require.NoError(t, os.Mkdir(runtimeFixture, 0o755))
		decoyFixture := filepath.Join(specDir, "task-fixtures")
		require.NoError(t, os.Mkdir(decoyFixture, 0o755))
		taskPath := filepath.Join(specDir, "tasks", "task.yaml")
		task, err := os.ReadFile(taskPath)
		require.NoError(t, err)
		task = append(task, []byte("context_dir: task-fixtures\n")...)
		require.NoError(t, os.WriteFile(taskPath, task, 0o644))
		root := filepath.Join(decoyFixture, "waza")

		cmd := newRunCommand()
		cmd.SetArgs([]string{specPath, "--workspace-root", root})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		require.NoError(t, cmd.Execute())
		require.DirExists(t, root)
	})
	t.Run("directory context fixture", func(t *testing.T) {
		resetRunGlobals()
		specPath := createTestSpec(t, "mock")
		specDir := filepath.Dir(specPath)
		fixture := filepath.Join(specDir, "context-fixture")
		require.NoError(t, os.Mkdir(fixture, 0o755))
		taskPath := filepath.Join(specDir, "tasks", "task.yaml")
		task, err := os.ReadFile(taskPath)
		require.NoError(t, err)
		task = bytes.Replace(task, []byte("  prompt: \"Explain this code\"\n"), []byte("  prompt: \"Explain this code\"\n  context:\n    fixture: context-fixture\n"), 1)
		require.NoError(t, os.WriteFile(taskPath, task, 0o644))
		root := filepath.Join(fixture, "waza")

		cmd := newRunCommand()
		cmd.SetArgs([]string{specPath, "--workspace-root", root})
		require.ErrorContains(t, cmd.Execute(), "cannot be inside fixture directory")
		require.NoDirExists(t, root)
	})
}

func (l *sequentialFailingSessionLogger) Log(session.Event) error {
	return fmt.Errorf("write failure %d", l.calls.Add(1))
}
func (l *sequentialFailingSessionLogger) Close() error { return nil }

func runSessionLogWarningTest(t *testing.T, logger session.Logger) (string, string, error) {
	t.Helper()
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)

	newBenchmarkRunner = func(*config.EvalConfig, execution.AgentEngine, ...orchestration.RunnerOption) benchmarkRunner {
		return &policyLogRunner{}
	}
	var logPath string
	newSessionLogger = func(path string) (session.Logger, error) {
		logPath = path
		return logger, nil
	}

	dir := t.TempDir()
	cmd := newRunCommand()
	cmd.SetArgs([]string{createTestSpec(t, "mock"), "--session-log", "--session-dir", dir})
	cmd.SetOut(io.Discard)
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	return logPath, stderr.String(), err
}

func TestRunCommandSessionLogWriteFailureWarnsWithoutFailingRun(t *testing.T) {
	logPath, stderr, err := runSessionLogWarningTest(t, failingSessionLogger{
		logErr: errors.New("encode failed"),
	})

	require.NoError(t, err)
	require.Contains(t, stderr, logPath)
	require.Contains(t, stderr, "is incomplete")
	require.Contains(t, stderr, "write: encode failed")
	require.NotContains(t, stderr, "close:")
	require.Equal(t, 1, strings.Count(stderr, "Warning: session log"))
}

func TestRunCommandSessionLogWarningKeepsFirstWriteFailure(t *testing.T) {
	logger := &sequentialFailingSessionLogger{}
	_, stderr, err := runSessionLogWarningTest(t, logger)

	require.NoError(t, err)
	require.GreaterOrEqual(t, logger.calls.Load(), int32(2), "need multiple failing writes")
	require.Contains(t, stderr, "write: write failure 1")
	require.NotContains(t, stderr, "write failure 2")
}

func TestSessionLogFailuresKeepsFirstWriteErrorConcurrently(t *testing.T) {
	var failures sessionLogFailures
	first := errors.New("first write failure")
	failures.recordLogError(nil)
	failures.recordLogError(first)

	const writers = 64
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			failures.recordLogError(fmt.Errorf("later write failure %d", i))
		}()
	}
	wg.Wait()
	failures.recordCloseError(errors.New("close failure"))

	require.Equal(t, "write: first write failure; close: close failure", failures.summary())
}

func TestSessionLogFailuresConcurrentFirstWriteIsStable(t *testing.T) {
	var failures sessionLogFailures
	const writers = 64
	var start, wg sync.WaitGroup
	start.Add(1)
	for i := range writers {
		wg.Add(2)
		go func() {
			defer wg.Done()
			start.Wait()
			failures.recordLogError(fmt.Errorf("write failure %d", i))
		}()
		go func() {
			defer wg.Done()
			start.Wait()
			_ = failures.summary()
		}()
	}
	start.Done()
	wg.Wait()

	winner := failures.summary()
	require.Regexp(t, `^write: write failure \d+$`, winner)
	failures.recordLogError(errors.New("after the race"))
	require.Equal(t, winner, failures.summary())
}

func TestRunCommandSessionLogCloseFailureWarnsWithoutFailingRun(t *testing.T) {
	logPath, stderr, err := runSessionLogWarningTest(t, failingSessionLogger{
		closeErr: errors.New("close failed"),
	})

	require.NoError(t, err)
	require.Contains(t, stderr, logPath)
	require.Contains(t, stderr, "is incomplete")
	require.Contains(t, stderr, "close: close failed")
	require.NotContains(t, stderr, "write:")
	require.Equal(t, 1, strings.Count(stderr, "Warning: session log"))
}

func TestRunCommandSessionLogSuccessDoesNotWarn(t *testing.T) {
	_, stderr, err := runSessionLogWarningTest(t, failingSessionLogger{})

	require.NoError(t, err)
	require.Empty(t, stderr)
}

// helper creates a valid minimal eval spec YAML in a temp dir,
// including a matching task file, and returns the spec path.
func createTestSpec(t *testing.T, engine string) string {
	t.Helper()
	dir := t.TempDir()

	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))

	task := `id: test-task-001
name: Test Task
inputs:
  prompt: "Explain this code"
`
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: test-eval
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  parallel: false
  executor: ` + engine + `
  model: test-model
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))
	return specPath
}

func TestRunCommand_DefaultWorkspaceRootRetainsTaskFixtureErrorsInReports(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createWorkspacePlacementSpec(t)
	dir := t.TempDir()
	outputPath := filepath.Join(dir, "results.json")
	junitPath := filepath.Join(dir, "results.xml")

	cmd := newRunCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		specPath,
		"--output", outputPath,
		"--reporter", "junit:" + junitPath,
	})
	err := cmd.Execute()
	require.ErrorContains(t, err, "benchmark completed: 0 failed and 1 error(s)")
	require.ErrorContains(t, err, "must not contain path traversal")

	raw, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(raw, &outcome))
	require.Len(t, outcome.TestOutcomes, 2)
	byID := make(map[string]models.TestOutcome, len(outcome.TestOutcomes))
	for _, result := range outcome.TestOutcomes {
		byID[result.TestID] = result
	}
	require.Equal(t, models.StatusPassed, byID["good"].Status)
	invalid := byID["invalid"]
	require.Equal(t, models.StatusError, invalid.Status)
	require.Len(t, invalid.Runs, 1)
	require.ErrorContains(t, errors.New(invalid.Runs[0].ErrorMsg), "must not contain path traversal")

	raw, err = os.ReadFile(junitPath)
	require.NoError(t, err)
	var report reporting.JUnitTestSuites
	require.NoError(t, xml.Unmarshal(raw, &report))
	require.Equal(t, 2, report.Tests)
	require.Equal(t, 1, report.Errors)
	require.Len(t, report.TestSuites, 1)
	require.Len(t, report.TestSuites[0].TestCases, 2)
	var invalidCase *reporting.JUnitTestCase
	for i := range report.TestSuites[0].TestCases {
		if strings.Contains(report.TestSuites[0].TestCases[i].Name, "invalid") {
			invalidCase = &report.TestSuites[0].TestCases[i]
			break
		}
	}
	require.NotNil(t, invalidCase)
	require.NotNil(t, invalidCase.Error)
	require.Contains(t, invalidCase.Error.Message, "must not contain path traversal")
}

func TestRunCommand_CustomWorkspaceRootRejectsInvalidTaskFixtureDuringAdmission(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createWorkspacePlacementSpec(t)
	dir := t.TempDir()
	workspaceRoot := filepath.Join(dir, "workspaces")
	require.NoError(t, os.Mkdir(workspaceRoot, 0o700))
	outputPath := filepath.Join(dir, "results.json")
	junitPath := filepath.Join(dir, "results.xml")

	cmd := newRunCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		specPath,
		"--workspace-root", workspaceRoot,
		"--output", outputPath,
		"--reporter", "junit:" + junitPath,
	})
	err := cmd.Execute()
	require.ErrorContains(t, err, "inputs.context.fixture path")
	require.ErrorContains(t, err, "must not contain path traversal")
	require.NoFileExists(t, outputPath)
	require.NoFileExists(t, junitPath)
}

func createWorkspacePlacementSpec(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "good.yaml"), []byte(`id: good
name: Good task
inputs:
  prompt: "Explain this code"
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "invalid.yaml"), []byte(`id: invalid
name: Invalid task
inputs:
  prompt: "Explain this code"
  context:
    fixture: ../outside
`), 0o600))
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(`name: workspace-placement
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  parallel: false
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`), 0o600))
	return specPath
}

// helper creates a valid eval spec that deterministically fails via a regex grader.
func createFailingTestSpec(t *testing.T, engine string) string {
	t.Helper()
	dir := t.TempDir()

	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))

	task := `id: test-task-001
name: Test Task
inputs:
  prompt: "Explain this code"
`
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: test-eval
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  parallel: false
  executor: ` + engine + `
  model: test-model
graders:
  - type: regex
    name: must-contain-never-match
    config:
      must_match:
        - "NEVER_MATCH_VALUE_12345"
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))
	return specPath
}

// ---------------------------------------------------------------------------
// Argument validation
// ---------------------------------------------------------------------------

func TestRunCommand_RequiresExactlyOneArg(t *testing.T) {
	t.Chdir(isolatedCLITempDir(t))
	tests := []struct {
		name string
		args []string
	}{
		{"no args", []string{}},
		{"two args", []string{"a.yaml", "b.yaml"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newRunCommand()
			cmd.SetArgs(tt.args)
			err := cmd.Execute()
			assert.Error(t, err, "expected error for args=%v", tt.args)
			if len(tt.args) == 0 {
				assert.ErrorContains(t, err, "no eval.yaml specified and workspace detection failed")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Flag parsing
// ---------------------------------------------------------------------------

func TestRunCommand_FlagsParsed(t *testing.T) {
	tmpCtx := filepath.Join(t.TempDir(), "ctx")
	tmpOut := filepath.Join(t.TempDir(), "out.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{
		"--context-dir", tmpCtx,
		"--output", tmpOut,
		"--verbose",
		"spec.yaml",
	})

	// Don't execute — just parse flags to verify they bind.
	require.NoError(t, cmd.ParseFlags([]string{
		"--context-dir", tmpCtx,
		"--output", tmpOut,
		"--verbose",
		"--update-snapshots",
	}))

	val, err := cmd.Flags().GetString("context-dir")
	require.NoError(t, err)
	assert.Equal(t, tmpCtx, val)

	val, err = cmd.Flags().GetString("output")
	require.NoError(t, err)
	assert.Equal(t, tmpOut, val)

	boolVal, err := cmd.Flags().GetBool("verbose")
	require.NoError(t, err)
	assert.True(t, boolVal)

	updateVal, err := cmd.Flags().GetBool("update-snapshots")
	require.NoError(t, err)
	assert.True(t, updateVal)
}

func TestRunCommand_ShortFlags(t *testing.T) {
	tmpOut := filepath.Join(t.TempDir(), "out.json")

	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{
		"-o", tmpOut,
		"-v",
	}))

	val, err := cmd.Flags().GetString("output")
	require.NoError(t, err)
	assert.Equal(t, tmpOut, val)

	boolVal, err := cmd.Flags().GetBool("verbose")
	require.NoError(t, err)
	assert.True(t, boolVal)
}

// ---------------------------------------------------------------------------
// Error handling
// ---------------------------------------------------------------------------

func TestRunCommand_MissingSpecFile(t *testing.T) {
	resetRunGlobals()

	cmd := newRunCommand()
	cmd.SetArgs([]string{"nonexistent.yaml"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load spec")
}

func TestRunCommand_InvalidSpecFile(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	badSpec := filepath.Join(dir, "bad.yaml")
	require.NoError(t, os.WriteFile(badSpec, []byte("foo: [bar"), 0o644))

	cmd := newRunCommand()
	cmd.SetArgs([]string{badSpec})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load spec")
}

func TestRunCommand_InvalidEngineType(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "t.yaml"),
		[]byte("id: t1\nname: t\ninputs:\n  prompt: hi\n"),
		0o644,
	))

	spec := `name: test
skill: s
config:
  trials_per_task: 1
  timeout_seconds: 10
  executor: nonexistent-engine
  model: m
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown engine type")
}

// ---------------------------------------------------------------------------
// Integration with mock engine — full run
// ---------------------------------------------------------------------------

func TestRunCommand_MockEngineRun(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath})

	// Suppress stdout/stderr noise during test
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err)
}

func TestRunCommand_OpenTelemetryTraceKeys(t *testing.T) {
	for _, mode := range []string{"default", "include-payloads"} {
		t.Run(mode, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			dir := t.TempDir()
			path := filepath.Join(dir, "trace.jsonl")
			args := []string{"run", createTestSpec(t, "mock"), "--output", filepath.Join(dir, "results.json"),
				"--otel-exporter", "file", "--otel-file", path}
			include := mode == "include-payloads"
			if include {
				args = append(args, "--otel-include-payloads")
			}
			cmd := newRootCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(args)
			require.NoError(t, cmd.Execute())

			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			var turns []map[string]any
			for line := range bytes.Lines(raw) {
				var span struct {
					Name       string
					Attributes []map[string]any
					Events     []struct{ Attributes []map[string]any }
				}
				require.NoError(t, json.Unmarshal(line, &span))
				readAttrs := func(entries []map[string]any) map[string]any {
					attrs := make(map[string]any)
					for _, entry := range entries {
						maps.Copy(attrs, entry)
					}
					for _, legacy := range []string{"gen_ai.prompt", "gen_ai.completion", "gen_ai.tool.arguments",
						"gen_ai.tool.result", "gen_ai.usage.cache_read_tokens"} {
						require.NotContains(t, attrs, legacy)
					}
					return attrs
				}
				attrs := readAttrs(span.Attributes)
				for _, event := range span.Events {
					readAttrs(event.Attributes)
				}
				if span.Name == "waza.turn" {
					turns = append(turns, attrs)
				}
			}
			require.Len(t, turns, 1)
			require.NotContains(t, turns[0], "gen_ai.operation.name")
			for key, value := range map[string]string{
				"waza.prompt":     "Explain this code",
				"waza.completion": "Mock response for: Explain this code\nTask: Test Task",
			} {
				if include {
					require.Equal(t, value, turns[0][key])
					require.NotContains(t, turns[0], key+".sha256")
					require.NotContains(t, turns[0], key+".length")
				} else {
					require.NotContains(t, turns[0], key)
					require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(value))), turns[0][key+".sha256"])
					require.Equal(t, float64(len(value)), turns[0][key+".length"])
				}
			}
		})
	}
}

func TestRunCommand_MockEngineVerbose(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--verbose"})

	err := cmd.Execute()
	assert.NoError(t, err)
}

func TestRunCommand_OutputJSON(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	outFile := filepath.Join(t.TempDir(), "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--output", outFile})

	err := cmd.Execute()
	require.NoError(t, err)

	// Verify JSON output was written and is valid
	data, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Greater(t, len(data), 0)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))
	assert.Equal(t, "test-eval", result["eval_name"])
	assert.Equal(t, "test-skill", result["skill"])
}

func TestRunCommand_GroupByTags(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	taskPath := filepath.Join(dir, "task.yaml")
	require.NoError(t, os.WriteFile(taskPath, []byte(`id: smoke
name: Smoke
tags: [smoke]
inputs:
  prompt: "Reply DOGFOOD_OK."
`), 0o644))

	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(`schemaVersion: "2.0"
name: grouping-repro
scenario: synthetic-reply
version: "1.0"
config:
  executor: mock
  model: offline
  trials_per_task: 1
  timeout_seconds: 5
  group_by: tags
metrics:
  - name: accuracy
    weight: 1
    threshold: 1
tasks: ["task.yaml"]
graders:
  - type: text
    name: response
    config:
      regex_match: ["(?s).+"]
`), 0o644))

	outFile := filepath.Join(dir, "result.json")
	var output bytes.Buffer
	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--output", outFile})
	cmd.SetOut(&output)
	cmd.SetErr(&output)

	require.NoError(t, cmd.Execute())
	assert.Contains(t, output.String(), "RESULTS BY GROUP")
	assert.Contains(t, output.String(), "smoke:")
	assert.NotContains(t, output.String(), "unknown group_by")

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)
	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &outcome))
	require.Len(t, outcome.TestOutcomes, 1)
	assert.Equal(t, "smoke", outcome.TestOutcomes[0].Group)
	require.Len(t, outcome.Digest.Groups, 1)
	assert.Equal(t, models.GroupStats{
		Name:     "smoke",
		Passed:   1,
		Total:    1,
		AvgScore: 1,
	}, outcome.Digest.Groups[0])
}

func TestRunCommand_ReporterJUnit(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	junitFile := filepath.Join(t.TempDir(), "results.xml")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--reporter", "junit:" + junitFile})

	err := cmd.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(junitFile)
	require.NoError(t, err)
	content := string(data)
	assert.Contains(t, content, "<?xml")
	assert.Contains(t, content, "<testsuites")
	assert.Contains(t, content, "<testsuite")
	assert.Contains(t, content, "<testcase")
	assert.Contains(t, content, "test-eval")
}

func TestRunCommand_ReporterJUnitGradingFailure(t *testing.T) {
	for _, writeFailure := range []bool{false, true} {
		t.Run(fmt.Sprintf("writeFailure=%t", writeFailure), func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			specPath := createTestSpec(t, "mock")
			spec, err := os.ReadFile(specPath)
			require.NoError(t, err)
			spec = append(spec, []byte(`
graders:
  - type: text
    name: must-contain-never-match
    config:
      regex_match:
        - "NEVER_MATCH_VALUE_12345"
`)...)
			require.NoError(t, os.WriteFile(specPath, spec, 0o644))
			dir := t.TempDir()
			junitFile := filepath.Join(dir, "results.xml")
			if writeFailure {
				require.NoError(t, os.Mkdir(junitFile, 0o755))
			}
			outputFile := filepath.Join(dir, "results.json")
			cmd := newRunCommand()
			cmd.SetArgs([]string{specPath, "--output", outputFile, "--reporter", "junit:" + junitFile})
			cmd.SetOut(io.Discard)
			var stderr bytes.Buffer
			cmd.SetErr(&stderr)
			err = cmd.Execute()
			require.Error(t, err)
			var failure *TestFailureError
			require.ErrorAs(t, err, &failure)
			assert.Contains(t, err.Error(), "benchmark completed:")
			data, readErr := os.ReadFile(outputFile)
			require.NoError(t, readErr)
			var outcome models.EvaluationOutcome
			require.NoError(t, json.Unmarshal(data, &outcome))
			require.Len(t, outcome.TestOutcomes, 1)
			assert.Equal(t, 1, outcome.Digest.Failed)
			assert.Zero(t, outcome.Digest.Errors)
			if writeFailure {
				assert.Contains(t, err.Error(), "failed to write JUnit XML")
				assert.Contains(t, stderr.String(), "unusable and may be stale or truncated")
				_, statErr := os.Stat(junitFile)
				assert.NoError(t, statErr)
				var pathErr *os.PathError
				assert.ErrorAs(t, err, &pathErr)
			} else {
				data, readErr := os.ReadFile(junitFile)
				require.NoError(t, readErr)
				assert.Contains(t, string(data), "<failure")
				assert.Contains(t, string(data), `name="eval=test-eval;skill=test-skill;task=test-task-001"`)
			}
		})
	}
}

type junitScriptedRunner struct {
	model        string
	eval         string
	skill        string
	fail         bool
	errorOutcome bool
	abort        error
}

func (r *junitScriptedRunner) OnProgress(orchestration.ProgressListener) {}

func (r *junitScriptedRunner) RunBenchmark(context.Context) (*models.EvaluationOutcome, error) {
	if r.abort != nil {
		return nil, r.abort
	}
	status := models.StatusPassed
	failed, succeeded := 0, 2
	if r.fail {
		status = models.StatusFailed
		failed, succeeded = 1, 1
	}
	operationalErrors := 0
	if r.errorOutcome {
		status = models.StatusError
		failed, succeeded, operationalErrors = 0, 1, 1
	}
	return &models.EvaluationOutcome{
		BenchName:   cmp.Or(r.eval, "test-eval"),
		SkillTested: cmp.Or(r.skill, "test-skill"),
		Timestamp:   time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		Setup: models.OutcomeSetup{
			ModelID:    r.model,
			EngineType: "mock",
		},
		Digest: models.OutcomeDigest{
			TotalTests:     2,
			Succeeded:      succeeded,
			Failed:         failed,
			Errors:         operationalErrors,
			AggregateScore: 0.5 + float64(succeeded)*0.25,
			DurationMs:     2500,
		},
		TestOutcomes: []models.TestOutcome{
			{
				TestID:      "task-a",
				DisplayName: "Duplicate label",
				Status:      status,
				Stats:       &models.TestStats{AvgDurationMs: 1000},
				Runs: []models.RunResult{{
					RunNumber:  1,
					Status:     status,
					DurationMs: 1000,
				}},
			},
			{
				TestID:      "task-b",
				DisplayName: "Duplicate label",
				Status:      models.StatusPassed,
				Stats:       &models.TestStats{AvgDurationMs: 1500},
				Runs: []models.RunResult{{
					RunNumber:  1,
					Status:     models.StatusPassed,
					DurationMs: 1500,
				}},
			},
		},
	}, nil
}

type runBenchmarkFuncRunner struct {
	run func(context.Context) (*models.EvaluationOutcome, error)
}

func (r runBenchmarkFuncRunner) OnProgress(orchestration.ProgressListener) {}

func (r runBenchmarkFuncRunner) RunBenchmark(ctx context.Context) (*models.EvaluationOutcome, error) {
	return r.run(ctx)
}

func TestRunCommand_ReporterJUnitAggregatesModelsAndPreservesJSON(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
		return &junitScriptedRunner{
			model: cfg.Spec().Config.ModelID,
			eval:  cfg.Spec().Name,
			skill: cfg.Spec().SkillName,
			fail:  cfg.Spec().Config.ModelID == "model-a",
		}
	}

	dir := t.TempDir()
	specPath := createTestSpec(t, "mock")
	jsonPath := filepath.Join(dir, "results.json")
	junitPath := filepath.Join(dir, "results.xml")
	var stdout, stderr bytes.Buffer
	cmd := newRunCommand()
	cmd.SetArgs([]string{
		specPath,
		"--model", "model-a",
		"--model", "model-b",
		"--output", jsonPath,
		"--reporter", "junit:" + junitPath,
		"--reporter", "json",
	})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	err := cmd.Execute()
	require.Error(t, err)
	var failure *TestFailureError
	require.ErrorAs(t, err, &failure)
	require.Empty(t, stderr.String())
	assert.Contains(t, stdout.String(), "JUnit XML saved to: "+junitPath)

	data, err := os.ReadFile(junitPath)
	require.NoError(t, err)
	var report reporting.JUnitTestSuites
	require.NoError(t, xml.Unmarshal(data, &report))
	assert.Equal(t, 4, report.Tests)
	assert.Equal(t, 1, report.Failures)
	require.Len(t, report.TestSuites, 2)
	assert.Equal(t, "test-eval [model=model-a]", report.TestSuites[0].Name)
	assert.Equal(t, "test-eval [model=model-b]", report.TestSuites[1].Name)
	require.Len(t, report.TestSuites[0].TestCases, 2)
	require.Len(t, report.TestSuites[1].TestCases, 2)
	assert.Equal(t, "eval=test-eval;skill=test-skill;model=model-a;task=task-a", report.TestSuites[0].TestCases[0].Name)
	assert.Equal(t, "eval=test-eval;skill=test-skill;model=model-a;task=task-b", report.TestSuites[0].TestCases[1].Name)
	assert.NotNil(t, report.TestSuites[0].TestCases[0].Failure)
	assert.Nil(t, report.TestSuites[1].TestCases[0].Failure)

	for _, model := range []string{"model-a", "model-b"} {
		modelJSON := filepath.Join(dir, "results_"+model+".json")
		jsonData, readErr := os.ReadFile(modelJSON)
		require.NoError(t, readErr)
		var outcome models.EvaluationOutcome
		require.NoError(t, json.Unmarshal(jsonData, &outcome))
		assert.Equal(t, model, outcome.Setup.ModelID)
		assert.Equal(t, "Duplicate label", outcome.TestOutcomes[0].DisplayName)
		assert.Len(t, outcome.TestOutcomes, 2)
	}
}

func TestRunCommand_ReporterJUnitPartialAbortRetainsCompletedError(t *testing.T) {
	for _, tc := range []struct {
		name         string
		fail         bool
		errorOutcome bool
		assertType   func(*testing.T, error)
	}{
		{
			name: "test failure",
			fail: true,
			assertType: func(t *testing.T, err error) {
				var failure *TestFailureError
				require.ErrorAs(t, err, &failure)
			},
		},
		{
			name:         "operational error",
			errorOutcome: true,
			assertType: func(t *testing.T, err error) {
				var operational *BenchmarkError
				require.ErrorAs(t, err, &operational)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			abortCause := errors.New("agent setup interrupted")
			newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
				runner := &junitScriptedRunner{
					model:        cfg.Spec().Config.ModelID,
					eval:         cfg.Spec().Name,
					skill:        cfg.Spec().SkillName,
					fail:         cfg.Spec().Config.ModelID == "model-a" && tc.fail,
					errorOutcome: cfg.Spec().Config.ModelID == "model-a" && tc.errorOutcome,
				}
				if runner.model == "model-b" {
					runner.abort = abortCause
				}
				return runner
			}

			junitPath := filepath.Join(t.TempDir(), "results.xml")
			var stderr bytes.Buffer
			cmd := newRunCommand()
			cmd.SetArgs([]string{
				createTestSpec(t, "mock"),
				"--model", "model-a",
				"--model", "model-b",
				"--model", "model-c",
				"--reporter", "junit:" + junitPath,
			})
			cmd.SetOut(io.Discard)
			cmd.SetErr(&stderr)
			err := cmd.Execute()
			require.Error(t, err)
			assert.ErrorIs(t, err, abortCause)
			tc.assertType(t, err)
			assert.Equal(t, ExitError, reportExit(io.Discard, err))
			assert.Contains(t, stderr.String(), "JUnit XML is incomplete")
			assert.Contains(t, stderr.String(), "test-eval / model=model-b aborted")
			assert.Contains(t, stderr.String(), "unstarted selections: test-eval / model=model-c")

			data, readErr := os.ReadFile(junitPath)
			require.NoError(t, readErr)
			var report reporting.JUnitTestSuites
			require.NoError(t, xml.Unmarshal(data, &report))
			require.Len(t, report.TestSuites, 1)
			assert.Equal(t, "test-eval [model=model-a]", report.TestSuites[0].Name)
			require.Len(t, report.TestSuites[0].TestCases, 2)
			if tc.fail {
				assert.NotNil(t, report.TestSuites[0].TestCases[0].Failure)
			} else {
				assert.NotNil(t, report.TestSuites[0].TestCases[0].Error)
			}
		})
	}
}

func TestRunCommand_ReporterJUnitWriteErrorPreservesCompletedOperationalError(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
		return &junitScriptedRunner{
			model:        cfg.Spec().Config.ModelID,
			eval:         cfg.Spec().Name,
			skill:        cfg.Spec().SkillName,
			errorOutcome: true,
		}
	}

	dir := t.TempDir()
	junitPath := filepath.Join(dir, "report.xml")
	require.NoError(t, os.Mkdir(junitPath, 0o755))
	cmd := newRunCommand()
	cmd.SetArgs([]string{createTestSpec(t, "mock"), "--reporter", "junit:" + junitPath})
	cmd.SetOut(io.Discard)
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	require.Error(t, err)
	var operational *BenchmarkError
	require.ErrorAs(t, err, &operational)
	var pathErr *os.PathError
	require.ErrorAs(t, err, &pathErr)
	assert.Contains(t, stderr.String(), "unusable and may be stale or truncated")
}

func TestRunCommand_ReporterJUnitNoOutcomeWarnsWithoutDeletingStaleFile(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
		return &junitScriptedRunner{model: cfg.Spec().Config.ModelID, abort: errors.New("never finalized")}
	}

	junitPath := filepath.Join(t.TempDir(), "results.xml")
	stale := []byte("stale-user-owned-report")
	require.NoError(t, os.WriteFile(junitPath, stale, 0o644))
	var stdout, stderr bytes.Buffer
	cmd := newRunCommand()
	cmd.SetArgs([]string{createTestSpec(t, "mock"), "--reporter", "junit:" + junitPath})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	err := cmd.Execute()
	require.Error(t, err)
	assert.NotContains(t, stdout.String(), "JUnit XML saved")
	assert.Contains(t, stderr.String(), "no finalized outcomes")
	assert.Contains(t, stderr.String(), "stale or not from this invocation")
	data, readErr := os.ReadFile(junitPath)
	require.NoError(t, readErr)
	assert.Equal(t, stale, data)
}

func TestRunCommand_ReporterJUnitNoOutcomeReportsAbortAndUnstartedSelections(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	abortCause := errors.New("first model setup interrupted")
	newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
		return &junitScriptedRunner{
			model: cfg.Spec().Config.ModelID,
			eval:  cfg.Spec().Name,
			skill: cfg.Spec().SkillName,
			abort: abortCause,
		}
	}

	junitPath := filepath.Join(t.TempDir(), "results.xml")
	stale := []byte("stale-user-owned-report")
	require.NoError(t, os.WriteFile(junitPath, stale, 0o644))
	var stderr bytes.Buffer
	cmd := newRunCommand()
	cmd.SetArgs([]string{
		createTestSpec(t, "mock"),
		"--model", "model-a",
		"--model", "model-b",
		"--model", "model-c",
		"--reporter", "junit:" + junitPath,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)

	err := cmd.Execute()
	require.Error(t, err)
	assert.ErrorIs(t, err, abortCause)
	assert.Contains(t, stderr.String(), "JUnit XML is incomplete because test-eval / model=model-a aborted")
	assert.Contains(t, stderr.String(), "unstarted selections: test-eval / model=model-b, test-eval / model=model-c")
	assert.Contains(t, stderr.String(), "no finalized outcomes")
	data, readErr := os.ReadFile(junitPath)
	require.NoError(t, readErr)
	assert.Equal(t, stale, data)
}

func TestRunCommand_ReporterJUnitEngineValidationRetainsSpecIdentity(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "mock")
	junitPath := filepath.Join(t.TempDir(), "junit.xml")
	var stderr bytes.Buffer

	cmd := newRunCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		specPath,
		"--engine", "mock",
		"--agent", "invalid-with-mock",
		"--model", "model-a",
		"--reporter", "junit:" + junitPath,
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.ErrorContains(t, err, "--agent requires --engine harbor")
	assert.Contains(t, stderr.String(), "test-eval aborted")
	assert.Contains(t, stderr.String(), "unstarted selections: test-eval / model=model-a")
}

func TestRunCommand_ReporterJUnitPreAdmissionHarborValidationRetainsSpecIdentity(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	specPath := createTestSpec(t, "mock")
	workspaceRoot := filepath.Join(t.TempDir(), "workspaces")
	junitPath := filepath.Join(t.TempDir(), "junit.xml")
	var stderr bytes.Buffer

	cmd := newRunCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		specPath,
		"--engine", "harbor",
		"--workspace-root", workspaceRoot,
		"--model", "model-a",
		"--reporter", "junit:" + junitPath,
	})
	err := cmd.Execute()
	require.Error(t, err)
	assert.ErrorContains(t, err, "Harbor engine")
	assert.Contains(t, stderr.String(), "test-eval aborted")
	assert.Contains(t, stderr.String(), "unstarted selections: test-eval / model=model-a")
}

func TestRunCommand_ReporterJUnitAggregatesMultiSkillSelectionOnce(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	root := t.TempDir()
	writeSkillRootEval(t, filepath.Join(root, "skills", "skill-one"), "skill-one")
	writeSkillRootEval(t, filepath.Join(root, "skills", "skill-two"), "skill-two")
	reportOne := filepath.Join(root, "report-one.xml")
	reportTwo := filepath.Join(root, "report-two.xml")

	cmd := newRunCommand()
	cmd.SetArgs([]string{
		"--discover", root,
		"--model", "model-a",
		"--model", "model-b",
		"--reporter", "junit:" + reportOne,
		"--reporter", "junit:" + reportTwo,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	require.NoError(t, cmd.Execute())

	for _, path := range []string{reportOne, reportTwo} {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var report reporting.JUnitTestSuites
		require.NoError(t, xml.Unmarshal(data, &report))
		assert.Equal(t, 4, report.Tests)
		require.Len(t, report.TestSuites, 4)
		assert.Equal(t, "test-eval [model=model-a]", report.TestSuites[0].Name)
		assert.Equal(t, "test-eval [model=model-b]", report.TestSuites[1].Name)
		assert.Contains(t, report.TestSuites[0].TestCases[0].Name, "skill=skill-one")
		assert.Contains(t, report.TestSuites[2].TestCases[0].Name, "skill=skill-two")
	}
}

func TestRunCommand_ReporterJUnitDiscoveryPerModelOutputAbortRetainsCurrentOutcomes(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	root := t.TempDir()
	writeSkillRootEval(t, filepath.Join(root, "skills", "skill-one"), "skill-one")
	writeSkillRootEval(t, filepath.Join(root, "skills", "skill-two"), "skill-two")
	require.NoError(t, os.Mkdir(filepath.Join(root, "results_model-a.json"), 0o755))

	var executed []string
	newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
		executed = append(executed, cfg.Spec().SkillName+"/"+cfg.Spec().Config.ModelID)
		return &junitScriptedRunner{
			model: cfg.Spec().Config.ModelID,
			eval:  cfg.Spec().Name,
			skill: cfg.Spec().SkillName,
		}
	}

	junitPath := filepath.Join(root, "results.xml")
	var stderr bytes.Buffer
	cmd := newRunCommand()
	cmd.SetArgs([]string{
		"--discover", root,
		"--model", "model-a",
		"--model", "model-b",
		"--output", filepath.Join(root, "results.json"),
		"--reporter", "junit:" + junitPath,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	require.Error(t, err)
	assert.ErrorContains(t, err, "is not a regular file")
	assert.Equal(t, ExitError, reportExit(io.Discard, err))
	assert.Equal(t, []string{"skill-one/model-a", "skill-one/model-b"}, executed)
	assert.Contains(t, stderr.String(), "JUnit XML is incomplete because skill-one (test-eval) / model=model-a aborted")
	assert.Contains(t, stderr.String(), "unstarted selections: skill-two / model=model-a, skill-two / model=model-b")

	data, readErr := os.ReadFile(junitPath)
	require.NoError(t, readErr)
	var report reporting.JUnitTestSuites
	require.NoError(t, xml.Unmarshal(data, &report))
	require.Len(t, report.TestSuites, 2)
	assert.Contains(t, report.TestSuites[0].TestCases[0].Name, "skill=skill-one")
	assert.Contains(t, report.TestSuites[1].TestCases[0].Name, "skill=skill-one")
}

func TestRunCommand_ReporterJUnitAbortListsLaterSkills(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	root := t.TempDir()
	writeSkillRootEval(t, filepath.Join(root, "skills", "skill-one"), "skill-one")
	writeSkillRootEval(t, filepath.Join(root, "skills", "skill-two"), "skill-two")
	writeSkillRootEval(t, filepath.Join(root, "skills", "skill-three"), "skill-three")
	abortCause := errors.New("second skill stopped")
	newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
		runner := &junitScriptedRunner{
			model: cfg.Spec().Config.ModelID,
			eval:  cfg.Spec().Name,
			skill: cfg.Spec().SkillName,
		}
		if runner.skill == "skill-three" && runner.model == "model-a" {
			runner.abort = abortCause
		}
		return runner
	}

	junitPath := filepath.Join(root, "report.xml")
	var stderr bytes.Buffer
	cmd := newRunCommand()
	cmd.SetArgs([]string{
		"--discover", root,
		"--model", "model-a",
		"--model", "model-b",
		"--reporter", "junit:" + junitPath,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	require.Error(t, err)
	assert.ErrorIs(t, err, abortCause)
	assert.Contains(t, stderr.String(), "skill-three (test-eval) / model=model-a aborted")
	assert.Contains(t, stderr.String(), "skill-three (test-eval) / model=model-b")
	assert.Contains(t, stderr.String(), "skill-two / model=model-a")
	assert.Contains(t, stderr.String(), "skill-two / model=model-b")

	data, readErr := os.ReadFile(junitPath)
	require.NoError(t, readErr)
	var report reporting.JUnitTestSuites
	require.NoError(t, xml.Unmarshal(data, &report))
	assert.Len(t, report.TestSuites, 2)
}

func TestRunCommand_ReporterJUnitSpecAbortRetainsPriorSkillAndRemainingSelections(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(string) string
	}{
		{
			name: "malformed",
			mutate: func(string) string {
				return "name: [\n"
			},
		},
		{
			name: "invalid",
			mutate: func(spec string) string {
				return strings.Replace(spec, "trials_per_task: 1", "trials_per_task: 0", 1)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			root := t.TempDir()
			writeSkillRootEval(t, filepath.Join(root, "01-prior"), "01-prior")
			brokenPath := writeSkillRootEval(t, filepath.Join(root, "02-broken"), "02-broken")
			writeSkillRootEval(t, filepath.Join(root, "03-later"), "03-later")
			broken, err := os.ReadFile(brokenPath)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(brokenPath, []byte(tc.mutate(string(broken))), 0o644))

			var executed []string
			newBenchmarkRunner = func(cfg *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
				executed = append(executed, cfg.Spec().SkillName+"/"+cfg.Spec().Config.ModelID)
				return &junitScriptedRunner{
					model: cfg.Spec().Config.ModelID,
					eval:  cfg.Spec().Name,
					skill: cfg.Spec().SkillName,
				}
			}

			junitPath := filepath.Join(root, "results.xml")
			var stderr bytes.Buffer
			cmd := newRunCommand()
			cmd.SetArgs([]string{
				"--discover", root,
				"--model", "model-a",
				"--model", "model-b",
				"--reporter", "junit:" + junitPath,
			})
			cmd.SetOut(io.Discard)
			cmd.SetErr(&stderr)
			err = cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "failed to load spec")
			assert.Equal(t, []string{"01-prior/model-a", "01-prior/model-b"}, executed)
			assert.Contains(t, stderr.String(), "JUnit XML is incomplete because 02-broken aborted")
			assert.Contains(t, stderr.String(), "02-broken / model=model-a")
			assert.Contains(t, stderr.String(), "02-broken / model=model-b")
			assert.Contains(t, stderr.String(), "03-later / model=model-a")
			assert.Contains(t, stderr.String(), "03-later / model=model-b")

			data, readErr := os.ReadFile(junitPath)
			require.NoError(t, readErr)
			var report reporting.JUnitTestSuites
			require.NoError(t, xml.Unmarshal(data, &report))
			require.Len(t, report.TestSuites, 2)
			assert.Equal(t, "01-prior", report.TestSuites[0].Properties[0].Value)
			assert.Equal(t, "01-prior", report.TestSuites[1].Properties[0].Value)
		})
	}
}

func TestRunCommand_ReporterJUnitWriteBeforeIsolationVerification(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)

	dir := t.TempDir()
	symlinkTarget := filepath.Join(dir, "symlink-target.txt")
	symlinkPath := filepath.Join(dir, "symlink-probe")
	require.NoError(t, os.WriteFile(symlinkTarget, []byte("target"), 0o644))
	if err := os.Symlink(symlinkTarget, symlinkPath); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	require.NoError(t, os.Remove(symlinkPath))

	specPath := createTestSpec(t, "mock")
	isolationPath := filepath.Join(dir, "isolation.json")
	junitPath := filepath.Join(dir, "junit.xml")
	requestPath := filepath.Join(dir, "request.json")
	require.NoError(t, os.WriteFile(requestPath, []byte(`{"kind":"waza.execution-isolation-request","schema_version":"1.0","dimensions":{}}`), 0o644))

	baseOutcome, baseErr := (&junitScriptedRunner{}).RunBenchmark(context.Background())
	require.NoError(t, baseErr)

	newBenchmarkRunner = func(_ *config.EvalConfig, _ execution.AgentEngine, _ ...orchestration.RunnerOption) benchmarkRunner {
		return runBenchmarkFuncRunner{
			run: func(context.Context) (*models.EvaluationOutcome, error) {
				require.NoError(t, os.RemoveAll(junitPath))
				require.NoError(t, os.Symlink(isolationPath, junitPath))
				return baseOutcome, nil
			},
		}
	}

	cmd := newRootCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		"run",
		specPath,
		"--reporter", "junit:" + junitPath,
		"--isolation-request", requestPath,
		"--isolation-report", isolationPath,
	})
	err := cmd.Execute()
	require.ErrorContains(t, err, "was replaced or removed during the run")
	data, readErr := os.ReadFile(junitPath)
	require.NoError(t, readErr)
	require.Contains(t, string(data), "<testsuites")
}

func TestRunCommand_ReporterFlagParsed(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{
		"--reporter", "junit:out.xml",
		"--reporter", "json",
	}))

	vals, err := cmd.Flags().GetStringArray("reporter")
	require.NoError(t, err)
	assert.Equal(t, []string{"junit:out.xml", "json"}, vals)
}

func TestRunCommand_ReporterUnknown(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--reporter", "csv"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown reporter")
}

func TestRunCommand_ContextDirFlag(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	// Pass an explicit --context-dir (the spec already has fixtures alongside it,
	// but the flag should override without error).
	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--context-dir", t.TempDir()})

	// This will succeed because the mock engine doesn't need real fixture files.
	err := cmd.Execute()
	assert.NoError(t, err)
}

func TestRunCommand_TranscriptDirWritesTaskFile(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	transcriptOutDir := filepath.Join(t.TempDir(), "transcripts")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--transcript-dir", transcriptOutDir})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	files, err := filepath.Glob(filepath.Join(transcriptOutDir, "*.json"))
	require.NoError(t, err)
	require.Len(t, files, 1)

	content, err := os.ReadFile(files[0])
	require.NoError(t, err)

	var taskTranscript map[string]any
	require.NoError(t, json.Unmarshal(content, &taskTranscript))
	assert.Equal(t, "test-task-001", taskTranscript["task_id"])
	assert.Equal(t, "Test Task", taskTranscript["task_name"])
}

// ---------------------------------------------------------------------------
// Root command wiring
// ---------------------------------------------------------------------------

func TestRootCommand_HasRunSubcommand(t *testing.T) {
	root := newRootCommand()
	found := false
	for _, c := range root.Commands() {
		if c.Name() == "run" {
			found = true
			break
		}
	}
	assert.True(t, found, "root command should have 'run' subcommand")
}

// ---------------------------------------------------------------------------
// Task filtering via --task flag
// ---------------------------------------------------------------------------

func TestRunCommand_TaskFlagParsed(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{
		"--task", "Create*",
		"--task", "tc-002",
	}))

	vals, err := cmd.Flags().GetStringArray("task")
	require.NoError(t, err)
	assert.Equal(t, []string{"Create*", "tc-002"}, vals)
}

func TestRunCommand_TaskFilterRunsMock(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--task", "Test Task"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err)
}

func TestRunCommand_TaskFilterNoMatch(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--task", "nonexistent-task"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no test cases found")
}

// ---------------------------------------------------------------------------
// Parallel execution via --parallel and --workers flags
// ---------------------------------------------------------------------------

func TestRunCommand_ParallelFlagParsed(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--parallel", "--workers", "8"}))

	boolVal, err := cmd.Flags().GetBool("parallel")
	require.NoError(t, err)
	assert.True(t, boolVal)

	intVal, err := cmd.Flags().GetInt("workers")
	require.NoError(t, err)
	assert.Equal(t, 8, intVal)
}

func TestRunCommand_ParallelFlagDefaultWorkers(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--parallel"}))

	boolVal, err := cmd.Flags().GetBool("parallel")
	require.NoError(t, err)
	assert.True(t, boolVal)

	intVal, err := cmd.Flags().GetInt("workers")
	require.NoError(t, err)
	assert.Equal(t, 0, intVal, "workers should default to 0 (runner defaults to 4)")
}

func TestRunCommand_TrialsFlagParsed(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--trials", "5"}))

	intVal, err := cmd.Flags().GetInt("trials")
	require.NoError(t, err)
	assert.Equal(t, 5, intVal)
}

func TestRunCommand_TrialsFlagInvalidValue(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--trials", "0"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--trials must be at least 1")
}

func TestRunCommand_TrialsOverridesSpec(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	outFile := filepath.Join(t.TempDir(), "results.json")
	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--trials", "3", "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)

	var result models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &result))
	require.NotEmpty(t, result.TestOutcomes)
	assert.Equal(t, 3, result.Setup.RunsPerTest)
	assert.Len(t, result.TestOutcomes[0].Runs, 3)
	assert.Equal(t, 3, result.TestOutcomes[0].Stats.TotalRuns)
}

func TestRunCommand_ParallelRunsMock(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--parallel", "--workers", "2"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err)
}

func TestRunCommand_ParallelOverridesSpec(t *testing.T) {
	resetRunGlobals()

	// The test spec has parallel: false. The --parallel flag should override it.
	specPath := createTestSpec(t, "mock")
	outFile := filepath.Join(t.TempDir(), "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--parallel", "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	// Verify results were produced (proves the concurrent path ran)
	data, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Greater(t, len(data), 0)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))
	assert.Equal(t, "test-eval", result["eval_name"])
}

// ---------------------------------------------------------------------------
// --interpret flag
// ---------------------------------------------------------------------------

func TestRunCommand_InterpretFlagParsed(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--interpret"}))

	boolVal, err := cmd.Flags().GetBool("interpret")
	require.NoError(t, err)
	assert.True(t, boolVal)
}

func TestRunCommand_InterpretRunsMock(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--interpret"})

	err := cmd.Execute()
	assert.NoError(t, err)
}

// ---------------------------------------------------------------------------
// Exit code behavior
// ---------------------------------------------------------------------------

func TestRunCommand_ReturnsTestFailureErrorOnTestFailure(t *testing.T) {
	resetRunGlobals()

	// Create a spec with a task that will fail validation
	dir := t.TempDir()
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))

	// Task with a code grader that will fail (checks for impossible condition)
	task := `id: failing-task
name: Failing Task
inputs:
  prompt: "This will fail"
graders:
  - name: impossible_check
    type: code
    config:
      assertions:
        - "False"  # This will always fail
`
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: test-eval-failure
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  parallel: false
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)

	// Verify it's a TestFailureError
	var testFailureErr *TestFailureError
	assert.True(t, errors.As(err, &testFailureErr), "expected TestFailureError type")
	assert.Contains(t, err.Error(), "benchmark completed:")
}

func TestRunCommand_ReturnsRegularErrorOnConfigFailure(t *testing.T) {
	resetRunGlobals()

	// Test with invalid spec (unknown engine type)
	dir := t.TempDir()
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "t.yaml"),
		[]byte("id: t1\nname: t\ninputs:\n  prompt: hi\n"),
		0o644,
	))

	spec := `name: test
skill: s
config:
  trials_per_task: 1
  timeout_seconds: 10
  executor: invalid-engine-type
  model: m
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)

	// Verify it's NOT a TestFailureError (it's a config error)
	var testFailureErr *TestFailureError
	assert.False(t, errors.As(err, &testFailureErr), "expected regular error, not TestFailureError")
	assert.Contains(t, err.Error(), "unknown engine type")
}

// ---------------------------------------------------------------------------
// --format flag
// ---------------------------------------------------------------------------

func TestRunCommand_FormatFlagParsed(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--format", "github-comment"}))

	val, err := cmd.Flags().GetString("format")
	require.NoError(t, err)
	assert.Equal(t, "github-comment", val)
}

func TestRunCommand_FormatFlagDefault(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{}))

	val, err := cmd.Flags().GetString("format")
	require.NoError(t, err)
	assert.Equal(t, "default", val)
}

func TestRunCommand_FormatGitHubComment(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--format", "github-comment"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err, "github-comment format should execute successfully")
}

func TestRunCommand_FormatInvalid(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--format", "invalid-format"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown output format")
	assert.Contains(t, err.Error(), "invalid-format")
}

// ---------------------------------------------------------------------------
// --model flag: multi-model support (#39)
// ---------------------------------------------------------------------------

func TestRunCommand_ModelFlagParsed(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--model", "gpt-4o-mini"}))

	vals, err := cmd.Flags().GetStringArray("model")
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4o-mini"}, vals)
}

func TestRunCommand_ModelFlagMultiple(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{
		"--model", "gpt-4o",
		"--model", "claude-sonnet",
	}))

	vals, err := cmd.Flags().GetStringArray("model")
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-4o", "claude-sonnet"}, vals)
}

func TestRunCommand_ModelFlagEdgeCases(t *testing.T) {
	tests := []struct {
		name     string
		flags    []string
		expected []string
	}{
		{
			name:     "single model",
			flags:    []string{"--model", "gpt-4o"},
			expected: []string{"gpt-4o"},
		},
		{
			name:     "three models for comparison",
			flags:    []string{"--model", "gpt-4o", "--model", "claude-sonnet", "--model", "gpt-4o-mini"},
			expected: []string{"gpt-4o", "claude-sonnet", "gpt-4o-mini"},
		},
		{
			name:     "model with version suffix",
			flags:    []string{"--model", "gpt-4o-2024-08-06"},
			expected: []string{"gpt-4o-2024-08-06"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newRunCommand()
			require.NoError(t, cmd.ParseFlags(tt.flags))

			vals, err := cmd.Flags().GetStringArray("model")
			require.NoError(t, err)
			assert.Equal(t, tt.expected, vals)
		})
	}
}

func TestParseSnapshotUpdates_DirectTypedSlice(t *testing.T) {
	input := []graders.SnapshotUpdate{
		{Path: "a.txt", Snapshot: "expected/a.txt", Status: "updated", LinesChanged: 2},
	}

	updates, err := parseSnapshotUpdates(input)
	require.NoError(t, err)
	require.Len(t, updates, 1)
	assert.Equal(t, "updated", updates[0].Status)
}

func TestParseSnapshotUpdates_JSONCompatibleShape(t *testing.T) {
	input := []map[string]any{
		{
			"path":          "b.txt",
			"snapshot":      "expected/b.txt",
			"status":        "created",
			"lines_changed": 1,
		},
	}

	updates, err := parseSnapshotUpdates(input)
	require.NoError(t, err)
	require.Len(t, updates, 1)
	assert.Equal(t, "created", updates[0].Status)
}

func TestRunCommand_ModelOverridesSpec(t *testing.T) {
	resetRunGlobals()

	// Spec declares model: claude-sonnet; CLI overrides with gpt-4o-mini.
	dir := t.TempDir()
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(taskDir, "t.yaml"),
		[]byte("id: t1\nname: t\ninputs:\n  prompt: hi\n"),
		0o644,
	))

	spec := `name: test-override
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: claude-sonnet
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))
	outFile := filepath.Join(dir, "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--model", "gpt-4o-mini", "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))
	cfg, ok := result["config"].(map[string]any)
	require.True(t, ok, "expected config key in output JSON")
	assert.Equal(t, "gpt-4o-mini", cfg["model_id"],
		"--model flag should override spec config model")
}

func TestRunCommand_MultiModelExecution(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	outDir := t.TempDir()
	outFile := filepath.Join(outDir, "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{
		specPath,
		"--model", "gpt-4o",
		"--model", "claude-sonnet",
		"--output", outFile,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	// Multi-model saves per-model files: results_<model>.json
	for _, model := range []string{"gpt-4o", "claude-sonnet"} {
		perModelPath := filepath.Join(outDir, fmt.Sprintf("results_%s.json", model))
		data, err := os.ReadFile(perModelPath)
		require.NoError(t, err, "expected per-model output for %s", model)
		assert.Greater(t, len(data), 0)

		var result map[string]any
		require.NoError(t, json.Unmarshal(data, &result))
		cfg, ok := result["config"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, model, cfg["model_id"],
			"per-model output should reflect the model that was evaluated")
	}
}

func TestRunCommand_NoModelFlagPreservesYAML(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock") // spec has model: test-model
	outFile := filepath.Join(t.TempDir(), "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))
	cfg, ok := result["config"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "test-model", cfg["model_id"],
		"without --model flag, spec config model should be preserved")
}

func TestRunCommand_ModelNameInOutputJSON(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	outFile := filepath.Join(t.TempDir(), "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--model", "gpt-4o", "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))

	// Model name must appear in config section of output
	cfg, ok := result["config"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "gpt-4o", cfg["model_id"],
		"model name should appear in results JSON config")
}

func TestRunCommand_SingleModelMatchingSpecIsNoop(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock") // model: test-model
	outFile := filepath.Join(t.TempDir(), "results.json")

	// Passing --model with the same value as the spec should behave
	// identically to not passing --model at all.
	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--model", "test-model", "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))
	cfg, ok := result["config"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "test-model", cfg["model_id"],
		"--model matching spec model should produce identical results")
}

func TestRunCommand_MultiModelComparisonTablePrinted(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	// Capture stdout to verify the comparison table is printed.
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--model", "gpt-4o", "--model", "claude-sonnet"})
	cmd.SetErr(io.Discard)

	execErr := cmd.Execute()

	require.NoError(t, w.Close())
	os.Stdout = oldStdout

	out, readErr := io.ReadAll(r)
	require.NoError(t, readErr)
	require.NoError(t, execErr)

	output := string(out)
	assert.Contains(t, output, "MODEL COMPARISON",
		"multi-model run should print comparison table header")
	assert.Contains(t, output, "gpt-4o",
		"comparison table should list gpt-4o")
	assert.Contains(t, output, "claude-sonnet",
		"comparison table should list claude-sonnet")
}

// ---------------------------------------------------------------------------
// --recommend flag: heuristic recommendation (#138)
// ---------------------------------------------------------------------------

func TestRunCommand_RecommendFlagPrintsRecommendation(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	// Capture stdout to verify RECOMMENDATION output.
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w

	cmd := newRunCommand()
	cmd.SetArgs([]string{
		specPath,
		"--model", "gpt-4o",
		"--model", "claude-sonnet",
		"--recommend",
	})
	cmd.SetErr(io.Discard)

	execErr := cmd.Execute()

	require.NoError(t, w.Close())
	os.Stdout = oldStdout

	out, readErr := io.ReadAll(r)
	require.NoError(t, readErr)
	require.NoError(t, execErr)

	output := string(out)
	assert.Contains(t, output, "RECOMMENDATION",
		"--recommend flag should print RECOMMENDATION header")
	assert.Contains(t, output, "Recommended Model:",
		"--recommend output should identify the recommended model")
}

func TestRunCommand_RecommendSetsMetadata(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	outDir := t.TempDir()
	outFile := filepath.Join(outDir, "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{
		specPath,
		"--model", "gpt-4o",
		"--model", "claude-sonnet",
		"--recommend",
		"--output", outFile,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	// Verify recommendation metadata is set in per-model output files.
	for _, model := range []string{"gpt-4o", "claude-sonnet"} {
		perModelPath := filepath.Join(outDir, fmt.Sprintf("results_%s.json", model))
		data, readErr := os.ReadFile(perModelPath)
		require.NoError(t, readErr, "expected per-model output for %s", model)

		var result map[string]any
		require.NoError(t, json.Unmarshal(data, &result))

		meta, ok := result["metadata"].(map[string]any)
		require.True(t, ok, "expected metadata key in output JSON for %s", model)
		_, hasRec := meta["recommendation"]
		assert.True(t, hasRec, "metadata should contain recommendation key for %s", model)
	}
}

func TestRunCommand_SuggestFlagSkipsReportWhenAllPass(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--suggest"})
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(io.Discard)

	execErr := cmd.Execute()

	require.NoError(t, execErr)

	output := buf.String()
	assert.NotContains(t, output, "SUGGESTIONS (test-model)")
	assert.NotContains(t, output, "Deterministic mock suggestion report")
}

func TestRunCommand_SuggestSkipsMetadataWhenAllPass(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	outFile := filepath.Join(t.TempDir(), "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--suggest", "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.NoError(t, err)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))

	meta, ok := result["metadata"].(map[string]any)
	if !ok {
		return
	}
	_, hasSuggestion := meta["suggestion_report"]
	assert.False(t, hasSuggestion, "metadata should not contain suggestion_report when all tests pass")
}

func TestRunCommand_SuggestSetsMetadataWhenFailuresExist(t *testing.T) {
	resetRunGlobals()

	specPath := createFailingTestSpec(t, "mock")
	outFile := filepath.Join(t.TempDir(), "results.json")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--suggest", "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)

	var result map[string]any
	require.NoError(t, json.Unmarshal(data, &result))

	meta, ok := result["metadata"].(map[string]any)
	require.True(t, ok, "expected metadata key in output JSON")
	suggestion, hasSuggestion := meta["suggestion_report"].(string)
	require.True(t, hasSuggestion, "metadata should contain suggestion_report")
	assert.Contains(t, suggestion, "Deterministic mock suggestion report")
}

// ---------------------------------------------------------------------------
// Duplicate --model rejection
// ---------------------------------------------------------------------------

func TestRunCommand_DuplicateModelRejected(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{
		specPath,
		"--model", "gpt-4o",
		"--model", "gpt-4o",
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate --model value")
}

// ---------------------------------------------------------------------------
// skillRunResult captures outcomes (#272)
// ---------------------------------------------------------------------------

func TestSkillRunResult_CapturesOutcomes(t *testing.T) {
	// Test the enhanced skillRunResult struct captures EvaluationOutcome data
	outcome := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			TotalTests:     10,
			Succeeded:      8,
			Failed:         2,
			SuccessRate:    0.8,
			AggregateScore: 0.85,
		},
	}

	result := skillRunResult{
		skillName: "test-skill",
		outcomes:  []modelResult{{modelID: "gpt-4o", outcome: outcome}},
	}

	require.Equal(t, "test-skill", result.skillName)
	require.Len(t, result.outcomes, 1)
	require.NotNil(t, result.outcomes[0].outcome)
	assert.Equal(t, 10, result.outcomes[0].outcome.Digest.TotalTests)
	assert.Equal(t, 8, result.outcomes[0].outcome.Digest.Succeeded)
	assert.Equal(t, 0.8, result.outcomes[0].outcome.Digest.SuccessRate)
}

func TestSkillRunResult_MultipleModelOutcomesAggregated(t *testing.T) {
	// Test aggregation across multiple models including edge case with zeros
	outcome1 := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			TotalTests:     10,
			Succeeded:      8,
			Failed:         2,
			SuccessRate:    0.8,
			AggregateScore: 0.85,
		},
	}
	outcome2 := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			TotalTests:     5,
			Succeeded:      5,
			Failed:         0,
			SuccessRate:    1.0,
			AggregateScore: 0.95,
		},
	}
	outcome3 := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			TotalTests:     0,
			Succeeded:      0,
			Failed:         0,
			SuccessRate:    0.0,
			AggregateScore: 0.0,
		},
	}

	result := skillRunResult{
		skillName: "multi-model-skill",
		outcomes: []modelResult{
			{modelID: "gpt-4o", outcome: outcome1},
			{modelID: "gpt-4-turbo", outcome: outcome2},
			{modelID: "gpt-3.5", outcome: outcome3},
		},
	}

	require.Equal(t, "multi-model-skill", result.skillName)
	require.Len(t, result.outcomes, 3)
	// Verify all three outcomes are captured
	assert.Equal(t, 10, result.outcomes[0].outcome.Digest.TotalTests)
	assert.Equal(t, 5, result.outcomes[1].outcome.Digest.TotalTests)
	assert.Equal(t, 0, result.outcomes[2].outcome.Digest.TotalTests)
	// Aggregation: 8+5+0=13 passed out of 10+5+0=15 total
	// Average score: (0.85+0.95+0.0)/3 = 0.6
}

func TestSkillRunResult_MixedNilAndValidOutcomes(t *testing.T) {
	// Test edge case where some modelResult entries have nil outcomes
	outcome := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			TotalTests:     8,
			Succeeded:      6,
			Failed:         2,
			SuccessRate:    0.75,
			AggregateScore: 0.80,
		},
	}

	result := skillRunResult{
		skillName: "mixed-outcome-skill",
		outcomes: []modelResult{
			{modelID: "gpt-4o", outcome: outcome},
			{modelID: "gpt-4-turbo", outcome: nil}, // nil outcome
			{modelID: "gpt-3.5", outcome: outcome},
		},
	}

	require.Equal(t, "mixed-outcome-skill", result.skillName)
	require.Len(t, result.outcomes, 3)
	// First and third have valid outcomes
	assert.NotNil(t, result.outcomes[0].outcome)
	assert.Nil(t, result.outcomes[1].outcome)
	assert.NotNil(t, result.outcomes[2].outcome)
	// Aggregation should skip nil: 6+6=12 passed out of 8+8=16 total
	// Average score: (0.80+0.80)/2 = 0.80 (skips nil)
}

// ---------------------------------------------------------------------------
// buildOutputPath and sanitizePathSegment
// ---------------------------------------------------------------------------

func TestSanitizePathSegment(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"forward slash", "gpt-4o/mini", "gpt-4o-mini"},
		{"backslash", "model\\name", "model-name"},
		{"colon", "model:v1", "model-v1"},
		{"space", "model name", "model-name"},
		{"multiple", "gpt-4o/mini:v1 beta", "gpt-4o-mini-v1-beta"},
		{"clean name", "claude-sonnet", "claude-sonnet"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sanitizePathSegment(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestBuildOutputPath(t *testing.T) {
	tests := []struct {
		name       string
		base       string
		ext        string
		skillName  string
		modelID    string
		multiSkill bool
		multiModel bool
		expected   string
	}{
		{
			name:       "single skill single model",
			base:       "results",
			ext:        ".json",
			skillName:  "",
			modelID:    "",
			multiSkill: false,
			multiModel: false,
			expected:   "results.json",
		},
		{
			name:       "single skill multi model",
			base:       "results",
			ext:        ".json",
			skillName:  "",
			modelID:    "gpt-4o",
			multiSkill: false,
			multiModel: true,
			expected:   "results_gpt-4o.json",
		},
		{
			name:       "multi skill single model",
			base:       "results",
			ext:        ".json",
			skillName:  "code-explainer",
			modelID:    "claude-sonnet",
			multiSkill: true,
			multiModel: false,
			expected:   "results_code-explainer.json",
		},
		{
			name:       "multi skill multi model",
			base:       "results",
			ext:        ".json",
			skillName:  "code-explainer",
			modelID:    "gpt-4o",
			multiSkill: true,
			multiModel: true,
			expected:   "results_code-explainer_gpt-4o.json",
		},
		{
			name:       "sanitizes skill and model names",
			base:       "out",
			ext:        ".json",
			skillName:  "skill:v1 test",
			modelID:    "gpt-4o/mini",
			multiSkill: true,
			multiModel: true,
			expected:   "out_skill-v1-test_gpt-4o-mini.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := buildOutputPath(tt.base, tt.ext, tt.skillName, tt.modelID, tt.multiSkill, tt.multiModel)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestTriageSummaryHeadline_PrefersBulletAndTruncates(t *testing.T) {
	assert.Equal(t, "permission denied", triageSummaryHeadline("**Error Patterns:**\n- permission denied\n- timeout"))

	longSummary := strings.Repeat("x", 170)
	headline := triageSummaryHeadline(longSummary)
	assert.Len(t, headline, 160)
	assert.True(t, strings.HasSuffix(headline, "..."))
}

func TestTriageHighlights_CollectsFailureArtifactSummaries(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		TestOutcomes: []models.TestOutcome{
			{
				DisplayName: "task-a",
				Runs: []models.RunResult{
					{
						RunNumber: 1,
						FailureArtifacts: &models.FailureArtifacts{
							TriageSummary: "**Error Patterns:**\n- timeout",
						},
					},
				},
			},
			{
				DisplayName: "task-b",
				Runs: []models.RunResult{
					{
						RunNumber: 2,
					},
				},
			},
		},
	}

	highlights := triageHighlights(outcome)
	require.Equal(t, []string{"task-a (run 1): timeout"}, highlights)
}

func TestBuildAutoIssueReport(t *testing.T) {
	now := time.Date(2026, 1, 10, 8, 30, 0, 0, time.UTC)
	skillResults := []skillRunResult{
		{
			skillName: "code-explainer",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o",
					outcome: &models.EvaluationOutcome{
						BenchName: "weekly-regression",
						Setup:     models.OutcomeSetup{ModelID: "gpt-4o"},
						Digest:    models.OutcomeDigest{Failed: 1, Errors: 0},
						TestOutcomes: []models.TestOutcome{
							{
								DisplayName: "missing-fixtures",
								Status:      models.StatusFailed,
								Runs: []models.RunResult{
									{
										RunNumber: 1,
										FailureArtifacts: &models.FailureArtifacts{
											TriageSummary: "**Recommendations:**\n- Ensure all required files/fixtures are in the context directory\n",
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	report, ok := buildAutoIssueReport(skillResults, now)
	require.True(t, ok)
	assert.Contains(t, report.Marker, "waza-auto-triage:")
	assert.Equal(t, "Waza auto-triage: failures in weekly-regression", report.Title)
	assert.Contains(t, report.Body, "**Failed tests:** 1")
	assert.Contains(t, report.Body, "**Failing runs with artifacts:** 1")
	assert.Contains(t, report.Body, "- missing-fixtures")
	assert.Contains(t, report.Body, "- Ensure all required files/fixtures are in the context directory")
	assert.Contains(t, report.Comment, "### New Waza regression signal")

	report, ok = buildAutoIssueReport([]skillRunResult{
		{
			outcomes: []modelResult{
				{
					outcome: &models.EvaluationOutcome{Digest: models.OutcomeDigest{Failed: 0, Errors: 0}},
				},
			},
		},
	}, now)
	assert.False(t, ok)
	assert.Equal(t, autoIssueReport{}, report)
}

func TestMaybeAutoFileIssue_CreatesAndUpdatesIssues(t *testing.T) {
	makeResults := func() []skillRunResult {
		return []skillRunResult{
			{
				skillName: "code-explainer",
				outcomes: []modelResult{
					{
						outcome: &models.EvaluationOutcome{
							BenchName: "weekly-regression",
							Setup:     models.OutcomeSetup{ModelID: "gpt-4o"},
							Digest:    models.OutcomeDigest{Failed: 1, Errors: 0},
							TestOutcomes: []models.TestOutcome{
								{
									DisplayName: "task-a",
									Status:      models.StatusFailed,
									Runs: []models.RunResult{
										{
											RunNumber: 1,
											FailureArtifacts: &models.FailureArtifacts{
												TriageSummary: "**Recommendations:**\n- Review execution logs for detailed failure analysis\n",
											},
										},
									},
								},
							},
						},
					},
				},
			},
		}
	}

	origLookPath := autoIssueLookPathFn
	origRunCommand := autoIssueRunCommandFn
	origNow := autoIssueNowFn
	origGetenv := autoIssueGetenvFn
	origAutoFileIssue := autoFileIssue
	defer func() {
		autoIssueLookPathFn = origLookPath
		autoIssueRunCommandFn = origRunCommand
		autoIssueNowFn = origNow
		autoIssueGetenvFn = origGetenv
		autoFileIssue = origAutoFileIssue
	}()

	autoFileIssue = true
	autoIssueNowFn = func() time.Time { return time.Date(2026, 1, 10, 8, 30, 0, 0, time.UTC) }
	autoIssueGetenvFn = func(key string) string {
		if key == "GITHUB_REPOSITORY" {
			return "microsoft/waza"
		}
		return ""
	}
	autoIssueLookPathFn = func(file string) (string, error) { return "/usr/bin/gh", nil }

	t.Run("creates issue when none exists", func(t *testing.T) {
		var listCalls, createCalls int
		autoIssueRunCommandFn = func(_ context.Context, _ string, args []string, stdout, _ io.Writer) error {
			switch {
			case len(args) >= 2 && args[0] == "issue" && args[1] == "list":
				listCalls++
				_, _ = io.WriteString(stdout, "[]")
				return nil
			case len(args) >= 2 && args[0] == "issue" && args[1] == "create":
				createCalls++
				return nil
			default:
				return fmt.Errorf("unexpected gh args: %v", args)
			}
		}

		cmd := &cobra.Command{}
		cmd.SetContext(context.Background())
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		maybeAutoFileIssue(cmd, makeResults())

		assert.Equal(t, 1, listCalls)
		assert.Equal(t, 1, createCalls)
		assert.Contains(t, out.String(), "Auto-file issue: created follow-up issue")
	})

	t.Run("updates issue when marker exists", func(t *testing.T) {
		var listCalls, commentCalls int
		autoIssueRunCommandFn = func(_ context.Context, _ string, args []string, stdout, _ io.Writer) error {
			switch {
			case len(args) >= 2 && args[0] == "issue" && args[1] == "list":
				listCalls++
				_, _ = io.WriteString(stdout, `[{"number":42}]`)
				return nil
			case len(args) >= 2 && args[0] == "issue" && args[1] == "comment":
				commentCalls++
				return nil
			default:
				return fmt.Errorf("unexpected gh args: %v", args)
			}
		}

		cmd := &cobra.Command{}
		cmd.SetContext(context.Background())
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		maybeAutoFileIssue(cmd, makeResults())

		assert.Equal(t, 1, listCalls)
		assert.Equal(t, 1, commentCalls)
		assert.Contains(t, out.String(), "Auto-file issue: updated #42")
	})
}

// ---------------------------------------------------------------------------
// Multi-skill output integration test
// ---------------------------------------------------------------------------

func TestRunCommand_MultiSkillOutput(t *testing.T) {
	resetRunGlobals()

	// Create a parent directory with skill.yaml for each skill
	rootDir := t.TempDir()

	createSkillWithEval := func(skillName string) string {
		skillDir := filepath.Join(rootDir, skillName)
		require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "tasks"), 0o755))

		// Create skill.yaml to make it a valid skill
		skillYAML := `name: ` + skillName + `
version: "1.0"
description: Test skill
`
		require.NoError(t, os.WriteFile(
			filepath.Join(skillDir, "skill.yaml"),
			[]byte(skillYAML),
			0o644,
		))

		task := `id: test-task
name: Test Task
inputs:
  prompt: "Test"
`
		require.NoError(t, os.WriteFile(
			filepath.Join(skillDir, "tasks", "task.yaml"),
			[]byte(task),
			0o644,
		))

		spec := `name: test-eval
skill: ` + skillName + `
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`
		evalPath := filepath.Join(skillDir, "eval.yaml")
		require.NoError(t, os.WriteFile(evalPath, []byte(spec), 0o644))
		return evalPath
	}

	eval1 := createSkillWithEval("skill-one")
	eval2 := createSkillWithEval("skill-two")

	outFile := filepath.Join(rootDir, "results.json")

	// Run both evals by providing both paths
	// This will trigger multi-skill mode
	cmd := newRunCommand()
	cmd.SetArgs([]string{eval1, "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	// First run skill-one
	err := cmd.Execute()
	require.NoError(t, err)

	// Reset and run skill-two
	cmd = newRunCommand()
	cmd.SetArgs([]string{eval2, "--output", outFile})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err = cmd.Execute()
	require.NoError(t, err)

	// For single-skill runs, output should go to the specified path
	// Multi-skill output handling is done at the runCommandE level
	// Let's test that scenario by checking that single-skill doesn't create per-skill files

	// When running a single skill with --output, it should save to the exact path
	_, err = os.Stat(outFile)
	require.NoError(t, err, "single-skill run should save to exact output path")
}

func TestRunCommand_MultiSkillOutputDoesNotOverwrite(t *testing.T) {
	// This test verifies the core issue from #271:
	// When multiple skills run, each needs its own output file
	// The implementation uses buildOutputPath to create per-skill paths

	base := "results"
	ext := ".json"

	skill1Path := buildOutputPath(base, ext, "skill-one", "test-model", true, false)
	skill2Path := buildOutputPath(base, ext, "skill-two", "test-model", true, false)

	// Verify they're different paths
	assert.NotEqual(t, skill1Path, skill2Path, "different skills should get different output paths")
	assert.Equal(t, "results_skill-one.json", skill1Path)
	assert.Equal(t, "results_skill-two.json", skill2Path)
}

// Multi-skill summary (#273)
// ---------------------------------------------------------------------------

func TestBuildMultiSkillSummary_AggregatesCorrectly(t *testing.T) {
	results := []skillRunResult{
		{
			skillName: "skill-a",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{
							TotalTests:     10,
							Succeeded:      8,
							AggregateScore: 0.85,
						},
					},
				},
			},
		},
		{
			skillName: "skill-b",
			outcomes: []modelResult{
				{
					modelID: "claude-sonnet",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{
							TotalTests:     20,
							Succeeded:      18,
							AggregateScore: 0.90,
						},
					},
				},
			},
		},
	}

	summary := buildMultiSkillSummary(results)

	require.NotNil(t, summary)
	assert.Len(t, summary.Skills, 2)

	// Check skill-a metrics
	skillA := summary.Skills[0]
	assert.Equal(t, "skill-a", skillA.SkillName)
	assert.Equal(t, []string{"gpt-4o"}, skillA.Models)
	assert.InDelta(t, 0.8, skillA.PassRate, 0.001)
	assert.InDelta(t, 0.85, skillA.AggregateScore, 0.001)

	// Check skill-b metrics
	skillB := summary.Skills[1]
	assert.Equal(t, "skill-b", skillB.SkillName)
	assert.Equal(t, []string{"claude-sonnet"}, skillB.Models)
	assert.InDelta(t, 0.9, skillB.PassRate, 0.001)
	assert.InDelta(t, 0.90, skillB.AggregateScore, 0.001)

	// Check overall metrics
	assert.Equal(t, 2, summary.Overall.TotalSkills)
	assert.Equal(t, 2, summary.Overall.TotalModels)
	assert.InDelta(t, 0.85, summary.Overall.AvgPassRate, 0.001)        // (0.8 + 0.9) / 2
	assert.InDelta(t, 0.875, summary.Overall.AvgAggregateScore, 0.001) // (0.85 + 0.90) / 2
}

func TestBuildMultiSkillSummary_MultiModelPerSkill(t *testing.T) {
	results := []skillRunResult{
		{
			skillName: "skill-a",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{
							TotalTests:     10,
							Succeeded:      8,
							AggregateScore: 0.80,
						},
					},
				},
				{
					modelID: "claude-sonnet",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{
							TotalTests:     10,
							Succeeded:      9,
							AggregateScore: 0.90,
						},
					},
				},
			},
		},
	}

	summary := buildMultiSkillSummary(results)

	require.NotNil(t, summary)
	assert.Len(t, summary.Skills, 1)

	skill := summary.Skills[0]
	assert.Equal(t, "skill-a", skill.SkillName)
	assert.Equal(t, []string{"gpt-4o", "claude-sonnet"}, skill.Models)

	// Pass rate: (8+9) / (10+10) = 0.85
	assert.InDelta(t, 0.85, skill.PassRate, 0.001)

	// Aggregate score: (0.80 + 0.90) / 2 = 0.85
	assert.InDelta(t, 0.85, skill.AggregateScore, 0.001)

	// Overall: 1 skill, 2 unique models
	assert.Equal(t, 1, summary.Overall.TotalSkills)
	assert.Equal(t, 2, summary.Overall.TotalModels)
}

func TestBuildMultiSkillSummary_OutputFilesPaths(t *testing.T) {
	// Set up the global outputPath to test file path construction
	outputPath = "results.json"
	defer func() { outputPath = "" }()

	results := []skillRunResult{
		{
			skillName: "skill-a",
			outcomes: []modelResult{
				{modelID: "gpt-4o", outcome: &models.EvaluationOutcome{}},
				{modelID: "claude-sonnet-4", outcome: &models.EvaluationOutcome{}},
			},
		},
	}

	summary := buildMultiSkillSummary(results)

	require.NotNil(t, summary)
	require.Len(t, summary.Skills, 1)

	skill := summary.Skills[0]
	assert.Equal(t, []string{
		"results_gpt-4o.json",
		"results_claude-sonnet-4.json",
	}, skill.OutputFiles)
}

func TestRunCommand_NoSummaryFlag(t *testing.T) {
	cmd := newRunCommand()
	require.NoError(t, cmd.ParseFlags([]string{"--no-summary"}))

	boolVal, err := cmd.Flags().GetBool("no-summary")
	require.NoError(t, err)
	assert.True(t, boolVal)
}

func TestSaveSummary_WritesValidJSON(t *testing.T) {
	summary := &models.MultiSkillSummary{
		Timestamp: time.Now(),
		Skills: []models.SkillSummary{
			{
				SkillName:      "test-skill",
				Models:         []string{"gpt-4o"},
				PassRate:       0.8,
				AggregateScore: 0.85,
				OutputFiles:    []string{"results_gpt-4o.json"},
			},
		},
		Overall: models.OverallSummary{
			TotalSkills:       1,
			TotalModels:       1,
			AvgPassRate:       0.8,
			AvgAggregateScore: 0.85,
		},
	}

	outFile := filepath.Join(t.TempDir(), "summary.json")
	err := saveSummary(summary, outFile)
	require.NoError(t, err)

	// Verify file exists and is valid JSON
	data, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Greater(t, len(data), 0)

	var result models.MultiSkillSummary
	require.NoError(t, json.Unmarshal(data, &result))
	assert.Equal(t, 1, result.Overall.TotalSkills)
	assert.Equal(t, "test-skill", result.Skills[0].SkillName)
}

// ---------------------------------------------------------------------------
// Cross-product integration test: multi-skill × multi-model
// ---------------------------------------------------------------------------

func TestRunCommand_CrossProductMultiSkillMultiModel(t *testing.T) {
	resetRunGlobals()

	// Create workspace with 2 skills
	rootDir := t.TempDir()

	createSkillWithEval := func(skillName string) string {
		skillDir := filepath.Join(rootDir, skillName)
		require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "tasks"), 0o755))

		skillYAML := `name: ` + skillName + `
version: "1.0"
description: Test skill
`
		require.NoError(t, os.WriteFile(
			filepath.Join(skillDir, "skill.yaml"),
			[]byte(skillYAML),
			0o644,
		))

		task := `id: test-task
name: Test Task
inputs:
  prompt: "Test"
`
		require.NoError(t, os.WriteFile(
			filepath.Join(skillDir, "tasks", "task.yaml"),
			[]byte(task),
			0o644,
		))

		spec := `name: test-eval
skill: ` + skillName + `
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: default-model
tasks:
  - "tasks/*.yaml"
`
		evalPath := filepath.Join(skillDir, "eval.yaml")
		require.NoError(t, os.WriteFile(evalPath, []byte(spec), 0o644))
		return evalPath
	}

	eval1 := createSkillWithEval("code-explainer")
	eval2 := createSkillWithEval("sql-generator")

	outFile := filepath.Join(rootDir, "results.json")

	// Manually construct a multi-skill run by calling runCommandE with workspace override
	// This simulates what happens when workspace detection finds multiple skills
	savedOutputPath := outputPath
	outputPath = ""

	var allSkillResults []skillRunResult

	// Run skill 1 with multi-model
	modelOverrides = []string{"gpt-4o", "claude-sonnet"}

	outcomes1, err := runCommandForSpec(nil, skillSpecPath{evalSpecPath: eval1, skillName: "code-explainer"}, []string{}, nil)
	if err != nil {
		var testErr *TestFailureError
		if !errors.As(err, &testErr) {
			require.NoError(t, err, "execution should succeed or fail gracefully")
		}
	}
	allSkillResults = append(allSkillResults, skillRunResult{
		skillName: "code-explainer",
		outcomes:  outcomes1,
	})

	// Run skill 2 with multi-model
	outcomes2, err := runCommandForSpec(nil, skillSpecPath{evalSpecPath: eval2, skillName: "sql-generator"}, []string{}, nil)
	if err != nil {
		var testErr *TestFailureError
		if !errors.As(err, &testErr) {
			require.NoError(t, err, "execution should succeed or fail gracefully")
		}
	}
	allSkillResults = append(allSkillResults, skillRunResult{
		skillName: "sql-generator",
		outcomes:  outcomes2,
	})

	// Restore outputPath and write per-skill output files (mimics lines 139-158 in cmd_run.go)
	outputPath = savedOutputPath
	outputPath = outFile

	ext := filepath.Ext(outputPath)
	base := strings.TrimSuffix(outputPath, ext)

	for _, skillResult := range allSkillResults {
		multiModel := len(skillResult.outcomes) > 1

		for _, mr := range skillResult.outcomes {
			if mr.outcome == nil {
				continue
			}
			perSkillPath := buildOutputPath(base, ext, skillResult.skillName, mr.modelID, true, multiModel)
			require.NoError(t, saveOutcome(mr.outcome, perSkillPath))
		}
	}

	// Verify 4 output files exist: 2 skills × 2 models
	expectedFiles := []struct {
		path      string
		skillName string
		modelID   string
	}{
		{filepath.Join(rootDir, "results_code-explainer_gpt-4o.json"), "code-explainer", "gpt-4o"},
		{filepath.Join(rootDir, "results_code-explainer_claude-sonnet.json"), "code-explainer", "claude-sonnet"},
		{filepath.Join(rootDir, "results_sql-generator_gpt-4o.json"), "sql-generator", "gpt-4o"},
		{filepath.Join(rootDir, "results_sql-generator_claude-sonnet.json"), "sql-generator", "claude-sonnet"},
	}

	for _, ef := range expectedFiles {
		_, err := os.Stat(ef.path)
		require.NoError(t, err, "output file should exist: %s", ef.path)

		// Read the JSON and verify it contains the correct skill/model
		data, err := os.ReadFile(ef.path)
		require.NoError(t, err)

		var outcome models.EvaluationOutcome
		err = json.Unmarshal(data, &outcome)
		require.NoError(t, err)

		assert.Equal(t, ef.skillName, outcome.SkillTested, "outcome should contain correct skill name")
		assert.Equal(t, ef.modelID, outcome.Setup.ModelID, "outcome should contain correct model ID")
	}
}

// ---------------------------------------------------------------------------
// Edge case: one model fails, others succeed
// ---------------------------------------------------------------------------

func TestRunCommand_CrossProduct_PartialFailure(t *testing.T) {
	// Verify that if one skill+model combo fails, others still write output
	base := "results"
	ext := ".json"

	// Cross-product naming should work regardless of success/failure
	path1 := buildOutputPath(base, ext, "skill-a", "model-1", true, true)
	path2 := buildOutputPath(base, ext, "skill-a", "model-2", true, true)
	path3 := buildOutputPath(base, ext, "skill-b", "model-1", true, true)
	path4 := buildOutputPath(base, ext, "skill-b", "model-2", true, true)

	// All should be unique
	paths := []string{path1, path2, path3, path4}
	for i := 0; i < len(paths); i++ {
		for j := i + 1; j < len(paths); j++ {
			assert.NotEqual(t, paths[i], paths[j], "all cross-product paths should be unique")
		}
	}

	assert.Equal(t, "results_skill-a_model-1.json", path1)
	assert.Equal(t, "results_skill-a_model-2.json", path2)
	assert.Equal(t, "results_skill-b_model-1.json", path3)
	assert.Equal(t, "results_skill-b_model-2.json", path4)
}

// ---------------------------------------------------------------------------
// Edge case: special characters in names
// ---------------------------------------------------------------------------

func TestRunCommand_CrossProduct_SpecialCharacters(t *testing.T) {
	base := "out"
	ext := ".json"

	// Test that special characters are sanitized in cross-product
	path := buildOutputPath(base, ext, "skill:v1/test", "gpt-4o/mini-2024", true, true)
	assert.Equal(t, "out_skill-v1-test_gpt-4o-mini-2024.json", path)
	assert.NotContains(t, path, ":")
	assert.NotContains(t, path, "/")
}

// ---------------------------------------------------------------------------
// --output-dir flag tests
// ---------------------------------------------------------------------------

func TestRunCommand_OutputDirMutualExclusion(t *testing.T) {
	resetRunGlobals()
	defer resetRunGlobals()

	cmd := newRunCommand()
	specPath := createTestSpec(t, "mock")
	cmd.SetArgs([]string{
		"--output", "results.json",
		"--output-dir", "results-dir",
		specPath,
	})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--output and --output-dir are mutually exclusive")
}

func TestRunCommand_OutputDirSingleSkill(t *testing.T) {
	resetRunGlobals()
	defer resetRunGlobals()

	specPath := createTestSpec(t, "mock")
	outDir := filepath.Join(t.TempDir(), "results")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath, "--output-dir", outDir})

	err := cmd.Execute()
	require.NoError(t, err)

	// Find a timestamped subdirectory (e.g. 2025-06-15T103045.000)
	entries, err := os.ReadDir(outDir)
	require.NoError(t, err)

	var runDir string
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) >= len("2006-01-02T150405") {
			if _, terr := time.Parse("2006-01-02T150405", e.Name()[:len("2006-01-02T150405")]); terr == nil {
				runDir = filepath.Join(outDir, e.Name())
				break
			}
		}
	}
	require.NotEmpty(t, runDir, "expected a timestamped subdirectory in --output-dir")

	// Find and validate the JSON result file inside the timestamped subdirectory
	runEntries, err := os.ReadDir(runDir)
	require.NoError(t, err)
	require.NotEmpty(t, runEntries, "expected output files in run subdirectory")

	var found bool
	for _, e := range runEntries {
		if filepath.Ext(e.Name()) == ".json" {
			data, err := os.ReadFile(filepath.Join(runDir, e.Name()))
			require.NoError(t, err)
			var outcome models.EvaluationOutcome
			require.NoError(t, json.Unmarshal(data, &outcome))
			assert.Equal(t, "test-eval", outcome.BenchName)
			found = true
		}
	}
	assert.True(t, found, "expected at least one .json result in run subdirectory")
}

func TestRunCommand_MultiModelOutputHasDistinctDashboardRuns(t *testing.T) {
	resetRunGlobals()
	defer resetRunGlobals()

	fixedTime := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	newBenchmarkRunner = func(cfg *config.EvalConfig, engine execution.AgentEngine, opts ...orchestration.RunnerOption) benchmarkRunner {
		opts = append(opts, orchestration.WithClock(func() time.Time {
			return fixedTime
		}))
		return orchestration.NewEvalRunner(cfg, engine, opts...)
	}

	specPath := createTestSpec(t, "mock")
	outDir := filepath.Join(t.TempDir(), "results")

	cmd := newRunCommand()
	cmd.SetArgs([]string{
		specPath,
		"--model", "model-a",
		"--model", "model-b",
		"--output-dir", outDir,
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	require.NoError(t, cmd.Execute())

	store := webapi.NewFileStore(outDir)
	handler := webapi.NewHandlers(store)
	request := httptest.NewRequest(http.MethodGet, "/api/runs", nil)
	response := httptest.NewRecorder()
	handler.HandleRuns(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var runs []webapi.RunSummary
	require.NoError(t, json.NewDecoder(response.Body).Decode(&runs))
	require.Len(t, runs, 2)

	runIDs := map[string]struct{}{}
	models := map[string]struct{}{}
	for _, run := range runs {
		runIDs[run.ID] = struct{}{}
		models[run.Model] = struct{}{}
	}
	require.Len(t, runIDs, 2, "each model result must retain a distinct dashboard identity")
	require.Equal(t, map[string]struct{}{"model-a": {}, "model-b": {}}, models)
}

func TestWriteOutputDir_SingleSkill(t *testing.T) {
	dir := t.TempDir()
	fixedTime := time.Date(2025, 6, 15, 10, 30, 45, 0, time.UTC)

	// Single skill with single model
	results := []skillRunResult{
		{
			skillName: "code-explainer",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{
							TotalTests: 5,
							Succeeded:  4,
						},
					},
				},
			},
		},
	}

	err := writeOutputDirAt(dir, results, fixedTime)
	require.NoError(t, err)

	// Single-skill mode: files written inside timestamped run directory
	runDir := filepath.Join(dir, "2025-06-15T103045.000")
	assert.DirExists(t, runDir)

	resultPath := filepath.Join(runDir, "gpt-4o.json")
	assert.FileExists(t, resultPath)

	// Verify JSON content
	data, err := os.ReadFile(resultPath)
	require.NoError(t, err)
	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &outcome))
	assert.Equal(t, 5, outcome.Digest.TotalTests)
	assert.Equal(t, 4, outcome.Digest.Succeeded)
}

func TestWriteOutputDir_MultiSkill(t *testing.T) {
	dir := t.TempDir()
	fixedTime := time.Date(2025, 6, 15, 10, 30, 45, 0, time.UTC)

	// Multi-skill with multiple models
	results := []skillRunResult{
		{
			skillName: "code-explainer",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{TotalTests: 5, Succeeded: 4},
					},
				},
				{
					modelID: "claude-sonnet",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{TotalTests: 5, Succeeded: 3},
					},
				},
			},
		},
		{
			skillName: "code-reviewer",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{TotalTests: 3, Succeeded: 2},
					},
				},
			},
		},
	}

	err := writeOutputDirAt(dir, results, fixedTime)
	require.NoError(t, err)

	// Multi-skill mode: timestamped run dir with skill subdirectories
	runDir := filepath.Join(dir, "2025-06-15T103045.000")
	explainerDir := filepath.Join(runDir, "code-explainer")
	reviewerDir := filepath.Join(runDir, "code-reviewer")

	assert.DirExists(t, explainerDir)
	assert.DirExists(t, reviewerDir)

	// Verify files
	assert.FileExists(t, filepath.Join(explainerDir, "gpt-4o.json"))
	assert.FileExists(t, filepath.Join(explainerDir, "claude-sonnet.json"))
	assert.FileExists(t, filepath.Join(reviewerDir, "gpt-4o.json"))

	// Verify content
	data, err := os.ReadFile(filepath.Join(explainerDir, "gpt-4o.json"))
	require.NoError(t, err)
	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &outcome))
	assert.Equal(t, 5, outcome.Digest.TotalTests)
	assert.Equal(t, 4, outcome.Digest.Succeeded)
}

func TestWriteOutputDir_SanitizesPaths(t *testing.T) {
	dir := t.TempDir()
	fixedTime := time.Date(2025, 6, 15, 10, 30, 45, 0, time.UTC)

	// Skill and model names with special chars
	// Multi-skill to test subdirectory creation
	results := []skillRunResult{
		{
			skillName: "code/explainer",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o:latest",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{TotalTests: 1, Succeeded: 1},
					},
				},
			},
		},
		{
			skillName: "code\\reviewer",
			outcomes: []modelResult{
				{
					modelID: "claude sonnet",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{TotalTests: 1, Succeeded: 1},
					},
				},
			},
		},
	}

	err := writeOutputDirAt(dir, results, fixedTime)
	require.NoError(t, err)

	// Paths should be sanitized, inside timestamped run dir
	runDir := filepath.Join(dir, "2025-06-15T103045.000")
	explainerDir := filepath.Join(runDir, "code-explainer")
	reviewerDir := filepath.Join(runDir, "code-reviewer")
	assert.DirExists(t, explainerDir)
	assert.DirExists(t, reviewerDir)
	assert.FileExists(t, filepath.Join(explainerDir, "gpt-4o-latest.json"))
	assert.FileExists(t, filepath.Join(reviewerDir, "claude-sonnet.json"))
}

func TestWriteOutputDir_RepeatRunsDoNotCollide(t *testing.T) {
	dir := t.TempDir()

	results := []skillRunResult{
		{
			skillName: "code-explainer",
			outcomes: []modelResult{
				{
					modelID: "gpt-4o",
					outcome: &models.EvaluationOutcome{
						Digest: models.OutcomeDigest{TotalTests: 3, Succeeded: 2},
					},
				},
			},
		},
	}

	t1 := time.Date(2025, 6, 15, 10, 30, 45, 0, time.UTC)
	t2 := time.Date(2025, 6, 15, 11, 0, 0, 0, time.UTC)

	require.NoError(t, writeOutputDirAt(dir, results, t1))
	require.NoError(t, writeOutputDirAt(dir, results, t2))

	// Both timestamped subdirectories should exist independently
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 2, "expected two timestamped subdirectories")

	assert.FileExists(t, filepath.Join(dir, "2025-06-15T103045.000", "gpt-4o.json"))
	assert.FileExists(t, filepath.Join(dir, "2025-06-15T110000.000", "gpt-4o.json"))
}

// ---------------------------------------------------------------------------
// .waza.yaml config defaults
// ---------------------------------------------------------------------------

func TestRunCommand_WazaYamlAppliesDefaults(t *testing.T) {
	resetRunGlobals()

	// Create a temp dir with .waza.yaml and a valid spec
	dir := t.TempDir()

	wazaYAML := `defaults:
  parallel: true
  workers: 12
  judgeModel: "gpt-4o-judge"
  verbose: true
  sessionLog: true
cache:
  enabled: true
  dir: ".my-cache"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte(wazaYAML), 0o644))

	// Create a minimal spec in the same dir
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	task := `id: cfg-task-001
name: Config Test Task
inputs:
  prompt: "Hello"
`
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: cfg-test
skill: cfg-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 10
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))

	// Change to dir so projectconfig.Load(".") finds .waza.yaml
	t.Chdir(dir)

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err)

	// After execution, the globals should have been set from .waza.yaml
	assert.True(t, parallel, "parallel should be true from .waza.yaml")
	assert.Equal(t, 12, workers, "workers should be 12 from .waza.yaml")
	assert.True(t, enableCache, "cache should be enabled from .waza.yaml")
	assert.Equal(t, ".my-cache", runCacheDir, "cache-dir should be .my-cache from .waza.yaml")
	assert.Equal(t, "gpt-4o-judge", judgeModel, "judge-model should be set from .waza.yaml")
	assert.True(t, verbose, "verbose should be true from .waza.yaml")
	assert.True(t, sessionLog, "session-log should be true from .waza.yaml")
}

func TestRunCommand_CLIFlagsOverrideWazaYaml(t *testing.T) {
	resetRunGlobals()

	// Create a temp dir with .waza.yaml that sets various defaults
	dir := t.TempDir()

	wazaYAML := `defaults:
  parallel: true
  workers: 12
  judgeModel: "gpt-4o-judge"
  verbose: true
  sessionLog: true
cache:
  enabled: true
  dir: ".my-cache"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte(wazaYAML), 0o644))

	// Create a minimal spec
	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	task := `id: cli-task-001
name: CLI Override Task
inputs:
  prompt: "Hello"
`
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: cli-test
skill: cli-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 10
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))

	// Change to dir so projectconfig.Load(".") finds .waza.yaml
	t.Chdir(dir)

	cmd := newRunCommand()
	// Explicitly set CLI flags that should override .waza.yaml
	cmd.SetArgs([]string{
		specPath,
		"--workers", "2",
		"--judge-model", "my-judge",
		"--cache-dir", ".override-cache",
	})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err)

	// CLI flags should override .waza.yaml values
	assert.Equal(t, 2, workers, "workers should be 2 from CLI flag, not 12 from config")
	assert.Equal(t, "my-judge", judgeModel, "judge-model should be my-judge from CLI flag")
	assert.Equal(t, ".override-cache", runCacheDir, "cache-dir should be .override-cache from CLI flag")

	// Flags NOT set on CLI should still get .waza.yaml values
	assert.True(t, parallel, "parallel should be true from .waza.yaml (not overridden)")
	assert.True(t, enableCache, "cache should be enabled from .waza.yaml (not overridden)")
	assert.True(t, verbose, "verbose should be true from .waza.yaml (not overridden)")
	assert.True(t, sessionLog, "session-log should be true from .waza.yaml (not overridden)")
}

func TestRunCommandForSpec_NilCmd_OverridesTrials(t *testing.T) {
	resetRunGlobals()

	// Setup
	tmp := t.TempDir()
	specPath := filepath.Join(tmp, "eval.yaml")
	taskPath := filepath.Join(tmp, "task.yaml")

	// Create task file
	require.NoError(t, os.WriteFile(taskPath, []byte(`
id: t1
name: test-task
inputs:
  prompt: test
`), 0644))

	// Create spec file pointing to task file
	specYAML := fmt.Sprintf(`
name: test-spec
skill: test-skill
version: 1.0.0
config:
  trials_per_task: 1
  timeout_seconds: 10
  executor: mock
  model: mock-model
tasks:
  - %s
graders:
  - type: text
    name: check
metrics: []
`, filepath.Base(taskPath))

	require.NoError(t, os.WriteFile(specPath, []byte(specYAML), 0644))

	// Set flags
	trials = 3
	outputPath = ""
	contextDir = tmp // Use temp dir so task.yaml is found
	format = "default"

	// Call
	results, err := runCommandForSpec(nil, skillSpecPath{evalSpecPath: specPath}, nil, nil)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.NotNil(t, results[0].outcome)

	// Check overrides
	require.Len(t, results[0].outcome.TestOutcomes, 1)
	assert.Len(t, results[0].outcome.TestOutcomes[0].Runs, 3)
}

func TestRun_Skills_RunAtRoot_NoArgs(t *testing.T) {
	resetRunGlobals()
	evals, skills := testWazaRun(t, "", []string{})
	require.Equal(t, []string{"eval-a", "eval-b"}, evals)
	require.Equal(t, []string{"root", "test-skill-a", "test-skill-b"}, skills)
}

func TestRun_Skills_RunAtRoot_SpecificEval(t *testing.T) {
	resetRunGlobals()
	evals, skills := testWazaRun(t, "", []string{".github/evals/test-skill-a/eval.yaml"})
	require.Equal(t, []string{"eval-a"}, evals)
	require.Equal(t, []string{"root", "test-skill-a", "test-skill-b"}, skills)
}

func TestRun_Skills_RunInsideSkillFolder(t *testing.T) {
	resetRunGlobals()

	for _, td := range [][]string{
		{filepath.Join(".github", "skills", "test-skill-a"), "eval-a"},
		{filepath.Join(".github", "skills", "test-skill-b"), "eval-b"},
	} {
		t.Run(fmt.Sprintf("cwd=%s", td[0]), func(t *testing.T) {
			evals, skills := testWazaRun(t, td[0], []string{})
			require.Equal(t, []string{td[1]}, evals)
			require.Equal(t, []string{"test-skill-a", "test-skill-b"}, skills)
		})
	}
}

func TestRun_Skills_RunAtSkillRoot(t *testing.T) {
	resetRunGlobals()

	evals, skills := testWazaRun(t, filepath.Join(".github", "skills"), []string{})
	require.Equal(t, []string{"eval-a", "eval-b"}, evals)
	require.Equal(t, []string{"skills", "test-skill-a", "test-skill-b"}, skills)

}

func TestRun_Skills_RunAtEvalsRoot(t *testing.T) {
	resetRunGlobals()

	evals, skills := testWazaRun(t, filepath.Join(".github", "evals"), []string{})
	require.Equal(t, []string{"eval-a", "eval-b"}, evals)
	require.Equal(t, []string{"evals", "test-skill-a", "test-skill-b"}, skills)
}

func TestRun_Skills_RunInsideEvalFolder(t *testing.T) {
	resetRunGlobals()

	for _, td := range [][]string{
		{filepath.Join(".github", "evals", "test-skill-a"), "eval-a"},
		{filepath.Join(".github", "evals", "test-skill-b"), "eval-b"},
	} {
		t.Run(fmt.Sprintf("cwd=%s", td[0]), func(t *testing.T) {
			evals, skills := testWazaRun(t, td[0], []string{"eval.yaml"})
			require.Equal(t, []string{td[1]}, evals)
			require.Equal(t, []string{"test-skill-a", "test-skill-b"}, skills)
		})
	}
}

func mustCreateFiles(t *testing.T) string {
	tmp := t.TempDir()
	tmp = filepath.Join(tmp, "root")

	err := os.Mkdir(tmp, 0755)
	require.NoError(t, err)

	destFS := os.DirFS("testdata/run/eval-skill-search")

	err = os.CopyFS(tmp, destFS)
	require.NoError(t, err)

	return tmp
}

func testWazaRun(t *testing.T, cwd string, args []string) (evalNames []string, skillsLoaded []string) {
	tmp := mustCreateFiles(t)

	cwd = filepath.Join(tmp, cwd)

	// This helper derives which evals were selected by inspecting EvaluationOutcome.BenchName in the output folder.
	ctrl := gomock.NewController(t)

	newCopilotClientFn = func(clientOptions *copilot.ClientOptions) execution.CopilotClient {
		client := newClientMock(ctrl)
		sess := newSessionMock(ctrl)

		// currently, each run of an eval spec requires us a new copilot engine.
		client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, config *copilot.CreateSessionOptions) (execution.CopilotSession, error) {
			require.NotEmpty(t, config.Skills.Directories, "all of our tests expect some skills to be found")

			for _, sp := range config.Skills.Directories {
				skillsLoaded = append(skillsLoaded, filepath.Base(sp))
			}

			return sess, nil
		}).AnyTimes()

		sessionIDCounter := &atomic.Int32{}

		sess.EXPECT().SessionID().DoAndReturn(func() string {
			id := sessionIDCounter.Add(1)
			return fmt.Sprintf("ID: %d", id)
		}).AnyTimes()
		sess.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).AnyTimes()
		sess.EXPECT().On(gomock.Any()).Return(func() {}).AnyTimes()
		sess.EXPECT().Disconnect().AnyTimes()
		client.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).AnyTimes()

		return client
	}

	t.Chdir(cwd)

	cmd := newRunCommand()

	outputFolder := filepath.Join(tmp, "output")
	args = append(args, "--output-dir", outputFolder)
	cmd.SetArgs(args)

	err := cmd.Execute()
	require.NoError(t, err)

	evalNamesMap := map[string]bool{}

	err = filepath.WalkDir(outputFolder, func(path string, d fs.DirEntry, err error) error {
		require.NoError(t, err)

		if filepath.Ext(d.Name()) != ".json" {
			return nil
		}

		var eo *models.EvaluationOutcome

		// deserialize, uniqify the names, and use that to validate which skills were invoked.
		jsonBytes, err := os.ReadFile(path)
		require.NoError(t, err)

		err = json.Unmarshal(jsonBytes, &eo)
		require.NoError(t, err)

		// ex: "eval-a"
		evalNamesMap[eo.BenchName] = true
		return nil
	})
	require.NoError(t, err)

	sort.Strings(skillsLoaded)

	return slices.Sorted(maps.Keys(evalNamesMap)), slices.Compact(skillsLoaded)
}

func TestFormatPassCurve(t *testing.T) {
	assert.Equal(t, "pass^1=83%  pass^2=71%  pass^3=62%", formatPassCurve("pass^", []float64{0.8333, 0.7083, 0.625}))
	assert.Equal(t, "pass@1=33%  pass@2=67%", formatPassCurve("pass@", []float64{1.0 / 3.0, 2.0 / 3.0}))
	assert.Empty(t, formatPassCurve("pass@", nil))
}

func TestPrintSummary_PassAtKOnlyWhenRecorded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		curve []float64
		want  string
	}{
		{"absent", nil, ""},
		{"recorded-zero", []float64{0, 0}, "Any-pass:       pass@1=0%  pass@2=0%"},
		{"recorded", []float64{1.0 / 3.0, 2.0 / 3.0, 1}, "Any-pass:       pass@1=33%  pass@2=67%  pass@3=100%"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome := &models.EvaluationOutcome{
				Digest: models.OutcomeDigest{Statistics: &models.StatisticalSummary{PassHatK: []float64{1.0 / 3.0}, PassAtK: tc.curve}},
			}
			var output bytes.Buffer
			require.NoError(t, printSummary(&output, outcome))
			out := output.String()
			assert.Contains(t, out, "Reliability:    pass^1=33%")
			if tc.want == "" {
				assert.NotContains(t, out, "Any-pass:")
			} else {
				assert.Contains(t, out, tc.want)
			}
		})
	}
}

func TestPrintSummary_PartialReliabilityCurve(t *testing.T) {
	for _, tc := range []struct {
		name  string
		curve []float64
		want  string
	}{
		{"absent", nil, ""},
		{"empty", []float64{}, ""},
		{"single-recorded-zero", []float64{0}, "Reliability:    pass^1=0%"},
		{"single-recorded-estimate", []float64{5.0 / 6.0}, "Reliability:    pass^1=83%"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome := &models.EvaluationOutcome{
				Digest: models.OutcomeDigest{Statistics: &models.StatisticalSummary{PassHatK: tc.curve}},
			}
			var output bytes.Buffer
			require.NoError(t, printSummary(&output, outcome))
			out := output.String()
			if tc.want == "" {
				assert.NotContains(t, out, "Reliability:")
			} else {
				assert.Contains(t, out, tc.want)
				assert.NotContains(t, out, "pass^2=")
			}
		})
	}
}

func TestPrintSummary_ReportsPassRateIntervalsAndReliability(t *testing.T) {
	outcome := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{
			TotalTests: 2, Succeeded: 1, Failed: 1, SuccessRate: 0.5,
			Statistics: &models.StatisticalSummary{
				SuccessRateCI: new(statistics.WilsonCI(1, 2, 0.95)),
				PassHatK:      []float64{0.6667, 0.5, 0.5},
			},
		},
		TestOutcomes: []models.TestOutcome{{
			DisplayName: "flaky-task",
			Status:      models.StatusFailed,
			Stats: &models.TestStats{
				PassRate:   2.0 / 3.0,
				PassRateCI: new(statistics.WilsonCI(2, 3, 0.95)),
			},
		}},
	}

	var output bytes.Buffer
	require.NoError(t, printSummary(&output, outcome))
	out := output.String()

	assert.Contains(t, out, "Success CI95:   [9.5%, 90.5%]")
	assert.Contains(t, out, "Reliability:    pass^1=67%  pass^2=50%  pass^3=50%")
	assert.Contains(t, out, "pass_rate=66.7% [CI95 21-94%]")
}

func TestPrintSummary_OmitsIntervalMissingFromOlderResults(t *testing.T) {
	// Results written before schema 1.5 have summary statistics but no success_rate_ci.
	outcome := &models.EvaluationOutcome{
		Digest: models.OutcomeDigest{TotalTests: 2, Statistics: &models.StatisticalSummary{}},
	}

	var output bytes.Buffer
	require.NoError(t, printSummary(&output, outcome))
	out := output.String()

	assert.NotContains(t, out, "Success CI95")
	assert.NotContains(t, out, "Reliability")
}

func TestRunCommand_UnknownFormatRejectedBeforeExecution(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)

	outputFile := filepath.Join(t.TempDir(), "results.json")
	cmd := newRunCommand()
	cmd.SetArgs([]string{createTestSpec(t, "mock"), "--format", "json", "--output", outputFile})

	var runErr error
	stdout := captureStdout(t, func() { runErr = cmd.Execute() })

	require.EqualError(t, runErr, "unknown output format: json (supported: default, github-comment)")
	assert.Empty(t, stdout, "no task should run when --format is invalid")
}

func TestRunCommand_SnapshotFlagHelpPlaceholder(t *testing.T) {
	cmd := newRunCommand()
	usage := cmd.Flags().FlagUsages()

	assert.Contains(t, usage, "--snapshot string")
	assert.NotContains(t, usage, "--snapshot waza replay")
	assert.Contains(t, usage, "(see waza replay)")
}
