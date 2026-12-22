package models

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestArtifactVersionSeparation(t *testing.T) {
	require.Equal(t, "1.4", CurrentSchemaVersion)
	require.Equal(t, "1.9", CurrentResultSchemaVersion)
	require.Equal(t, "2.0", ScenarioSchemaVersion)
	require.Equal(t, "1.4", defaultSchemaVersion(""))

	for _, tc := range []struct {
		name, fields, want, wantError string
	}{
		{"legacy-default", "skill: reader\n", "1.4", ""},
		{"legacy-pinned", "skill: reader\nschemaVersion: \"1.4\"\n", "1.4", ""},
		{"legacy-forward-minor", "skill: reader\nschemaVersion: \"1.5\"\n", "1.5", ""},
		{"scenario", "scenario: inventory\nschemaVersion: \"2.0\"\n", "2.0", ""},
		{"scenario-with-result-version", "scenario: inventory\nschemaVersion: \"1.5\"\n", "", "scenario requires"},
		{"scenario-with-current-result-version", "scenario: inventory\nschemaVersion: \"1.9\"\n", "", "scenario requires"},
		{"scenario-without-version", "scenario: inventory\n", "", "scenario requires"},
		{"scenario-future-minor", "scenario: inventory\nschemaVersion: \"2.1\"\n", "", "scenario requires"},
		{"legacy-with-scenario-version", "skill: reader\nschemaVersion: \"2.0\"\n", "", "schema major"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte("name: versions\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n" + tc.fields)
			path := filepath.Join(t.TempDir(), "eval.yaml")
			require.NoError(t, os.WriteFile(path, data, 0o600))
			spec, err := LoadEvalSpec(path)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				require.Nil(t, spec)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, spec.SchemaVersion)
		})
	}

	var schema struct {
		Properties struct {
			SchemaVersion struct {
				Default string `json:"default"`
			} `json:"schemaVersion"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal([]byte(schemas.EvalSchemaJSON), &schema))
	require.Equal(t, "1.4", schema.Properties.SchemaVersion.Default)

	// Task YAML never negotiated an independent schemaVersion. The writer
	// bump must not introduce one or alter its existing loading defaults.
	path := filepath.Join(t.TempDir(), "task.yaml")
	require.NoError(t, os.WriteFile(path, []byte("id: legacy\nname: Legacy\ninputs:\n  prompt: Read inventory.\n"), 0o600))
	task, err := LoadTestCase(path)
	require.NoError(t, err)
	require.Equal(t, "legacy", task.TestID)
	require.Nil(t, task.Active)
	require.Nil(t, task.SkillPaths)
	taskData, err := yaml.Marshal(task)
	require.NoError(t, err)
	require.NotContains(t, string(taskData), "schemaVersion")
}

func TestHistoricalResultVersionsSurviveWriterVersionBump(t *testing.T) {
	for _, version := range []string{"", "1.0", "1.1", "1.4", "1.5", "1.6", "1.7", "1.8", "1.9", "1.99"} {
		t.Run("version="+version, func(t *testing.T) {
			outcome, err := ParseEvaluationOutcome([]byte(minimalOutcomeJSON(version)), "historical.json")
			require.NoError(t, err)
			want := version
			if want == "" {
				want = "1.4"
			}
			require.Equal(t, want, outcome.SchemaVersion)
			data, err := json.Marshal(outcome)
			require.NoError(t, err)
			var wire EvaluationOutcome
			require.NoError(t, json.Unmarshal(data, &wire))
			require.Equal(t, want, wire.SchemaVersion)
			require.NotContains(t, string(data), "pass_rate_ci")
			require.NotContains(t, string(data), "success_rate_ci")
			require.NotContains(t, string(data), "pass_hat_k")
			require.NotContains(t, string(data), "pass_at_k")
		})
	}
	for _, version := range []string{"2.0", "2.1", "3.0"} {
		t.Run("reject-result-version="+version, func(t *testing.T) {
			_, err := ParseEvaluationOutcome([]byte(minimalOutcomeJSON(version)), "historical.json")
			require.ErrorContains(t, err, "waza migrate")
		})
	}

	data, err := json.Marshal(EvaluationOutcome{RunID: "new-result"})
	require.NoError(t, err)
	var emitted EvaluationOutcome
	require.NoError(t, json.Unmarshal(data, &emitted))
	require.Equal(t, CurrentResultSchemaVersion, emitted.SchemaVersion)
}

func TestEvidenceResultFieldsUseCurrentWriterVersion(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		t.Run(map[bool]string{false: "absent", true: "recorded"}[recorded], func(t *testing.T) {
			run := RunResult{RunNumber: 1}
			if recorded {
				run.Evidence = &EvidenceManifest{
					Version:   "1.0",
					SHA256:    "0000000000000000000000000000000000000000000000000000000000000000",
					Runtime:   EvidenceRuntime{ExecutionMode: "unknown", NativeSkillControl: "unknown"},
					Artifacts: []EvidenceArtifact{},
				}

				run.RequirementExplanations = []RequirementExplanation{{
					TaskID: "task", RequirementID: "requirement", Checks: []CheckExplanation{},
				}}
			}
			outcome := EvaluationOutcome{RunID: "new", TestOutcomes: []TestOutcome{{TestID: "task", Runs: []RunResult{run}}}}
			data, err := json.Marshal(outcome)
			require.NoError(t, err)
			var wire struct {
				SchemaVersion string `json:"schemaVersion"`
				Tasks         []struct {
					Runs []map[string]json.RawMessage `json:"runs"`
				} `json:"tasks"`
			}
			require.NoError(t, json.Unmarshal(data, &wire))
			require.Equal(t, CurrentResultSchemaVersion, wire.SchemaVersion)
			require.Len(t, wire.Tasks, 1)
			require.Len(t, wire.Tasks[0].Runs, 1)
			require.Equal(t, recorded, wire.Tasks[0].Runs[0]["evidence"] != nil)
			require.Equal(t, recorded, wire.Tasks[0].Runs[0]["requirement_explanations"] != nil)
			restored, err := ParseEvaluationOutcome(data, "new.json")
			require.NoError(t, err)
			require.Equal(t, CurrentResultSchemaVersion, restored.SchemaVersion)
			require.Equal(t, run.Evidence, restored.TestOutcomes[0].Runs[0].Evidence)
			require.Equal(t, run.RequirementExplanations, restored.TestOutcomes[0].Runs[0].RequirementExplanations)
		})
	}
}

func TestDependencyModesRoundTripInCurrentResultVersion(t *testing.T) {
	outcome := EvaluationOutcome{RunID: "dependency-modes", TestOutcomes: []TestOutcome{{
		TestID: "task",
		Runs: []RunResult{{RunNumber: 1, DependencyModes: []DependencyMode{
			{Kind: "mcp", Name: "inventory", Mode: "mocked"},
			{Kind: "cli", Name: "az", Mode: "mocked"},
		}}},
	}}}
	data, err := json.Marshal(outcome)
	require.NoError(t, err)
	var wire struct {
		SchemaVersion string `json:"schemaVersion"`
		Tasks         []struct {
			Runs []struct {
				DependencyModes []DependencyMode `json:"dependency_modes"`
			} `json:"runs"`
		} `json:"tasks"`
	}
	require.NoError(t, json.Unmarshal(data, &wire))
	require.Equal(t, CurrentResultSchemaVersion, wire.SchemaVersion)
	require.Equal(t, []DependencyMode{
		{Kind: "mcp", Name: "inventory", Mode: "mocked"},
		{Kind: "cli", Name: "az", Mode: "mocked"},
	}, wire.Tasks[0].Runs[0].DependencyModes)
	restored, err := ParseEvaluationOutcome(data, "dependency-modes.json")
	require.NoError(t, err)
	require.Equal(t, wire.Tasks[0].Runs[0].DependencyModes, restored.TestOutcomes[0].Runs[0].DependencyModes)
}

func TestHostLifecyclePresenceRoundTripsInCurrentResultVersion(t *testing.T) {
	exitCode := int64(0)
	for _, tc := range []struct {
		name      string
		lifecycle *HostLifecycle
		wire      string
	}{
		{"unavailable", nil, ""},
		{"observed without shells", &HostLifecycle{ModelTurns: []ModelTurn{}, Shells: []ShellLifecycle{}}, `{"model_turns":[],"shells":[]}`},
		{"exit code zero", &HostLifecycle{ModelTurns: []ModelTurn{}, Shells: []ShellLifecycle{{ShellID: "s", Calls: []ShellToolCall{},
			Exits: []ShellExitEvent{{Source: ShellExitSourceNotification, Kind: "shell_completed", ExitCode: &exitCode, Index: 1}}}}},
			`{"model_turns":[],"shells":[{"shell_id":"s","calls":[],"exits":[{"source":"system.notification","kind":"shell_completed","exit_code":0,"index":1}]}]}`},
		{"exit code unreported", &HostLifecycle{ModelTurns: []ModelTurn{}, Shells: []ShellLifecycle{{ShellID: "s", Calls: []ShellToolCall{},
			Exits: []ShellExitEvent{{Source: ShellExitSourceNotification, Kind: "shell_completed", Index: 1}}}}},
			`{"model_turns":[],"shells":[{"shell_id":"s","calls":[],"exits":[{"source":"system.notification","kind":"shell_completed","index":1}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome := EvaluationOutcome{RunID: "lifecycle", TestOutcomes: []TestOutcome{{
				TestID: "task", Runs: []RunResult{{RunNumber: 1, HostLifecycle: tc.lifecycle}},
			}}}
			data, err := json.Marshal(outcome)
			require.NoError(t, err)
			var wire struct {
				SchemaVersion string `json:"schemaVersion"`
				Tasks         []struct {
					Runs []map[string]json.RawMessage `json:"runs"`
				} `json:"tasks"`
			}
			require.NoError(t, json.Unmarshal(data, &wire))
			require.Equal(t, CurrentResultSchemaVersion, wire.SchemaVersion)
			raw, present := wire.Tasks[0].Runs[0]["host_lifecycle"]
			require.Equal(t, tc.lifecycle != nil, present)
			if present {
				require.JSONEq(t, tc.wire, string(raw))
			}
			restored, err := ParseEvaluationOutcome(data, "lifecycle.json")
			require.NoError(t, err)
			require.Equal(t, tc.lifecycle, restored.TestOutcomes[0].Runs[0].HostLifecycle)
		})
	}
}
