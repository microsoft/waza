package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

const harborFixtureDir = "../../internal/harborimport/testdata"

func TestResultsImportHarborWritesOutcome(t *testing.T) {
	out := filepath.Join(t.TempDir(), "harbor.json")
	root := newRootCommand()
	var stderr bytes.Buffer
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&stderr)
	root.SetArgs([]string{"results", "import", "harbor", harborFixtureDir + "/job",
		"--dataset", harborFixtureDir + "/dataset", "--skip-unsupported", "-o", out})
	require.NoError(t, root.Execute())

	outcome, err := models.LoadEvaluationOutcome(out)
	require.NoError(t, err)
	require.Equal(t, "harbor", outcome.Setup.EngineType)
	require.Len(t, outcome.TestOutcomes, 2)
	require.Contains(t, stderr.String(), "warning: task hello: no grader configuration found")
	require.Contains(t, stderr.String(), "Imported 2 Harbor task(s)")
}

func TestResultsImportHarborStdout(t *testing.T) {
	root := newRootCommand()
	var stdout bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"results", "import", "harbor", harborFixtureDir + "/job"})
	require.NoError(t, root.Execute())

	var outcome models.EvaluationOutcome
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &outcome))
	require.Equal(t, "harbor-0b5f6a3e-0000-4000-8000-000000001166", outcome.RunID)
}

func TestResultsImportHarborRejectsEvalAndDataset(t *testing.T) {
	root := newRootCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"results", "import", "harbor", harborFixtureDir + "/job", "--eval", "eval.yaml", "--dataset", "d"})
	require.Error(t, root.Execute())
}
