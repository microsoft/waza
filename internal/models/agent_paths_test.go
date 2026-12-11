package models

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestAgentPathListStrictYAMLAndPresence(t *testing.T) {
	for _, tt := range []struct {
		name, value string
		want        []string
		nilValue    bool
	}{
		{name: "omitted", nilValue: true},
		{name: "null", value: "agent_directories: null\n", nilValue: true},
		{name: "empty", value: "agent_directories: []\n", want: []string{}},
		{name: "populated", value: "agent_directories: [./one, ./two]\n", want: []string{"./one", "./two"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var task TestCase
			require.NoError(t, yaml.Unmarshal([]byte(tt.value+"inputs:\n  prompt: hello\n"), &task))
			if tt.nilValue {
				require.Nil(t, task.AgentPaths)
			} else {
				require.NotNil(t, task.AgentPaths)
				require.Equal(t, tt.want, []string(*task.AgentPaths))
			}

			jsonBytes, err := json.Marshal(task)
			require.NoError(t, err)
			var jsonTask TestCase
			require.NoError(t, json.Unmarshal(jsonBytes, &jsonTask))
			yamlBytes, err := yaml.Marshal(task)
			require.NoError(t, err)
			var yamlTask TestCase
			require.NoError(t, yaml.Unmarshal(yamlBytes, &yamlTask))
			for _, roundTripped := range []*TestCase{&jsonTask, &yamlTask} {
				if tt.nilValue {
					require.Nil(t, roundTripped.AgentPaths)
				} else {
					require.NotNil(t, roundTripped.AgentPaths)
					require.Equal(t, tt.want, []string(*roundTripped.AgentPaths))
				}
			}
		})
	}
}

func TestAgentPathListRejectsInvalidItems(t *testing.T) {
	invalid := []string{`[123]`, `[true]`, `[null]`, `[{}]`, `[[]]`, `[""]`, `["   "]`, `["\u00a0"]`, `42`, `{path: agents}`}
	for _, value := range invalid {
		t.Run(value, func(t *testing.T) {
			eval := "agent_directories: " + value + "\n"
			var config struct {
				Paths AgentPathList `yaml:"agent_directories"`
			}
			require.Error(t, yaml.Unmarshal([]byte(eval), &config))

			var task TestCase
			require.Error(t, yaml.Unmarshal([]byte(eval+"inputs:\n  prompt: hello\n"), &task))
		})
	}
}

func TestAgentPathListYAMLAndJSONDecodePresenceAndTypes(t *testing.T) {
	type evalConfig struct {
		Paths AgentPathList `yaml:"agent_directories" json:"agent_directories"`
	}
	type taskConfig struct {
		Paths *AgentPathList `yaml:"agent_directories" json:"agent_directories"`
	}
	tests := []struct {
		name        string
		yaml        string
		json        string
		yamlEvalOK  bool
		jsonEvalOK  bool
		taskOK      bool
		taskNil     bool
		emptyPaths  bool
		runtimeNull bool
	}{
		{name: "null", yaml: "agent_directories: null\n", json: `{"agent_directories":null}`, taskOK: true, taskNil: true, runtimeNull: true},
		{name: "empty", yaml: "agent_directories: []\n", json: `{"agent_directories":[]}`, yamlEvalOK: true, jsonEvalOK: true, taskOK: true, emptyPaths: true},
		{name: "empty string", yaml: "agent_directories: \"\"\n", json: `{"agent_directories":""}`},
		{name: "spaces", yaml: "agent_directories: [\"   \"]\n", json: `{"agent_directories":["   "]}`},
		{name: "tab newline", yaml: "agent_directories: [\"\\t\\n\"]\n", json: `{"agent_directories":["\t\n"]}`},
		{name: "nonbreaking space", yaml: "agent_directories: [\"\\u00a0\"]\n", json: `{"agent_directories":["\u00a0"]}`},
		{name: "number item", yaml: "agent_directories: [123]\n", json: `{"agent_directories":[123]}`},
		{name: "boolean item", yaml: "agent_directories: [true]\n", json: `{"agent_directories":[true]}`},
		{name: "null item", yaml: "agent_directories: [null]\n", json: `{"agent_directories":[null]}`},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/yaml", func(t *testing.T) {
			if !tt.runtimeNull {
				var eval evalConfig
				evalErr := yaml.Unmarshal([]byte(tt.yaml), &eval)
				require.Equal(t, tt.yamlEvalOK, evalErr == nil, "%v", evalErr)
			}

			var task taskConfig
			taskErr := yaml.Unmarshal([]byte(tt.yaml), &task)
			require.Equal(t, tt.taskOK, taskErr == nil, "%v", taskErr)
			if taskErr == nil {
				require.Equal(t, tt.taskNil, task.Paths == nil)
				if tt.emptyPaths {
					require.NotNil(t, task.Paths)
					require.Empty(t, *task.Paths)
				}
			}
		})
		t.Run(tt.name+"/json", func(t *testing.T) {
			var eval evalConfig
			evalErr := json.Unmarshal([]byte(tt.json), &eval)
			require.Equal(t, tt.jsonEvalOK, evalErr == nil, "%v", evalErr)

			var task taskConfig
			taskErr := json.Unmarshal([]byte(tt.json), &task)
			require.Equal(t, tt.taskOK, taskErr == nil, "%v", taskErr)
			if taskErr == nil {
				require.Equal(t, tt.taskNil, task.Paths == nil)
				if tt.emptyPaths {
					require.NotNil(t, task.Paths)
					require.Empty(t, *task.Paths)
				}
			}
		})
	}
}

func TestParseEvalSpecRejectsNullAgentDirectoriesWhileTaskInherits(t *testing.T) {
	eval := `name: agents
skill: helper
version: "1.0"
config:
  executor: mock
  model: model
  trials_per_task: 1
  timeout_seconds: 30
  agent_directories: null
tasks: [task.yaml]
`
	_, err := ParseEvalSpec([]byte(eval), "eval.yaml")
	require.ErrorContains(t, err, "config.agent_directories must be an array")

	task, err := ParseTestCase([]byte(`id: task
name: Task
inputs:
  prompt: hello
agent_directories: null
`), "task.yaml")
	require.NoError(t, err)
	require.Nil(t, task.AgentPaths)
}

func TestParseEvalSpecAgentDirectoriesMergeParity(t *testing.T) {
	const base = `name: agents
skill: helper
version: "1.0"
config:
  executor: mock
  model: model
  trials_per_task: 1
  timeout_seconds: 30
%s
tasks: [task.yaml]
`
	for _, tt := range []struct {
		name   string
		config string
		valid  bool
	}{
		{
			name:   "merged null",
			config: "  <<: {agent_directories: null}\n",
		},
		{
			name:   "explicit empty overrides merged null",
			config: "  <<: {agent_directories: null}\n  agent_directories: []\n",
			valid:  true,
		},
		{
			name:   "anchored merged null",
			config: "  mcp_servers: &defaults {agent_directories: null}\n  <<: *defaults\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec, err := ParseEvalSpec([]byte(fmt.Sprintf(base, tt.config)), "eval.yaml")
			if tt.valid {
				require.NoError(t, err)
				require.NotNil(t, spec.Config.AgentPaths)
				require.Empty(t, spec.Config.AgentPaths)
				return
			}
			require.ErrorContains(t, err, "config.agent_directories must be an array")
		})
	}
}

func TestEffectiveAgentPathsPreservesOverrideSemantics(t *testing.T) {
	spec := &EvalSpec{Config: Config{AgentPaths: AgentPathList{"eval-a", "eval-b"}}}
	empty := AgentPathList{}
	override := AgentPathList{"task"}
	for _, tt := range []struct {
		name  string
		input *AgentPathList
		want  []string
	}{
		{name: "omitted", want: []string{"eval-a", "eval-b"}},
		{name: "empty clears", input: &empty, want: []string{}},
		{name: "populated overrides", input: &override, want: []string{"task"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, spec.EffectiveAgentPaths(tt.input))
		})
	}
}

func TestAgentPathsProgrammaticValidation(t *testing.T) {
	require.NoError(t, ValidateAgentPaths([]string{"agents"}))
	require.ErrorContains(t, ValidateAgentPaths([]string{" "}), "must not be blank")
	require.ErrorContains(t, ValidateAgentPaths([]string{"\u00a0"}), "must not be blank")
	require.ErrorContains(t, (&EvalSpec{Config: Config{AgentPaths: AgentPathList{"\t"}}}).Validate(), "must not be blank")
	paths := AgentPathList{"\n"}
	require.ErrorContains(t, (&TestCase{AgentPaths: &paths}).Validate(), "must not be blank")
}

func TestParseEvalSpecAcceptsAgentDirectoriesForLegacyAndScenarioSchemas(t *testing.T) {
	legacy := `schemaVersion: "1.4"
name: agents
skill: helper
version: "1.0"
config:
  executor: copilot-sdk
  model: model
  trials_per_task: 1
  timeout_seconds: 30
  agent_directories: [./agents]
tasks: [task.yaml]
`
	scenario := strings.Replace(legacy, `schemaVersion: "1.4"`, "schemaVersion: \"2.0\"\nscenario: inventory", 1)
	for _, source := range []string{legacy, scenario} {
		spec, err := ParseEvalSpec([]byte(source), "eval.yaml")
		require.NoError(t, err)
		require.Equal(t, AgentPathList{"./agents"}, spec.Config.AgentPaths)
	}
	_, err := ParseEvalSpec([]byte(strings.Replace(scenario, "tasks: [task.yaml]", "future_config: true\ntasks: [task.yaml]", 1)), "eval.yaml")
	require.ErrorContains(t, err, "field future_config not found")
}
