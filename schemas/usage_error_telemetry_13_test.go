package schemas_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

// Pinned so the collector mirror can prove byte-identical contract files.
const (
	usageError13SchemaSHA256   = "adb26002dc4cd5516e8ccb18c89541c8a314e875be3aec28cde26465f710ff8c"
	usageError11TaxonomySHA256 = "b15e929e9e63c663359617a8624b0ed269aaf6eb8e0d28fefac072af04bd3f75"
	usageError13ManifestSHA256 = "040e7234a46d20b5c4de16b038585cc90152795ff1297e947abdc68e0fbf41ff"
)

func TestUsageErrorTelemetry13CanonicalArtifacts(t *testing.T) {
	schemaBytes := []byte(schemas.UsageErrorTelemetry13SchemaJSON)
	require.Equal(t, usageError13SchemaSHA256, digest(canonicalLF(t, schemaBytes)))
	taxonomyBytes := []byte(schemas.UsageErrorTelemetryTaxonomy11JSON)
	require.Equal(t, usageError11TaxonomySHA256, digest(canonicalLF(t, taxonomyBytes)))
	manifest := canonicalFile(t, filepath.Join("testdata", "usage-error-telemetry-1.3", "manifest.json"))
	require.Equal(t, usageError13ManifestSHA256, digest(manifest))

	var schema map[string]any
	require.NoError(t, json.Unmarshal(schemaBytes, &schema))
	walkJSON(t, schema, func(ref string) { require.Regexp(t, `^#`, ref) })

	var taxonomy struct {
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
			}
		}
		Grouping struct{ Tuple []string }
	}
	require.NoError(t, json.Unmarshal(taxonomyBytes, &taxonomy))
	require.Equal(t, "1.1", taxonomy.TaxonomyVersion)
	require.Equal(t, []string{"taxonomy_version", "command", "error_code", "error_stage"}, taxonomy.Grouping.Tuple)
	var enum struct {
		Properties struct {
			ErrorCode struct{ Enum []string } `json:"error_code"`
		}
	}
	require.NoError(t, json.Unmarshal(schemaBytes, &enum))
	codes := make([]string, 0, len(taxonomy.Entries))
	for _, e := range taxonomy.Entries {
		require.Equal(t, []string{"1.1", "input", "expected_configuration"}, []string{e.TaxonomyVersion, e.ErrorStage, e.Classification})
		require.Len(t, e.Coordinates, 1)
		c := e.Coordinates[0]
		require.Equal(t, []string{"command_completed", "run", "runtime_error", "1.1", e.ErrorCode},
			[]string{c.Event, c.Command, c.Outcome, c.TaxonomyVersion, c.ErrorCode})
		codes = append(codes, e.ErrorCode)
	}
	require.ElementsMatch(t, enum.Properties.ErrorCode.Enum, codes, "taxonomy and schema must admit the same codes")
	require.NotContains(t, schemas.UsageErrorTelemetrySchemaJSON, `"run_spec`, "1.1 codes must not leak into schema 1.2")
	for _, code := range codes {
		require.NotContains(t, schemas.UsageErrorTelemetryTaxonomyJSON, `"`+code+`"`, "taxonomy 1.1 must not redefine a 1.0 code")
	}
}

func TestUsageErrorTelemetry13ConformanceFixtures(t *testing.T) {
	root := filepath.Join("testdata", "usage-error-telemetry-1.3")
	var manifest usageErrorFixtureManifest
	require.NoError(t, json.Unmarshal(canonicalFile(t, filepath.Join(root, "manifest.json")), &manifest))
	for _, artifact := range manifest.Artifacts {
		require.Equal(t, artifact.SHA256, digest(canonicalFile(t, filepath.Join(root, artifact.Path))), artifact.Path)
	}

	retained := map[string]bool{"manifest.json": true}
	for _, fixture := range manifest.Fixtures {
		retained[fixture.Path] = true
		t.Run(fixture.Path, func(t *testing.T) {
			data := canonicalFile(t, filepath.Join(root, fixture.Path))
			require.Equal(t, fixture.SHA256, digest(data))
			err13 := schemas.ValidateUsageErrorTelemetry13Event(data)
			clientErr := usagetelemetry.ValidateEvent(data)
			switch fixture.Expected {
			case "valid":
				require.NoError(t, err13)
				require.NoError(t, clientErr)
				require.Error(t, schemas.ValidateUsageErrorTelemetryEvent(data), "1.3 must not validate as 1.2")
			case "invalid":
				require.Error(t, err13)
				require.Error(t, clientErr)
			case "invalid-1.2":
				require.Error(t, schemas.ValidateUsageErrorTelemetryEvent(data), "a 1.1 code must not be admitted as 1.2")
				require.Error(t, clientErr)
			default:
				t.Fatalf("unknown expected result %q", fixture.Expected)
			}
		})
	}
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	actual := map[string]bool{}
	for _, entry := range entries {
		actual[entry.Name()] = true
	}
	require.Equal(t, retained, actual, "fixture directory and manifest must contain the same files")
}

func TestUsageErrorTelemetry13RejectsWithoutEchoingInput(t *testing.T) {
	err := schemas.ValidateUsageErrorTelemetry13Event([]byte(`{"schema_version":"1.3","event_id":"sensitive-canary"}`))
	require.EqualError(t, err, "usage error event does not satisfy schema 1.3")
	unknown := schemas.ValidateUsageErrorTelemetry13Event([]byte(`{"spec_path":"sensitive-canary"}`))
	require.EqualError(t, unknown, "usage error event contains unknown field")
	require.NotContains(t, unknown.Error(), "sensitive-canary")
}
