package schemas_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

// Pinned so the collector, which produces snapshots, can prove it validates
// against byte-identical contract files.
const (
	usageErrorGroupsSchemaSHA256   = "1d04dd55dce185287d7f4a83e99cbea83f7d89fae7249c76877821d893c4d234"
	usageErrorGroupsManifestSHA256 = "61816b4fa7a9b1bfc087ae9187c8ed589cab7d09bdc67ce8879a71f0dc50b211"
)

func TestUsageErrorGroupsCanonicalArtifacts(t *testing.T) {
	schemaBytes := canonicalLF(t, []byte(schemas.UsageErrorGroupsSchemaJSON))
	require.Equal(t, usageErrorGroupsSchemaSHA256, digest(schemaBytes))
	manifest := canonicalFile(t, filepath.Join("testdata", "usage-error-groups-1.0", "manifest.json"))
	require.Equal(t, usageErrorGroupsManifestSHA256, digest(manifest))
	var generic map[string]any
	require.NoError(t, json.Unmarshal(schemaBytes, &generic))
	walkJSON(t, generic, func(ref string) { require.Regexp(t, `^#`, ref) })

	type tuple struct{ TaxonomyVersion, Command, ErrorCode, ErrorStage string }
	var schema struct {
		Properties struct {
			Groups struct {
				MaxItems int `json:"maxItems"`
			}
		}
		Defs struct {
			Group struct {
				AnyOf []struct {
					Properties map[string]struct{ Const string }
				} `json:"anyOf"`
			}
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(schemaBytes, &schema))
	var pinned []tuple
	for _, c := range schema.Defs.Group.AnyOf {
		require.Len(t, c.Properties, 4)
		p := c.Properties
		pinned = append(pinned, tuple{p["taxonomy_version"].Const, p["command"].Const, p["error_code"].Const, p["error_stage"].Const})
	}
	var coordinates []tuple
	for _, raw := range []string{schemas.UsageErrorTelemetryTaxonomyJSON, schemas.UsageErrorTelemetryTaxonomy11JSON} {
		var taxonomy struct {
			Entries []struct {
				Coordinates []struct {
					TaxonomyVersion string `json:"taxonomy_version"`
					Command         string `json:"command"`
					ErrorCode       string `json:"error_code"`
					ErrorStage      string `json:"error_stage"`
				}
			}
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &taxonomy))
		for _, entry := range taxonomy.Entries {
			for _, c := range entry.Coordinates {
				coordinates = append(coordinates, tuple{c.TaxonomyVersion, c.Command, c.ErrorCode, c.ErrorStage})
			}
		}
	}
	require.Len(t, coordinates, 11)
	require.ElementsMatch(t, coordinates, pinned, "the snapshot admits exactly the taxonomy coordinates")
	require.Equal(t, len(pinned), schema.Properties.Groups.MaxItems, "one group per coordinate")
}

func TestUsageErrorGroupsConformanceFixtures(t *testing.T) {
	root := filepath.Join("testdata", "usage-error-groups-1.0")
	var manifest struct {
		Artifacts []struct{ Path, SHA256 string }
		Fixtures  []struct {
			Path, Expected, Error, SHA256 string
			WindowDays                    int `json:"window_days"`
			Occurrences                   []int
		}
	}
	require.NoError(t, json.Unmarshal(canonicalFile(t, filepath.Join(root, "manifest.json")), &manifest))
	require.Len(t, manifest.Artifacts, 3)
	for _, artifact := range manifest.Artifacts {
		require.Equal(t, artifact.SHA256, digest(canonicalFile(t, filepath.Join(root, artifact.Path))), artifact.Path)
	}

	retained := map[string]bool{"manifest.json": true}
	for _, fixture := range manifest.Fixtures {
		retained[fixture.Path] = true
		t.Run(fixture.Path, func(t *testing.T) {
			data := canonicalFile(t, filepath.Join(root, fixture.Path))
			require.Equal(t, fixture.SHA256, digest(data))
			snapshot, err := errortriage.ParseSnapshot(data)
			switch fixture.Expected {
			case "valid":
				require.NoError(t, err)
				// Every integer spelling must parse to the value the manifest records.
				occurrences := []int{}
				for _, group := range snapshot.Groups {
					occurrences = append(occurrences, int(group.Occurrences))
				}
				require.Equal(t, fixture.WindowDays, int(snapshot.WindowDays))
				require.Equal(t, fixture.Occurrences, occurrences)
			case "invalid":
				// Exact fixed messages prove the intended rule rejected the
				// fixture and that no input is echoed.
				require.EqualError(t, err, fixture.Error)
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
