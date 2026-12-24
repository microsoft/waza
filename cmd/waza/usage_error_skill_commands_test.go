package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/generate"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyNewEvalErrorAdmitsOutputFailuresOnlyAtTheScaffoldBoundary(t *testing.T) {
	denied := &fs.PathError{Op: "open", Path: "evals/x/eval.yaml", Err: fs.ErrPermission}
	exists := &scaffoldExistsError{path: "evals/x/eval.yaml"}
	missing := &fs.PathError{Op: "open", Path: "skills/x/SKILL.md", Err: fs.ErrNotExist}

	for name, tc := range map[string]struct {
		err  error
		want usagetelemetry.ErrorCode
	}{
		"options":                {withSentinel(errNewEvalInvalidOptions, errors.New("bad name")), usagetelemetry.ErrorNewEvalInvalidOptions},
		"exists":                 {&scaffoldWriteError{err: exists}, usagetelemetry.ErrorNewEvalOutputExists},
		"write failed":           {&scaffoldWriteError{err: fmt.Errorf("creating x: %w", denied)}, usagetelemetry.ErrorNewEvalOutputWriteFailed},
		"exclusive create clash": {&scaffoldWriteError{err: &fs.PathError{Op: "open", Path: "x", Err: fs.ErrExist}}, usagetelemetry.ErrorNewEvalOutputExists},
		"write with cleanup":     {&scaffoldWriteError{err: errors.Join(denied, scaffoldCleanupFailure(errors.New("rollback")))}, usagetelemetry.NoErrorCode},
		"close failure":          {&scaffoldWriteError{err: scaffoldCleanupFailure(&fs.PathError{Op: "close", Path: "x", Err: fs.ErrClosed})}, usagetelemetry.NoErrorCode},
		"untyped write":          {&scaffoldWriteError{err: errors.New("disk full")}, usagetelemetry.NoErrorCode},
		"path error outside":     {fmt.Errorf("creating x: %w", denied), usagetelemetry.NoErrorCode},
		"exists text only":       {errors.New(exists.Error()), usagetelemetry.NoErrorCode},
		"skill not found":        {&newEvalSkillLookupError{err: errors.New("SKILL.md not found")}, usagetelemetry.ErrorNewEvalSkillUnavailable},
		"skill vanished":         {skillParseError("SKILL.md", missing), usagetelemetry.ErrorNewEvalSkillUnavailable},
		"skill unreadable":       {skillParseError("SKILL.md", denied), usagetelemetry.NoErrorCode},
		"skill frontmatter":      {skillParseError("SKILL.md", fmt.Errorf("x: %w", generate.ErrInvalidFrontmatter)), usagetelemetry.ErrorNewEvalSkillInvalid},
		"skill read error":       {skillParseError("SKILL.md", fmt.Errorf("reading skill file: %w", bufio.ErrTooLong)), usagetelemetry.NoErrorCode},
		"other sentinel":         {withSentinel(errors.New("other"), errors.New("x")), usagetelemetry.NoErrorCode},
		"distinct causes joined": {errors.Join(&scaffoldWriteError{err: exists}, withSentinel(errNewEvalInvalidOptions, errors.New("x"))), usagetelemetry.NoErrorCode},
	} {
		assert.Equal(t, tc.want, classifyNewEvalError(tc.err), name)
	}
	assert.NoError(t, scaffoldCleanupFailure(nil))
}

// Every code these commands emit is registered as a setup or service fault
// with a hint, so the CLI never calls one a possible waza bug.
func TestSkillCommandCodesCarryFaultAndHint(t *testing.T) {
	for _, code := range []usagetelemetry.ErrorCode{
		usagetelemetry.ErrorNewEvalInvalidOptions, usagetelemetry.ErrorNewEvalSkillUnavailable,
		usagetelemetry.ErrorNewEvalSkillInvalid, usagetelemetry.ErrorNewEvalOutputExists,
		usagetelemetry.ErrorNewEvalOutputWriteFailed,
	} {
		spec, ok := usagetelemetry.LookupError(code)
		require.True(t, ok, code)
		assert.NotEqual(t, usagetelemetry.FaultWaza, spec.Fault, code)
		line := faultLine(code)
		assert.Contains(t, line, "("+string(code)+"), not a waza bug. "+spec.Hint, code)
	}
}

func TestNewEvalCommandFailuresAreClassified(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "my-skill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "my-skill", "SKILL.md"), []byte("---\nname: my-skill\ndescription: Analyze logs.\n---\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills", "broken"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "broken", "SKILL.md"), []byte("---\nname: [unterminated\n---\n"), 0o644))
	t.Chdir(dir)

	run := func(args ...string) (usagetelemetry.ErrorCode, error) {
		root := newRootCommand()
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(append([]string{"new", "eval"}, args...))
		err := root.Execute()
		return commandErrorCode("new eval", err, true), err
	}

	code, _ := run("my-skill")
	require.Equal(t, usagetelemetry.NoErrorCode, code)
	for name, tc := range map[string]struct {
		args []string
		want usagetelemetry.ErrorCode
	}{
		"invalid name":      {[]string{"../escape"}, usagetelemetry.ErrorNewEvalInvalidOptions},
		"template alone":    {[]string{"x", "--template", "basic"}, usagetelemetry.ErrorNewEvalInvalidOptions},
		"missing skill":     {[]string{"missing-skill"}, usagetelemetry.ErrorNewEvalSkillUnavailable},
		"bad frontmatter":   {[]string{"broken"}, usagetelemetry.ErrorNewEvalSkillInvalid},
		"existing output":   {[]string{"my-skill"}, usagetelemetry.ErrorNewEvalOutputExists},
		"existing scenario": {[]string{"my-skill", "--scenario"}, usagetelemetry.ErrorNewEvalOutputExists},
	} {
		code, err := run(tc.args...)
		require.Error(t, err, name)
		assert.Equal(t, tc.want, code, "%s: %v", name, err)
	}
}
