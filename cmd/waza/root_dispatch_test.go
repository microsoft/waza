package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

func TestCLIDispatchDynamicCompletion(t *testing.T) {
	isolateUsageTelemetry(t)
	t.Setenv("WAZA_NO_UPDATE_CHECK", "1")
	for _, name := range []string{cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd} {
		result := invokeCLI(t, name, "regi")
		require.Equal(t, ExitSuccess, result.code, result.stderr)
		require.Contains(t, result.stdout, "registry")
		require.Regexp(t, `(?m)^:\d+$`, result.stdout)
	}
}

func TestCLIDispatchUnknownSubcommandsAndHelpTopics(t *testing.T) {
	isolateUsageTelemetry(t)
	t.Setenv("WAZA_NO_UPDATE_CHECK", "1")
	for _, test := range []struct {
		args []string
		help string
	}{
		{[]string{"registry", "serach"}, "waza registry --help"},
		{[]string{"registry", "serach", "--help"}, "waza registry --help"},
		{[]string{"telemetry", "statsu"}, "waza telemetry --help"},
		{[]string{"completion", "no-such-shell"}, "waza completion --help"},
		{[]string{"help", "registry", "serach"}, "waza registry --help"},
		{[]string{"help", "registry", "serach", "--help"}, "waza registry --help"},
		{[]string{"help", "not-a-topic"}, "waza --help"},
	} {
		result := invokeCLI(t, append([]string{"--no-telemetry"}, test.args...)...)
		require.Equal(t, ExitError, result.code, test.args)
		require.Contains(t, result.stderr, test.help, test.args)
		require.Empty(t, result.stdout, test.args)
	}
	for _, args := range [][]string{
		{"registry"}, {"registry", "--help"}, {"help"}, {"help", "registry", "search"},
		{"completion", "--help"}, {"completion", "bash", "--help"}, {"assure", "--help"},
		{"cache", "clear", "stray", "--help"},
	} {
		result := invokeCLI(t, append([]string{"--no-telemetry"}, args...)...)
		require.Equal(t, ExitSuccess, result.code, args)
		require.NotEmpty(t, result.stdout, args)
	}
}

func TestCLIDispatchUnknownLeadingFlag(t *testing.T) {
	for _, args := range [][]string{
		{"--dbug", "run", "dummy.yaml"}, {"--dbug=true", "run", "dummy.yaml"},
		{"-z", "run", "dummy.yaml"}, {"--dbug", "run"},
	} {
		_, entered, err := execute(io.Discard, args)
		require.False(t, entered)
		require.Equal(t, usagetelemetry.ErrorCLIUnknownFlag, commandErrorCode("", err, entered))
		var unknown *pflag.NotExistError
		require.True(t, errors.As(err, &unknown), "%v: %v", args, err)
		require.Contains(t, args[0], unknown.GetSpecifiedName())
	}
	cmd, entered, err := execute(io.Discard, []string{"--debug", "run", "--help"})
	require.NoError(t, err)
	require.False(t, entered)
	require.Equal(t, "run", commandName(cmd))
	_, entered, err = execute(io.Discard, []string{"--debug", "rnu", "--dbug"})
	require.False(t, entered)
	require.ErrorContains(t, err, `unknown command "rnu"`)
}

func TestCLIDispatchRejectsStrayFlagOnlyOperands(t *testing.T) {
	t.Setenv("WAZA_NO_UPDATE_CHECK", "1")
	cacheDir := t.TempDir()
	marker := filepath.Join(cacheDir, "keep.json")
	require.NoError(t, os.WriteFile(marker, []byte("{}"), 0o600))
	for _, args := range [][]string{
		{"cache", "clear", "stray", "--cache-dir", cacheDir},
		{"gate", "stray"}, {"results", "list", "stray"}, {"session", "list", "stray"},
		{"adversarial", "stray"}, {"serve", "stray"},
	} {
		_, entered, err := execute(io.Discard, args)
		require.False(t, entered, args)
		require.ErrorContains(t, err, "stray", args)
	}
	require.FileExists(t, marker)

	_, entered, err := execute(io.Discard, []string{"gate"})
	require.True(t, entered)
	require.ErrorContains(t, err, "--baseline is required")
}
