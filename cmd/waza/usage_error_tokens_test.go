package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/microsoft/waza/internal/checks"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireTokensCode(t *testing.T, command string, err error, code usagetelemetry.ErrorCode, hint string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, commandErrorCode(command, err, true))
	spec, ok := usagetelemetry.LookupError(code)
	require.True(t, ok)
	assert.Equal(t, usagetelemetry.FaultUser, spec.Fault)
	assert.Equal(t, hint, spec.Hint)
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("serve", err, true), "codes are per command")
}

func runTokensForTest(t *testing.T, out *bytes.Buffer, args ...string) error {
	t.Helper()
	root := newRootCommand()
	if out == nil {
		out = new(bytes.Buffer)
	}
	root.SetOut(out)
	root.SetErr(new(bytes.Buffer))
	root.SetArgs(append([]string{"tokens"}, args...))
	return root.Execute()
}

// With taxonomy 1.3 on, a tokens option failure is sent as schema 1.5
// without changing output or exit status; by default it stays 1.0.
func TestUsageTelemetry_TokensOptionErrorsUseSchema15OnlyWhenEnabled(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	dir := t.TempDir()
	t.Chdir(dir)
	for name, tc := range map[string][]string{
		"count format":      {"count", "--format", "secret"},
		"count tokenizer":   {"count", "--tokenizer", "secret"},
		"count sort json":   {"count", "--format", "json", "--sort", "tokens"},
		"check format":      {"check", "--format", "secret"},
		"compare format":    {"compare", "--format", "secret"},
		"compare threshold": {"compare", "--threshold", "-1"},
		"profile format":    {"profile", "--format", "secret"},
		"suggest format":    {"suggest", "--format", "secret"},
		"suggest model":     {"suggest", "--model", "secret"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--no-update-check", "tokens"}, tc...)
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
			assert.Equal(t, "tokens "+tc[0], command["command"])
			assert.Equal(t, "runtime_error", command["outcome"])
			assert.Equal(t, "tokens_invalid_options", command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
		})
	}
}

func TestTokensErrorCodesCarryHints(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	err := runTokensForTest(t, nil, "count", "--format", "xml")
	assert.EqualError(t, err, `invalid format "xml": expected table or json`)
	requireTokensCode(t, "tokens count", err, usagetelemetry.ErrorTokensInvalidOptions,
		"Run the tokens command with `--help` to see the accepted flag values.")

	err = runTokensForTest(t, nil, "compare")
	assert.EqualError(t, err, "not a git repository; compare command requires git")
	requireTokensCode(t, "tokens compare", err, usagetelemetry.ErrorTokensCompareNotGit,
		"Run inside a git repository, or use `waza tokens count` instead.")
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", err, true), "a compare code never classifies count")
}

func TestTokensOutputWriteFailuresAreCoded(t *testing.T) {
	single := t.TempDir()
	writeCheckSkill(t, single, "---\nname: alpha\ndescription: d\n---\n# Body\n")
	for _, tc := range []struct {
		dir  string
		args []string
	}{
		{single, []string{"count", "--format", "json"}},
		{single, []string{"count", "--format", "table"}},
		{single, []string{"check", "--format", "json"}},
		{single, []string{"check", "--format", "table"}},
		{single, []string{"profile", "--format", "json"}},
		{single, []string{"profile", "--format", "text"}},
		{t.TempDir(), []string{"profile", "--format", "text"}},
	} {
		args := tc.args
		for name, writer := range map[string]io.Writer{"failed": failingWriter{}, "short": shortWriter{}} {
			t.Run(args[0]+" "+args[2]+" "+name, func(t *testing.T) {
				t.Chdir(tc.dir)
				root := newRootCommand()
				root.SetOut(writer)
				root.SetErr(new(bytes.Buffer))
				root.SetArgs(append([]string{"tokens"}, args...))
				err := root.Execute()
				assert.ErrorContains(t, err, map[string]string{"failed": "pipe closed", "short": io.ErrShortWrite.Error()}[name])
				requireTokensCode(t, "tokens "+args[0], err, usagetelemetry.ErrorTokensOutputWriteFailed,
					"Check that the output pipe or redirect target is still open and writable.")
			})
		}
	}
}

func TestTokensCopilotFailuresAreCodedOnlyForSuggest(t *testing.T) {
	for code, want := range map[execution.DiagnosticCode]usagetelemetry.ErrorCode{
		execution.CodeProvider: usagetelemetry.ErrorTokensCopilotProviderFailed,
		execution.CodeStart:    usagetelemetry.ErrorTokensCopilotStartFailed,
		execution.CodeAuth:     usagetelemetry.ErrorTokensCopilotAuthFailed,
		execution.CodeCreate:   usagetelemetry.ErrorTokensCopilotSessionCreateFailed,
	} {
		failure := fmt.Errorf("analyzing x: %w", &execution.CopilotFailure{Code: code, Err: errors.New("boom")})
		require.Equal(t, want, commandErrorCode("tokens suggest", failure, true))
		assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", failure, true))
		spec, ok := usagetelemetry.LookupError(want)
		require.True(t, ok)
		assert.Equal(t, usagetelemetry.FaultUser == spec.Fault, code == execution.CodeProvider, "only provider settings are user-resolvable")
	}
	send := &execution.CopilotFailure{Code: execution.CodeSend, Err: errors.New("boom")}
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens suggest", send, true))
}

func TestTokensErrorCodesRejectMixedAndTextualCauses(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	err := runTokensForTest(t, nil, "count", "--format", "xml")
	require.Error(t, err)
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", errors.Join(err, errors.New("other")), true))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", errors.New(err.Error()), true), "text is never read")
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", withErrorCode(usagetelemetry.ErrorCheckInvalidOptions, errors.New("x")), true))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.md"), []byte("# a"), 0o644))
	require.NoError(t, runTokensForTest(t, nil, "count", "a.md"))
}

// firstWriteFails fails or shortens only the first write, so a later write
// cannot hide an ignored error from an earlier one.
type firstWriteFails struct {
	calls *int
	short bool
}

func (w firstWriteFails) Write(p []byte) (int, error) {
	*w.calls++
	if *w.calls > 1 {
		return len(p), nil
	}
	if w.short {
		return len(p) / 2, nil
	}
	return 0, errors.New("pipe closed")
}

func TestTokensCheckBatchHeaderWriteFailureIsCoded(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", name, "SKILL.md"),
			[]byte("---\nname: "+name+"\ndescription: d\n---\n# Body\n"), 0o644))
	}
	t.Chdir(dir)
	for name, short := range map[string]bool{"failed": false, "short": true} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			root := newRootCommand()
			root.SetOut(firstWriteFails{calls: &calls, short: short})
			root.SetErr(new(bytes.Buffer))
			root.SetArgs([]string{"tokens", "check", "--format", "table"})
			err := root.Execute()
			assert.ErrorContains(t, err, map[bool]string{false: "pipe closed", true: io.ErrShortWrite.Error()}[short])
			assert.Equal(t, 1, calls, "the failed header stops the report")
			requireTokensCode(t, "tokens check", err, usagetelemetry.ErrorTokensOutputWriteFailed,
				"Check that the output pipe or redirect target is still open and writable.")
		})
	}
}

// A malformed .waza.yaml stops each subcommand that reads it as
// tokens_config_invalid, emitted as runtime_error because RunE loads it (#1696).
// A malformed per-skill .waza.yaml stops a batch run instead of becoming a
// per-skill warning, whether or not --strict or another skill is over budget.
func TestTokensBatchNestedMalformedConfigIsCoded(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		writeCheckSkill(t, filepath.Join(root, "skills", name), "---\nname: "+name+"\ndescription: d\n---\n# Body\n")
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "skills", "alpha", ".waza.yaml"), []byte("paths:\n  unknown: x\n"), 0o644))
	t.Chdir(root)
	for _, args := range [][]string{{"check"}, {"check", "--strict"}, {"check", "--format", "json"}, {"suggest"}, {"suggest", "--format", "json"}} {
		err := runTokensForTest(t, nil, args...)
		require.Error(t, err, args)
		assert.Contains(t, err.Error(), `.waza.yaml line 2: unknown key "unknown"`, args)
		requireTokensCode(t, "tokens "+args[0], err, usagetelemetry.ErrorTokensConfigInvalid, "Fix the `.waza.yaml` errors shown above.")
	}
}
func TestTokensMalformedProjectConfigIsCoded(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	dir := t.TempDir()
	writeCheckSkill(t, dir, "---\nname: alpha\ndescription: d\n---\n# Body\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".waza.yaml"), []byte("paths:\n  unknown: x\n"), 0o644))
	require.NoError(t, exec.Command("git", "init", "-q", dir).Run())
	t.Chdir(dir)
	// The config error also wins over the lookup of a name that is no skill.
	for _, args := range [][]string{
		{"check"}, {"check", "alpha"}, {"profile"}, {"profile", "alpha"}, {"profile", "missing"},
		{"suggest"}, {"suggest", "alpha"}, {"suggest", "missing"}, {"compare", "--strict"},
	} {
		err := runTokensForTest(t, nil, args...)
		require.Error(t, err, args)
		assert.Contains(t, err.Error(), `.waza.yaml line 2: unknown key "unknown"`)
		requireTokensCode(t, "tokens "+args[0], err, usagetelemetry.ErrorTokensConfigInvalid, "Fix the `.waza.yaml` errors shown above.")
	}
	require.NoError(t, runTokensForTest(t, nil, "count", "SKILL.md"), "count does not read .waza.yaml")
	require.NoError(t, runTokensForTest(t, nil, "compare"), "compare reads .waza.yaml only for limits or working-tree skill roots")

	defer usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)()
	defer usagetelemetry.OverrideErrorTaxonomy13ForTesting(true)()
	for _, args := range [][]string{{"check"}, {"profile"}, {"suggest"}, {"compare", "--skills"}} {
		t.Run(args[0], func(t *testing.T) {
			got := invokeCLI(t, append([]string{"--no-update-check", "tokens"}, args...)...)
			assert.Equal(t, ExitError, got.code)
			command := commandCompletedEvent(t, collector.take())
			assert.Equal(t, "tokens "+args[0], command["command"])
			assert.Equal(t, "runtime_error", command["outcome"])
			assert.Equal(t, "tokens_config_invalid", command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
		})
	}
}

func TestTokensInputErrorsAreCoded(t *testing.T) {
	dir := t.TempDir()
	writeCheckSkill(t, dir, "---\nname: alpha\ndescription: d\n---\n# Body\n")
	t.Chdir(dir)
	for _, sub := range []string{"count", "check", "profile"} {
		err := runTokensForTest(t, nil, sub, "missing.md")
		assert.Contains(t, err.Error(), `stat "`, sub)
		requireTokensCode(t, "tokens "+sub, err, usagetelemetry.ErrorTokensPathNotFound,
			"Check the path, which resolves relative to the current directory.")
	}

	for content, text := range map[string]string{"{": "error parsing limits ", "{}": `missing or invalid "defaults" field`} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".token-limits.json"), []byte(content), 0o644))
		err := runTokensForTest(t, nil, "check")
		assert.Contains(t, err.Error(), text)
		requireTokensCode(t, "tokens check", err, usagetelemetry.ErrorTokensLimitsConfigInvalid,
			"Fix the token limits in `.waza.yaml`, or migrate `.token-limits.json` into it.")
		err = runTokensForTest(t, nil, "suggest")
		require.Error(t, err)
		assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens suggest", err, true), "limits are admitted only for tokens check")
	}
}

func TestTokensUnreadableSkillFileIsCoded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file mode 0 does not deny reads on Windows; TestTokensInputCausesAdmitOnlyTypedCauses covers the mapping")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	writeCheckSkill(t, dir, "---\nname: alpha\ndescription: d\n---\n# Body\n")
	path := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.Chmod(path, 0))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	t.Chdir(dir)
	for _, sub := range []string{"count", "profile", "check", "suggest"} {
		err := runTokensForTest(t, nil, sub, "SKILL.md")
		requireTokensCode(t, "tokens "+sub, err, usagetelemetry.ErrorTokensInputUnreadable, "Check the read permissions of the skill files.")
	}
}

func TestTokensInputCausesAdmitOnlyTypedCauses(t *testing.T) {
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", fmt.Errorf("stat: %w", fs.ErrNotExist), true),
		"only the path boundary codes a missing path")
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", fmt.Errorf("reading: %w", fs.ErrPermission), true),
		"only the read boundary codes a denied read")
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens count", fmt.Errorf("limits: %w", checks.ErrInvalidLimitsConfig), true),
		"only the limits load codes an invalid limits file")
}
