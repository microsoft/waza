package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/require"
)

func TestRunProjectConfigAdmission(t *testing.T) {
	const results = "paths:\n  results: custom-results\n"
	for _, tc := range []struct {
		name, config, diagnostic string
		customResults            int
		zeroByte                 bool
	}{
		{name: "zero byte", zeroByte: true, diagnostic: ".waza.yaml: expected a YAML mapping"},
		{name: "missing"},
		{name: "valid", config: results, customResults: 1},
		{name: "unknown", config: results + "defaults:\n  unexpected: secret-marker\n",
			diagnostic: `.waza.yaml line 4: unknown key "unexpected"`},
		{name: "syntax", config: results + "defaults:\n  @secret-marker: true\n",
			diagnostic: ".waza.yaml line 4: invalid YAML"},
		{name: "type", config: results + "defaults:\n  workers: secret-marker\n",
			diagnostic: ".waza.yaml line 4: invalid field or value"},
		{name: "validation", config: results + "files:\n  evalFile: nested/secret-marker\n",
			diagnostic: ".waza.yaml line 4: files.evalFile must be a filename"},
		{name: "trailing document", config: results + "---\nsecret-marker: true\n",
			diagnostic: ".waza.yaml line 3: expected a single YAML document"},
		{name: "null document", config: "null\n", diagnostic: ".waza.yaml line 1: expected a YAML mapping"},
		{name: "empty document", config: "---\n", diagnostic: ".waza.yaml line 2: expected a YAML mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeProjectConfigTestFile(t, "eval.yaml", `name: config-test
skill: config-test
version: "1.0"
config: {trials_per_task: 1, timeout_seconds: 10, executor: mock, model: config-test-model}
tasks: [task.yaml]
`)
			writeProjectConfigTestFile(t, "task.yaml", "id: config-test\nname: Config test\ninputs:\n  prompt: Hello\n")
			if tc.config != "" || tc.zeroByte {
				writeProjectConfigTestFile(t, ".waza.yaml", tc.config)
			}
			if tc.diagnostic == "" {
				var stderr bytes.Buffer
				_, _, err := execute(&stderr, []string{"--no-update-check", "--no-telemetry", "run", "eval.yaml"})
				require.Equal(t, ExitSuccess, reportExit(&stderr, err), stderr.String())
				matches, err := filepath.Glob(filepath.Join("custom-results", "*", "config-test-model.json"))
				require.NoError(t, err)
				require.Len(t, matches, tc.customResults)
				return
			}
			assertProjectConfigCLIError(t, tc.diagnostic, "run", "eval.yaml")
			require.NoDirExists(t, "results")
			require.NoDirExists(t, "custom-results")
		})
	}
}

func TestProjectConfigAdmissionOutsideRun(t *testing.T) {
	t.Chdir(t.TempDir())
	config := "defaults:\n  unexpected: secret-marker\n"
	writeProjectConfigTestFile(t, ".waza.yaml", config)
	writeProjectConfigTestFile(t, "SKILL.md", "# Test")
	const diagnostic = `.waza.yaml line 2: unknown key "unexpected"`
	workflow := filepath.Join(".github", "workflows", "eval.yml")
	writeProjectConfigTestFile(t, workflow, "existing workflow")
	for _, args := range [][]string{
		{"results", "list"}, {"results", "compare", "first", "second"}, {"check", "."}, {"check", "bogus"},
		{"registry", "search", "test"}, {"quality", "SKILL.md", "--format", "invalid"},
		{"init", "--no-skill"},
	} {
		assertProjectConfigCLIError(t, diagnostic, args...)
	}
	// adversarial reserves exit 2 for unsafe outcomes; config errors use 3.
	assertProjectConfigCLIErrorCode(t, AdversarialExitConfig, diagnostic, "adversarial", "--list-packs")
	var compatErr bytes.Buffer
	_, _, err := execute(&compatErr, []string{"--no-update-check", "--no-telemetry", "run", "--runner-compat", "./eval.yaml"})
	require.Equal(t, ExitError, reportExit(&compatErr, err))
	require.Contains(t, compatErr.String(), "cannot preserve ambient .waza.yaml")
	require.NotContains(t, compatErr.String(), "secret-marker")
	_, _, err = execute(&bytes.Buffer{}, []string{"--no-update-check", "quality", "SKILL.md", "--format", "invalid", "--model", "fixed"})
	require.ErrorContains(t, err, `invalid format "invalid"`)
	_, _, err = execute(&bytes.Buffer{}, []string{"--no-update-check", "adversarial", "--list-packs", "--model", "fixed"})
	require.NoError(t, err)
	for path, want := range map[string]string{".waza.yaml": config, workflow: "existing workflow"} {
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
	var entries []string
	require.NoError(t, filepath.WalkDir(".", func(path string, _ fs.DirEntry, err error) error {
		entries = append(entries, filepath.ToSlash(path))
		return err
	}))
	require.ElementsMatch(t, []string{".", ".github", ".github/workflows", ".github/workflows/eval.yml",
		".waza.yaml", "SKILL.md"}, entries)
}

func TestInitRejectsDanglingProjectConfigSymlinkBeforeScaffolding(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Symlink("missing.yaml", ".waza.yaml"); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	var stderr bytes.Buffer
	_, _, err := execute(&stderr, []string{"--no-update-check", "--no-telemetry", "init", "--no-skill"})
	require.Equal(t, ExitError, reportExit(&stderr, err))
	require.Contains(t, stderr.String(), ".waza.yaml")
	require.Contains(t, stderr.String(), "https://microsoft.github.io/waza/reference/waza-yaml/")
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, ".waza.yaml", entries[0].Name())
}

func TestCheckProjectConfigAdmissionBeforeSkillFallback(t *testing.T) {
	t.Chdir(t.TempDir())
	writeProjectConfigTestFile(t, ".waza.yaml", "paths:\n  skills: plugin/skills\nunexpected: secret-marker\n")
	writeProjectConfigTestFile(t, filepath.Join("plugin", "skills", "demo", "SKILL.md"), "---\nname: demo\ndescription: Demo.\n---\n# Demo\n")
	assertProjectConfigCLIError(t, `.waza.yaml line 3: unknown key "unexpected"`, "check")
}

func assertProjectConfigCLIError(t *testing.T, diagnostic string, args ...string) {
	t.Helper()
	assertProjectConfigCLIErrorCode(t, ExitError, diagnostic, args...)
}

func assertProjectConfigCLIErrorCode(t *testing.T, want int, diagnostic string, args ...string) {
	t.Helper()
	var stderr bytes.Buffer
	cmd, entered, err := execute(&stderr, append([]string{"--no-update-check", "--no-telemetry"}, args...))
	require.Error(t, err)
	code := reportExit(&stderr, err)
	require.Equal(t, want, code)
	require.Contains(t, stderr.String(), diagnostic)
	require.Contains(t, stderr.String(), "https://microsoft.github.io/waza/reference/waza-yaml/")
	require.NotContains(t, stderr.String(), "secret-marker")
	require.True(t, entered)
	require.Equal(t, usagetelemetry.CommandRuntimeError, commandOutcome(err, code, entered))
	require.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode(commandName(cmd), err, entered))
}

func writeProjectConfigTestFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}
