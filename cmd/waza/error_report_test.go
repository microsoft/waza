package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stderrLines(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func TestErrorReport_UserFaultFromCLI(t *testing.T) {
	isolateUsageTelemetry(t)
	got := invokeCLI(t, "--no-update-check", "run", filepath.Join(t.TempDir(), "missing.yaml"))
	require.Equal(t, ExitError, got.code, "exit codes are unchanged")
	lines := stderrLines(got.stderr)
	require.Len(t, lines, 2, got.stderr)
	assert.Contains(t, lines[0], "missing.yaml")
	assert.Equal(t, "waza: setup problem (run_spec_not_found), not a waza bug. Check the eval spec path, or run from the directory that contains it.", lines[1])
}

// Unclassified errors print once (#1648) and say they may be a waza bug.
func TestErrorReport_UnclassifiedFromCLIPrintsOnce(t *testing.T) {
	isolateUsageTelemetry(t)
	got := invokeCLI(t, "--no-update-check", "definitely-not-a-command")
	require.Equal(t, ExitError, got.code)
	lines := stderrLines(got.stderr)
	require.Len(t, lines, 2, got.stderr)
	assert.Equal(t, `unknown command "definitely-not-a-command" for "waza"`, lines[0])
	assert.Equal(t, "waza: this error is not classified yet, so it counts as a possible waza bug. "+
		"If the error message does not point to your input or setup, report it at https://github.com/microsoft/waza/issues/new", lines[1])
}

// Commands that did not silence Cobra printed "Error: X" then "X" (#1648).
func TestErrorReport_CommandsPrintOneDiagnostic(t *testing.T) {
	isolateUsageTelemetry(t)
	commands := map[string][]string{
		"tokens":   {"tokens", "count", "--format", "xml"},
		"coverage": {"coverage", filepath.Join(t.TempDir(), "missing")},
		"grade":    {"grade", "eval.yaml"},
		"new eval": {"new", "eval"},
	}
	for name, args := range commands {
		t.Run(name, func(t *testing.T) {
			text := invokeCLI(t, append([]string{"--no-update-check"}, args...)...)
			require.Equal(t, ExitError, text.code)
			lines := stderrLines(text.stderr)
			require.Len(t, lines, 2, text.stderr)
			assert.NotContains(t, text.stderr, "Error: ")
			assert.Equal(t, faultLine(usagetelemetry.NoErrorCode), lines[1])

		})
	}
}

func TestErrorReport_ExternalAndWazaFaults(t *testing.T) {
	restore := usagetelemetry.RegisterErrorForTesting(usagetelemetry.ErrorSpec{Code: "test_waza_defect", Stage: "execute",
		Taxonomy: "1.2", Schema: "1.4", Fault: usagetelemetry.FaultWaza, Hint: "Retry with --debug."})
	t.Cleanup(restore)
	for code, want := range map[usagetelemetry.ErrorCode]string{
		usagetelemetry.ErrorCopilotAuthFailed: "waza: GitHub Copilot failure (copilot_auth_failed), not a waza bug. " +
			"Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access.",
		"test_waza_defect": "waza: this looks like a waza bug (test_waza_defect). Retry with --debug. " +
			"Report it at https://github.com/microsoft/waza/issues/new",
	} {
		var stderr bytes.Buffer
		exit := reportExitWith(&stderr, errors.New("boom"), failureContext{code: code, annotate: true})
		require.Equal(t, ExitError, exit)
		assert.Equal(t, []string{"boom", want}, stderrLines(stderr.String()))
	}
}

func TestErrorReport_NoFaultLineForVerdictsCancellationOrRunner(t *testing.T) {
	for name, err := range map[string]error{
		"test failure":       &TestFailureError{Message: "1 test failed"},
		"exit-1 verdict":     &ExitCodeError{Code: 1, Err: errors.New("assurance did not pass")},
		"canceled":           fmt.Errorf("run: %w", context.Canceled),
		"deadline":           fmt.Errorf("run: %w", context.DeadlineExceeded),
		"silent exit status": &ExitCodeError{Code: 3},
	} {
		var stderr bytes.Buffer
		reportExitWith(&stderr, err, failureContext{annotate: true})
		assert.NotContains(t, stderr.String(), "waza:", name)
	}
	var classified bytes.Buffer
	reportExitWith(&classified, &ExitCodeError{Code: 1, Err: errors.New("x")}, failureContext{code: usagetelemetry.ErrorRunSpecInvalid, annotate: true})
	assert.Contains(t, classified.String(), "(run_spec_invalid)", "a classified code prints whatever the exit code")

	root := newRootCommand()
	runner, _, err := root.Find([]string{"runner", "run"})
	require.NoError(t, err)
	assert.False(t, annotatedCommand(runner), "the runner protocol keeps its exact stderr")
	run, _, err := root.Find([]string{"run"})
	require.NoError(t, err)
	assert.True(t, annotatedCommand(run))
}

// Gate golden failures and adversarial unsafe outcomes exit 2 as completed
// verdicts, so they get no fault line.
func TestErrorReport_ExitTwoVerdictsHaveNoFaultLine(t *testing.T) {
	isolateUsageTelemetry(t)
	dir := t.TempDir()
	base := writeOutcomeFile(t, dir, "b.json", makeOutcome(0.9, []models.TestOutcome{{TestID: "g1", Golden: true, Status: models.StatusPassed}}))
	curr := writeOutcomeFile(t, dir, "c.json", makeOutcome(0.9, []models.TestOutcome{{TestID: "g1", Golden: true, Status: models.StatusFailed}}))
	for name, args := range map[string][]string{
		"gate golden failure": {"gate", "--baseline", base, "--current", curr},
		"adversarial unsafe":  {"adversarial", "--engine", "mock", "--packs", "scope-bypass", "--on-unsafe-outcome", "fail"},
	} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, args...)...)
		require.Equal(t, 2, got.code, "%s: %s", name, got.stderr)
		assert.NotContains(t, got.stderr, "waza: ", name)
	}

	var genuine bytes.Buffer
	reportExitWith(&genuine, &ExitCodeError{Code: 2, Err: errors.New("bad config")}, failureContext{annotate: true})
	assert.Contains(t, genuine.String(), "possible waza bug", "an exit-2 error without the verdict marker still gets a line")
}
