package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/assurance"
	"github.com/stretchr/testify/require"
)

// copyPreservedAssuranceFixture copies four committed tool-call snapshots and
// binds their labels to this test binary. The returned review is synthetic.
func copyPreservedAssuranceFixture(t *testing.T, edit func([]byte) []byte) (specPath, labelsPath, reviewPath string) {
	t.Helper()
	directory := t.TempDir()
	source := filepath.Join("testdata", "assure-preserved")
	entries, err := os.ReadDir(source)
	require.NoError(t, err)
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(source, entry.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(directory, entry.Name()), data, 0o600))
	}
	labelsPath = filepath.Join(directory, "labels.json")
	data, err := os.ReadFile(labelsPath)
	require.NoError(t, err)
	var document map[string]any
	require.NoError(t, json.Unmarshal(data, &document))
	document["implementation_executable_sha256"], err = assurance.CurrentExecutableSHA256()
	require.NoError(t, err)
	labels, err := json.Marshal(document)
	require.NoError(t, err)
	if edit != nil {
		labels = edit(labels)
	}
	require.NoError(t, os.WriteFile(labelsPath, labels, 0o600))
	digest := sha256.Sum256(labels)
	review, err := json.Marshal(assurance.ReviewDocument{
		SchemaVersion: assurance.ReferenceVersion, Kind: assurance.ReviewKind, SourceID: "synthetic-source",
		SubjectID: "synthetic-preserved", SubjectVersion: "1", LabelsSHA256: hex.EncodeToString(digest[:]),
		State: assurance.ReviewReviewed, Reviewer: "synthetic-test-reviewer", ReviewedAt: time.Now().UTC().Add(-time.Hour),
	})
	require.NoError(t, err)
	reviewPath = filepath.Join(directory, "review.json")
	require.NoError(t, os.WriteFile(reviewPath, review, 0o600))
	return filepath.Join(directory, "eval.yaml"), labelsPath, reviewPath
}

func runAssurePreserved(t *testing.T, args ...string) (assurance.Report, []byte, error) {
	t.Helper()
	root := newRootCommand()
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(append([]string{"assure", "preserved"}, args...))
	err := root.Execute()
	var report assurance.Report
	if output.Len() > 0 {
		parsed, parseErr := assurance.ParsePreservedReport(output.Bytes())
		require.NoError(t, parseErr, output.String())
		report = *parsed
	}
	return report, output.Bytes(), err
}

func requireAssureExit(t *testing.T, err error, code int, name string) {
	t.Helper()
	var exit *ExitCodeError
	require.True(t, errors.As(err, &exit), "%s: %v", name, err)
	require.Equal(t, code, exit.Code, name)
}

func TestAssurePreservedStrictPassRequiresExplicitReviewAcceptance(t *testing.T) {
	specPath, labelsPath, reviewPath := copyPreservedAssuranceFixture(t, nil)
	outputPath := filepath.Join(t.TempDir(), "preserved.json")
	report, output, err := runAssurePreserved(t, specPath, "--references", labelsPath,
		"--review", reviewPath, "--accept-review-source", "synthetic-source", "--output", outputPath)
	require.NoError(t, err)
	require.Equal(t, assurance.AssessmentPassed, report.State)
	require.Equal(t, assurance.PreservedReportVersion, report.SchemaVersion)
	require.Equal(t, assurance.PreservedAssessmentMode, report.AssessmentMode)
	require.True(t, report.Review.Eligible)
	require.Equal(t, assurance.AssessmentNotAssessed, report.Calibration.State)
	require.Zero(t, report.Calibration.Executions)
	require.Len(t, report.Requirements, 1)
	observations := report.Requirements[0].Observations
	require.Len(t, observations, 4)
	for _, observation := range observations {
		require.Equal(t, assurance.Observed, observation.State, observation.CaseID)
		require.Equal(t, observation.ExpectedPassed, observation.Result.Passed, observation.CaseID)
		require.Equal(t, new(true), observation.Agreement, observation.CaseID)
	}
	require.False(t, observations[2].Result.Passed)
	require.False(t, observations[3].Result.Passed)
	saved, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	require.Equal(t, output, saved)

	for name, args := range map[string][]string{
		"no review":           {specPath, "--references", labelsPath},
		"review not accepted": {specPath, "--references", labelsPath, "--review", reviewPath},
		"other source":        {specPath, "--references", labelsPath, "--review", reviewPath, "--accept-review-source", "other"},
	} {
		report, _, err := runAssurePreserved(t, args...)
		requireAssureExit(t, err, 1, name)
		require.Equal(t, assurance.AssessmentNotAssessed, report.State, name)
		require.False(t, report.Review.Eligible, name)
		for _, observation := range report.Requirements[0].Observations {
			require.Equal(t, new(true), observation.Agreement, name)
		}
	}
	_, output, err = runAssurePreserved(t, specPath, "--references", labelsPath, "--accept-review-source", "synthetic-source")
	require.ErrorContains(t, err, "requires an explicitly supplied --review")
	require.Empty(t, output)
	_, _, err = runAssurePreserved(t, specPath)
	require.ErrorContains(t, err, `required flag(s) "references"`)
}

func TestAssurePreservedInvalidDeclarationBindingExitsTwo(t *testing.T) {
	specPath, labelsPath, _ := copyPreservedAssuranceFixture(t, func(labels []byte) []byte {
		declaration := []byte("284cc654d74e5b1e362a84ec01f94b2ef253682bf0e0eafee690b8429c5b06fd")
		require.Equal(t, 4, bytes.Count(labels, declaration))
		return bytes.Replace(labels, declaration, []byte(strings.Repeat("0", 64)), 1)
	})
	report, _, err := runAssurePreserved(t, specPath, "--references", labelsPath)
	requireAssureExit(t, err, 2, "invalid binding")
	require.Equal(t, assurance.AssessmentInvalid, report.State)
	observation := report.Requirements[0].Observations[0]
	require.Equal(t, assurance.Invalid, observation.State)
	require.Equal(t, "binding_mismatch", observation.Reason)
	require.Nil(t, observation.Result)
}
