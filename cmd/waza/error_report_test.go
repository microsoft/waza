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

// Command-line mistakes found before a command runs print once (#1648) and are
// the user's input, not a possible waza bug.
func TestErrorReport_CommandLineErrorsPrintOnceAsSetup(t *testing.T) {
	isolateUsageTelemetry(t)
	for args, message := range map[string]string{
		"definitely-not-a-command": `unknown command "definitely-not-a-command" for "waza"`,
		"tokens count --nope":      "unknown flag: --nope",
		"--nope run":               "unknown flag: --nope",
		"help nothere":             `unknown help topic ["nothere"]; see waza --help`,
		"new eval":                 "accepts 1 arg(s), received 0",
		"run --workers abc":        `invalid argument "abc" for "--workers" flag: must be an integer`,
	} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, strings.Fields(args)...)...)
		require.Equal(t, ExitError, got.code, args)
		assert.Equal(t, []string{message, "waza: command-line problem, not a waza bug. " +
			"Check the command, its arguments and its flags with waza help <command>."}, stderrLines(got.stderr), args)
	}
}

func TestErrorReport_CommandLineFailureExcludesChosenExitCodes(t *testing.T) {
	plain := errors.New("accepts 1 arg(s), received 0")
	assert.True(t, commandLineFailure(plain, false))
	assert.False(t, commandLineFailure(plain, true), "a run function was entered")
	assert.False(t, commandLineFailure(&ExitCodeError{Code: 2, Err: plain}, false), "an Args check chose its exit code")
	assert.False(t, commandLineFailure(nil, false))
}

func TestErrorReport_UnclassifiedRuntimeErrorIsPossibleBug(t *testing.T) {
	var stderr bytes.Buffer
	reportExitWith(&stderr, errors.New("boom"), failureContext{annotate: true})
	assert.Equal(t, []string{"boom", "waza: this error is not classified yet, so it counts as a possible waza bug. " +
		"If the error message does not point to your input or setup, report it at https://github.com/microsoft/waza/issues/new"},
		stderrLines(stderr.String()))
}

// Commands that did not silence Cobra printed "Error: X" then "X" (#1648).
func TestErrorReport_CommandsPrintOneDiagnostic(t *testing.T) {
	isolateUsageTelemetry(t)
	commandLine := failureLine(failureContext{commandLine: true})
	unclassified := faultLine(usagetelemetry.NoErrorCode)
	commands := map[string]struct {
		args  []string
		fault string
	}{
		"tokens":   {[]string{"tokens", "count", "--format", "xml"}, unclassified},
		"coverage": {[]string{"coverage", filepath.Join(t.TempDir(), "missing")}, unclassified},
		"grade":    {[]string{"grade", "eval.yaml"}, commandLine},
		"new eval": {[]string{"new", "eval"}, commandLine},
	}
	for name, tc := range commands {
		t.Run(name, func(t *testing.T) {
			text := invokeCLI(t, append([]string{"--no-update-check"}, tc.args...)...)
			require.Equal(t, ExitError, text.code)
			lines := stderrLines(text.stderr)
			require.Len(t, lines, 2, text.stderr)
			assert.NotContains(t, text.stderr, "Error: ")
			assert.Equal(t, tc.fault, lines[1])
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
