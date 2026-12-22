package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/scaffold"
	"github.com/microsoft/waza/internal/wizard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// ── In-Project Mode Tests ──────────────────────────────────────────────────────

func TestNewCommand_InProjectMode(t *testing.T) {
	// Set up a temp dir with a skills/ directory to trigger in-project mode
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// Verify all expected files exist
	expectedFiles := []string{
		filepath.Join(dir, "skills", "my-skill", "SKILL.md"),
		filepath.Join(dir, "evals", "my-skill", "eval.yaml"),
		filepath.Join(dir, "evals", "my-skill", "tasks", "basic-usage.yaml"),
		filepath.Join(dir, "evals", "my-skill", "tasks", "edge-case.yaml"),
		filepath.Join(dir, "evals", "my-skill", "tasks", "should-not-trigger.yaml"),
		filepath.Join(dir, "evals", "my-skill", "fixtures", "sample.py"),
	}
	for _, f := range expectedFiles {
		assert.FileExists(t, f, "expected file: %s", f)
	}

	// Verify project-level files are NOT created in-project mode
	notExpected := []string{
		filepath.Join(dir, "skills", "my-skill", ".github"),
		filepath.Join(dir, "skills", "my-skill", ".gitignore"),
		filepath.Join(dir, "skills", "my-skill", "README.md"),
		filepath.Join(dir, "evals", "my-skill", ".github"),
		filepath.Join(dir, "evals", "my-skill", ".gitignore"),
		filepath.Join(dir, "evals", "my-skill", "README.md"),
	}
	for _, f := range notExpected {
		assert.NoFileExists(t, f, "should not exist in-project mode: %s", f)
	}

	output := buf.String()
	assert.Contains(t, output, "SKILL.md")
	assert.Contains(t, output, "eval.yaml")
}

func TestNewCommand_InProjectModeCustomFileNaming(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte(`
files:
  evalFile: waza-eval.yaml
  taskGlob: tasks/*.waza-task.yaml
  taskFileSuffix: .waza-task.yaml
`), 0o644))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	evalPath := filepath.Join(dir, "evals", "my-skill", "waza-eval.yaml")
	assert.FileExists(t, evalPath)
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "tasks", "basic-usage.waza-task.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "tasks", "edge-case.waza-task.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "tasks", "should-not-trigger.waza-task.yaml"))
	assert.NoFileExists(t, filepath.Join(dir, "evals", "my-skill", "eval.yaml"))

	data, err := os.ReadFile(evalPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"tasks/*.waza-task.yaml"`)
}

// ── Standalone Mode Tests ──────────────────────────────────────────────────────

func TestNewCommand_StandaloneMode(t *testing.T) {
	// No skills/ directory → standalone mode
	dir := t.TempDir()

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// Verify all expected files — standalone creates everything under {name}/
	expectedFiles := []string{
		filepath.Join(dir, "my-skill", "SKILL.md"),
		filepath.Join(dir, "my-skill", "evals", "eval.yaml"),
		filepath.Join(dir, "my-skill", "evals", "tasks", "basic-usage.yaml"),
		filepath.Join(dir, "my-skill", "evals", "tasks", "edge-case.yaml"),
		filepath.Join(dir, "my-skill", "evals", "tasks", "should-not-trigger.yaml"),
		filepath.Join(dir, "my-skill", "evals", "fixtures", "sample.py"),
		filepath.Join(dir, "my-skill", ".github", "workflows", "eval.yml"),
		filepath.Join(dir, "my-skill", ".gitignore"),
		filepath.Join(dir, "my-skill", "README.md"),
	}
	for _, f := range expectedFiles {
		assert.FileExists(t, f, "expected file: %s", f)
	}

	output := buf.String()
	assert.Contains(t, output, "SKILL.md")
	assert.Contains(t, output, "eval.yml")
	assert.Contains(t, output, "README.md")
}

// ── No-Overwrite Safety Tests ──────────────────────────────────────────────────

func TestNewCommand_NoOverwriteSafety(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// Pre-create SKILL.md with valid frontmatter — this should NOT be overwritten
	skillDir := filepath.Join(dir, "skills", "my-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	customContent := "---\nname: my-skill\ndescription: My custom skill\n---\n\n# My Custom Skill\nDo not overwrite me."
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(customContent), 0o644))

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// SKILL.md should be unchanged (valid frontmatter → preserved)
	data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, customContent, string(data), "valid SKILL.md should not be overwritten")

	// Output should mention ✅ for skipped file
	assert.Contains(t, buf.String(), "✅")
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "eval.yaml"))
}

// ── Idempotent Behavior Tests ──────────────────────────────────────────────────

func TestNewCommand_IdempotentWithExistingSkillMD(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// Pre-create SKILL.md with valid frontmatter
	skillDir := filepath.Join(dir, "skills", "my-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	validSkillMD := "---\nname: my-skill\ndescription: A test skill\n---\n\n# My Skill\n"
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(validSkillMD), 0o644))

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// SKILL.md should be unchanged (idempotent — detected and skipped)
	data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, validSkillMD, string(data), "existing SKILL.md should not be overwritten")

	// Output should mention ✅ for skipped file
	assert.Contains(t, buf.String(), "✅")

	// Eval files should be created
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "eval.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "tasks", "basic-usage.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "fixtures", "sample.py"))
}

func TestNewCommand_IdempotentRunTwice(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// First run
	cmd1 := newNewSkillCommand()
	cmd1.SetOut(&bytes.Buffer{})
	cmd1.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd1.Execute())

	// Second run should succeed (idempotent, skip all existing)
	var buf bytes.Buffer
	cmd2 := newNewSkillCommand()
	cmd2.SetOut(&buf)
	cmd2.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd2.Execute())

	output := buf.String()
	assert.Contains(t, output, "✅")
	assert.Contains(t, output, "Project up to date")
}

// ── SKILL.md Status Variation Tests ────────────────────────────────────────────

func TestNewCommand_EmptySkillMD_NonTTY_OverwritesWithDefaults(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// Pre-create an empty SKILL.md (0 bytes)
	skillDir := filepath.Join(dir, "skills", "my-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte{}, 0o644))

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// SKILL.md should be overwritten with default content (not empty anymore)
	data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)
	content := string(data)
	assert.NotEmpty(t, content, "empty SKILL.md should be overwritten with defaults")
	assert.Contains(t, content, "name: my-skill", "overwritten SKILL.md should have valid frontmatter")
	assert.NotContains(t, content, "type:", "new SKILL.md frontmatter should not include nonstandard type metadata")

	// Warning should appear in output
	output := buf.String()
	assert.Contains(t, output, "empty or malformed")
	assert.Contains(t, output, "➕")

	// Other eval files should still be created
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "eval.yaml"))
}

func TestNewCommand_MalformedSkillMD_NonTTY_OverwritesWithDefaults(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// Pre-create a SKILL.md with invalid content (no frontmatter)
	skillDir := filepath.Join(dir, "skills", "my-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("just some text, no frontmatter"), 0o644))

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// SKILL.md should be overwritten
	data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)
	content := string(data)
	assert.Contains(t, content, "name: my-skill", "malformed SKILL.md should be overwritten")
	assert.NotContains(t, content, "type:", "new SKILL.md frontmatter should not include nonstandard type metadata")

	// Warning should appear
	assert.Contains(t, buf.String(), "empty or malformed")
}

func TestNewCommand_ValidSkillMD_NonTTY_SkipsToInventory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// Pre-create a valid SKILL.md
	skillDir := filepath.Join(dir, "skills", "my-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	validContent := "---\nname: my-skill\ndescription: A valid skill\n---\n\n# My Skill\n"
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(validContent), 0o644))

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// SKILL.md should NOT be changed
	data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, validContent, string(data), "valid SKILL.md should not be modified")

	// Output should show "Checking" header (not "Scaffolding") and ✓ for SKILL.md
	output := buf.String()
	assert.Contains(t, output, "Checking skill")
	assert.NotContains(t, output, "empty or malformed")

	// Eval files should be created
	assert.FileExists(t, filepath.Join(dir, "evals", "my-skill", "eval.yaml"))
}

func TestNewCommand_NoSkillMD_NonTTY_CreatesEverything(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// SKILL.md should be created with default content
	data, err := os.ReadFile(filepath.Join(dir, "skills", "my-skill", "SKILL.md"))
	require.NoError(t, err)
	content := string(data)
	assert.Contains(t, content, "name: my-skill")
	assert.NotContains(t, content, "type:", "new SKILL.md frontmatter should not include nonstandard type metadata")

	// Output should show "Scaffolding" header
	output := buf.String()
	assert.Contains(t, output, "Scaffolding skill")
	assert.Contains(t, output, "Skill created")
}

func TestNewCommand_EmptySkillMD_EvalFilesPreExist(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// Pre-create empty SKILL.md AND some eval files
	skillDir := filepath.Join(dir, "skills", "my-skill")
	evalDir := filepath.Join(dir, "evals", "my-skill")
	tasksDir := filepath.Join(evalDir, "tasks")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.MkdirAll(tasksDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte{}, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(evalDir, "eval.yaml"), []byte("existing eval"), 0o644))

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	// SKILL.md should be overwritten
	data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "name: my-skill")

	// eval.yaml should NOT be overwritten (it's not marked for overwrite)
	evalData, err := os.ReadFile(filepath.Join(evalDir, "eval.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "existing eval", string(evalData), "eval.yaml should not be overwritten")

	// Output should show ➕ for repaired SKILL.md, ✅ for existing eval.yaml
	output := buf.String()
	assert.Contains(t, output, "➕")
}

// ── Name Validation Tests ──────────────────────────────────────────────────────

func TestNewCommand_NameValidation(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantError bool
		errorMsg  string
	}{
		{
			name:      "valid kebab-case name",
			args:      []string{"my-skill"},
			wantError: false,
		},
		{
			name:      "valid simple name",
			args:      []string{"skill"},
			wantError: false,
		},
		{
			name:      "no argument",
			args:      []string{},
			wantError: true,
		},
		{
			name:      "path traversal with dots",
			args:      []string{"../evil"},
			wantError: true,
			errorMsg:  "invalid path characters",
		},
		{
			name:      "path traversal with forward slash",
			args:      []string{"a/b"},
			wantError: true,
			errorMsg:  "invalid path characters",
		},
		{
			name:      "path traversal with backslash",
			args:      []string{"a\\b"},
			wantError: true,
			errorMsg:  "invalid path characters",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			origDir, err := os.Getwd()
			require.NoError(t, err)
			require.NoError(t, os.Chdir(dir))
			t.Cleanup(func() { _ = os.Chdir(origDir) })

			cmd := newNewSkillCommand()
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(tc.args)
			err = cmd.Execute()

			if tc.wantError {
				assert.Error(t, err)
				if tc.errorMsg != "" {
					assert.Contains(t, err.Error(), tc.errorMsg)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// ── Content Validation Tests ───────────────────────────────────────────────────

func TestNewCommand_EvalYAMLContent(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"code-analyzer"})
	require.NoError(t, cmd.Execute())

	data, err := os.ReadFile(filepath.Join(dir, "evals", "code-analyzer", "eval.yaml"))
	require.NoError(t, err)
	content := string(data)

	// Verify skill name is embedded correctly
	assert.Contains(t, content, "name: code-analyzer-eval")
	assert.Contains(t, content, "skill: code-analyzer")

	assert.Contains(t, content, "type: code")
	assert.NotContains(t, content, "relevant_content")
	assert.NotContains(t, content, "type: behavior")

	// Verify default engine is copilot-sdk (not mock)
	assert.Contains(t, content, "executor: copilot-sdk")
	assert.NotContains(t, content, "executor: mock")

	// Verify task glob
	assert.Contains(t, content, `"tasks/*.yaml"`)
}

func TestNewCommand_WazaYAMLDefaults(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	// Write .waza.yaml with custom defaults
	wazaConfig := "defaults:\n  engine: mock\n  model: claude-sonnet\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte(wazaConfig), 0o644))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	defer os.Chdir(origDir) //nolint:errcheck // best-effort cleanup

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	data, err := os.ReadFile(filepath.Join(dir, "evals", "my-skill", "eval.yaml"))
	require.NoError(t, err)
	content := string(data)

	// Verify .waza.yaml defaults were applied
	assert.Contains(t, content, "executor: mock")
	assert.Contains(t, content, "model: claude-sonnet")
}

func TestNewCommand_FreshScaffoldPassesUnderMock(t *testing.T) {
	t.Cleanup(resetRunGlobals)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte("defaults:\n  engine: mock\n  model: test\n"), 0o644))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	newCmd := newNewSkillCommand()
	newCmd.SetOut(&bytes.Buffer{})
	newCmd.SetArgs([]string{"demo-skill"})
	require.NoError(t, newCmd.Execute())

	results := filepath.Join(dir, "results.json")
	runCmd := newRunCommand()
	runCmd.SetArgs([]string{filepath.Join(dir, "evals", "demo-skill", "eval.yaml"), "--output", results})
	runCmd.SetOut(io.Discard)
	runCmd.SetErr(io.Discard)
	runErr := runCmd.Execute()

	data, err := os.ReadFile(results)
	require.NoError(t, err)
	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &outcome))
	require.Len(t, outcome.TestOutcomes, 3)
	for _, task := range outcome.TestOutcomes {
		assert.Equal(t, models.StatusPassed, task.Status, task.DisplayName)
	}
	require.NoError(t, runErr)

	report, err := buildCoverageReport(dir, nil)
	require.NoError(t, err)
	require.Len(t, report.Skills, 1)
	assert.Equal(t, []string{"code", "text"}, report.Skills[0].Graders)
	assert.Equal(t, "✅ Full", report.Skills[0].Coverage)
}

func TestNewCommand_SkillMDContent(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"code-analyzer"})
	require.NoError(t, cmd.Execute())

	data, err := os.ReadFile(filepath.Join(dir, "skills", "code-analyzer", "SKILL.md"))
	require.NoError(t, err)
	content := string(data)

	// Verify frontmatter has correct name
	assert.Contains(t, content, "name: code-analyzer")
	// Verify title case heading
	assert.Contains(t, content, "# Code Analyzer")
	// Verify USE FOR / DO NOT USE FOR scaffold
	assert.Contains(t, content, "USE FOR:")
	assert.Contains(t, content, "DO NOT USE FOR:")
}

func TestNewCommand_TaskFileIDs(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	tasksDir := filepath.Join(dir, "evals", "my-skill", "tasks")

	tests := []struct {
		file string
		id   string
	}{
		{"basic-usage.yaml", "id: basic-usage-001"},
		{"edge-case.yaml", "id: edge-case-001"},
		{"should-not-trigger.yaml", "id: should-not-trigger-001"},
	}

	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(tasksDir, tc.file))
			require.NoError(t, err)
			assert.Contains(t, string(data), tc.id)
		})
	}
}

// ── Interactive Flag Tests ─────────────────────────────────────────────────────

func TestNewCommand_InteractiveFlagRemoved(t *testing.T) {
	// Verify --interactive flag is no longer accepted
	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--interactive", "test-skill"})
	err := cmd.Execute()
	assert.Error(t, err, "--interactive flag should no longer be accepted")
}

// ── Template Flag Tests ────────────────────────────────────────────────────────

func TestNewCommand_TemplateFlagNote(t *testing.T) {
	dir := t.TempDir()

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--template", "fancy", "my-skill"})
	require.NoError(t, cmd.Execute())

	assert.Contains(t, buf.String(), "template packs coming soon")
}

// ── Root Command Registration Test ─────────────────────────────────────────────

func TestRootCommand_HasNewSubcommand(t *testing.T) {
	root := newRootCommand()
	found := false
	for _, c := range root.Commands() {
		if c.Name() == "new" {
			found = true
			break
		}
	}
	assert.True(t, found, "root command should have 'new' subcommand")
}

// ── CI Workflow Content (Standalone Only) ──────────────────────────────────────

func TestNewCommand_StandaloneCIWorkflowContent(t *testing.T) {
	dir := t.TempDir()

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"code-analyzer"})
	require.NoError(t, cmd.Execute())

	data, err := os.ReadFile(filepath.Join(dir, "code-analyzer", ".github", "workflows", "eval.yml"))
	require.NoError(t, err)
	content := string(data)

	assert.Contains(t, content, "name: Validate and Evaluate Skills")
	assert.Contains(t, content, "Offline configuration inventory (not an evaluation)")
	assert.Contains(t, content, "WAZA_VERSION: '0.42.9'")
	assert.NotContains(t, content, "/main/")
	assert.Contains(t, content, "waza run")
}

func TestNewCommand_StandaloneGitignoreContent(t *testing.T) {
	dir := t.TempDir()

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	data, err := os.ReadFile(filepath.Join(dir, "my-skill", ".gitignore"))
	require.NoError(t, err)
	content := string(data)

	assert.Contains(t, content, "results.json")
	assert.Contains(t, content, ".waza-cache/")
}

func TestNewCommand_StandaloneReadmeContent(t *testing.T) {
	dir := t.TempDir()

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	data, err := os.ReadFile(filepath.Join(dir, "my-skill", "README.md"))
	require.NoError(t, err)
	content := string(data)

	assert.Contains(t, content, "# My Skill")
	assert.Contains(t, content, "waza run")
}

// ── Fixture Content Test ───────────────────────────────────────────────────────

func TestNewCommand_FixtureContent(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	cmd := newNewSkillCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"my-skill"})
	require.NoError(t, cmd.Execute())

	data, err := os.ReadFile(filepath.Join(dir, "evals", "my-skill", "fixtures", "sample.py"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "def hello(name):")
}

// ── Title Case Helper Test ─────────────────────────────────────────────────────

func TestTitleCase(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"my-skill", "My Skill"},
		{"code-analyzer", "Code Analyzer"},
		{"skill", "Skill"},
		{"a-b-c", "A B C"},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			assert.Equal(t, tc.want, scaffold.TitleCase(tc.input))
		})
	}
}

// ── Output Dir Flag Tests ──────────────────────────────────────────────────────

func TestNewCommand_OutputDirFlag(t *testing.T) {
	dir := t.TempDir()
	outDir := filepath.Join(dir, "output")

	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	var buf bytes.Buffer
	cmd := newNewSkillCommand()
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"my-skill", "--output-dir", outDir})
	require.NoError(t, cmd.Execute())

	// Files should be created inside outDir (standalone mode since no skills/)
	assert.FileExists(t, filepath.Join(outDir, "my-skill", "SKILL.md"))
	assert.FileExists(t, filepath.Join(outDir, "my-skill", "evals", "eval.yaml"))
	assert.FileExists(t, filepath.Join(outDir, "my-skill", "evals", "tasks", "basic-usage.yaml"))
}

func TestNewCommand_OutputDirAncestorWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name          string
		outputDir     string
		explicit      bool
		targetProject bool
	}{
		{name: "absolute new directory", outputDir: "absolute", explicit: true},
		{name: "relative new directory", outputDir: "output", explicit: true},
		{name: "explicit current directory", outputDir: ".", explicit: true},
		{name: "explicit empty directory", explicit: true},
		{name: "explicit target workspace", outputDir: "output", explicit: true, targetProject: true},
		{name: "implicit ancestor workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			ancestorSkill := filepath.Join(parent, "skills", "existing-skill", "SKILL.md")
			require.NoError(t, os.MkdirAll(filepath.Dir(ancestorSkill), 0o755))
			const existing = "existing ancestor skill must stay unchanged"
			require.NoError(t, os.WriteFile(ancestorSkill, []byte(existing), 0o644))
			child := filepath.Join(parent, "child")
			require.NoError(t, os.Mkdir(child, 0o755))
			t.Chdir(child)

			outputDir := tc.outputDir
			if outputDir == "absolute" {
				outputDir = filepath.Join(child, "output")
			}
			target := child
			if outputDir != "" {
				target = filepath.Join(child, outputDir)
				if filepath.IsAbs(outputDir) {
					target = outputDir
				}
			}
			if tc.targetProject {
				require.NoError(t, os.MkdirAll(filepath.Join(target, "skills"), 0o755))
			}

			cmd := newNewSkillCommand()
			cmd.SetIn(strings.NewReader(""))
			cmd.SetOut(&bytes.Buffer{})
			args := []string{"my-skill"}
			if tc.explicit {
				args = append(args, "--output-dir", outputDir)
			}
			cmd.SetArgs(args)
			require.NoError(t, cmd.Execute())
			cwd, err := os.Getwd()
			require.NoError(t, err)
			assert.Equal(t, child, cwd, "working directory must be restored")

			skillDir := filepath.Join(target, "my-skill")
			evalDir := filepath.Join(skillDir, "evals")
			if tc.targetProject || !tc.explicit {
				root := target
				if !tc.explicit {
					root = parent
				}
				skillDir = filepath.Join(root, "skills", "my-skill")
				evalDir = filepath.Join(root, "evals", "my-skill")
			}
			for _, path := range []string{
				filepath.Join(skillDir, "SKILL.md"),
				filepath.Join(evalDir, "eval.yaml"),
				filepath.Join(evalDir, "tasks", "basic-usage.yaml"),
				filepath.Join(evalDir, "tasks", "edge-case.yaml"),
				filepath.Join(evalDir, "tasks", "should-not-trigger.yaml"),
				filepath.Join(evalDir, "fixtures", "sample.py"),
			} {
				assert.FileExists(t, path)
			}
			if tc.explicit {
				assert.NoDirExists(t, filepath.Join(parent, "evals"))
				entries, err := os.ReadDir(filepath.Join(parent, "skills"))
				require.NoError(t, err)
				require.Len(t, entries, 1, "explicit output must not create ancestor skills")
			}
			data, err := os.ReadFile(ancestorSkill)
			require.NoError(t, err)
			assert.Equal(t, existing, string(data))
			if tc.explicit && !tc.targetProject {
				assert.FileExists(t, filepath.Join(skillDir, ".github", "workflows", "eval.yml"))
				assert.FileExists(t, filepath.Join(skillDir, ".gitignore"))
				assert.FileExists(t, filepath.Join(skillDir, "README.md"))
			}
		})
	}
}

func TestExtensionExamplesUseSupportedCommands(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "extension.yaml"))
	require.NoError(t, err)
	var manifest struct {
		Examples []struct {
			Name  string `yaml:"name"`
			Usage string `yaml:"usage"`
		} `yaml:"examples"`
	}
	require.NoError(t, yaml.Unmarshal(data, &manifest))
	require.NotEmpty(t, manifest.Examples)
	for _, example := range manifest.Examples {
		t.Run(example.Name, func(t *testing.T) {
			argv := strings.Fields(example.Usage)
			require.GreaterOrEqual(t, len(argv), 3)
			require.Equal(t, []string{"azd", "waza"}, argv[:2])
			cmd, args, err := newRootCommand().Find(argv[2:])
			require.NoError(t, err, "extension example must name a supported command")
			require.True(t, cmd.Runnable(), "extension example must name a runnable command")
			require.NoError(t, cmd.ParseFlags(args), "extension example must use supported flags")
			require.NoError(t, cmd.ValidateArgs(cmd.Flags().Args()), "extension example must use supported arguments")
		})
	}
}

func TestNewCommand_RejectsNonSpecNames(t *testing.T) {
	for _, name := range []string{"Bad Name!", "My-Skill", "my_skill", "-skill", "a--b", strings.Repeat("a", 65)} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())

			cmd := newNewSkillCommand()
			cmd.SetIn(strings.NewReader(""))
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetArgs([]string{"--", name})
			require.ErrorContains(t, cmd.Execute(), "Name violates spec rules")
			assert.NoDirExists(t, name)
		})
	}
}

func TestNewCommand_ExistingSkillWithNonSpecName(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "My_Skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "My_Skill", "SKILL.md"),
		[]byte("---\nname: My_Skill\ndescription: An existing skill.\n---\n\n# My Skill\n"), 0o644))

	cmd := newNewSkillCommand()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"My_Skill"})
	require.NoError(t, cmd.Execute())
	assert.FileExists(t, filepath.Join(dir, "evals", "My_Skill", "eval.yaml"))
}

func TestNewCommand_RejectsNonSpecNameBeforeCreatingOutputDir(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "new-out")

	cmd := newNewSkillCommand()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"My_Skill", "--output-dir", outDir})
	require.ErrorContains(t, cmd.Execute(), "Name violates spec rules")
	assert.NoDirExists(t, outDir)
}

func TestNewCommand_ExistingSkillWithNonSpecNameInOutputDir(t *testing.T) {
	outDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(outDir, "skills", "My_Skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outDir, "skills", "My_Skill", "SKILL.md"),
		[]byte("---\nname: My_Skill\ndescription: An existing skill.\n---\n\n# My Skill\n"), 0o644))

	cmd := newNewSkillCommand()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"My_Skill", "--output-dir", outDir})
	require.NoError(t, cmd.Execute())
	assert.FileExists(t, filepath.Join(outDir, "evals", "My_Skill", "eval.yaml"))
}
func TestNewSkillWizard_ValidatesEnteredName(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "My_Skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "My_Skill", "SKILL.md"),
		[]byte("---\nname: My_Skill\ndescription: An existing skill.\n---\n"), 0o644))

	for _, tc := range []struct {
		names []string
		want  string
	}{
		{[]string{"My_Skill"}, "My_Skill"},
		{[]string{"Bad_Name", "my-skill"}, "my-skill"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			out := &bytes.Buffer{}
			// The accessible form reads one line per prompt, so feed them one at a time.
			in, w := io.Pipe()
			go func() {
				defer w.Close() //nolint:errcheck // io.PipeWriter.Close always returns nil
				for _, line := range append(tc.names, "A description.", "", "") {
					w.Write([]byte(line + "\n")) //nolint:errcheck // the wizard may stop reading early
					time.Sleep(50 * time.Millisecond)
				}
			}()
			spec, err := wizard.RunSkillWizard(in, out, "", newSkillNameValidator(dir, true))
			require.NoError(t, err)
			assert.Equal(t, tc.want, spec.Name)
		})
	}
}
