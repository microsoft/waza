package scaffold

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/validation"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
		errMsg  string
	}{
		{"valid kebab-case", "my-skill", false, ""},
		{"valid simple", "skill", false, ""},
		{"empty", "", true, "must not be empty"},
		{"path traversal dots", "../evil", true, "invalid path characters"},
		{"forward slash", "a/b", true, "invalid path characters"},
		{"backslash", "a\\b", true, "invalid path characters"},
		{"traversal masked by clean", "a/..", true, "invalid path characters"},
		{"nested traversal", "a/../b", true, "invalid path characters"},
		{"dot only", ".", true, "invalid path characters"},
		{"double dot embedded", "foo..bar", true, "invalid path characters"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateName(tc.input)
			if tc.wantErr {
				assert.Error(t, err)
				if tc.errMsg != "" {
					assert.Contains(t, err.Error(), tc.errMsg)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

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
			assert.Equal(t, tc.want, TitleCase(tc.input))
		})
	}
}

func TestEvalYAML(t *testing.T) {
	content := EvalYAML("code-analyzer", "copilot-sdk", "claude-sonnet-4.6")

	assert.Contains(t, content, "name: code-analyzer-eval")
	assert.Contains(t, content, "skill: code-analyzer")
	assert.Contains(t, content, `schemaVersion: "1.0"`)
	assert.Contains(t, content, "executor: copilot-sdk")
	assert.Contains(t, content, "model: claude-sonnet-4.6")
	assert.Contains(t, content, "type: code")
	assert.NotContains(t, content, "relevant_content")
	assert.Contains(t, content, `"tasks/*.yaml"`)
}

func TestEvalYAML_CustomEngine(t *testing.T) {
	content := EvalYAML("my-skill", "mock", "gpt-4o")

	assert.Contains(t, content, "executor: mock")
	assert.Contains(t, content, "model: gpt-4o")
}

func TestEvalYAMLWithTaskGlob(t *testing.T) {
	content := EvalYAMLWithTaskGlob("my-skill", "mock", "gpt-4o", "tasks/*.waza-task.yaml")

	assert.Contains(t, content, `"tasks/*.waza-task.yaml"`)
}

func TestTaskFiles(t *testing.T) {
	tasks := TaskFiles("my-skill")

	assert.Contains(t, tasks, "basic-usage.yaml")
	assert.Contains(t, tasks, "edge-case.yaml")
	assert.Contains(t, tasks, "should-not-trigger.yaml")
	assert.Len(t, tasks, 3)

	assert.Contains(t, tasks["basic-usage.yaml"], "id: basic-usage-001")
	assert.Contains(t, tasks["basic-usage.yaml"], `prompt: "Read sample.py and explain the function it contains."`)
	assert.Contains(t, tasks["basic-usage.yaml"], "path: sample.py")
	assert.Contains(t, tasks["basic-usage.yaml"], "name: relevant_content")
	assert.NotContains(t, tasks["edge-case.yaml"], "relevant_content")
	assert.NotContains(t, tasks["should-not-trigger.yaml"], "relevant_content")
	assert.Contains(t, tasks["edge-case.yaml"], "id: edge-case-001")
	assert.Contains(t, tasks["should-not-trigger.yaml"], "id: should-not-trigger-001")
}

func TestTaskFilesWithSuffix(t *testing.T) {
	tasks := TaskFilesWithSuffix(".waza-task.yaml")

	assert.Contains(t, tasks, "basic-usage.waza-task.yaml")
	assert.Contains(t, tasks, "edge-case.waza-task.yaml")
	assert.Contains(t, tasks, "should-not-trigger.waza-task.yaml")
	assert.Len(t, tasks, 3)
}

func TestFixture(t *testing.T) {
	content := Fixture()
	assert.Contains(t, content, "def hello(name):")
}

func TestReadProjectDefaults(t *testing.T) {
	dir := t.TempDir()
	// Keep inherited project configuration outside the loader's search depth.
	for range 10 {
		dir = filepath.Join(dir, "nested")
	}
	require.NoError(t, os.MkdirAll(dir, 0o755))
	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { os.Chdir(origDir) }) //nolint:errcheck // best-effort cleanup

	// No .waza.yaml → defaults
	engine, model := ReadProjectDefaults()
	assert.Equal(t, "copilot-sdk", engine)
	assert.Equal(t, "auto", model)
}

func TestReadProjectDefaults_WithConfig(t *testing.T) {
	dir := t.TempDir()
	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { os.Chdir(origDir) }) //nolint:errcheck // best-effort cleanup

	wazaConfig := "defaults:\n  engine: mock\n  model: gpt-4o\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte(wazaConfig), 0o644))

	engine, model := ReadProjectDefaults()
	assert.Equal(t, "mock", engine)
	assert.Equal(t, "gpt-4o", model)
}

func TestReadProjectFiles_WithConfig(t *testing.T) {
	dir := t.TempDir()
	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { os.Chdir(origDir) }) //nolint:errcheck // best-effort cleanup

	wazaConfig := "files:\n  evalFile: waza-eval.yaml\n  taskGlob: tasks/*.waza-task.yaml\n  taskFileSuffix: .waza-task.yaml\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte(wazaConfig), 0o644))

	files := ReadProjectFiles()
	assert.Equal(t, "waza-eval.yaml", files.EvalFile)
	assert.Equal(t, "tasks/*.waza-task.yaml", files.TaskGlob)
	assert.Equal(t, ".waza-task.yaml", files.TaskFileSuffix)
}

func TestEvalYAML_SchemaCompliant(t *testing.T) {
	content := EvalYAML("test-skill", "mock", "gpt-4o")
	errs := validation.ValidateEvalBytes([]byte(content))
	require.Empty(t, errs, "scaffolded eval.yaml should pass schema validation: %v", errs)
}

func TestTaskFiles_SchemaCompliant(t *testing.T) {
	tasks := TaskFiles("test-skill")
	for name, content := range tasks {
		errs := validation.ValidateTaskBytes([]byte(content))
		require.Empty(t, errs, "scaffolded task %s should pass schema validation: %v", name, errs)
	}
}
