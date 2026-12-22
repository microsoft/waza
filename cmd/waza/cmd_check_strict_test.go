package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const strictTestDescription = "Extracts text from PDF files for review."

func writeStrictSkill(t *testing.T, dir, frontmatter string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	content := "---\n" + frontmatter + "description: " + strictTestDescription + "\n---\n\n# Skill\n\nBody.\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644))
}

// runCheckCLI runs `waza <args>` through the root command and the process
// exit mapping, returning stdout, diagnostics and the exit code.
func runCheckCLI(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := newRootCommand()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	code := reportExit(&stderr, err)
	return stdout.String(), stderr.String(), code
}

// normalizeCheckOutput drops the volatile JSON timestamp so outputs from two
// runs can be compared field for field.
func normalizeCheckOutput(t *testing.T, format, out string) string {
	t.Helper()
	if format != "json" {
		return out
	}
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	require.Contains(t, doc, "timestamp")
	delete(doc, "timestamp")
	normalized, err := json.Marshal(doc)
	require.NoError(t, err)
	return string(normalized)
}

func TestCheckCommand_StrictSpecExit(t *testing.T) {
	tests := []struct {
		name        string
		dir         string
		frontmatter string
		failedCheck string
	}{
		{name: "known good with low readiness", dir: "pdf-processing", frontmatter: "name: pdf-processing\n"},
		{name: "uppercase name", dir: "PDF-Processing", frontmatter: "name: PDF-Processing\n", failedCheck: "spec-name"},
		{name: "leading hyphen", dir: "-pdf", frontmatter: "name: -pdf\n", failedCheck: "spec-name"},
		{name: "consecutive hyphens", dir: "pdf--processing", frontmatter: "name: pdf--processing\n", failedCheck: "spec-name"},
		{name: "directory mismatch", dir: "double-hyphen", frontmatter: "name: pdf-processing\n", failedCheck: "spec-dir-match"},
		{name: "compatibility too long", dir: "pdf-processing", frontmatter: "name: pdf-processing\ncompatibility: " + strings.Repeat("x", 600) + "\n", failedCheck: "spec-compatibility"},
	}
	for _, tt := range tests {
		for _, format := range []string{"text", "json"} {
			t.Run(tt.name+"/"+format, func(t *testing.T) {
				skillDir := filepath.Join(t.TempDir(), tt.dir)
				writeStrictSkill(t, skillDir, tt.frontmatter)

				plain, plainErr, plainCode := runCheckCLI(t, "check", skillDir, "--format", format)
				strict, strictErr, strictCode := runCheckCLI(t, "check", skillDir, "--format", format, "--strict")

				assert.Equal(t, ExitSuccess, plainCode)
				assert.Empty(t, plainErr)
				assert.Equal(t, normalizeCheckOutput(t, format, plain), normalizeCheckOutput(t, format, strict),
					"--strict must not change stdout")
				if format == "text" {
					assert.Contains(t, plain, "Compliance Score: Low", "fixture must not meet heuristic readiness")
				}

				if tt.failedCheck == "" {
					assert.Equal(t, ExitSuccess, strictCode)
					assert.Empty(t, strictErr)
					return
				}
				assert.Equal(t, CheckExitSpecViolation, strictCode)
				assert.Contains(t, strictErr, "spec compliance failed for 1 skill(s)")
				assert.Contains(t, plain, tt.failedCheck)
			})
		}
	}
}

func TestCheckCommand_StrictWorkspaceReportsEverySkill(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			writeStrictSkill(t, filepath.Join(dir, "skills", "a-invalid"), "name: a--invalid\n")
			writeStrictSkill(t, filepath.Join(dir, "skills", "b-valid"), "name: b-valid\n")
			t.Chdir(dir)

			stdout, stderr, code := runCheckCLI(t, "check", "--format", format, "--strict")

			assert.Equal(t, CheckExitSpecViolation, code)
			assert.Contains(t, stderr, "spec compliance failed for 1 skill(s): a--invalid")
			assert.NotContains(t, stderr, "b-valid")
			if format == "text" {
				assert.Contains(t, stdout, "CHECK SUMMARY")
			}
			var names []string
			if format == "json" {
				var report checkJSONReport
				require.NoError(t, json.Unmarshal([]byte(stdout), &report))
				for _, s := range report.Skills {
					names = append(names, s.Name)
				}
				assert.ElementsMatch(t, []string{"a--invalid", "b-valid"}, names)
				return
			}
			assert.Contains(t, stdout, "a--invalid")
			assert.Contains(t, stdout, "b-valid")
		})
	}
}

func TestCheckCommand_StrictTargetBranches(t *testing.T) {
	t.Run("SKILL.md file path", func(t *testing.T) {
		skillDir := filepath.Join(t.TempDir(), "mismatch")
		writeStrictSkill(t, skillDir, "name: pdf-processing\n")
		_, stderr, code := runCheckCLI(t, "check", filepath.Join(skillDir, "SKILL.md"), "--strict")
		assert.Equal(t, CheckExitSpecViolation, code)
		assert.Contains(t, stderr, "pdf-processing")
	})
	t.Run("current directory", func(t *testing.T) {
		skillDir := filepath.Join(t.TempDir(), "mismatch")
		writeStrictSkill(t, skillDir, "name: pdf-processing\n")
		t.Chdir(skillDir)
		_, stderr, code := runCheckCLI(t, "check", "--strict")
		assert.Equal(t, CheckExitSpecViolation, code)
		assert.Contains(t, stderr, "pdf-processing")
	})
}

func TestCheckCommand_StrictKeepsErrorExit(t *testing.T) {
	skillDir := filepath.Join(t.TempDir(), "pdf-processing")
	writeStrictSkill(t, skillDir, "name: pdf--processing\n")

	_, stderr, code := runCheckCLI(t, "check", skillDir, "--format", "xml", "--strict")
	assert.Equal(t, ExitError, code)
	assert.Contains(t, stderr, "invalid format")

	_, stderr, code = runCheckCLI(t, "check", t.TempDir(), "--strict")
	assert.Equal(t, ExitError, code)
	assert.Contains(t, stderr, "no SKILL.md found")
}
