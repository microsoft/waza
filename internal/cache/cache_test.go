package cache

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/microsoft/waza/internal/hooks"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCacheKeyIncludesFrozenFixtureDeclarationsAtBothScopes(t *testing.T) {
	for _, taskScope := range []bool{false, true} {
		t.Run(fmt.Sprintf("task=%t", taskScope), func(t *testing.T) {
			spec, task := &models.EvalSpec{}, &models.TestCase{}
			var params models.PromptGraderParameters
			require.NoError(t, json.Unmarshal([]byte(`{"prompt":"Judge.","evidence_context":{}}`), &params))
			config := models.GraderConfig{Identifier: "judge", Kind: models.GraderKindPrompt, Parameters: params}
			set := func() {
				config.Parameters = params
				if taskScope {
					task.Validators = []models.ValidatorInline{{Identifier: config.Identifier, Kind: config.Kind, Parameters: params}}
				} else {
					spec.Graders = []models.GraderConfig{config}
				}
			}
			set()
			baseline, err := CacheKey(spec, task, "")
			require.NoError(t, err)
			values := []string{}
			params.EvidenceContext.NonSecretLiterals = &values
			set()
			empty, err := CacheKey(spec, task, "")
			require.NoError(t, err)
			require.NotEqual(t, baseline, empty, "explicit empty declaration retains its presence")
			values = []string{"PROJ-1"}
			declared, err := CacheKey(spec, task, "")
			require.NoError(t, err)
			require.NotEqual(t, empty, declared)
			values[0] = "PROJ-2"
			changed, err := CacheKey(spec, task, "")
			require.NoError(t, err)
			require.NotEqual(t, declared, changed)
		})
	}
}

func TestCacheKeyMCPEffectiveFixtures(t *testing.T) {
	dir := t.TempDir()
	fixtures := filepath.Join(dir, "mcp")
	require.NoError(t, os.Mkdir(fixtures, 0700))
	fixture := filepath.Join(fixtures, "read.json")
	require.NoError(t, os.WriteFile(fixture, []byte(`{"responses":[{"sequence":[{"return":1},{"return":2}]}]}`), 0600))
	spec := &models.EvalSpec{SchemaVersion: models.ScenarioSchemaVersion,
		MCPMocks: []models.MCPMockConfig{{Name: "counter", Fixtures: "mcp"}}}
	task := &models.TestCase{TestID: "cache"}
	contextDir := t.TempDir()
	key, err := CacheKeyWithSpecDir(spec, task, contextDir, dir)
	require.NoError(t, err)
	legacyCaller, err := CacheKey(spec, task, dir)
	require.NoError(t, err)
	require.Equal(t, key, legacyCaller)

	require.NoError(t, os.WriteFile(fixture, []byte(`{"responses":[{"sequence":[{"return":3},{"return":2}]}]}`), 0600))
	changed, err := CacheKeyWithSpecDir(spec, task, contextDir, dir)
	require.NoError(t, err)
	require.NotEqual(t, key, changed)

	spec.MCPMocks[0].Tools = map[string]models.MCPMockTool{"read": {
		Responses: []models.MCPMockResponse{{Return: "inline override"}},
	}}
	overridden, err := CacheKeyWithSpecDir(spec, task, contextDir, dir)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fixture, []byte(`{"responses":[{"sequence":[{"return":4}]}]}`), 0600))
	same, err := CacheKeyWithSpecDir(spec, task, contextDir, dir)
	require.NoError(t, err)
	require.Equal(t, overridden, same, "overridden fixture responses are not effective behavior")
	spec.MCPMocks[0].Fixtures = fixtures
	absolute, err := CacheKeyWithSpecDir(spec, task, contextDir, dir)
	require.NoError(t, err)
	require.Equal(t, same, absolute, "equivalent relative and absolute fixture paths resolve identically")
	require.NoError(t, os.WriteFile(filepath.Join(fixtures, "ignored.txt"), []byte("not a tool"), 0600))
	ignored, err := CacheKeyWithSpecDir(spec, task, contextDir, dir)
	require.NoError(t, err)
	require.Equal(t, same, ignored)
}

func TestCacheKeyMCPRejectsUnresolvedConfig(t *testing.T) {
	for _, invalid := range []string{"missing-fixtures", "invalid-version", "external-schema", "unmarshalable-output"} {
		t.Run(invalid, func(t *testing.T) {
			dir := t.TempDir()
			spec := &models.EvalSpec{SchemaVersion: models.ScenarioSchemaVersion,
				MCPMocks: []models.MCPMockConfig{{Name: "counter", Tools: map[string]models.MCPMockTool{
					"read": {Responses: []models.MCPMockResponse{{Sequence: []models.MCPMockStep{{Return: 1}}}}},
				}}}}
			switch invalid {
			case "missing-fixtures":
				spec.MCPMocks[0].Fixtures = "missing"
			case "invalid-version":
				spec.SchemaVersion = "1.4"
			case "external-schema":
				spec.MCPMocks[0].Tools["read"].Responses[0].MatchSchema = map[string]any{"$ref": "file:///unavailable-cache-schema.json"}
			case "unmarshalable-output":
				spec.MCPMocks[0].Tools["read"].Responses[0].Sequence[0].Return = make(chan int)
			}
			key, err := CacheKeyWithSpecDir(spec, &models.TestCase{}, dir, dir)
			require.Error(t, err)
			require.Empty(t, key)
			if invalid == "external-schema" {
				require.ErrorContains(t, err, "external schema references are unavailable offline")
			}
			if invalid == "unmarshalable-output" {
				require.ErrorContains(t, err, "marshaling MCP mocks for cache")
			}
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Empty(t, entries, "cache resolution must not materialize subprocess configuration or state")
		})
	}
}

func TestCacheKey(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{
			Name: "test-spec",
		},
		SkillName: "test-skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
		},
		Graders: []models.GraderConfig{
			{Kind: models.GraderKindText, Identifier: "test-grader"},
		},
	}

	task := &models.TestCase{
		TestID:      "test-1",
		DisplayName: "Test Task",
		Stimulus: models.TaskStimulus{
			Message: "Do something",
			Resources: []models.ResourceRef{
				{Location: "file1.txt"},
				{Location: "file2.txt"},
			},
		},
	}

	tempDir := t.TempDir()

	// Create fixture files
	file1 := filepath.Join(tempDir, "file1.txt")
	file2 := filepath.Join(tempDir, "file2.txt")
	require.NoError(t, os.WriteFile(file1, []byte("content1"), 0644))
	require.NoError(t, os.WriteFile(file2, []byte("content2"), 0644))

	// Generate key
	key1, err := CacheKey(spec, task, tempDir)
	require.NoError(t, err)
	assert.NotEmpty(t, key1)
	assert.Len(t, key1, 64) // SHA256 hex is 64 chars

	// Same inputs should produce same key
	key2, err := CacheKey(spec, task, tempDir)
	require.NoError(t, err)
	assert.Equal(t, key1, key2)
}

func TestCacheKey_HookInputsChangeKey(t *testing.T) {
	task := &models.TestCase{TestID: "hook-task", Stimulus: models.TaskStimulus{Message: "go"}}
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "hook-eval"},
		Config:       models.Config{ModelID: "mock"},
		Inputs:       map[string]string{"marker": "first"},
		Hooks: hooks.HooksConfig{
			BeforeTask: []hooks.HookConfig{{Command: "select {{.Vars.marker}}"}},
		},
	}

	first, err := CacheKey(spec, task, "")
	require.NoError(t, err)
	spec.Inputs["marker"] = "second"
	second, err := CacheKey(spec, task, "")
	require.NoError(t, err)

	require.NotEqual(t, first, second)
}

func TestCacheKey_DifferentModelChangesKey(t *testing.T) {
	spec1 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
		},
	}

	spec2 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4o", // Different model
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
		},
	}

	task := &models.TestCase{
		TestID:      "test-1",
		DisplayName: "Test",
		Stimulus: models.TaskStimulus{
			Message: "Test",
		},
	}

	key1, err := CacheKey(spec1, task, "")
	require.NoError(t, err)

	key2, err := CacheKey(spec2, task, "")
	require.NoError(t, err)

	assert.NotEqual(t, key1, key2)
}

func TestCacheKey_DifferentSkillPathsChangesKey(t *testing.T) {
	spec1 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
			SkillPaths: []string{"skills/my-skill"},
		},
	}

	spec2 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
			SkillPaths: []string{}, // No skills (baseline pass)
		},
	}

	task := &models.TestCase{
		TestID:      "test-1",
		DisplayName: "Test",
		Stimulus: models.TaskStimulus{
			Message: "Test",
		},
	}

	key1, err := CacheKey(spec1, task, "")
	require.NoError(t, err)

	key2, err := CacheKey(spec2, task, "")
	require.NoError(t, err)

	assert.NotEqual(t, key1, key2, "with-skills and without-skills runs must have different cache keys")
}

func TestCacheKeyAgentDirectoriesDeclarationAndTaskPresence(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		Config: models.Config{
			ModelID: "model", EngineType: "copilot-sdk", TimeoutSec: 30,
		},
	}
	task := &models.TestCase{TestID: "task", Stimulus: models.TaskStimulus{Message: "hello"}}

	unset, err := CacheKey(spec, task, "")
	require.NoError(t, err)
	spec.Config.AgentPaths = models.AgentPathList{}
	empty, err := CacheKey(spec, task, "")
	require.NoError(t, err)
	require.Equal(t, unset, empty, "omitted and empty eval-level agent directories preserve the historical key")

	spec.Config.AgentPaths = models.AgentPathList{"agents-a"}
	first, err := CacheKey(spec, task, "")
	require.NoError(t, err)
	spec.Config.AgentPaths = models.AgentPathList{"agents-b"}
	second, err := CacheKey(spec, task, "")
	require.NoError(t, err)
	require.NotEqual(t, first, second)

	spec.Config.AgentPaths = models.AgentPathList{"agents-a"}
	explicitEmpty := models.AgentPathList{}
	task.AgentPaths = &explicitEmpty
	cleared, err := CacheKey(spec, task, "")
	require.NoError(t, err)
	task.AgentPaths = nil
	inherited, err := CacheKey(spec, task, "")
	require.NoError(t, err)
	require.NotEqual(t, cleared, inherited, "an explicit task clear differs from inheritance")
}

func TestCacheKeyWithInputs_AgentDirectoryTree(t *testing.T) {
	spec := &models.EvalSpec{Config: models.Config{ModelID: "m"}}
	task := &models.TestCase{TestID: "t"}
	agentDir := t.TempDir()
	agentFile := filepath.Join(agentDir, "reviewer.agent.md")
	outputFile := filepath.Join(agentDir, "results.json")
	require.NoError(t, os.WriteFile(agentFile, []byte("# Reviewer v1\n"), 0o644))

	key := func() string {
		got, err := CacheKeyWithInputs(spec, task, "", "", &ConsumedInputs{
			AgentDirs:    []string{agentDir},
			ExcludePaths: []string{outputFile},
		})
		require.NoError(t, err)
		return got
	}

	original := key()
	require.NoError(t, os.WriteFile(agentFile, []byte("# Reviewer v2\n"), 0o644))
	edited := key()
	require.NotEqual(t, original, edited, "editing an agent definition must miss")

	require.NoError(t, os.WriteFile(outputFile, []byte(`{"status":"passed"}`), 0o644))
	require.Equal(t, edited, key(), "run outputs beneath an agent directory must not change the key")
}

func TestCacheKeyWithInputs_AgentDirectoryHashError(t *testing.T) {
	spec := &models.EvalSpec{Config: models.Config{ModelID: "m"}}
	task := &models.TestCase{TestID: "t"}
	invalidPath := filepath.Join(t.TempDir(), "invalid\x00name")

	key, err := CacheKeyWithInputs(spec, task, "", "", &ConsumedInputs{AgentDirs: []string{invalidPath}})
	require.Error(t, err)
	require.Empty(t, key)
	require.ErrorContains(t, err, "agent directory")
}

func TestCacheKey_TriggerSkillRoutingChangesKey(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
		},
	}
	task := &models.TestCase{
		TestID:      "test-1",
		DisplayName: "Test",
		Stimulus:    models.TaskStimulus{Message: "Test"},
	}

	withoutRouting, err := CacheKey(spec, task, "")
	require.NoError(t, err)

	spec.Config.TriggerSkillRouting = true
	withRouting, err := CacheKey(spec, task, "")
	require.NoError(t, err)

	assert.NotEqual(t, withoutRouting, withRouting)
}

// #1688 salts only routing-enabled keys; all other key bytes stay unchanged.
func TestWriteSkillRoutingFlagsSaltsOnlyRoutingKeys(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		var off, on bytes.Buffer
		require.NoError(t, writeSkillRoutingFlags(&off, false, disabled))
		require.Equal(t, fmt.Sprintf("false\x00%t\x00", disabled), off.String())
		require.NoError(t, writeSkillRoutingFlags(&on, true, disabled))
		require.Contains(t, on.String(), skillRoutingAvailabilityVersion)
	}
}
func TestCacheKey_UserInputResponsesChangeKey(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		Config:       models.Config{ModelID: "gpt-4", EngineType: "copilot-sdk", TimeoutSec: 300},
	}
	answer, other := "staging", "prod"
	variants := []*[]models.UserInputResponseConfig{
		nil,
		{},
		{{Answer: &answer}},
		{{Question: "Deploy where.*", Answer: &answer}},
		{{Question: "Deploy where.*", Answer: &other}},
		{{Question: "Deploy", Answer: &answer}},
	}
	seen := make(map[string]int, len(variants))
	for i, responses := range variants {
		task := &models.TestCase{TestID: "test-1", Stimulus: models.TaskStimulus{Message: "Test"}, UserInputResponses: responses}
		key, err := CacheKey(spec, task, "")
		require.NoError(t, err)
		repeat, err := CacheKey(spec, task, "")
		require.NoError(t, err)
		require.Equal(t, key, repeat)
		if previous, ok := seen[key]; ok {
			t.Fatalf("user_input_responses variant %d reused the cache key of variant %d", i, previous)
		}
		seen[key] = i
	}
}

func TestCacheKey_DifferentFixturesChangesKey(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
		},
	}

	task := &models.TestCase{
		TestID:      "test-1",
		DisplayName: "Test",
		Stimulus: models.TaskStimulus{
			Message: "Test",
			Resources: []models.ResourceRef{
				{Location: "file1.txt"},
			},
		},
	}

	tempDir := t.TempDir()
	file1 := filepath.Join(tempDir, "file1.txt")
	require.NoError(t, os.WriteFile(file1, []byte("content1"), 0644))

	key1, err := CacheKey(spec, task, tempDir)
	require.NoError(t, err)

	// Change file content
	require.NoError(t, os.WriteFile(file1, []byte("different content"), 0644))

	key2, err := CacheKey(spec, task, tempDir)
	require.NoError(t, err)

	assert.NotEqual(t, key1, key2)
}

func TestCache_GetPut(t *testing.T) {
	cacheDir := t.TempDir()
	c := New(cacheDir)

	key := "test-key-123"
	outcome := &models.TestOutcome{
		TestID:      "test-1",
		DisplayName: "Test Task",
		Status:      models.StatusPassed,
		Runs: []models.RunResult{
			{
				RunNumber:  1,
				Status:     models.StatusPassed,
				DurationMs: 1000,
			},
		},
	}

	// Cache miss
	retrieved, found := c.Get(key)
	assert.False(t, found)
	assert.Nil(t, retrieved)

	// Store in cache
	err := c.Put(key, outcome)
	require.NoError(t, err)

	// Cache hit
	retrieved, found = c.Get(key)
	assert.True(t, found)
	require.NotNil(t, retrieved)
	assert.Equal(t, outcome.TestID, retrieved.TestID)
	assert.Equal(t, outcome.DisplayName, retrieved.DisplayName)
	assert.Equal(t, outcome.Status, retrieved.Status)
	assert.Len(t, retrieved.Runs, 1)
}

func TestCache_Clear(t *testing.T) {
	cacheDir := t.TempDir()
	c := New(cacheDir)

	// Add some entries
	key1 := "key1"
	key2 := "key2"
	outcome := &models.TestOutcome{
		TestID: "test",
		Status: models.StatusPassed,
	}

	require.NoError(t, c.Put(key1, outcome))
	require.NoError(t, c.Put(key2, outcome))

	// Verify entries exist
	_, found := c.Get(key1)
	assert.True(t, found)
	_, found = c.Get(key2)
	assert.True(t, found)

	// Clear cache
	err := c.Clear()
	require.NoError(t, err)

	// Verify cache is empty
	_, found = c.Get(key1)
	assert.False(t, found)
	_, found = c.Get(key2)
	assert.False(t, found)

	// Directory should not exist
	_, err = os.Stat(cacheDir)
	assert.True(t, os.IsNotExist(err))
}

func TestCache_EmptyDir(t *testing.T) {
	c := New("")

	// Get should return false
	_, found := c.Get("any-key")
	assert.False(t, found)

	// Put should be no-op
	outcome := &models.TestOutcome{TestID: "test"}
	err := c.Put("key", outcome)
	assert.NoError(t, err)

	// Clear should be no-op
	err = c.Clear()
	assert.NoError(t, err)
}

func TestHasNonDeterministicGraders(t *testing.T) {
	tests := []struct {
		name     string
		graders  []models.GraderConfig
		expected bool
	}{
		{
			name:     "no graders",
			graders:  []models.GraderConfig{},
			expected: false,
		},
		{
			name: "only deterministic graders",
			graders: []models.GraderConfig{
				{Kind: models.GraderKindText},
				{Kind: models.GraderKindFile},
				{Kind: models.GraderKindInlineScript},
			},
			expected: false,
		},
		{
			name: "has behavior grader",
			graders: []models.GraderConfig{
				{Kind: models.GraderKindText},
				{Kind: models.GraderKindBehavior},
			},
			expected: true,
		},
		{
			name: "has prompt grader",
			graders: []models.GraderConfig{
				{Kind: models.GraderKindText},
				{Kind: models.GraderKindPrompt},
			},
			expected: true,
		},
		{
			name: "has both non-deterministic graders",
			graders: []models.GraderConfig{
				{Kind: models.GraderKindBehavior},
				{Kind: models.GraderKindPrompt},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := &models.EvalSpec{
				Graders: tt.graders,
			}
			result := HasNonDeterministicGraders(spec)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestHasNonDeterministicTaskGraders(t *testing.T) {
	tests := []struct {
		name     string
		task     *models.TestCase
		expected bool
	}{
		{name: "nil task", expected: false},
		{name: "no task graders", task: &models.TestCase{}, expected: false},
		{
			name: "deterministic task grader",
			task: &models.TestCase{Validators: []models.ValidatorInline{{Kind: models.GraderKindText}}},
		},
		{
			name:     "prompt task grader",
			task:     &models.TestCase{Validators: []models.ValidatorInline{{Kind: models.GraderKindPrompt}}},
			expected: true,
		},
		{
			name:     "behavior checkpoint grader",
			task:     &models.TestCase{Checkpoints: []models.Checkpoint{{Graders: []models.ValidatorInline{{Kind: models.GraderKindBehavior}}}}},
			expected: true,
		},
		{
			name:     "expected behavior rules",
			task:     &models.TestCase{Expectation: models.TaskExpectation{BehaviorRules: models.BehaviorRules{MustUseTool: []string{"grep"}}}},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, HasNonDeterministicTaskGraders(tt.task))
		})
	}
}

func TestCacheKey_FixtureOrdering(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
		},
	}

	// Different fixture order in task definition will produce different keys
	// because the task structure itself is different. This is acceptable.
	task1 := &models.TestCase{
		TestID: "test-1",
		Stimulus: models.TaskStimulus{
			Message: "Test",
			Resources: []models.ResourceRef{
				{Location: "b.txt"},
				{Location: "a.txt"},
				{Location: "c.txt"},
			},
		},
	}

	task2 := &models.TestCase{
		TestID: "test-1",
		Stimulus: models.TaskStimulus{
			Message: "Test",
			Resources: []models.ResourceRef{
				{Location: "a.txt"},
				{Location: "c.txt"},
				{Location: "b.txt"},
			},
		},
	}

	tempDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "a.txt"), []byte("a"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "b.txt"), []byte("b"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "c.txt"), []byte("c"), 0644))

	key1, err := CacheKey(spec, task1, tempDir)
	require.NoError(t, err)

	key2, err := CacheKey(spec, task2, tempDir)
	require.NoError(t, err)

	// Different task structure = different keys (this is expected)
	assert.NotEqual(t, key1, key2, "different fixture order in task creates different cache keys")
}

func TestCacheKey_MissingFixtures(t *testing.T) {
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:    "gpt-4",
			EngineType: "copilot-sdk",
			TimeoutSec: 300,
		},
	}

	task := &models.TestCase{
		TestID: "test-1",
		Stimulus: models.TaskStimulus{
			Message: "Test",
			Resources: []models.ResourceRef{
				{Location: "nonexistent.txt"},
			},
		},
	}

	tempDir := t.TempDir()

	// Should not error on missing fixtures
	key, err := CacheKey(spec, task, tempDir)
	require.NoError(t, err)
	assert.NotEmpty(t, key)
}

func TestCacheKey_DifferentRunsPerTaskChangesKey(t *testing.T) {
	spec1 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:       "gpt-4",
			EngineType:    "copilot-sdk",
			TimeoutSec:    300,
			TrialsPerTask: 3,
		},
	}

	spec2 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "test"},
		SkillName:    "skill",
		Config: models.Config{
			ModelID:       "gpt-4",
			EngineType:    "copilot-sdk",
			TimeoutSec:    300,
			TrialsPerTask: 5, // Different runs
		},
	}

	task := &models.TestCase{
		TestID: "test-1",
		Stimulus: models.TaskStimulus{
			Message: "Test",
		},
	}

	key1, err := CacheKey(spec1, task, "")
	require.NoError(t, err)

	key2, err := CacheKey(spec2, task, "")
	require.NoError(t, err)

	assert.NotEqual(t, key1, key2, "changing RunsPerTest should change cache key")
}

func TestCacheKey_NoHashCollision(t *testing.T) {
	// Test that field delimiters prevent hash collisions
	spec1 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "ab"},
		SkillName:    "cd",
		Config: models.Config{
			ModelID:       "gpt-4",
			EngineType:    "copilot-sdk",
			TimeoutSec:    300,
			TrialsPerTask: 1,
		},
	}

	spec2 := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "abc"},
		SkillName:    "d",
		Config: models.Config{
			ModelID:       "gpt-4",
			EngineType:    "copilot-sdk",
			TimeoutSec:    300,
			TrialsPerTask: 1,
		},
	}

	task := &models.TestCase{
		TestID: "test-1",
		Stimulus: models.TaskStimulus{
			Message: "Test",
		},
	}

	key1, err := CacheKey(spec1, task, "")
	require.NoError(t, err)

	key2, err := CacheKey(spec2, task, "")
	require.NoError(t, err)

	assert.NotEqual(t, key1, key2, "field delimiters should prevent hash collisions")
}

func TestCache_Clear_SafetyChecks(t *testing.T) {
	t.Run("refuses to clear directory with subdirectories", func(t *testing.T) {
		cacheDir := t.TempDir()
		c := New(cacheDir)

		// Add a cache file
		outcome := &models.TestOutcome{TestID: "test", Status: models.StatusPassed}
		require.NoError(t, c.Put("key1", outcome))

		// Add a subdirectory
		subDir := filepath.Join(cacheDir, "subdir")
		require.NoError(t, os.Mkdir(subDir, 0755))

		// Clear should fail
		err := c.Clear()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "subdirectories")

		// Cache directory should still exist
		_, err = os.Stat(cacheDir)
		assert.NoError(t, err)
	})

	t.Run("refuses to clear directory with non-json files", func(t *testing.T) {
		cacheDir := t.TempDir()
		c := New(cacheDir)

		// Add a cache file
		outcome := &models.TestOutcome{TestID: "test", Status: models.StatusPassed}
		require.NoError(t, c.Put("key1", outcome))

		// Add a non-JSON file
		nonCacheFile := filepath.Join(cacheDir, "README.txt")
		require.NoError(t, os.WriteFile(nonCacheFile, []byte("test"), 0644))

		// Clear should fail
		err := c.Clear()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "non-cache files")

		// Cache directory should still exist
		_, err = os.Stat(cacheDir)
		assert.NoError(t, err)
	})

	t.Run("successfully clears valid cache directory", func(t *testing.T) {
		cacheDir := t.TempDir()
		c := New(cacheDir)

		var args any = "dynamic tool input"
		for range 70 {
			args = map[string]any{"nested": args}
		}
		var event models.TranscriptEvent
		require.NoError(t, json.Unmarshal([]byte(`{"type":"tool.execution_complete","tool_call_id":"call","success":true,"tool_result":{"content":"ok","contents":[{"type":"text","text":"ok"}]}}`), &event))
		outcome := &models.TestOutcome{
			TestID: "test",
			Status: models.StatusPassed,
			Runs: []models.RunResult{{
				RunNumber:  1,
				Status:     models.StatusPassed,
				Transcript: []models.TranscriptEvent{event},
				ToolEvents: []models.ToolEvent{{Args: args}},
			}},
		}
		require.NoError(t, c.Put("key1", outcome))
		require.NoError(t, c.Put("key2", outcome))

		// Clear should succeed
		err := c.Clear()
		assert.NoError(t, err)

		// Directory should not exist
		_, err = os.Stat(cacheDir)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("successfully clears empty cache directory", func(t *testing.T) {
		cacheDir := t.TempDir()
		c := New(cacheDir)

		// Clear empty directory should succeed
		err := c.Clear()
		assert.NoError(t, err)

		// Directory should not exist
		_, err = os.Stat(cacheDir)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("refuses to clear directory with arbitrary user json files", func(t *testing.T) {
		cacheDir := t.TempDir()
		c := New(cacheDir)

		baseline := filepath.Join(cacheDir, "baseline.json")
		important := filepath.Join(cacheDir, "important.json")
		require.NoError(t, os.WriteFile(baseline, []byte(`{"a":1}`), 0644))
		require.NoError(t, os.WriteFile(important, []byte(`{"b":2}`), 0644))

		err := c.Clear()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-cache")

		// Directory and user files must still exist
		_, err = os.Stat(baseline)
		assert.NoError(t, err)
		_, err = os.Stat(important)
		assert.NoError(t, err)
	})

	for _, tt := range []struct{ name, data string }{
		{"evaluation result", `{"eval_name":"my-eval","test_outcomes":[]}`},
		{"user data", `{"note":"keep"}`},
		{"invalid JSON", `not json`},
		{"duplicate outcome key", `{"test_id":"keep","test_id":"test","status":"passed"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			c := New(dir)
			require.NoError(t, c.Put("key1", &models.TestOutcome{TestID: "test", Status: models.StatusPassed}))
			path := filepath.Join(dir, "notes.json")
			require.NoError(t, os.WriteFile(path, []byte(tt.data), 0o600))
			requireCacheClearKeeps(t, path, tt.data)
			_, cached := c.Get("key1")
			require.False(t, cached, "validated entries encountered before the refusal are removed")
		})
	}
}

func TestCache_ClearKeepsLateEntries(t *testing.T) {
	for _, name := range []string{"notes.json", filepath.Join("subdir", "notes.json")} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			c := New(dir)
			require.NoError(t, c.Put("key1", &models.TestOutcome{TestID: "test", Status: models.StatusPassed}))
			const data = "keep this user data"
			err := c.clear(func(root *os.Root) error {
				if err := removeClearEntries(root); err != nil {
					return err
				}
				require.NoFileExists(t, c.cachePath("key1"))
				require.NoError(t, root.MkdirAll(filepath.Dir(name), 0o700))
				return root.WriteFile(name, []byte(data), 0o600)
			})
			var pathErr *os.PathError
			require.ErrorAs(t, err, &pathErr)
			require.Equal(t, dir, pathErr.Path)
			saved, err := os.ReadFile(filepath.Join(dir, name))
			require.NoError(t, err)
			require.Equal(t, data, string(saved))
		})
	}
}

func TestCache_ClearRejectsNestedUnknownFields(t *testing.T) {
	for _, tt := range []struct {
		name string
		runs string
	}{
		{"run", `[{"note":"keep this user data"}]`},
		{"transcript", `[{"transcript":[{"type":"user.message","note":"keep this user data"}]}]`},
		{"sdk tool result", `[{"transcript":[{"type":"tool.execution_complete","tool_result":{"contents":[{"type":"text","text":"ok","note":"keep this user data"}]}}]}]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "notes.json")
			data := `{"test_id":"test","status":"passed","runs":` + tt.runs + `}`
			var legacy models.TestOutcome
			require.NoError(t, json.Unmarshal([]byte(data), &legacy))
			require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
			requireCacheClearKeeps(t, path, data)
		})
	}
}

func TestCache_ClearRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "notes.json")
	const data = `{"test_id":"test","status":"passed"}`
	require.NoError(t, os.WriteFile(target, []byte(data), 0o600))
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}

	requireCacheClearKeeps(t, target, data)
	linkTarget, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, target, linkTarget)
}

func TestCache_ClearEntrySizeLimit(t *testing.T) {
	const entry = `{"test_id":"test","status":"passed"}`
	const limit = 16 << 20
	for _, size := range []int{limit, limit + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "entry.json")
			data := entry + strings.Repeat(" ", size-len(entry))
			require.NoError(t, os.WriteFile(path, []byte(data), 0o600))

			if size == limit {
				require.NoError(t, New(dir).Clear())
				require.NoDirExists(t, dir)
				return
			}
			requireCacheClearKeeps(t, path, data)
		})
	}
}

func requireCacheClearKeeps(t *testing.T, path, data string) {
	t.Helper()
	require.ErrorContains(t, New(filepath.Dir(path)).Clear(), "non-cache JSON file")
	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, string(saved) == data, "contents changed: %s", path)
}

func TestCache_ConcurrentOperations(t *testing.T) {
	cacheDir := t.TempDir()
	c := New(cacheDir)

	// Create test outcomes for different keys
	numGoroutines := 10
	numOperations := 50

	t.Run("concurrent Put operations on different keys", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < numGoroutines; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < numOperations; j++ {
					key := fmt.Sprintf("key-%d-%d", id, j)
					outcome := &models.TestOutcome{
						TestID: fmt.Sprintf("test-%d-%d", id, j),
						Status: models.StatusPassed,
					}
					err := c.Put(key, outcome)
					assert.NoError(t, err)
				}
			}(i)
		}
		wg.Wait()

		// Verify all entries were written
		entries, err := os.ReadDir(cacheDir)
		require.NoError(t, err)
		assert.Equal(t, numGoroutines*numOperations, len(entries))
	})

	t.Run("concurrent Get operations", func(t *testing.T) {
		// Pre-populate cache
		testKey := "shared-key"
		testOutcome := &models.TestOutcome{
			TestID: "shared-test",
			Status: models.StatusPassed,
		}
		require.NoError(t, c.Put(testKey, testOutcome))

		// Concurrent reads
		var wg sync.WaitGroup
		for i := 0; i < numGoroutines; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < numOperations; j++ {
					outcome, found := c.Get(testKey)
					assert.True(t, found)
					if found {
						assert.Equal(t, "shared-test", outcome.TestID)
					}
				}
			}()
		}
		wg.Wait()
	})

	t.Run("concurrent Put on same key", func(t *testing.T) {
		// This tests that concurrent writes to the same key don't cause corruption
		sharedKey := "same-key"
		var wg sync.WaitGroup
		for i := 0; i < numGoroutines; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				outcome := &models.TestOutcome{
					TestID: fmt.Sprintf("test-%d", id),
					Status: models.StatusPassed,
				}
				err := c.Put(sharedKey, outcome)
				assert.NoError(t, err)
			}(i)
		}
		wg.Wait()

		// Verify the cache file is valid JSON and can be read
		outcome, found := c.Get(sharedKey)
		assert.True(t, found, "cache entry should exist after concurrent writes")
		assert.NotNil(t, outcome, "cached outcome should be valid")
	})

	t.Run("concurrent mixed operations", func(t *testing.T) {
		// Mix of Gets and Puts
		var wg sync.WaitGroup
		for i := 0; i < numGoroutines; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for j := 0; j < numOperations; j++ {
					if j%2 == 0 {
						// Put operation
						key := fmt.Sprintf("mixed-key-%d", id)
						outcome := &models.TestOutcome{
							TestID: fmt.Sprintf("mixed-test-%d", id),
							Status: models.StatusPassed,
						}
						require.NoError(t, c.Put(key, outcome))
					} else {
						// Get operation
						key := fmt.Sprintf("mixed-key-%d", id)
						_, _ = c.Get(key)
					}
				}
			}(i)
		}
		wg.Wait()
	})
}
