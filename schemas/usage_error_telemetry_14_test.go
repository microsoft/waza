package schemas_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

// Pinned so the collector mirror can prove byte-identical contract files.
const (
	usageError14SchemaSHA256   = "adff1aebdfba4fefa6c6a74b382b39747444798bb4b771425f6f1bf030b3ba91"
	usageError12TaxonomySHA256 = "fbbe680d9d5426732c6daddcf6ccebeaf90c016790fab03a7f3cf58c9a4cea2d"
	usageError14ManifestSHA256 = "f380b98746138e58f2126f93b892797754df489d24ffe24266c622ea4cc5ffce"
)

func TestUsageErrorTelemetry14CanonicalArtifacts(t *testing.T) {
	schemaBytes := []byte(schemas.UsageErrorTelemetry14SchemaJSON)
	require.Equal(t, usageError14SchemaSHA256, digest(canonicalLF(t, schemaBytes)))
	taxonomyBytes := []byte(schemas.UsageErrorTelemetryTaxonomy12JSON)
	require.Equal(t, usageError12TaxonomySHA256, digest(canonicalLF(t, taxonomyBytes)))
	manifest := canonicalFile(t, filepath.Join("testdata", "usage-error-telemetry-1.4", "manifest.json"))
	require.Equal(t, usageError14ManifestSHA256, digest(manifest))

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
				ErrorStage              string `json:"error_stage"`
				Classification          string `json:"classification"`
			}
		}
		Grouping struct{ Tuple []string }
	}
	require.NoError(t, json.Unmarshal(taxonomyBytes, &taxonomy))
	require.Equal(t, "1.2", taxonomy.TaxonomyVersion)
	require.Equal(t, []string{"taxonomy_version", "command", "error_code", "error_stage"}, taxonomy.Grouping.Tuple)
	var enum struct {
		Properties struct {
			ErrorCode struct{ Enum []string } `json:"error_code"`
		}
	}
	require.NoError(t, json.Unmarshal(schemaBytes, &enum))
	codes := make([]string, 0, len(taxonomy.Entries))
	for _, e := range taxonomy.Entries {
		require.Equal(t, "1.2", e.TaxonomyVersion)
		require.Len(t, e.Coordinates, 1)
		c := e.Coordinates[0]
		command, _, _ := strings.Cut(e.ErrorCode, "_")
		require.Equal(t, []string{"command_completed", command, "runtime_error", "1.2", e.ErrorCode, e.ErrorStage, e.Classification},
			[]string{c.Event, c.Command, c.Outcome, c.TaxonomyVersion, c.ErrorCode, c.ErrorStage, c.Classification})
		codes = append(codes, e.ErrorCode)
	}
	require.ElementsMatch(t, enum.Properties.ErrorCode.Enum, codes, "taxonomy and schema must admit the same codes")
	// Triage labels name only the code, so no code may name two groups.
	for _, code := range codes {
		require.NotContains(t, schemas.UsageErrorTelemetryTaxonomyJSON, `"`+code+`"`)
		require.NotContains(t, schemas.UsageErrorTelemetryTaxonomy11JSON, `"`+code+`"`)
		require.NotContains(t, schemas.UsageErrorTelemetrySchemaJSON, `"`+code+`"`)
		require.NotContains(t, schemas.UsageErrorTelemetry13SchemaJSON, `"`+code+`"`)
	}
}

func TestUsageErrorTelemetry14ConformanceFixtures(t *testing.T) {
	root := filepath.Join("testdata", "usage-error-telemetry-1.4")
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
			err14 := schemas.ValidateUsageErrorTelemetry14Event(data)
			clientErr := usagetelemetry.ValidateEvent(data)
			switch fixture.Expected {
			case "valid":
				valid++
				require.NoError(t, err14)
				require.NoError(t, clientErr)
				require.Error(t, schemas.ValidateUsageErrorTelemetry13Event(data), "1.4 must not validate as 1.3")
			case "invalid":
				require.Error(t, err14)
				require.Error(t, clientErr)
			case "invalid-1.3":
				require.Error(t, schemas.ValidateUsageErrorTelemetry13Event(data), "a 1.2 code must not be admitted as 1.3")
				require.Error(t, clientErr)
			default:
				t.Fatalf("unknown expected result %q", fixture.Expected)
			}
		})
	}
	require.Equal(t, 8, valid, "one valid fixture per taxonomy 1.2 coordinate")
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	actual := map[string]bool{}
	for _, entry := range entries {
		actual[entry.Name()] = true
	}
	require.Equal(t, retained, actual, "fixture directory and manifest must contain the same files")
}

func TestUsageErrorTelemetry14RejectsWithoutEchoingInput(t *testing.T) {
	err := schemas.ValidateUsageErrorTelemetry14Event([]byte(`{"schema_version":"1.4","event_id":"sensitive-canary"}`))
	require.EqualError(t, err, "usage error event does not satisfy schema 1.4")
	unknown := schemas.ValidateUsageErrorTelemetry14Event([]byte(`{"model":"sensitive-canary"}`))
	require.EqualError(t, unknown, "usage error event contains unknown field")
	require.NotContains(t, unknown.Error(), "sensitive-canary")
}
