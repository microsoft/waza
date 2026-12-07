package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/preflight"
	"github.com/stretchr/testify/require"
)

type requiredSkillCLITestCase struct {
	name, path, required, requiredYAML, disabled string
	symlinkName                                  string
	invalid                                      bool
	files                                        map[string]string
	nonregular, malformed                        bool
	symlinkDirectory                             bool
}

func TestRequiredSkillCollectionCLI(t *testing.T) {
	binary := buildRecoveryCLI(t)
	const wantedAgent = "---\nname: wanted\ndescription: Valid\n---\nBody\n"
	const otherAgent = "---\nname: other\ndescription: Valid\n---\nBody\n"
	for _, tc := range []requiredSkillCLITestCase{
		{name: "collection child", path: "skills", required: "example"},
		{name: "direct directory", path: "skills/example", required: "example"},
		{name: "missing child", path: "skills", required: "missing", invalid: true},
		{name: "disabled child", path: "skills", required: "example", disabled: "  disabled_skills: [example]\n", invalid: true},
		{name: "enabled sibling", path: "skills", required: "other", disabled: "  disabled_skills: [example]\n"},
		{name: "direct agent", path: "skills", required: "wanted", files: map[string]string{"review.agent.md": wantedAgent}},
		{name: "nonmatching direct agent then child", path: "skills", required: "wanted", files: map[string]string{"a.agent.md": otherAgent, "child/SKILL.md": wantedAgent}},
		{name: "matching among direct agents", path: "skills", required: "wanted", files: map[string]string{"a.agent.md": otherAgent, "b.agent.md": wantedAgent}},
		{name: "direct skill precedence", path: "skills", required: "wanted", files: map[string]string{"SKILL.md": wantedAgent, "review.agent.md": otherAgent, "child/SKILL.md": otherAgent}},
		{name: "direct skill blocks child", path: "skills", required: "wanted", files: map[string]string{"SKILL.md": otherAgent, "child/SKILL.md": wantedAgent}, invalid: true},
		{name: "missing agent name fallback", path: "skills", required: "review", files: map[string]string{"review.agent.md": "---\ndescription: Valid\n---\nBody\n"}},
		{name: "trimmed agent name and case folding", path: "skills", required: "WaNtEd", files: map[string]string{"review.agent.md": "---\nname: ' wanted '\n---\nBody\n"}},
		{name: "whitespace only agent name fallback", path: "skills", required: "review", files: map[string]string{"review.agent.md": "---\nname: '  '\n---\nBody\n"}},
		{name: "empty agent filename cannot satisfy empty requirement", path: "skills", requiredYAML: `""`, files: map[string]string{".agent.md": "---\ndescription: Valid\n---\nBody\n"}, invalid: true},
		{name: "empty agent filename permits later agent", path: "skills", required: "wanted", files: map[string]string{".agent.md": "---\ndescription: Valid\n---\nBody\n", "review.agent.md": wantedAgent}},
		{name: "empty agent filename permits child fallback", path: "skills", required: "wanted", files: map[string]string{".agent.md": "---\ndescription: Valid\n---\nBody\n", "child/SKILL.md": wantedAgent}},
		{name: "malformed agent", path: "skills", required: "wanted", files: map[string]string{"review.agent.md": "---\nname: [private-payload\n---\n"}, invalid: true, malformed: true},
		{name: "malformed direct agent blocks child", path: "skills", required: "wanted", files: map[string]string{"review.agent.md": "---\nname: [private-payload\n---\n", "child/SKILL.md": wantedAgent}, invalid: true, malformed: true},
		{name: "malformed then valid agent", path: "skills", required: "wanted", files: map[string]string{"a.agent.md": "---\nname: [private-payload\n---\n", "b.agent.md": wantedAgent}, invalid: true, malformed: true},
		{name: "valid then malformed agent", path: "skills", required: "wanted", files: map[string]string{"a.agent.md": wantedAgent, "b.agent.md": "---\nname: [private-payload\n---\n", "c.agent.md": otherAgent}, malformed: true},
		{name: "agent named child directory", path: "skills", required: "wanted", files: map[string]string{"folder.agent.md/SKILL.md": wantedAgent}},
		{name: "hidden directory excluded", path: "skills", required: "wanted", files: map[string]string{".hidden/SKILL.md": wantedAgent}, invalid: true},
		{name: "vendor directory excluded", path: "skills", required: "wanted", files: map[string]string{"vendor/SKILL.md": wantedAgent}, invalid: true},
		{name: "node modules excluded", path: "skills", required: "wanted", files: map[string]string{"node_modules/SKILL.md": wantedAgent}, invalid: true},
		{name: "grandchild excluded", path: "skills", required: "wanted", files: map[string]string{"outer/child/SKILL.md": wantedAgent}, invalid: true},
		{name: "regular agent symlink", path: "skills", required: "wanted", symlinkName: "review.agent.md"},
		{name: "regular skill symlink", path: "skills", required: "wanted", symlinkName: "SKILL.md"},
		{name: "nonregular definition", path: "skills", required: "wanted", nonregular: true, invalid: true},
		{name: "agent symlink to directory", path: "skills", required: "wanted", symlinkName: "review.agent.md", symlinkDirectory: true, nonregular: true, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRequiredSkillCLIFixture(t, dir, tc, wantedAgent)
			code := 0
			if tc.invalid {
				code = 1
			}
			output, preflightStderr := adapterProcess(t, binary, dir, nil, code, "--no-telemetry", "--no-update-check", "preflight", "eval.yaml", "--format", "json")
			var report preflight.Report
			require.NoError(t, json.Unmarshal(output, &report), string(output))
			require.Len(t, report.Tasks, 1)
			require.Equal(t, tc.invalid, report.Failed(false))
			assertRequiredSkillDiagnostics(t, report, tc.required, tc.invalid, tc.nonregular)
			runCode := 0
			if tc.invalid {
				runCode = 2
			}
			_, stderr := adapterProcess(t, binary, dir, nil, runCode, "--no-telemetry", "--no-update-check",
				"run", "eval.yaml", "--no-cache", "--output", "results.json", "--no-summary")
			resultPath := filepath.Join(dir, "results.json")
			if tc.malformed {
				require.Contains(t, preflightStderr, "skipping malformed definition")
				require.Contains(t, stderr, "skipping malformed skill definition")
				require.NotContains(t, preflightStderr+stderr+string(output), "private-payload")
			}
			if tc.invalid {
				assertInvalidRequiredSkillRun(t, stderr, tc.required, tc.nonregular)
				require.NoFileExists(t, resultPath)
				return
			}
			outcome, err := models.LoadEvaluationOutcome(resultPath)
			require.NoError(t, err)
			require.Len(t, outcome.TestOutcomes, 1)
			require.Equal(t, models.StatusPassed, outcome.TestOutcomes[0].Status)
			require.False(t, outcome.TestOutcomes[0].Cached)
			require.Len(t, outcome.TestOutcomes[0].Runs, 1)
			require.Equal(t, models.StatusPassed, outcome.TestOutcomes[0].Runs[0].Status)
			require.Equal(t, 1, outcome.Digest.Succeeded)
			require.Zero(t, outcome.Digest.Errors)
		})
	}
}

func writeRequiredSkillCLIFixture(t *testing.T, dir string, tc requiredSkillCLITestCase, wantedAgent string) {
	t.Helper()
	require.NoError(t, validateCLIIsolation(dir))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o700))
	if tc.files == nil && tc.symlinkName == "" && !tc.nonregular {
		for _, name := range []string{"example", "other"} {
			skillDir := filepath.Join(dir, "skills", name)
			require.NoError(t, os.MkdirAll(skillDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"),
				[]byte("---\nname: "+name+"\ndescription: Local skill\n---\nRespond.\n"), 0o600))
		}
	}
	for path, content := range tc.files {
		full := filepath.Join(dir, "skills", filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	if tc.symlinkName != "" {
		target := filepath.Join(dir, "definition.md")
		if tc.symlinkDirectory {
			require.NoError(t, os.Mkdir(target, 0o700))
		} else {
			require.NoError(t, os.WriteFile(target, []byte(wantedAgent), 0o600))
		}
		err := os.Symlink(target, filepath.Join(dir, "skills", tc.symlinkName))
		if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
			t.Skipf("symlinks unavailable: %v", err)
		}
		require.NoError(t, err)
	}
	if tc.nonregular && !tc.symlinkDirectory {
		require.NoError(t, os.Mkdir(filepath.Join(dir, "skills", "SKILL.md"), 0o700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"),
		[]byte("id: hello\nname: Hello\ninputs: {prompt: Say hello}\n"), 0o600))
	requiredYAML := tc.requiredYAML
	if requiredYAML == "" {
		requiredYAML = tc.required
	}
	eval := fmt.Sprintf(`schemaVersion: "2.0"
name: required-skill
scenario: local-workflow
version: "1.0"
config:
  executor: mock
  model: mock
  trials_per_task: 1
  timeout_seconds: 10
  skill_directories: [%s]
  required_skills: [%s]
%smetrics: [{name: accuracy, weight: 1, threshold: 1}]
tasks: [task.yaml]
graders:
  - type: text
    name: response
    config:
      regex_match: ["(?s).+"]
`, tc.path, requiredYAML, tc.disabled)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o600))
}

func assertRequiredSkillDiagnostics(t *testing.T, report preflight.Report, required string, invalid, nonregular bool) {
	t.Helper()
	foundInvalid := false
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "skill.required" && diagnostic.State == preflight.Invalid {
			foundInvalid = true
			if nonregular {
				require.Contains(t, diagnostic.Message, "not a regular file")
			} else {
				require.Contains(t, diagnostic.Message, "required skills not found")
				if required != "" {
					require.Contains(t, diagnostic.Message, required)
				}
			}
		}
	}
	require.Equal(t, invalid, foundInvalid, "%+v", report.Diagnostics)
}

func assertInvalidRequiredSkillRun(t *testing.T, stderr, required string, nonregular bool) {
	t.Helper()
	require.Contains(t, stderr, "required skills not found")
	if required != "" {
		require.Contains(t, stderr, required)
	}
	if nonregular {
		require.Contains(t, stderr, "not a regular file")
	}
}
