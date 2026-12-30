package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/require"
)

type qualityTestEngine struct {
	output     string
	err        error
	initCalled bool
	initErr    error
}

func (e *qualityTestEngine) Initialize(context.Context) error {
	e.initCalled = true
	return e.initErr
}

func (e *qualityTestEngine) Execute(_ context.Context, _ *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	if !e.initCalled {
		return nil, fmt.Errorf("initialize was not called before Execute!")
	}
	if e.err != nil {
		return nil, e.err
	}
	return &execution.ExecutionResponse{FinalOutput: e.output, Success: true}, nil
}

func (e *qualityTestEngine) Shutdown(context.Context) error         { return nil }
func (e *qualityTestEngine) SessionUsage(string) *models.UsageStats { return nil }

func writeQualitySkill(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	content := `---
name: quality-test-skill
description: "A test skill. USE FOR: testing, debugging. DO NOT USE FOR: production deploys."
---

# Quality Test Skill

## Overview
This skill helps with testing and debugging workflows.

## Steps
1. Analyze the test input
2. Generate appropriate test output
3. Report results

## Error Handling
If input is invalid, return an error message.
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644))
	return dir
}

const qualityValidJSON = `{
  "dimensions": [
    {"name": "clarity", "score": 4, "feedback": "Instructions are clear and well-structured."},
    {"name": "completeness", "score": 3, "feedback": "Missing some edge case documentation."},
    {"name": "trigger_precision", "score": 5, "feedback": "USE FOR and DO NOT USE FOR are precise and non-overlapping."},
    {"name": "scope_coverage", "score": 4, "feedback": "Scope is well-defined with clear boundaries."},
    {"name": "anti_patterns", "score": 3, "feedback": "Some steps could be more specific to avoid ambiguity."}
  ],
  "overall_score": 3.8,
  "summary": "A solid skill with good clarity and triggers. Completeness and anti-pattern avoidance could be improved."
}`

func TestQualityCommand_TableOutput(t *testing.T) {
	skillDir := writeQualitySkill(t)

	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{output: qualityValidJSON}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{skillDir})

	require.NoError(t, cmd.Execute())
	output := out.String()
	require.Contains(t, output, "clarity")
	require.Contains(t, output, "completeness")
	require.Contains(t, output, "trigger_precision")
	require.Contains(t, output, "scope_coverage")
	require.Contains(t, output, "anti_patterns")
	require.Contains(t, output, "Overall: 3.8/5.0")
}

func TestQualityCommand_JSONOutput(t *testing.T) {
	skillDir := writeQualitySkill(t)

	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{output: qualityValidJSON}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{skillDir, "--format", "json"})

	require.NoError(t, cmd.Execute())
	output := out.String()
	require.Contains(t, output, `"overall_score"`)
	require.Contains(t, output, `"dimensions"`)
	require.Contains(t, output, `"clarity"`)
}

// A rubric validation issue is a warning: the command prints the partial
// report and succeeds, so taxonomy 1.3's quality_judge_response_invalid
// boundary excludes it.
func TestQualityCommand_RubricValidationIssueWarnsAndSucceeds(t *testing.T) {
	skillDir := writeQualitySkill(t)

	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{output: strings.Replace(qualityValidJSON, `"overall_score": 3.8`, `"overall_score": 9`, 1)}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{skillDir})

	require.NoError(t, cmd.Execute())
	require.Contains(t, errOut.String(), "Warning: judge response validation: overall_score must be between 1.0 and 5.0")
	require.Contains(t, out.String(), "clarity")
}

func TestQualityCommand_InvalidFormat(t *testing.T) {
	skillDir := writeQualitySkill(t)

	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{output: qualityValidJSON}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	cmd.SetArgs([]string{skillDir, "--format", "xml"})

	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid format")
}

func TestQualityCommand_AuthError(t *testing.T) {
	skillDir := writeQualitySkill(t)

	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{
			initErr: &execution.CopilotFailure{Code: execution.CodeAuth, Err: fmt.Errorf(`copilot is not authenticated. Use any installed instance of copilot CLI and run "copilot login" before using this command`)},
		}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{skillDir})

	err := cmd.Execute()
	require.EqualError(t, err, `not authenticated — run "copilot login" first`)
	require.Equal(t, usagetelemetry.ErrorQualityJudgeAuthFailed, commandErrorCode("quality", err, true))
}

func TestQualityCommand_EngineError(t *testing.T) {
	skillDir := writeQualitySkill(t)

	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{err: fmt.Errorf("LLM unavailable")}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{skillDir})

	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "judge execution")
}

func TestQualityCommand_InvalidSkillRejectedBeforeRuntime(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-skill")
	empty := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(empty, "SKILL.md"), []byte(" \n"), 0o644))
	badFrontmatter := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(badFrontmatter, "SKILL.md"), []byte("---\nname: [unterminated\n---\n# Body\n"), 0o644))

	cases := []struct {
		name, path, want string
	}{
		{"missing", missing, "skill path does not exist"},
		{"empty", empty, "parsing SKILL.md"},
		{"malformed frontmatter", badFrontmatter, "parsing SKILL.md"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := newQualityEngine
			newQualityEngine = func(string) execution.AgentEngine {
				t.Fatal("quality must not create the judge runtime for invalid skill input")
				return nil
			}
			t.Cleanup(func() { newQualityEngine = orig })

			cmd := newQualityCommand()
			cmd.SetArgs([]string{tc.path, "--model", "judge-model"})

			err := cmd.Execute()
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestQualityCommand_CustomRubricNotYetSupported(t *testing.T) {
	skillDir := writeQualitySkill(t)

	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{output: qualityValidJSON}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	cmd.SetArgs([]string{skillDir, "--rubric", "custom.yaml"})

	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "not yet supported")
}

func TestQualityCommand_NoArgs(t *testing.T) {
	orig := newQualityEngine
	newQualityEngine = func(string) execution.AgentEngine {
		return &qualityTestEngine{output: qualityValidJSON}
	}
	t.Cleanup(func() { newQualityEngine = orig })

	cmd := newQualityCommand()
	err := cmd.Execute()
	require.Error(t, err) // cobra requires exactly 1 arg
}
