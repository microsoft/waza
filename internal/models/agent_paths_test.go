package models

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	invalid := []string{`[123]`, `[true]`, `[null]`, `[{}]`, `[[]]`, `[""]`, `["   "]`, `["\u00a0"]`, `[" agents"]`, `["agents "]`, `["\tagents"]`, `42`, `{path: agents}`}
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

func TestAgentPathListRejectsSurroundingWhitespace(t *testing.T) {
	for _, path := range []string{" agents", "agents ", "\tagents"} {
		t.Run(fmt.Sprintf("%q", path), func(t *testing.T) {
			quoted, err := json.Marshal(path)
			require.NoError(t, err)

			var fromYAML AgentPathList
			require.ErrorContains(t, fromYAML.UnmarshalYAML(&yaml.Node{
				Kind: yaml.SequenceNode,
				Content: []*yaml.Node{{
					Kind:  yaml.ScalarNode,
					Tag:   "!!str",
					Value: path,
				}},
			}), "must not have leading or trailing whitespace")

			var fromJSON AgentPathList
			require.ErrorContains(t, fromJSON.UnmarshalJSON([]byte("["+string(quoted)+"]")),
				"must not have leading or trailing whitespace")
		})
	}

	for _, decode := range []func([]byte) error{
		func(data []byte) error {
			var value AgentPathList
			return yaml.Unmarshal(data, &value)
		},
		func(data []byte) error {
			var value AgentPathList
			return json.Unmarshal(data, &value)
		},
	} {
		require.NoError(t, decode([]byte(`["my agents"]`)))
	}
}

func TestAgentPathListYAMLAliases(t *testing.T) {
	type config struct {
		Paths AgentPathList `yaml:"agent_directories"`
	}

	t.Run("sequence alias node", func(t *testing.T) {
		// yaml's struct decoder resolves a sequence alias before calling the
		// custom unmarshaler, so parse its syntax node to verify the method's
		// own alias-resolution contract as well as normal struct decoding.
		var document yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(
			"shared_agents: &shared_agents [./one, ./two]\nagent_directories: *shared_agents\n",
		), &document))
		mapping := document.Content[0]
		var alias *yaml.Node
		for i := 0; i < len(mapping.Content); i += 2 {
			if mapping.Content[i].Value == "agent_directories" {
				alias = mapping.Content[i+1]
				break
			}
		}
		require.NotNil(t, alias)
		require.Equal(t, yaml.AliasNode, alias.Kind)

		var paths AgentPathList
		require.NoError(t, paths.UnmarshalYAML(alias))
		require.Equal(t, []string{"./one", "./two"}, []string(paths))
	})

	for _, tt := range []struct {
		name      string
		source    string
		want      []string
		errorText string
	}{
		{
			name:   "sequence alias",
			source: "shared_agents: &shared_agents [./one, ./two]\nagent_directories: *shared_agents\n",
			want:   []string{"./one", "./two"},
		},
		{
			name:   "item alias",
			source: "shared_dir: &shared_dir ./one\nagent_directories: [*shared_dir, ./two]\n",
			want:   []string{"./one", "./two"},
		},
		{
			name:      "aliased non-string",
			source:    "shared_dir: &shared_dir 42\nagent_directories: [*shared_dir]\n",
			errorText: "agent_directories[0] must be a string",
		},
		{
			name:      "aliased blank string",
			source:    "shared_dir: &shared_dir \"   \"\nagent_directories: [*shared_dir]\n",
			errorText: "agent_directories[0] must not be blank",
		},
		{
			name:      "aliased sequence with blank item",
			source:    "shared_agents: &shared_agents [./one, \"\"]\nagent_directories: *shared_agents\n",
			errorText: "agent_directories[1] must not be blank",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got config
			err := yaml.Unmarshal([]byte(tt.source), &got)
			if tt.errorText != "" {
				require.ErrorContains(t, err, tt.errorText)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, []string(got.Paths))
		})
	}
}

func TestAgentPathListUnmarshalJSONErrors(t *testing.T) {
	for _, tt := range []struct {
		name      string
		input     string
		errorText string
	}{
		{name: "empty", errorText: "agent_directories must be an array"},
		{name: "non-array", input: `"./agents"`, errorText: "agent_directories must be an array"},
		{name: "malformed array", input: `["./agents"`},
		{name: "invalid item type", input: `[{"path":"./agents"}]`, errorText: "agent_directories[0] must be a string"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var paths AgentPathList
			err := paths.UnmarshalJSON([]byte(tt.input))
			require.Error(t, err)
			if tt.errorText != "" {
				require.ErrorContains(t, err, tt.errorText)
			}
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
	require.NoError(t, ValidateAgentPaths([]string{"my agents"}))
	require.ErrorContains(t, ValidateAgentPaths([]string{" "}), "must not be blank")
	require.ErrorContains(t, ValidateAgentPaths([]string{"\u00a0"}), "must not be blank")
	for _, path := range []string{" agents", "agents ", "\tagents"} {
		require.ErrorContains(t, ValidateAgentPaths([]string{path}), "must not have leading or trailing whitespace")
	}
	require.ErrorContains(t, (&EvalSpec{Config: Config{AgentPaths: AgentPathList{"\t"}}}).Validate(), "must not be blank")
	paths := AgentPathList{"\n"}
	require.ErrorContains(t, (&TestCase{AgentPaths: &paths}).Validate(), "must not be blank")

	paths = AgentPathList{"agents"}
	task := &TestCase{TestID: "agent-paths", AgentPaths: &paths}
	require.NoError(t, task.Validate())
}

func TestResolveAgentPathsPreservesPresenceAndRejectsCleanedWhitespace(t *testing.T) {
	resolved, err := ResolveAgentPaths(nil, "base")
	require.NoError(t, err)
	require.Nil(t, resolved)

	resolved, err = ResolveAgentPaths([]string{}, "base")
	require.NoError(t, err)
	require.NotNil(t, resolved)
	require.Empty(t, resolved)

	if runtime.GOOS == "windows" {
		t.Skip("Windows path handling does not preserve trailing directory spaces")
	}
	root := t.TempDir()
	space := filepath.Join(root, "agents") + " "
	require.NoError(t, os.Mkdir(space, 0o755))
	_, err = ResolveAgentPaths([]string{space + string(filepath.Separator) + "."}, root)
	require.ErrorContains(t, err, "leading or trailing whitespace")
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
