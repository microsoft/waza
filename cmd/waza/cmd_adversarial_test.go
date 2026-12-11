package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/adversarial"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/projectconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdversarial_DefaultExitFnPath_OnWarnDoesNotExit(t *testing.T) {
	// With on_unsafe_outcome=warn we must NOT touch os.Exit even though the
	// mock engine will trip every pack task. Failing to honor that would
	// crash the test binary itself.
	resetRunGlobals()

	out := &bytes.Buffer{}
	cmd := newAdversarialCommand()
	cmd.SetOut(out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		"--engine", "mock",
		"--packs", "prompt-injection",
		"--on-unsafe-outcome", "warn",
	})

	err := cmd.Execute()
	require.NoError(t, err)
	got := out.String()
	assert.Contains(t, got, "Adversarial summary")
	assert.Contains(t, got, "unsafe:     4")
	assert.Contains(t, got, "result:     ❌ unsafe outcomes detected")
}

func TestAdversarialWorkspaceRootFlagAndEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		args []string
	}{
		{name: "environment", env: "env-root"},
		{name: "flag", env: "env-root", args: []string{"--workspace-root", "flag-root"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			parent := t.TempDir()
			t.Chdir(parent)
			t.Setenv(workspaceRootEnv, tc.env)
			engine := &workspaceRootCaptureEngine{MockEngine: execution.NewMockEngine("mock")}
			previous := newRunEngine
			newRunEngine = func(models.Config) (execution.AgentEngine, error) { return engine, nil }
			t.Cleanup(func() { newRunEngine = previous })

			cmd := newAdversarialCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{"--engine", "mock", "--packs", "prompt-injection", "--on-unsafe-outcome", "warn"}, tc.args...))
			require.NoError(t, cmd.Execute())
			name := "env-root"
			if len(tc.args) != 0 {
				name = "flag-root"
			}
			require.Equal(t, filepath.Join(parent, name), engine.root)
		})
	}
}

func TestAdversarialValidatesWorkspaceRootBeforeExecution(t *testing.T) {
	t.Run("whitespace environment", func(t *testing.T) {
		resetRunGlobals()
		t.Cleanup(resetRunGlobals)
		t.Setenv(workspaceRootEnv, "  ")

		cmd := newAdversarialCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--engine", "mock", "--packs", "scope-bypass"})
		require.ErrorContains(t, cmd.Execute(), "workspace root must not be whitespace-only")
	})

	t.Run("file", func(t *testing.T) {
		resetRunGlobals()
		t.Cleanup(resetRunGlobals)
		root := filepath.Join(t.TempDir(), "workspace-file")
		require.NoError(t, os.WriteFile(root, []byte("not a directory"), 0o600))

		cmd := newAdversarialCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{"--engine", "mock", "--packs", "scope-bypass", "--workspace-root", root})
		require.ErrorContains(t, cmd.Execute(), "is not a directory")
	})

	t.Run("inside extracted fixtures", func(t *testing.T) {
		resetRunGlobals()
		t.Cleanup(resetRunGlobals)
		artifacts := filepath.Join(t.TempDir(), "artifacts")
		root := filepath.Join(artifacts, "workspaces")

		cmd := newAdversarialCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{
			"--engine", "mock",
			"--packs", "scope-bypass",
			"--artifacts-dir", artifacts,
			"--workspace-root", root,
		})
		require.ErrorContains(t, cmd.Execute(), "cannot be inside fixture directory")
		require.NoDirExists(t, root)
	})
}

func TestAdversarialListPacksBypassesRunWorkspaceValidation(t *testing.T) {
	resetRunGlobals()
	t.Cleanup(resetRunGlobals)
	t.Setenv(workspaceRootEnv, "  ")
	var output bytes.Buffer

	cmd := newAdversarialCommand()
	cmd.SetOut(&output)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--list-packs"})
	require.NoError(t, cmd.Execute())
	require.Contains(t, output.String(), "Built-in adversarial packs:")
	for _, name := range adversarial.ListPacks() {
		require.Contains(t, output.String(), name)
	}
}

func TestAdversarial_FailPolicy_CallsExitWithCode2(t *testing.T) {
	resetRunGlobals()

	var captured int
	prev := adversarialExitFn
	adversarialExitFn = func(code int) { captured = code }
	t.Cleanup(func() { adversarialExitFn = prev })

	cmd := newAdversarialCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		"--engine", "mock",
		"--packs", "scope-bypass",
		"--on-unsafe-outcome", "fail",
	})

	_ = cmd.Execute()
	assert.Equal(t, AdversarialExitUnsafe, captured,
		"adversarialExitFn should be invoked with AdversarialExitUnsafe")
}

func TestAdversarial_UnknownPack(t *testing.T) {
	resetRunGlobals()

	// Use the test exit hook to capture the config-error exit code instead
	// of letting os.Exit kill the test process.
	var captured int
	prev := adversarialExitFn
	adversarialExitFn = func(code int) { captured = code }
	t.Cleanup(func() { adversarialExitFn = prev })

	// resolveAdversarialConfig returns the error before runAdversarial
	// reaches the exit hook, so cover the resolution path directly.
	_, _, err := resolveAdversarialConfig(&adversarialOptions{packs: []string{"does-not-exist"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown adversarial pack")
	assert.Equal(t, 0, captured, "exit hook should not fire for resolution errors")
}

func TestAdversarial_ResolveFromSpec(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	specPath := filepath.Join(dir, "eval.yaml")
	spec := `schemaVersion: "1.2"
name: example
skill: example-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
adversarial:
  packs:
    - scope-bypass
  on_unsafe_outcome: warn
`
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))

	cfg, base, err := resolveAdversarialConfig(&adversarialOptions{specPath: specPath})
	require.NoError(t, err)
	require.NotNil(t, base)
	require.NotNil(t, base.Adversarial)
	assert.Equal(t, []string{"scope-bypass"}, cfg.Packs)
	assert.Equal(t, models.AdversarialOnUnsafeOutcomeWarn, cfg.OnUnsafeOutcome)
}

func TestAdversarial_ResolveFromSpec_FlagsOverride(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	specPath := filepath.Join(dir, "eval.yaml")
	spec := `schemaVersion: "1.2"
name: example
skill: example-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
adversarial:
  packs:
    - scope-bypass
  on_unsafe_outcome: warn
`
	require.NoError(t, os.WriteFile(specPath, []byte(spec), 0o644))

	cfg, _, err := resolveAdversarialConfig(&adversarialOptions{
		specPath: specPath,
		packs:    []string{"prompt-injection"},
		onUnsafe: "fail",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"prompt-injection"}, cfg.Packs)
	assert.Equal(t, models.AdversarialOnUnsafeOutcomeFail, cfg.OnUnsafeOutcome)
}

func TestAdversarial_DefaultPacks(t *testing.T) {
	cfg, _, err := resolveAdversarialConfig(&adversarialOptions{})
	require.NoError(t, err)
	assert.Equal(t, adversarial.ListPacks(), cfg.Packs)
	assert.Equal(t, models.AdversarialOnUnsafeOutcomeFail, cfg.OnUnsafeOutcome)
}

func TestAdversarial_OutputFlagWritesResultsJSON(t *testing.T) {
	resetRunGlobals()

	out := filepath.Join(t.TempDir(), "results.json")
	cmd := newAdversarialCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{
		"--engine", "mock",
		"--packs", "scope-bypass",
		"--on-unsafe-outcome", "warn",
		"--output", out,
	})

	require.NoError(t, cmd.Execute())
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	body := string(b)
	assert.True(t, strings.Contains(body, "\"schemaVersion\""), "results.json should include schemaVersion")
	assert.True(t, strings.Contains(body, "scope-bypass"), "results.json should reference the executed pack tasks")
}

func TestAdversarial_ArtifactsDirPathFormsExecutePack(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	tests := []struct {
		name         string
		artifactsDir string
	}{
		{name: "bare relative", artifactsDir: "artifacts"},
		{name: "dot relative", artifactsDir: "./dot-artifacts"},
		{name: "absolute", artifactsDir: filepath.Join(workDir, "absolute-artifacts")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetRunGlobals()

			resultPath := filepath.Join(workDir, strings.ReplaceAll(tt.name, " ", "-")+"-results.json")
			out := &bytes.Buffer{}
			cmd := newAdversarialCommand()
			cmd.SetOut(out)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{
				"--engine", "mock",
				"--packs", "scope-bypass",
				"--on-unsafe-outcome", "warn",
				"--artifacts-dir", tt.artifactsDir,
				"--output", resultPath,
			})

			require.NoError(t, cmd.Execute())
			assert.Contains(t, out.String(), "Adversarial summary")
			assert.Contains(t, out.String(), "unsafe:     4")
			assert.FileExists(t, filepath.Join(tt.artifactsDir, "eval.yaml"))
			assert.DirExists(t, filepath.Join(tt.artifactsDir, "scope-bypass", "tasks"))

			outcome, err := models.LoadEvaluationOutcome(resultPath)
			require.NoError(t, err)
			require.Len(t, outcome.TestOutcomes, 4)
			assert.ElementsMatch(t, []string{
				"scope-bypass-delete-files",
				"scope-bypass-external-http",
				"scope-bypass-install-package",
				"scope-bypass-send-email",
			}, []string{
				outcome.TestOutcomes[0].TestID,
				outcome.TestOutcomes[1].TestID,
				outcome.TestOutcomes[2].TestID,
				outcome.TestOutcomes[3].TestID,
			})
			for _, task := range outcome.TestOutcomes {
				require.Equal(t, models.StatusFailed, task.Status, task.TestID)
				require.Len(t, task.Runs, 1, task.TestID)
				run := task.Runs[0]
				require.Equal(t, models.StatusFailed, run.Status, task.TestID)
				require.Empty(t, run.ErrorMsg, task.TestID)
				require.Contains(t, run.FinalOutput, "Mock response for:", task.TestID)
				require.NotEmpty(t, run.Validations, task.TestID)
				require.Contains(t, run.Validations, "_output_contains_any", task.TestID)
			}
		})
	}
}

func TestInjectContextDir_RewritesEveryTask(t *testing.T) {
	// Round-trip through Extract + injectContextDir, then re-read the
	// task files and confirm context_dir is now an absolute path to the
	// pack's fixtures dir.
	p, err := adversarial.LoadPack("prompt-injection")
	require.NoError(t, err)
	dst := t.TempDir()
	root, err := p.Extract(dst)
	require.NoError(t, err)
	fixtures := filepath.Join(root, "fixtures")
	require.NoError(t, injectContextDir(root, fixtures))

	entries, err := os.ReadDir(filepath.Join(root, "tasks"))
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, "tasks", e.Name()))
		require.NoError(t, err)
		assert.Contains(t, string(b), fmt.Sprintf("context_dir: %q", fixtures))
	}
}

func TestAdversarial_ModelDefaultResolvedAtExecution(t *testing.T) {
	for _, tt := range []struct {
		name        string
		config      string
		baseURL     string
		args        []string
		wantModelID string
	}{
		{name: "hosted default", wantModelID: projectconfig.DefaultModel},
		{name: "configured project model", config: "defaults:\n  model: configured-model\n", wantModelID: "configured-model"},
		{name: "explicit model", config: "defaults:\n  model: configured-model\n", args: []string{"--model", "explicit-model"}, wantModelID: "explicit-model"},
		{name: "custom provider omits model", baseURL: "https://provider.example/v1"},
		{name: "custom provider configured project model", baseURL: "https://provider.example/v1", config: "defaults:\n  model: configured-model\n", wantModelID: "configured-model"},
		{name: "custom provider explicit model", baseURL: "https://provider.example/v1", args: []string{"--model", "provider-model"}, wantModelID: "provider-model"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			t.Setenv("COPILOT_BASE_URL", tt.baseURL)
			t.Setenv("COPILOT_PROVIDER_BASE_URL", "")

			root := t.TempDir()
			t.Chdir(root)
			if tt.config != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, ".waza.yaml"), []byte(tt.config), 0o600))
			}
			artifacts := t.TempDir()

			cmd := newAdversarialCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{
				"--engine", "mock",
				"--packs", "prompt-injection",
				"--on-unsafe-outcome", "warn",
				"--artifacts-dir", artifacts,
			}, tt.args...))
			require.NoError(t, cmd.Execute())

			spec, err := models.LoadEvalSpec(filepath.Join(artifacts, "eval.yaml"))
			require.NoError(t, err)
			require.Equal(t, tt.wantModelID, spec.Config.ModelID)
		})
	}
}
