package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvalNewCommand_GeneratesScaffoldFromSkill(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "deploy-assistant"), 0o755))

	skillMD := `---
name: deploy-assistant
description: |
  USE FOR: "deploy web applications", "roll back releases"
  DO NOT USE FOR: "write a poem"
---
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "deploy-assistant", "SKILL.md"), []byte(skillMD), 0o644))

	t.Chdir(dir)

	var out bytes.Buffer
	root := newRootCommand()
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"new", "eval", "deploy-assistant"})
	require.NoError(t, root.Execute())

	evalPath := filepath.Join(dir, "evals", "deploy-assistant", "eval.yaml")
	assert.FileExists(t, evalPath)
	assert.FileExists(t, filepath.Join(dir, "evals", "deploy-assistant", "tasks", "positive-trigger-1.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "deploy-assistant", "tasks", "positive-trigger-2.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "deploy-assistant", "tasks", "negative-trigger-1.yaml"))

	evalData, err := os.ReadFile(evalPath)
	require.NoError(t, err)
	assert.Contains(t, string(evalData), "name: deploy-assistant-eval")
	assert.Contains(t, string(evalData), "type: behavior")
	assert.Contains(t, string(evalData), "max_tokens: 1200")
	require.Empty(t, validation.ValidateEvalBytes(evalData))
	spec, err := models.LoadEvalSpec(evalPath)
	require.NoError(t, err)
	require.Equal(t, "auto", spec.Config.ModelID)

	positiveData, err := os.ReadFile(filepath.Join(dir, "evals", "deploy-assistant", "tasks", "positive-trigger-1.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(positiveData), "contains:")
	assert.Contains(t, string(positiveData), "deploy")
	require.Empty(t, validation.ValidateTaskBytes(positiveData))

	negativeData, err := os.ReadFile(filepath.Join(dir, "evals", "deploy-assistant", "tasks", "negative-trigger-1.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(negativeData), "not_contains:")
	assert.Contains(t, string(negativeData), "should_trigger: false")
	require.Empty(t, validation.ValidateTaskBytes(negativeData))
}

func TestEvalNewCommand_CustomOutputPath(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "my-skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "my-skill", "SKILL.md"), []byte(`---
name: my-skill
description: |
  USE FOR: "analyze logs"
  DO NOT USE FOR: "plan a vacation"
---
`), 0o644))

	t.Chdir(dir)

	customEvalPath := filepath.Join("custom", "evals", "my-skill", "eval.yaml")

	root := newRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"new", "eval", "my-skill", "--output", customEvalPath})
	require.NoError(t, root.Execute())

	assert.FileExists(t, filepath.Join(dir, customEvalPath))
	assert.FileExists(t, filepath.Join(dir, "custom", "evals", "my-skill", "tasks", "positive-trigger-1.yaml"))
}

func TestEvalNewCommand_MissingSkillMDError(t *testing.T) {
	dir := t.TempDir()

	t.Chdir(dir)

	root := newRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"new", "eval", "missing-skill"})
	err := root.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SKILL.md not found")
}

func TestNewCommand_HasEvalSubcommand(t *testing.T) {
	root := newRootCommand()
	found := false
	for _, c := range root.Commands() {
		if c.Name() == "new" {
			for _, sub := range c.Commands() {
				if sub.Name() == "eval" {
					found = true
				}
			}
		}
	}
	assert.True(t, found, "'new' command should have 'eval' subcommand")
}

func TestEvalNewCommand_RespectsCustomSkillsDirFromConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte("paths:\n  skills: custom-skills/\ndefaults:\n  model: custom-model\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "custom-skills", "deploy-assistant"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "custom-skills", "deploy-assistant", "SKILL.md"), []byte(`---
name: deploy-assistant
description: |
  USE FOR: "deploy web applications"
  DO NOT USE FOR: "write a poem"
---
`), 0o644))

	t.Chdir(dir)

	root := newRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"new", "eval", "deploy-assistant"})
	require.NoError(t, root.Execute())

	evalPath := filepath.Join(dir, "evals", "deploy-assistant", "eval.yaml")
	assert.FileExists(t, evalPath)
	spec, err := models.LoadEvalSpec(evalPath)
	require.NoError(t, err)
	require.Equal(t, "custom-model", spec.Config.ModelID)
}

func TestEvalNewCommand_RespectsCustomFileNamingFromConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte(`
files:
  evalFile: waza-eval.yaml
  taskGlob: tasks/*.waza-task.yaml
  taskFileSuffix: .waza-task.yaml
`), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "deploy-assistant"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "deploy-assistant", "SKILL.md"), []byte(`---
name: deploy-assistant
description: |
  USE FOR: "deploy web applications"
  DO NOT USE FOR: "write a poem"
---
`), 0o644))

	t.Chdir(dir)

	root := newRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"new", "eval", "deploy-assistant"})
	require.NoError(t, root.Execute())

	evalPath := filepath.Join(dir, "evals", "deploy-assistant", "waza-eval.yaml")
	assert.FileExists(t, evalPath)
	assert.FileExists(t, filepath.Join(dir, "evals", "deploy-assistant", "tasks", "positive-trigger-1.waza-task.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "deploy-assistant", "tasks", "positive-trigger-2.waza-task.yaml"))
	assert.FileExists(t, filepath.Join(dir, "evals", "deploy-assistant", "tasks", "negative-trigger-1.waza-task.yaml"))

	evalData, err := os.ReadFile(evalPath)
	require.NoError(t, err)
	assert.Contains(t, string(evalData), `"tasks/*.waza-task.yaml"`)
}

func setupEvalScaffoldSkill(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "demo"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "demo", "SKILL.md"),
		[]byte("---\nname: demo\ndescription: |\n  USE FOR: \"demo work\"\n---\n"), 0o644))
	t.Chdir(dir)
	return filepath.Join(dir, "evals", "demo")
}

func runEvalNew(t *testing.T) error {
	t.Helper()
	root := newRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"new", "eval", "demo"})
	return root.Execute()
}

func injectScaffoldCreator(t *testing.T, create func(*os.Root, string, string, string) (*os.File, error)) {
	t.Helper()
	original := createScaffoldFile
	createScaffoldFile = create
	t.Cleanup(func() { createScaffoldFile = original })
}

func TestEvalNewCommand_CompetingLeafIsNotOverwritten(t *testing.T) {
	evalDir := setupEvalScaffoldSkill(t)
	competitor := []byte("competing writer\n")
	injectScaffoldCreator(t, func(parent *os.Root, name, path, contents string) (*os.File, error) {
		if name == "positive-trigger-2.yaml" {
			require.NoError(t, parent.WriteFile(name, competitor, 0o644))
		}
		return writeScenarioFileAt(parent, name, path, contents)
	})

	err := runEvalNew(t)
	require.ErrorContains(t, err, "refusing to overwrite existing file")
	got, readErr := os.ReadFile(filepath.Join(evalDir, "tasks", "positive-trigger-2.yaml"))
	require.NoError(t, readErr)
	require.Equal(t, competitor, got)
	for _, owned := range []string{"eval.yaml", filepath.Join("tasks", "negative-trigger-1.yaml"), filepath.Join("tasks", "positive-trigger-1.yaml")} {
		require.NoFileExists(t, filepath.Join(evalDir, owned), "files this call created must be rolled back")
	}
}

func TestEvalNewCommand_RollbackRetainsReplacedFile(t *testing.T) {
	evalDir := setupEvalScaffoldSkill(t)
	replacement := []byte("replaced by another writer\n")
	writeFailed := errors.New("injected write failure")
	injectScaffoldCreator(t, func(parent *os.Root, name, path, contents string) (*os.File, error) {
		if name == "positive-trigger-2.yaml" {
			evalYAML := filepath.Join(evalDir, "eval.yaml")
			require.NoError(t, os.Remove(evalYAML))
			require.NoError(t, os.WriteFile(evalYAML, replacement, 0o644))
			return nil, writeFailed
		}
		return writeScenarioFileAt(parent, name, path, contents)
	})

	err := runEvalNew(t)
	require.ErrorIs(t, err, writeFailed)
	require.ErrorContains(t, err, "refusing scaffold rollback of replaced file")
	got, readErr := os.ReadFile(filepath.Join(evalDir, "eval.yaml"))
	require.NoError(t, readErr)
	require.Equal(t, replacement, got)
	require.NoFileExists(t, filepath.Join(evalDir, "tasks", "positive-trigger-1.yaml"))
}

func TestEvalNewCommand_DanglingLeafLinkIsExisting(t *testing.T) {
	evalDir := setupEvalScaffoldSkill(t)
	tasksDir := filepath.Join(evalDir, "tasks")
	require.NoError(t, os.MkdirAll(tasksDir, 0o755))
	target := filepath.Join(t.TempDir(), "outside.yaml")
	link := filepath.Join(tasksDir, "negative-trigger-1.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	require.ErrorContains(t, runEvalNew(t), "refusing to overwrite existing file")
	require.NoFileExists(t, target)
	require.NoFileExists(t, filepath.Join(evalDir, "eval.yaml"))
}
