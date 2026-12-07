package suggest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	waza "github.com/microsoft/waza"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/testutil/copilotfake"
	"github.com/stretchr/testify/require"
)

type generateTestEngine struct {
	responses []*execution.ExecutionResponse
	callIdx   int
}

func (e *generateTestEngine) Initialize(context.Context) error { return nil }

func (e *generateTestEngine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	if len(e.responses) == 0 {
		return nil, errors.New("no engine responses configured")
	}
	idx := e.callIdx
	e.callIdx++
	if idx < len(e.responses) {
		return e.responses[idx], nil
	}
	return e.responses[len(e.responses)-1], nil
}

func (e *generateTestEngine) Shutdown(context.Context) error { return nil }

func (e *generateTestEngine) SessionUsage(string) *models.UsageStats { return nil }

func writeGenerateSkill(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	raw := `---
name: suggest-skill
description: "Useful skill. USE FOR: summarize. DO NOT USE FOR: deploy."
---

# Suggest Skill

Summarize things.
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(raw), 0o644))
	return dir
}

func TestGenerateSurfacesSDKModelFailure(t *testing.T) {
	for _, selectionPass := range []bool{false, true} {
		t.Run(fmt.Sprintf("selection=%t", selectionPass), func(t *testing.T) {
			t.Setenv("COPILOT_BASE_URL", "")
			t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
			cause := &copilot.RPCError{Code: -32603, Message: `Execution failed: Model "unavailable-model" is not available.`}
			client := &copilotfake.Client{Send: func(options *copilot.CreateSessionOptions, _ copilot.MessageOptions) ([]copilot.SessionEvent, error) {
				require.Equal(t, "unavailable-model", options.Model)
				return nil, cause
			}}
			engine := execution.NewCopilotEngineBuilder("unavailable-model", &execution.CopilotEngineBuilderOptions{
				NewCopilotClient: func(*copilot.ClientOptions) execution.CopilotClient { return client },
			}).Build()
			require.NoError(t, engine.Initialize(t.Context()))
			t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
			opts := Options{SkillPath: writeGenerateSkill(t)}
			if selectionPass {
				opts.GraderDocs = waza.GraderDocsFS
			}
			_, err := Generate(t.Context(), engine, opts)
			require.ErrorIs(t, err, cause)
			require.ErrorContains(t, err, "waza models")
			require.ErrorContains(t, err, "--model <id>")
			require.EqualValues(t, 1, client.Creates.Load())
		})
	}
}

func TestBuildPromptIncludesSkillMetadata(t *testing.T) {
	raw := `---
name: prompt-skill
description: "Useful skill. USE FOR: summarize, explain. DO NOT USE FOR: coding, deployment."
---

# Prompt Skill

## Overview
This skill summarizes docs.
`

	var sk skill.Skill
	require.NoError(t, sk.UnmarshalText([]byte(raw)))
	sk.Path = filepath.Join(t.TempDir(), "SKILL.md")

	prompt := BuildPrompt(&sk, raw)
	require.Contains(t, prompt, "Name: prompt-skill")
	require.Contains(t, prompt, "Triggers (USE FOR): summarize, explain")
	require.Contains(t, prompt, "Anti-triggers (DO NOT USE FOR): coding, deployment")
	require.Contains(t, prompt, "waza eval YAML schema summary")
	require.Contains(t, prompt, "Skill content (SKILL.md)")
	require.Contains(t, prompt, "NEVER use bare strings")
	require.Contains(t, prompt, "required_skills")
	require.Contains(t, prompt, "Task YAML must use inputs")
}

func TestSelectionPromptIncludesGraderSummaries(t *testing.T) {
	raw := `---
name: test-skill
description: "A test skill."
---
# Test
`
	var sk skill.Skill
	require.NoError(t, sk.UnmarshalText([]byte(raw)))
	sk.Path = filepath.Join(t.TempDir(), "SKILL.md")

	data := buildPromptData(&sk, raw)
	prompt := renderSelectionPrompt(data)
	require.Contains(t, prompt, "selecting grader types")
	require.Contains(t, prompt, "Name: test-skill")
	require.Contains(t, prompt, "code: Assertion-based")
	require.Contains(t, prompt, "text: Text matching")
	require.Contains(t, prompt, "skill_invocation: Skill invocation")
}

func TestImplementationPromptIncludesGraderDocs(t *testing.T) {
	raw := `---
name: test-skill
description: "A test skill."
---
# Test
`
	var sk skill.Skill
	require.NoError(t, sk.UnmarshalText([]byte(raw)))
	sk.Path = filepath.Join(t.TempDir(), "SKILL.md")

	data := buildPromptData(&sk, raw)
	graderDocs := "### `code` - Assertion-Based Grader\nSome docs here."
	prompt := renderImplementationPrompt(data, graderDocs)
	require.Contains(t, prompt, "Grader documentation for the types you should use")
	require.Contains(t, prompt, "Assertion-Based Grader")
	require.Contains(t, prompt, "NEVER use bare strings")
}

func TestParseGraderSelectionStructured(t *testing.T) {
	input := "graders:\n  - code\n  - text\n  - skill_invocation\n"
	result := parseGraderSelection(input)
	require.Equal(t, []string{"code", "text", "skill_invocation"}, result)
}

func TestParseGraderSelectionBareList(t *testing.T) {
	input := "- code\n- text\n- file\n"
	result := parseGraderSelection(input)
	require.Equal(t, []string{"code", "text", "file"}, result)
}

func TestParseGraderSelectionFiltersInvalid(t *testing.T) {
	input := "graders:\n  - code\n  - not_a_real_grader\n  - text\n"
	result := parseGraderSelection(input)
	require.Equal(t, []string{"code", "text"}, result)
}

func TestParseGraderSelectionCodeFence(t *testing.T) {
	input := "```yaml\ngraders:\n  - text\n  - diff\n```\n"
	result := parseGraderSelection(input)
	require.Equal(t, []string{"text", "diff"}, result)
}

func TestParseGraderSelectionEmpty(t *testing.T) {
	result := parseGraderSelection("")
	require.Nil(t, result)
}

func TestGraderSummariesListsAllTypes(t *testing.T) {
	summaries := GraderSummaries()
	for _, graderType := range AvailableGraderTypes() {
		require.Contains(t, summaries, graderType+":")
	}
}

func TestLoadGraderDocsNilFS(t *testing.T) {
	result := LoadGraderDocs(nil, []string{"code", "text"})
	require.Equal(t, "", result)
}

func TestLoadGraderDocsFromEmbeddedFS(t *testing.T) {
	docs := LoadGraderDocs(waza.GraderDocsFS, []string{"code", "text"})
	require.Contains(t, docs, "Assertion-Based Grader")
	require.Contains(t, docs, "Text Matching Grader")
	// unknown types silently skipped
	docs2 := LoadGraderDocs(waza.GraderDocsFS, []string{"not_a_type"})
	require.Equal(t, "", docs2)
}

func TestGenerateSurfacesGraderSelectionEngineError(t *testing.T) {
	engine := &generateTestEngine{responses: []*execution.ExecutionResponse{
		{Success: false, ErrorMsg: "upstream rejected grader selection"},
	}}

	_, err := Generate(context.Background(), engine, Options{
		SkillPath:  writeGenerateSkill(t),
		GraderDocs: waza.GraderDocsFS,
	})

	require.ErrorContains(t, err, "grader selection: engine execution failed: upstream rejected grader selection")
	require.NotContains(t, err.Error(), "parsing suggest response")
}

func TestGenerateEmptyEngineErrorPreservesCause(t *testing.T) {
	cause := errors.New("private execution error")
	engine := &generateTestEngine{responses: []*execution.ExecutionResponse{
		{ExecutionCause: cause},
	}}

	_, err := Generate(context.Background(), engine, Options{
		SkillPath:  writeGenerateSkill(t),
		GraderDocs: waza.GraderDocsFS,
	})

	require.EqualError(t, err, "grader selection: engine execution failed")
	require.ErrorIs(t, err, cause)
}

func TestGenerateSurfacesImplementationEngineError(t *testing.T) {
	engine := &generateTestEngine{responses: []*execution.ExecutionResponse{
		{Success: true, FinalOutput: "graders:\n  - text\n"},
		{Success: false, ErrorMsg: "upstream rejected implementation request"},
	}}

	_, err := Generate(context.Background(), engine, Options{
		SkillPath:  writeGenerateSkill(t),
		GraderDocs: waza.GraderDocsFS,
	})

	require.ErrorContains(t, err, "getting suggestions: engine execution failed: upstream rejected implementation request")
	require.NotContains(t, err.Error(), "parsing suggest response")
}

func TestParseResponseStructuredYAML(t *testing.T) {
	resp := "```yaml\neval_yaml: |\n  name: generated-eval\n  description: generated\n  skill: sample\n  version: \"1.0\"\n  config:\n    trials_per_task: 1\n    timeout_seconds: 120\n    parallel: false\n    executor: mock\n    model: test\n  graders:\n    - type: code\n      name: has_output\n      config:\n        assertions:\n          - \\\"len(output) > 0\\\"\n  metrics:\n    - name: completion\n      weight: 1.0\n      threshold: 0.8\n  tasks:\n    - \"tasks/*.yaml\"\ntasks:\n  - path: tasks/basic.yaml\n    content: |\n      id: basic-001\n      name: Basic\n      inputs:\n        prompt: \"hello\"\nfixtures:\n  - path: fixtures/sample.txt\n    content: |\n      sample\n```"

	s, err := ParseResponse(resp)
	require.NoError(t, err)
	require.Equal(t, 1, len(s.Tasks))
	require.Equal(t, "tasks/basic.yaml", s.Tasks[0].Path)
	require.Equal(t, 1, len(s.Fixtures))
}

func TestParseResponseInvalid(t *testing.T) {
	_, err := ParseResponse("not valid yaml")
	require.Error(t, err)
}

func TestParseResponseEmpty(t *testing.T) {
	_, err := ParseResponse("")
	require.ErrorContains(t, err, "empty suggest response")
}

// TestParseResponseRejectsBareStringGraders verifies that grader entries
// must be objects with at least a "name" field, not bare strings.
func TestParseResponseRejectsBareStringGraders(t *testing.T) {
	// This is what an LLM might produce: graders as plain strings.
	// It must be rejected because []GraderConfig can't unmarshal strings.
	resp := `eval_yaml: |
  name: bad-eval
  description: graders are bare strings
  skill: test-skill
  version: "1.0"
  config:
    trials_per_task: 1
    timeout_seconds: 120
    parallel: false
    executor: mock
    model: test
  graders:
    - some_custom_grader
    - another_grader
  metrics:
    - name: completion
      weight: 1.0
      threshold: 0.8
  tasks:
    - "tasks/*.yaml"
`
	_, err := ParseResponse(resp)
	require.Error(t, err, "bare-string grader entries should be rejected")
}

// TestEvalYAMLRoundTrip verifies that valid eval YAML can be marshaled and
// then unmarshaled back into a EvalSpec without loss.
func TestEvalYAMLRoundTrip(t *testing.T) {
	evalYAML := `name: roundtrip-eval
description: test round-trip
skill: sample-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 300
  parallel: false
  executor: copilot-sdk
  model: gpt-4o
graders:
  - type: text
    name: check_keywords
    config:
      contains:
        - hello
  - type: skill_invocation
    name: skill_was_invoked
    config:
      required_skills:
        - my-skill
      mode: any_order
metrics:
  - name: task_completion
    weight: 1.0
    threshold: 0.8
tasks:
  - "tasks/*.yaml"
`
	err := validateEvalYAML(evalYAML)
	require.NoError(t, err)
}

func TestValidateEvalYAMLRejectsGraderMissingName(t *testing.T) {
	evalYAML := `name: bad-eval
description: grader missing name
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 120
  executor: mock
  model: test
graders:
  - type: code
    config:
      assertions:
        - "len(output) > 0"
metrics:
  - name: completion
    weight: 1.0
    threshold: 0.8
tasks:
  - "tasks/*.yaml"
`
	err := validateEvalYAML(evalYAML)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing required 'name'")
}

func TestValidateEvalYAMLRejectsGraderMissingType(t *testing.T) {
	evalYAML := `name: bad-eval
description: grader missing type
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 120
  executor: mock
  model: test
graders:
  - name: orphan_grader
metrics:
  - name: completion
    weight: 1.0
    threshold: 0.8
tasks:
  - "tasks/*.yaml"
`
	err := validateEvalYAML(evalYAML)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing required 'type'")
}

func TestWriteToDirWritesFiles(t *testing.T) {
	s := &Suggestion{
		EvalYAML: `name: generated-eval
description: generated
skill: sample
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 120
  parallel: false
  executor: mock
  model: test
graders:
  - type: code
    name: has_output
    config:
      assertions:
        - "len(output) > 0"
metrics:
  - name: completion
    weight: 1.0
    threshold: 0.8
tasks:
  - "tasks/*.yaml"`,
		Tasks: []GeneratedFile{
			{Path: "tasks/basic.yaml", Content: "id: basic-001\nname: Basic\ninputs:\n  prompt: \"hello\"", Confidence: 0.8, Rationale: "matches USE FOR"},
		},
		Fixtures: []GeneratedFile{
			{Path: "fixtures/sample.txt", Content: "sample"},
		},
	}

	outDir := t.TempDir()
	written, err := s.WriteToDir(outDir, WriteOptions{})
	require.NoError(t, err)
	require.Len(t, written, 3)

	evalData, err := os.ReadFile(filepath.Join(outDir, "eval.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(evalData), "name: generated-eval")

	taskData, err := os.ReadFile(filepath.Join(outDir, "tasks", "basic.yaml"))
	require.NoError(t, err)
	require.True(t, strings.Contains(string(taskData), "id: basic-001"))
}

func TestValidateInvalidConfigFields(t *testing.T) {
	invalidEvalYAML := `name: bad-eval
description: has unknown field
skill: test-skill
version: "1.0"
config:
  trials_per_task: 1
  timeout_seconds: 120
  executor: mock
  model: test
  unknown_field: should cause error
`
	err := validateEvalYAML(invalidEvalYAML)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown_field")
}

func TestValidateInvalidEvalSpecFields(t *testing.T) {
	invalidEvalYAML := `name: bad-eval
description: has unknown field
skill: test-skill
version: "1.0"
unknown_field: should cause error
config:
  trials_per_task: 1
  timeout_seconds: 120
  executor: mock
  model: test
`
	err := validateEvalYAML(invalidEvalYAML)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown_field")
}
