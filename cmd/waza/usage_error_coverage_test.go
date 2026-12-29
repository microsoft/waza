package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireCoverageCode(t *testing.T, err error, code usagetelemetry.ErrorCode, hint string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, commandErrorCode("coverage", err, true))
	spec, ok := usagetelemetry.LookupError(code)
	require.True(t, ok)
	assert.Equal(t, usagetelemetry.FaultUser, spec.Fault)
	assert.Equal(t, hint, spec.Hint)
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", err, true), "codes are per command")
}

func runCoverageForTest(t *testing.T, out io.Writer, args ...string) error {
	t.Helper()
	cmd := newCoverageCommand()
	cmd.SetOut(out)
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs(args)
	return cmd.Execute()
}

// With taxonomy 1.3 on, a coverage input failure is sent as schema 1.5
// without changing output or exit status; by default it stays 1.0.
func TestUsageTelemetry_CoverageInputErrorsUseSchema15OnlyWhenEnabled(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	root := t.TempDir()
	empty := filepath.Join(root, "secret-empty")
	require.NoError(t, os.Mkdir(empty, 0o755))
	file := filepath.Join(root, "secret-file")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	for name, tc := range map[string]struct {
		args []string
		code string
	}{
		"bad format":     {[]string{empty, "--format", "secret"}, "coverage_invalid_options"},
		"missing root":   {[]string{filepath.Join(root, "secret-missing")}, "coverage_root_invalid"},
		"root is a file": {[]string{file}, "coverage_root_invalid"},
		"no skills":      {[]string{empty}, "coverage_no_skills"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--no-update-check", "coverage"}, tc.args...)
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
			assert.Equal(t, ExitError, on.code)
			command = commandCompletedEvent(t, collector.take())
			assert.Equal(t, "1.5", command["schema_version"])
			assert.Equal(t, "coverage", command["command"])
			assert.Equal(t, "runtime_error", command["outcome"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
		})
	}
}

func TestCoverageErrorCodesCarryHints(t *testing.T) {
	root := t.TempDir()
	err := runCoverageForTest(t, new(bytes.Buffer), root, "--format", "yaml")
	assert.EqualError(t, err, `unsupported format "yaml": must be text, markdown, or json`)
	requireCoverageCode(t, err, usagetelemetry.ErrorCoverageInvalidOptions, "Use `--format text`, `markdown` or `json`.")

	err = runCoverageForTest(t, new(bytes.Buffer), root)
	assert.Contains(t, err.Error(), "no SKILL.md files found under ")
	requireCoverageCode(t, err, usagetelemetry.ErrorCoverageNoSkills,
		"Run from the project root, or pass `--path` with the directory that holds your skills.")

	err = runCoverageForTest(t, new(bytes.Buffer), filepath.Join(root, "missing"))
	assert.Contains(t, err.Error(), "invalid root path ")
	requireCoverageCode(t, err, usagetelemetry.ErrorCoverageRootInvalid, "Pass a directory path, or run from the project root.")

	writeCheckSkill(t, filepath.Join(root, "skills", "alpha"), "---\nname: alpha\n---\n")
	for name, out := range map[string]io.Writer{"failed": failingWriter{}, "short": shortWriter{}} {
		t.Run(name, func(t *testing.T) {
			err := runCoverageForTest(t, out, root, "--format", "json")
			requireCoverageCode(t, err, usagetelemetry.ErrorCoverageOutputWriteFailed,
				"Check that the output pipe or redirect target is still open and writable.")
		})
	}
	require.NoError(t, runCoverageForTest(t, new(bytes.Buffer), root, "--format", "json"))
}

func TestCoverageUnreadableSkillDirIsCoded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory mode 0 does not deny reads on Windows; the boundary is covered by TestCoverageBoundariesAdmitOnlyTheirCause")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "skills", "locked")
	require.NoError(t, os.MkdirAll(locked, 0o755))
	require.NoError(t, os.Chmod(locked, 0))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	err := runCoverageForTest(t, new(bytes.Buffer), root)
	assert.Contains(t, err.Error(), "walking skill directory ")
	requireCoverageCode(t, err, usagetelemetry.ErrorCoverageInputUnreadable,
		"Check the read permissions of the skill and eval directories.")
}

func TestCoverageBoundariesAdmitOnlyTheirCause(t *testing.T) {
	denied := coverageWalkError(fmt.Errorf("walking skill directory x: %w", &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}))
	assert.Equal(t, usagetelemetry.ErrorCoverageInputUnreadable, commandErrorCode("coverage", denied, true))
	other := coverageWalkError(fmt.Errorf("walking skill directory x: %w", errors.New("i/o error")))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("coverage", other, true))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("coverage", errors.Join(denied, other), true), "mixed causes stay uncoded")

	deniedStat := coverageRootStatError(fmt.Errorf("invalid root path x: %w", &fs.PathError{Op: "stat", Path: "x", Err: fs.ErrPermission}))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("coverage", deniedStat, true), "only a missing root is coded")

	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("coverage", specInvalidOptionsError(errors.New("x")), true),
		"a spec code never classifies coverage")
}

func TestCoverageMalformedProjectConfigIsCoded(t *testing.T) {
	root := t.TempDir()
	writeCheckSkill(t, filepath.Join(root, "skills", "alpha"), "---\nname: alpha\n---\n")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".waza.yaml"), []byte("unexpected: secret-marker\n"), 0o644))
	err := runCoverageForTest(t, new(bytes.Buffer), root)
	require.ErrorContains(t, err, `.waza.yaml line 1: unknown key "unexpected"`)
	require.Equal(t, usagetelemetry.ErrorCoverageConfigInvalid, commandErrorCode("coverage", err, true))
	spec, ok := usagetelemetry.LookupError(usagetelemetry.ErrorCoverageConfigInvalid)
	require.True(t, ok)
	assert.Equal(t, usagetelemetry.FaultUser, spec.Fault)
	assert.Equal(t, "Fix the `.waza.yaml` errors shown above.", spec.Hint)

	isolateUsageTelemetry(t)
	got := invokeCLI(t, "--no-update-check", "coverage", root)
	assert.Equal(t, ExitError, got.code)
	assert.NotContains(t, got.stderr, "secret-marker")
	assert.Contains(t, got.stderr, faultLine(usagetelemetry.ErrorCoverageConfigInvalid))
}
