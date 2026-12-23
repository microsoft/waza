package schemas_test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

// Pinned so the collector mirror can prove byte-identical contract files.
const (
	usageError15SchemaSHA256   = "f369bbca4d7aebf9a66d77aefa92cd4d752ce1fedd24ad3eab95338189b9fbf7"
	usageError13TaxonomySHA256 = "273f1df0dfb715065cde2ff44e97d7bdcdb7f2250fa2c948c72540a0f8d486a3"
	usageError15ManifestSHA256 = "744eda6226c66550272af8abc1feb3c67a112dee7d8a819888a3cd5cf622eab9"
)

type taxonomy13 struct {
	TaxonomyVersion string `json:"taxonomy_version"`
	Entries         []struct {
		TaxonomyVersion string `json:"taxonomy_version"`
		ErrorCode       string `json:"error_code"`
		ErrorStage      string `json:"error_stage"`
		Classification  string `json:"classification"`
		Coordinates     []struct {
			Event, Command, Outcome string
			TaxonomyVersion         string `json:"taxonomy_version"`
			ErrorCode               string `json:"error_code"`
			ErrorStage              string `json:"error_stage"`
			Classification          string `json:"classification"`
		}
	}
	FaultClasses map[string]string `json:"fault_classes"`
	Faults       []struct {
		ErrorCode string `json:"error_code"`
		Fault     string `json:"fault"`
		Service   *string
		Hint      string
	}
	Grouping struct{ Tuple []string }
}

func TestUsageErrorTelemetry15CanonicalArtifacts(t *testing.T) {
	schemaBytes := []byte(schemas.UsageErrorTelemetry15SchemaJSON)
	require.Equal(t, usageError15SchemaSHA256, digest(canonicalLF(t, schemaBytes)))
	taxonomyBytes := []byte(schemas.UsageErrorTelemetryTaxonomy13JSON)
	require.Equal(t, usageError13TaxonomySHA256, digest(canonicalLF(t, taxonomyBytes)))
	manifest := canonicalFile(t, filepath.Join("testdata", "usage-error-telemetry-1.5", "manifest.json"))
	require.Equal(t, usageError15ManifestSHA256, digest(manifest))

	var schema map[string]any
	require.NoError(t, json.Unmarshal(schemaBytes, &schema))
	walkJSON(t, schema, func(ref string) { require.Regexp(t, `^#`, ref) })

	var taxonomy taxonomy13
	require.NoError(t, json.Unmarshal(taxonomyBytes, &taxonomy))
	require.Equal(t, "1.3", taxonomy.TaxonomyVersion)
	require.Equal(t, []string{"taxonomy_version", "command", "error_code", "error_stage"}, taxonomy.Grouping.Tuple)
	var enum struct {
		Properties struct {
			ErrorCode struct{ Enum []string } `json:"error_code"`
		}
	}
	require.NoError(t, json.Unmarshal(schemaBytes, &enum))
	codes := make([]string, 0, len(taxonomy.Entries))
	for _, e := range taxonomy.Entries {
		require.Equal(t, "1.3", e.TaxonomyVersion)
		require.Len(t, e.Coordinates, 1)
		c := e.Coordinates[0]
		require.Equal(t, []string{"command_completed", "run", "runtime_error", "1.3", e.ErrorCode, e.ErrorStage, e.Classification},
			[]string{c.Event, c.Command, c.Outcome, c.TaxonomyVersion, c.ErrorCode, c.ErrorStage, c.Classification})
		codes = append(codes, e.ErrorCode)
	}
	require.Len(t, codes, 10)
	require.ElementsMatch(t, enum.Properties.ErrorCode.Enum, codes, "taxonomy and schema must admit the same codes")
	// Triage labels name only the code, so no code may name two groups.
	for _, code := range codes {
		for _, earlier := range []string{schemas.UsageErrorTelemetryTaxonomyJSON, schemas.UsageErrorTelemetryTaxonomy11JSON,
			schemas.UsageErrorTelemetryTaxonomy12JSON, schemas.UsageErrorTelemetrySchemaJSON,
			schemas.UsageErrorTelemetry13SchemaJSON, schemas.UsageErrorTelemetry14SchemaJSON} {
			require.NotContains(t, earlier, `"`+code+`"`)
		}
	}

	// Faults are the approved #1636 records; hints follow the registry's
	// one-sentence rule, and only external faults name a service.
	for _, class := range []string{"user", "external", "waza"} {
		require.Contains(t, taxonomy.FaultClasses, class)
	}
	const copilot = "GitHub Copilot"
	want := map[string][3]string{
		"run_copilot_send_failed":         {"external", copilot, "The Copilot service rejected or dropped the request; check its status and retry."},
		"run_copilot_resume_failed":       {"external", copilot, "Copilot could not resume the session; rerun the evaluation."},
		"run_copilot_first_event_timeout": {"external", copilot, "Copilot did not start the turn in time; check its status, or raise the first-event timeout."},
		"run_task_timed_out":              {"user", "", "Raise `timeout_seconds` in the eval config, or shorten the task."},
		"run_tool_policy_denied":          {"user", "", "Add the tool to the agent's `tools:` allow-list, or change the task so it does not need it."},
		"run_duplicate_model":             {"user", "", "Pass each `--model` value only once."},
		"run_invalid_options":             {"user", "", "Fix the conflicting or invalid `waza run` options shown above."},
		"run_discovery_empty":             {"user", "", "Add an `eval.yaml` beside each skill, or pass an eval spec to `waza run`."},
		"run_workspace_no_eval":           {"user", "", "Run from a skill workspace, or pass the eval spec path."},
		"run_output_write_failed":         {"user", "", "Make the output directory writable and rerun."},
	}
	got := map[string][3]string{}
	for _, f := range taxonomy.Faults {
		require.NotContains(t, got, f.ErrorCode, "one faults item per code")
		service := ""
		if f.Service != nil {
			service = *f.Service
		}
		got[f.ErrorCode] = [3]string{f.Fault, service, f.Hint}
		require.True(t, strings.HasSuffix(f.Hint, ".") && !strings.ContainsAny(f.Hint, "\r\n") &&
			!strings.Contains(f.Hint, ". ") && !strings.Contains(f.Hint, "? ") && !strings.Contains(f.Hint, "! "), f.ErrorCode)
	}
	require.Equal(t, want, got)
	require.ElementsMatch(t, codes, slices.Collect(maps.Keys(want)))
}

func TestUsageErrorTelemetry15ConformanceFixtures(t *testing.T) {
	root := filepath.Join("testdata", "usage-error-telemetry-1.5")
	var manifest usageErrorFixtureManifest
	require.NoError(t, json.Unmarshal(canonicalFile(t, filepath.Join(root, "manifest.json")), &manifest))
	for _, artifact := range manifest.Artifacts {
		require.Equal(t, artifact.SHA256, digest(canonicalFile(t, filepath.Join(root, artifact.Path))), artifact.Path)
	}

	retained := map[string]bool{"manifest.json": true}
	valid := 0
	for _, fixture := range manifest.Fixtures {
		retained[fixture.Path] = true
		t.Run(fixture.Path, func(t *testing.T) {
			data := canonicalFile(t, filepath.Join(root, fixture.Path))
			require.Equal(t, fixture.SHA256, digest(data))
			err15 := schemas.ValidateUsageErrorTelemetry15Event(data)
			clientErr := usagetelemetry.ValidateEvent(data)
			switch fixture.Expected {
			case "valid":
				valid++
				require.NoError(t, err15)
				require.NoError(t, clientErr)
				require.Error(t, schemas.ValidateUsageErrorTelemetry14Event(data), "1.5 must not validate as 1.4")
			case "invalid":
				require.Error(t, err15)
				require.Error(t, clientErr)
			case "invalid-1.4":
				require.Error(t, schemas.ValidateUsageErrorTelemetry14Event(data), "a 1.3 code must not be admitted as 1.4")
				require.Error(t, clientErr)
			default:
				t.Fatalf("unknown expected result %q", fixture.Expected)
			}
		})
	}
	require.Equal(t, 10, valid, "one valid fixture per taxonomy 1.3 coordinate")
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	actual := map[string]bool{}
	for _, entry := range entries {
		actual[entry.Name()] = true
	}
	require.Equal(t, retained, actual, "fixture directory and manifest must contain the same files")
}

func TestUsageErrorTelemetry15RejectsWithoutEchoingInput(t *testing.T) {
	err := schemas.ValidateUsageErrorTelemetry15Event([]byte(`{"schema_version":"1.5","event_id":"sensitive-canary"}`))
	require.EqualError(t, err, "usage error event does not satisfy schema 1.5")
	unknown := schemas.ValidateUsageErrorTelemetry15Event([]byte(`{"tool":"sensitive-canary"}`))
	require.EqualError(t, unknown, "usage error event contains unknown field")
	require.NotContains(t, unknown.Error(), "sensitive-canary")
}
