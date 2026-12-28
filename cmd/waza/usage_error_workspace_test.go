package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	checkSkillNotFoundHint  = "Pass a directory that contains SKILL.md, or a skill name listed by `waza check` with no argument."
	tokensSkillNotFoundHint = "Pass a skill name from this workspace, or a path."
	cwdUnavailableHint      = "Run waza from an existing directory you can read."
	runSkillNotFoundHint    = "Check the skill name, or pass the path to its eval spec."
)

func requireWorkspaceCode(t *testing.T, command string, err error, code usagetelemetry.ErrorCode, hint string) {
	t.Helper()
	require.Equal(t, code, commandErrorCode(command, err, true), command)
	spec, ok := usagetelemetry.LookupError(code)
	require.True(t, ok)
	assert.Equal(t, usagetelemetry.FaultUser, spec.Fault)
	assert.Equal(t, hint, spec.Hint)
}

func TestWorkspaceSentinelsAreCodedPerCommand(t *testing.T) {
	skill := fmt.Errorf("resolving: %w", workspace.MarkSkillNotFound(errors.New("missing")))
	cwd := fmt.Errorf("getting working directory: %w", workspace.MarkCwdUnavailable(errors.New("gone")))

	requireWorkspaceCode(t, "check", skill, usagetelemetry.ErrorCheckSkillNotFound, checkSkillNotFoundHint)
	requireWorkspaceCode(t, "check", cwd, usagetelemetry.ErrorCheckCwdUnavailable, cwdUnavailableHint)
	requireWorkspaceCode(t, "spec verify", cwd, usagetelemetry.ErrorSpecCwdUnavailable, cwdUnavailableHint)
	requireWorkspaceCode(t, "coverage", cwd, usagetelemetry.ErrorCoverageCwdUnavailable, cwdUnavailableHint)
	for _, sub := range []string{"count", "check", "compare", "profile", "suggest"} {
		requireWorkspaceCode(t, "tokens "+sub, cwd, usagetelemetry.ErrorTokensCwdUnavailable, cwdUnavailableHint)
		if sub != "compare" {
			requireWorkspaceCode(t, "tokens "+sub, skill, usagetelemetry.ErrorTokensSkillNotFound, tokensSkillNotFoundHint)
		}
	}

	requireWorkspaceCode(t, "run", skill, usagetelemetry.ErrorRunSkillNotFound, runSkillNotFoundHint)
	requireWorkspaceCode(t, "run", cwd, usagetelemetry.ErrorRunCwdUnavailable, cwdUnavailableHint)
	for _, command := range []string{"spec verify", "coverage", "tokens compare"} {
		assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode(command, skill, true), "%s admits no workspace skill code", command)
	}
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", errors.Join(skill, errors.New("other")), true))
	assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", errors.New(skill.Error()), true), "text is never read")
}

func runCheckForTest(t *testing.T, args ...string) error {
	t.Helper()
	cmd := newCheckCommand()
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs(args)
	return cmd.Execute()
}

func TestCheckMissingSkillIsCoded(t *testing.T) {
	empty := t.TempDir()
	t.Chdir(empty)
	err := runCheckForTest(t, "bogus")
	require.EqualError(t, err, `no workspace detected and "bogus" is not a file path`)
	requireWorkspaceCode(t, "check", err, usagetelemetry.ErrorCheckSkillNotFound, checkSkillNotFoundHint)

	require.NoError(t, os.Mkdir(filepath.Join(empty, "noskill"), 0o755))
	err = runCheckForTest(t, filepath.Join(empty, "noskill"))
	require.ErrorContains(t, err, "no SKILL.md found in")
	requireWorkspaceCode(t, "check", err, usagetelemetry.ErrorCheckSkillNotFound, checkSkillNotFoundHint)

	root := t.TempDir()
	writeCheckSkill(t, filepath.Join(root, "skills", "alpha"), "---\nname: alpha\ndescription: \"A test skill description.\"\n---\n# Body\n")
	t.Chdir(root)
	err = runCheckForTest(t, "bogus")
	require.ErrorContains(t, err, `skill "bogus" not found in workspace`)
	requireWorkspaceCode(t, "check", err, usagetelemetry.ErrorCheckSkillNotFound, checkSkillNotFoundHint)
}

func TestRunMissingSkillIsCoded(t *testing.T) {
	isolateUsageTelemetry(t)
	t.Chdir(t.TempDir())
	got := invokeCLI(t, "--no-update-check", "run", "bogus")
	assert.Equal(t, ExitError, got.code)
	assert.Contains(t, got.stderr, "no workspace detected and \"bogus\" is not a file path")
	assert.Contains(t, got.stderr, faultLine(usagetelemetry.ErrorRunSkillNotFound))

	root := t.TempDir()
	writeCheckSkill(t, filepath.Join(root, "skills", "alpha"), "---\nname: alpha\ndescription: \"A test skill description.\"\n---\n# Body\n")
	t.Chdir(root)
	got = invokeCLI(t, "--no-update-check", "run", "bogus")
	assert.Equal(t, ExitError, got.code)
	assert.Contains(t, got.stderr, "skill \"bogus\" not found in workspace")
	assert.Contains(t, got.stderr, faultLine(usagetelemetry.ErrorRunSkillNotFound))
}

func TestTokensMissingSkillIsCoded(t *testing.T) {
	root := t.TempDir()
	writeCheckSkill(t, filepath.Join(root, "skills", "alpha"), "---\nname: alpha\ndescription: \"A test skill description.\"\n---\n# Body\n")
	t.Chdir(root)
	for _, sub := range []string{"count", "profile"} {
		err := runTokensForTest(t, nil, sub, "bogus")
		require.ErrorContains(t, err, `skill "bogus" not found in workspace`, sub)
		requireWorkspaceCode(t, "tokens "+sub, err, usagetelemetry.ErrorTokensSkillNotFound, tokensSkillNotFoundHint)
	}
}

func TestRemovedWorkingDirectoryIsCoded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot remove the current directory")
	}
	isolateUsageTelemetry(t)
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.Remove(dir))
	err := runTokensForTest(t, nil, "count")
	require.ErrorIs(t, err, workspace.ErrCwdUnavailable)
	requireWorkspaceCode(t, "tokens count", err, usagetelemetry.ErrorTokensCwdUnavailable, cwdUnavailableHint)
	for _, args := range [][]string{nil, {"bogus"}} {
		err = runCheckForTest(t, args...)
		require.ErrorIs(t, err, workspace.ErrCwdUnavailable, "check %v", args)
		requireWorkspaceCode(t, "check", err, usagetelemetry.ErrorCheckCwdUnavailable, cwdUnavailableHint)
	}
	for _, args := range [][]string{{"run"}, {"run", "bogus"}} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, args...)...)
		assert.Equal(t, ExitError, got.code, args)
		assert.Contains(t, got.stderr, faultLine(usagetelemetry.ErrorRunCwdUnavailable), args)
	}
}
