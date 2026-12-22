package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestRunCommand_CreatesMissingOutputParentDirectories(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		files []string
	}{
		{
			name:  "output and JUnit reporter",
			args:  []string{"-o", "results/mock1.json", "--reporter", "junit:reports/mock1.xml"},
			files: []string{"results/mock1.json", "reports/mock1.xml"},
		},
		{
			name:  "per-model outputs",
			args:  []string{"--output", "out/results.json", "--model", "model-a", "--model", "model-b"},
			files: []string{"out/results_model-a.json", "out/results_model-b.json"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			dir := t.TempDir()
			t.Chdir(dir)
			// Same minimal mock fixture as the issue report.
			require.NoError(t, os.WriteFile("t1.yaml", []byte("id: t1\nname: T1\ninputs:\n  prompt: Explain demo.\n"), 0o600))
			require.NoError(t, os.WriteFile("eval.yaml", []byte(`name: demo-eval
skill: demo
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 30
  executor: mock
  model: mock
graders:
  - type: code
    name: has_output
    config:
      assertions: ["len(output) > 0"]
tasks:
  - t1.yaml
`), 0o600))

			command := newRunCommand()
			command.SetArgs(append([]string{"eval.yaml"}, tc.args...))
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)

			require.NoError(t, command.Execute())
			for _, file := range tc.files {
				require.FileExists(t, filepath.Join(dir, file))
			}
		})
	}
}

func TestSaveSummary_CreatesMissingParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out", "results_summary.json")

	require.NoError(t, saveSummary(&models.MultiSkillSummary{}, path))
	_, err := os.Stat(path)
	require.NoError(t, err)
}
