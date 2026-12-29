package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The two Args sentinels choose their own exit status, so they are admitted
// only for their own command and only before the run function is entered.
func TestUsageErrorPreEntrySentinels(t *testing.T) {
	for sentinel, want := range map[error]struct {
		command string
		code    usagetelemetry.ErrorCode
		exit    int
	}{
		errCalibrationOutputUnsupported: {"assure calibrate", usagetelemetry.ErrorAssureCalibrateOutputUnsupported, 2},
		errAssessmentPositionalResults:  {"compare", usagetelemetry.ErrorComparePolicyWithResultFiles, 1},
	} {
		err := &ExitCodeError{Code: want.exit, Err: fmt.Errorf("wrapped: %w", sentinel)}
		assert.Equal(t, want.code, commandErrorCode(want.command, err, false))
		assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode(want.command, err, true), "an entered command keeps the sentinel unclassified")
		assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("run", err, false), "codes are per command")
		spec, ok := usagetelemetry.LookupError(want.code)
		require.True(t, ok)
		assert.Equal(t, usagetelemetry.FaultUser, spec.Fault)
		assert.Equal(t, "input", spec.Stage)
	}
	plain := &ExitCodeError{Code: 2, Err: errors.New("calibration --output requires Unix atomic replacement")}
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("assure calibrate", plain, false), "matched by sentinel, never by text")
}

func TestErrorReport_PreEntrySentinelsKeepExitAndPrintHint(t *testing.T) {
	isolateUsageTelemetry(t)
	cases := []struct {
		args    []string
		exit    int
		message string
		code    usagetelemetry.ErrorCode
	}{
		{[]string{"compare", "--release-policy", "policy.yaml", "a.json"}, 1,
			errAssessmentPositionalResults.Error(), usagetelemetry.ErrorComparePolicyWithResultFiles},
	}
	if !calibrationAtomicOutputSupported {
		cases = append(cases, struct {
			args    []string
			exit    int
			message string
			code    usagetelemetry.ErrorCode
		}{[]string{"assure", "calibrate", "--output", "report.json", "eval.yaml"}, 2,
			errCalibrationOutputUnsupported.Error(), usagetelemetry.ErrorAssureCalibrateOutputUnsupported})
	}
	for _, tc := range cases {
		got := invokeCLI(t, append([]string{"--no-update-check"}, tc.args...)...)
		require.Equal(t, tc.exit, got.code, tc.args)
		spec, ok := usagetelemetry.LookupError(tc.code)
		require.True(t, ok)
		assert.Equal(t, []string{tc.message, fmt.Sprintf("waza: setup problem (%s), not a waza bug. %s", tc.code, spec.Hint)},
			stderrLines(got.stderr), tc.args)
	}
}

// With taxonomy 1.3 on, each pre-entry command-line failure is sent as one
// schema 1.5 event for its canonical command; by default it stays 1.0. Output
// and exit status never change, and typed values never reach the event.
func TestUsageTelemetry_CommandLineErrorsUseSchema15OnlyWhenEnabled(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	for name, tc := range map[string]struct {
		args    []string
		command string
		code    usagetelemetry.ErrorCode
	}{
		"unknown command":    {[]string{"secret-command"}, "root", usagetelemetry.ErrorCLIUnknownCommand},
		"unknown flag":       {[]string{"tokens", "count", "--secret"}, "tokens count", usagetelemetry.ErrorCLIUnknownFlag},
		"bad flag syntax":    {[]string{"preflight", "---secret"}, "preflight", usagetelemetry.ErrorCLIUnknownFlag},
		"invalid flag value": {[]string{"run", "--workers", "secret"}, "run", usagetelemetry.ErrorCLIInvalidFlagValue},
		"missing flag value": {[]string{"run", "--workers"}, "run", usagetelemetry.ErrorCLIInvalidFlagValue},
		"invalid arguments":  {[]string{"new", "eval", "secret", "secret-extra"}, "new eval", usagetelemetry.ErrorCLIInvalidArguments},
		"missing required":   {[]string{"grade", "secret.yaml"}, "grade", usagetelemetry.ErrorCLIMissingRequiredFlag},
		"flag combination": {[]string{"artifact", "--store=secret", "--azure-container-url=https://secret.example", "inspect", "secret"},
			"artifact inspect", usagetelemetry.ErrorCLIInvalidFlagCombination},
		"compare policy with files": {[]string{"compare", "--release-policy", "secret.yaml", "secret.json"},
			"compare", usagetelemetry.ErrorComparePolicyWithResultFiles},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--no-update-check"}, tc.args...)
			off := invokeCLI(t, args...)
			restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
			defer restore()

			shipped := invokeCLI(t, args...)
			assert.Equal(t, off, shipped)
			command := commandCompletedEvent(t, collector.take())
			assert.Equal(t, "1.0", command["schema_version"], "taxonomy 1.3 is inert by default")
			assert.NotContains(t, command, "error_code")

			defer usagetelemetry.OverrideErrorTaxonomy13ForTesting(true)()
			on := invokeCLI(t, args...)
			assert.Equal(t, off, on)
			command = commandCompletedEvent(t, collector.take())
			assert.Equal(t, "1.5", command["schema_version"])
			assert.Equal(t, tc.command, command["command"])
			assert.Equal(t, "setup_error", command["outcome"])
			assert.Equal(t, string(tc.code), command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
		})
	}
}

// Controls: help succeeds without an event, an entered RunE failure and a
// runner protocol flag error stay uncoded.
func TestUsageTelemetry_CommandLineControlsStayUncoded(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	defer usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)()
	defer usagetelemetry.OverrideErrorTaxonomy13ForTesting(true)()

	for _, args := range [][]string{{"run", "--help"}, {"help", "run"}} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, args...)...)
		require.Equal(t, ExitSuccess, got.code, args)
		assert.Empty(t, collector.take(), args)
	}

	got := invokeCLI(t, "--no-update-check", "gate")
	require.NotEqual(t, ExitSuccess, got.code)
	command := commandCompletedEvent(t, collector.take())
	assert.Equal(t, "gate", command["command"])
	assert.Equal(t, "runtime_error", command["outcome"])
	assert.NotContains(t, command, "error_code", "a RunE check after entry is not a command-line code")

	got = invokeCLI(t, "--no-update-check", "runner", "negotiate", "--secret", "--spec", filepath.Join(t.TempDir(), "spec.json"))
	require.NotEqual(t, ExitSuccess, got.code)
	assert.NotContains(t, got.stderr, "cli_unknown_flag", "the runner protocol keeps its own contract")
	for _, event := range collector.take() {
		assert.NotContains(t, event, "error_code")
	}
}
