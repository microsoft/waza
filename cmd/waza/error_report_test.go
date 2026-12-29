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
	for args, want := range map[string]struct {
		message string
		code    usagetelemetry.ErrorCode
		help    string
	}{
		"definitely-not-a-command": {`unknown command "definitely-not-a-command" for "waza"`, usagetelemetry.ErrorCLIUnknownCommand, "waza"},
		"tokens count --nope":      {"unknown flag: --nope", usagetelemetry.ErrorCLIUnknownFlag, "waza tokens count"},
		"preflight ---bad=canary":  {"bad flag syntax", usagetelemetry.ErrorCLIUnknownFlag, "waza preflight"},
		"help nothere":             {`unknown help topic ["nothere"]; see waza --help`, usagetelemetry.ErrorCLIUnknownCommand, "waza"},
		"new eval":                 {"accepts 1 arg(s), received 0", usagetelemetry.ErrorCLIInvalidArguments, "waza new eval"},
		"run --workers abc":        {"invalid value for --workers: expected an integer", usagetelemetry.ErrorCLIInvalidFlagValue, "waza run"},
		"run --harbor-timeout abc": {"invalid value for --harbor-timeout: expected a duration with units (for example, 5s or 2m)", usagetelemetry.ErrorCLIInvalidFlagValue, "waza run"},
	} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, strings.Fields(args)...)...)
		require.Equal(t, ExitError, got.code, args)
		lines := stderrLines(got.stderr)
		require.Len(t, lines, 2, args)
		assert.Equal(t, want.message, lines[0], args)
		assert.Contains(t, lines[1], "waza: setup problem ("+string(want.code)+"), not a waza bug.")
		assert.Contains(t, lines[1], "`"+want.help+" --help`")
	}
}

func TestErrorReport_CommandLineSuggestions(t *testing.T) {
	isolateUsageTelemetry(t)
	for _, test := range []struct{ args, hint string }{
		{"preflight --formt", "Did you mean `--format`?"},
		{"registry serach", "Did you mean `waza registry search`?"},
	} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, strings.Fields(test.args)...)...)
		require.Equal(t, ExitError, got.code)
		assert.Contains(t, got.stderr, test.hint)
	}
	got := invokeCLI(t, "--no-update-check", "artifact", "--store=x", "--azure-container-url=y", "inspect", "bogus")
	require.Equal(t, ExitError, got.code)
	assert.Contains(t, got.stderr, "waza: setup problem (cli_invalid_flag_combination), not a waza bug. Fix the flag combination; run `waza artifact inspect --help`")
}

func TestErrorReport_CommandLineAndVerdictPredicates(t *testing.T) {
	plain := errors.New("accepts 1 arg(s), received 0")
	assert.True(t, commandLineFailure(plain, false))
	assert.False(t, commandLineFailure(plain, true), "a run function was entered")
	assert.False(t, commandLineFailure(&ExitCodeError{Code: 2, Err: plain}, false), "an Args check chose its exit code")
	verdict := &ExitCodeError{Code: 1, Err: errors.New("did not pass"), Verdict: true}
	joined := errors.Join(&ExitCodeError{Code: 1, Err: errors.New("read failed")}, &TestFailureError{Message: "1 failed"})
	assert.True(t, isVerdict(verdict, 1))
	assert.False(t, isVerdict(joined, 1), "the ExitCodeError that picked the exit decides")
	assert.True(t, isVerdict(&TestFailureError{Message: "1 failed"}, ExitTestFailed))
	assert.Equal(t, usagetelemetry.NoErrorCode, verdictFreeCode(usagetelemetry.ErrorRunSpecInvalid, verdict, 1))
	assert.Equal(t, usagetelemetry.ErrorRunSpecInvalid, verdictFreeCode(usagetelemetry.ErrorRunSpecInvalid, joined, 1))
}

// Commands that did not silence Cobra printed "Error: X" then "X" (#1648).
func TestErrorReport_CommandsPrintOneDiagnostic(t *testing.T) {
	isolateUsageTelemetry(t)
	commands := map[string]struct {
		args  []string
		fault string
	}{
		"tokens":   {[]string{"tokens", "count", "--format", "xml"}, faultLine(usagetelemetry.ErrorTokensInvalidOptions)},
		"coverage": {[]string{"coverage", filepath.Join(t.TempDir(), "missing")}, faultLine(usagetelemetry.ErrorCoverageRootInvalid)},
		"grade":    {[]string{"grade", "eval.yaml"}, "waza: setup problem (cli_missing_required_flag), not a waza bug. Add the required flag; run `waza grade --help` to see which flags are required."},
		"new eval": {[]string{"new", "eval"}, "waza: setup problem (cli_invalid_arguments), not a waza bug. Check the arguments; run `waza new eval --help` to see its usage."},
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
		"exit-1 verdict":     &ExitCodeError{Code: 1, Err: errors.New("assurance did not pass"), Verdict: true},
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

// Completed verdicts get no fault line and record test_failed at exit 1 and
// exit 2. Any other exit-1 error gets a fault line and records runtime_error.
func TestErrorReport_VerdictsAndErrorsAgreeWithTelemetry(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	t.Cleanup(usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false))
	dir := t.TempDir()
	golden := writeOutcomeFile(t, dir, "gb.json", makeOutcome(0.9, []models.TestOutcome{{TestID: "g1", Golden: true, Status: models.StatusPassed}}))
	goldenFailed := writeOutcomeFile(t, dir, "gc.json", makeOutcome(0.9, []models.TestOutcome{{TestID: "g1", Golden: true, Status: models.StatusFailed}}))
	base := writeOutcomeFile(t, dir, "b.json", makeOutcome(0.95, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}}))
	regressed := writeOutcomeFile(t, dir, "c.json", makeOutcome(0.92, []models.TestOutcome{{TestID: "t1", Status: models.StatusPassed}}))
	for name, tc := range map[string]struct {
		args    []string
		exit    int
		outcome string
		fault   bool
	}{
		"gate regression":          {[]string{"gate", "--baseline", base, "--current", regressed}, 1, "test_failed", false},
		"gate golden failure":      {[]string{"gate", "--baseline", golden, "--current", goldenFailed}, 2, "test_failed", false},
		"adversarial unsafe":       {[]string{"adversarial", "--engine", "mock", "--packs", "scope-bypass", "--on-unsafe-outcome", "fail"}, 2, "test_failed", false},
		"exit-1 operational error": {[]string{"compare-plan"}, 1, "runtime_error", true},
	} {
		t.Run(name, func(t *testing.T) {
			got := invokeCLI(t, append([]string{"--no-update-check"}, tc.args...)...)
			require.Equal(t, tc.exit, got.code, got.stderr)
			assert.Equal(t, tc.fault, strings.Contains(got.stderr, "possible waza bug"), got.stderr)
			var outcomes []any
			for _, event := range collector.take() {
				if event["event"] == "command_completed" {
					outcomes = append(outcomes, event["outcome"])
				}
			}
			assert.Equal(t, []any{tc.outcome}, outcomes)
		})
	}
}
