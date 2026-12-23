package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runCheckForError(t *testing.T, dir string, args ...string) error {
	t.Helper()
	t.Chdir(dir)
	cmd := newCheckCommand()
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs(args)
	err := cmd.Execute()
	require.Error(t, err)
	return err
}

func writeCheckSkill(t *testing.T, dir, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644))
}

func TestCheckErrorCodes(t *testing.T) {
	valid := "---\nname: alpha\ndescription: \"A test skill description.\"\n---\n# Body\n"
	cases := map[string]struct {
		setup   func(t *testing.T, dir string)
		args    []string
		code    usagetelemetry.ErrorCode
		message string
	}{
		"empty directory": {func(*testing.T, string) {}, nil, usagetelemetry.ErrorCheckSkillNotFound, "no SKILL.md found in "},
		"missing path":    {func(*testing.T, string) {}, []string{"./missing"}, usagetelemetry.ErrorCheckSkillNotFound, "no SKILL.md found in "},
		"unknown name": {func(t *testing.T, dir string) { writeCheckSkill(t, filepath.Join(dir, "skills", "alpha"), valid) },
			[]string{"bogus"}, usagetelemetry.ErrorCheckSkillNotFound, `skill "bogus" not found in workspace`},
		"empty file": {func(t *testing.T, dir string) { writeCheckSkill(t, dir, "  \n") },
			nil, usagetelemetry.ErrorCheckSkillInvalid, "parsing SKILL.md: SKILL.md is empty"},
		"unclosed frontmatter": {func(t *testing.T, dir string) { writeCheckSkill(t, dir, "---\nname: alpha\n") },
			nil, usagetelemetry.ErrorCheckSkillInvalid, "closing frontmatter delimiter not found"},
		"invalid yaml": {func(t *testing.T, dir string) { writeCheckSkill(t, dir, "---\nname: [alpha\n---\n# Body\n") },
			nil, usagetelemetry.ErrorCheckSkillInvalid, "unmarshalling frontmatter"},
		"invalid workspace skill": {func(t *testing.T, dir string) {
			writeCheckSkill(t, filepath.Join(dir, "skills", "alpha"), "---\nname: [alpha\n---\n# Body\n")
		}, nil, usagetelemetry.ErrorCheckSkillInvalid, "checking skill alpha: parsing SKILL.md"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(t, dir)
			err := runCheckForError(t, dir, tc.args...)
			assert.Contains(t, err.Error(), tc.message, "diagnostic text is unchanged")

			code := commandErrorCode("check", err, true)
			require.Equal(t, tc.code, code)
			spec, ok := usagetelemetry.LookupError(code)
			require.True(t, ok)
			assert.Equal(t, usagetelemetry.FaultUser, spec.Fault)
			assert.Equal(t, "input", spec.Stage)
			assert.NotEmpty(t, spec.Hint)
			assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", err, false), "setup errors stay uncoded")
			assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("tokens check", err, true), "codes are per command")
		})
	}
}

func TestCheckErrorCodesRejectUnknownAndMixedCauses(t *testing.T) {
	missing := &checkSkillMissingError{dir: "x"}
	for name, err := range map[string]error{
		"permission":   fmt.Errorf("checking SKILL.md: %w", fs.ErrPermission),
		"mixed causes": errors.Join(missing, errors.New("tokenizer failed")),
		"text only":    errors.New("no SKILL.md found in x"),
	} {
		assert.Equal(t, usagetelemetry.NoErrorCode, commandErrorCode("check", err, true), name)
	}
	wrapped := fmt.Errorf("checking skill alpha: %w", missing)
	assert.Equal(t, usagetelemetry.ErrorCheckSkillNotFound, commandErrorCode("check", errors.Join(wrapped, missing), true),
		"one distinct cause stays classified")
}
