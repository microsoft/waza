package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/snapshot"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGradeEvidenceSnapshotFailuresAreClassified(t *testing.T) {
	fixture := newPreservedGradeFixture(t, preservedFileTask)
	// A snapshot without the preserved workspace file is rejected by
	// verification on every platform.
	bare, err := snapshot.Capture(snapshot.CaptureInput{
		EvalID: "source-eval", Task: &models.TestCase{TestID: "task-001"}, Run: &fixture.run, ExecutionMode: "mock",
	})
	require.NoError(t, err)
	mismatched, err := snapshot.NewWriter(filepath.Join(fixture.dir, "bare")).Write(bare)
	require.NoError(t, err)
	outcome := outcomeWithTasks(models.TestOutcome{TestID: "task-001", Runs: []models.RunResult{fixture.run}})
	outcome.RunID = "source-eval"
	results := gradeResultsFile(t, fixture.dir, outcome)
	malformed := filepath.Join(fixture.dir, "malformed.json")
	require.NoError(t, os.WriteFile(malformed, []byte("{not json"), 0o600))

	for name, snapshotPath := range map[string]string{
		"missing":    filepath.Join(fixture.dir, "absent.json"),
		"malformed":  malformed,
		"mismatched": mismatched,
	} {
		_, err := executeGrade(t, fixture.specPath, "--task", "task-001", "--results", results, "--evidence-snapshot", snapshotPath)
		require.Error(t, err, name)
		assert.Equal(t, usagetelemetry.ErrorGradeEvidenceInvalid, commandErrorCode("grade", err, true), "%s: %v", name, err)
		if name == "mismatched" {
			_, rejected := errors.AsType[*snapshot.WorkspaceVerificationError](err)
			assert.True(t, rejected, "verification rejected the snapshot: %v", err)
		}
	}

	// Results that cannot bind one assessed run to the snapshot are invalid
	// original evidence the user replaces, not a waza failure.
	unassessed := fixture.run
	unassessed.Evidence = nil
	for name, runs := range map[string][]models.RunResult{
		"no assessed evidence": {unassessed},
		"several runs":         {fixture.run, fixture.run},
	} {
		bad := outcomeWithTasks(models.TestOutcome{TestID: "task-001", Runs: runs})
		bad.RunID = "source-eval"
		dir := t.TempDir()
		_, err := executeGrade(t, fixture.specPath, "--task", "task-001", "--results", gradeResultsFile(t, dir, bad), "--evidence-snapshot", mismatched)
		require.ErrorContains(t, err, "exactly one run with assessed evidence", name)
		assert.Equal(t, usagetelemetry.ErrorGradeEvidenceInvalid, commandErrorCode("grade", err, true), "%s: %v", name, err)
	}
	restore := fmt.Errorf("preserved-state grading: %w", errors.New("creating private workspace: denied"))
	assert.Equal(t, usagetelemetry.NoErrorCode, classifyGradeError(snapshotMaterializeError(restore)))
}
