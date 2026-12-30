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

func writeCheckSkill(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644))
}

func requireCheckCode(t *testing.T, err error, code usagetelemetry.ErrorCode, hint string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, commandErrorCode("check", err, true))
	spec, ok := usagetelemetry.LookupError(code)
	require.True(t, ok)
	assert.Equal(t, usagetelemetry.FaultUser, spec.Fault)
	assert.Equal(t, hint, spec.Hint)
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens check", err, true), "codes are per command")
}

// With taxonomy 1.3 on, a waza check input failure is sent as schema 1.5
// without changing output or exit status; by default it stays 1.0.
func TestUsageTelemetry_CheckInputErrorsUseSchema15OnlyWhenEnabled(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	for name, tc := range map[string]struct {
		content string
		args    []string
		code    string
	}{
		"bad format":           {"---\nname: secret\ndescription: d\n---\n", []string{"--format", "secret"}, "check_invalid_options"},
		"empty SKILL.md":       {"  \n", nil, "check_skill_invalid"},
		"unclosed frontmatter": {"---\nname: secret\n", nil, "check_skill_invalid"},
		"invalid yaml":         {"---\nname: [secret\n---\n# Body\n", nil, "check_skill_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "secret-skill")
			writeCheckSkill(t, dir, tc.content)
			args := append([]string{"--no-update-check", "check", dir}, tc.args...)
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
			assert.Equal(t, "check", command["command"])
			assert.Equal(t, "runtime_error", command["outcome"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
		})
	}
}

func TestCheckErrorCodesCarryHints(t *testing.T) {
	dir := t.TempDir()
	writeCheckSkill(t, dir, "---\nname: [alpha\n---\n# Body\n")
	cmd := newCheckCommand()
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{dir})
	err := cmd.Execute()
	assert.Contains(t, err.Error(), "parsing SKILL.md: parsing frontmatter: unmarshalling frontmatter", "text is unchanged")
	requireCheckCode(t, err, usagetelemetry.ErrorCheckSkillInvalid,
		"Fix SKILL.md so it starts with a `---`-delimited block of valid YAML frontmatter.")

	cmd = newCheckCommand()
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{dir, "--format", "yaml"})
	err = cmd.Execute()
	assert.EqualError(t, err, `invalid format "yaml": expected text or json`)
	requireCheckCode(t, err, usagetelemetry.ErrorCheckInvalidOptions, "Use `--format text` or `--format json`.")
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("pipe closed") }

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }

func TestCheckShortOutputWriteIsCoded(t *testing.T) {
	dir := t.TempDir()
	writeCheckSkill(t, dir, "---\nname: alpha\ndescription: \"A test skill description.\"\n---\n# Body\n")
	cmd := newCheckCommand()
	cmd.SetOut(shortWriter{})
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{dir, "--format", "json"})
	err := cmd.Execute()
	require.ErrorIs(t, err, io.ErrShortWrite)
	requireCheckCode(t, err, usagetelemetry.ErrorCheckOutputWriteFailed,
		"Check that the output pipe or redirect target is still open and writable.")
}

func TestCheckOutputWriteFailureIsCoded(t *testing.T) {
	dir := t.TempDir()
	writeCheckSkill(t, dir, "---\nname: alpha\ndescription: \"A test skill description.\"\n---\n# Body\n")
	cmd := newCheckCommand()
	cmd.SetOut(failingWriter{})
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{dir, "--format", "json"})
	err := cmd.Execute()
	assert.EqualError(t, err, "pipe closed")
	requireCheckCode(t, err, usagetelemetry.ErrorCheckOutputWriteFailed,
		"Check that the output pipe or redirect target is still open and writable.")
}

func TestCheckUnreadableSkillIsCoded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode 0 does not deny reads on Windows; the input boundary is covered by TestCheckInputErrorAdmitsOnlyPermission")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	writeCheckSkill(t, dir, "---\nname: alpha\n---\n")
	path := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.Chmod(path, 0))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	_, err := checkReadiness(dir, nil)
	assert.Contains(t, err.Error(), "reading SKILL.md: ")
	requireCheckCode(t, err, usagetelemetry.ErrorCheckInputUnreadable, "Check the read permissions of SKILL.md and its eval files.")
}

func TestCheckInputErrorAdmitsOnlyPermission(t *testing.T) {
	denied := checkInputError(fmt.Errorf("reading SKILL.md: %w", &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}))
	assert.Equal(t, usagetelemetry.ErrorCheckInputUnreadable, commandErrorCode("check", denied, true))
	other := checkInputError(fmt.Errorf("reading SKILL.md: %w", errors.New("i/o error")))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", other, true))
}

func TestCheckErrorCodesRejectMixedAndUnenteredCauses(t *testing.T) {
	invalid := checkInvalidOptionsError(errors.New("x"))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", errors.Join(invalid, errors.New("tokenizer")), true))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", errors.Join(invalid, &checkOutputError{err: errors.New("y")}), true))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", invalid, false), "setup errors stay uncoded")
	assert.Equal(t, usagetelemetry.ErrorCheckInvalidOptions,
		commandErrorCode("check", fmt.Errorf("wrapped: %w", errors.Join(invalid, invalid)), true), "one distinct cause stays classified")
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", errors.New("invalid format"), true), "text is never read")
}
