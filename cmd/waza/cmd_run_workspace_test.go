package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/workspace"
)

func TestRunCommand_WorkspaceDetection_SingleSkill(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	// Create a skill directory with SKILL.md and eval.yaml
	skillContent := "---\nname: ws-run-skill\ndescription: \"test\"\n---\n# Body\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skillContent), 0o644))

	taskDir := filepath.Join(dir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	task := "id: t1\nname: Task One\ninputs:\n  prompt: \"test\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: ws-run-eval
skill: ws-run-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(spec), 0o644))

	t.Chdir(dir)

	cmd := newRunCommand()
	cmd.SetArgs(nil) // no args — workspace detection
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err, "workspace detection should find eval.yaml and run it")
}

func TestRunCommand_WorkspaceDetection_BySkillName(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	skillsDir := filepath.Join(dir, "skills", "my-skill")
	require.NoError(t, os.MkdirAll(skillsDir, 0o755))

	skillContent := "---\nname: my-skill\ndescription: \"test\"\n---\n# Body\n"
	require.NoError(t, os.WriteFile(filepath.Join(skillsDir, "SKILL.md"), []byte(skillContent), 0o644))

	taskDir := filepath.Join(skillsDir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	task := "id: t1\nname: Task One\ninputs:\n  prompt: \"test\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: my-eval
skill: my-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`
	require.NoError(t, os.WriteFile(filepath.Join(skillsDir, "eval.yaml"), []byte(spec), 0o644))

	t.Chdir(dir)

	cmd := newRunCommand()
	cmd.SetArgs([]string{"my-skill"}) // skill name, not a path
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err, "should find eval.yaml for the named skill")
}

func TestRunCommand_WorkspaceDetection_APMInstalledSkill(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	sourceDir := filepath.Join(dir, "skills", "my-skill")
	compiledDir := filepath.Join(sourceDir, ".apm", "skills", "my-skill")
	require.NoError(t, os.MkdirAll(compiledDir, 0o755))

	skillContent := "---\nname: my-skill\ndescription: \"test\"\n---\n# Body\n"
	require.NoError(t, os.WriteFile(filepath.Join(compiledDir, "SKILL.md"), []byte(skillContent), 0o644))

	taskDir := filepath.Join(sourceDir, "tasks")
	require.NoError(t, os.MkdirAll(taskDir, 0o755))
	task := "id: t1\nname: Task One\ninputs:\n  prompt: \"test\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task.yaml"), []byte(task), 0o644))

	spec := `name: apm-eval
skill: my-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: test-model
tasks:
  - "tasks/*.yaml"
`
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "eval.yaml"), []byte(spec), 0o644))

	t.Chdir(dir)

	cmd := newRunCommand()
	cmd.SetArgs(nil) // no args — workspace detection
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err, "workspace detection should find APM-installed skill eval.yaml")
}

func TestRunCommand_ExplicitPath_BackwardCompat(t *testing.T) {
	resetRunGlobals()

	specPath := createTestSpec(t, "mock")

	cmd := newRunCommand()
	cmd.SetArgs([]string{specPath})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	assert.NoError(t, err, "explicit path should still work")
}

func TestRunCommand_NoArgsNoWorkspace_Errors(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	t.Chdir(dir)

	cmd := newRunCommand()
	cmd.SetArgs(nil)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no eval.yaml specified")
}

func TestResolveSpecPaths_ExplicitEvalYaml(t *testing.T) {
	paths, err := resolveSpecPaths([]string{"some/eval.yaml"})
	require.NoError(t, err)
	require.Len(t, paths, 1)
	assert.Equal(t, "some/eval.yaml", paths[0].evalSpecPath)
}

func TestResolveSpecPaths_MultiSkill(t *testing.T) {
	resetRunGlobals()

	dir := t.TempDir()
	skillsDir := filepath.Join(dir, "skills")

	for _, name := range []string{"alpha", "beta"} {
		skillDir := filepath.Join(skillsDir, name)
		require.NoError(t, os.MkdirAll(skillDir, 0o755))
		content := "---\nname: " + name + "\ndescription: \"test\"\n---\n# Body\n"
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, "eval.yaml"), []byte("name: "+name+"\n"), 0o644))
	}
	t.Chdir(dir)

	paths, err := resolveSpecPaths(nil)
	require.NoError(t, err)
	assert.Len(t, paths, 2)
}

func TestCollectWorkspaceSpecPathsCodesOnlyEvalAbsence(t *testing.T) {
	skills := []workspace.SkillInfo{{Name: "alpha"}, {Name: "beta"}}
	absent := func(si *workspace.SkillInfo) (string, error) {
		return "", fmt.Errorf("%w for skill %q", errNoWorkspaceEval, si.Name)
	}
	ioFailure := func(si *workspace.SkillInfo) (string, error) {
		if si.Name == "beta" {
			return "", &fs.PathError{Op: "stat", Path: "eval.yaml", Err: errors.New("input/output error")}
		}
		return absent(si)
	}
	for name, tc := range map[string]struct {
		skills  []workspace.SkillInfo
		resolve func(*workspace.SkillInfo) (string, error)
		want    usagetelemetry.ErrorCode
	}{
		"single skill absent":     {skills[:1], absent, usagetelemetry.ErrorRunWorkspaceNoEval},
		"single skill io failure": {skills[1:], ioFailure, usagetelemetry.NoErrorCode},
		"every skill absent":      {skills, absent, usagetelemetry.ErrorRunWorkspaceNoEval},
		"one lookup io failure":   {skills, ioFailure, usagetelemetry.NoErrorCode},
		"absence joined with io": {skills[:1], func(si *workspace.SkillInfo) (string, error) {
			_, absence := absent(si)
			_, io := ioFailure(&skills[1])
			return "", errors.Join(absence, io)
		}, usagetelemetry.NoErrorCode},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := collectWorkspaceSpecPaths(tc.skills, tc.resolve)
			require.Error(t, err)
			require.Equal(t, tc.want, classifyRunError(err))
		})
	}
}

func TestResolveSpecPathsSingleSkillWithoutEvalIsCoded(t *testing.T) {
	resetRunGlobals()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: lone\ndescription: \"test\"\n---\n# Body\n"), 0o644))
	t.Chdir(dir)

	_, err := resolveSpecPaths(nil)
	require.EqualError(t, err, `no eval file found for skill "lone"`)
	require.Equal(t, usagetelemetry.ErrorRunWorkspaceNoEval, classifyRunError(err))
}

func TestResolveSpecPathsNamedSkillWithoutEvalIsCoded(t *testing.T) {
	resetRunGlobals()
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "skills", "named")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: named\ndescription: \"test\"\n---\n# Body\n"), 0o644))
	t.Chdir(dir)

	_, err := resolveSpecPaths([]string{"named"})
	require.EqualError(t, err, `no eval file found for skill "named"`)
	require.Equal(t, usagetelemetry.ErrorRunWorkspaceNoEval, classifyRunError(err))
}
