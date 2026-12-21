package schemas_test

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

// Pinned so a plan contract change needs a new plan version, not an edit the
// triage workflow and its agent instructions would silently disagree with.
const usageErrorTriagePlanSchemaSHA256 = "fe854bd5603ed383582919553b8122cf7ae61ed64eccaa846ca0df94bd87d317"

func TestUsageErrorTriagePlanSchemaNamesExactlyTheTaxonomyGroups(t *testing.T) {
	schemaBytes := canonicalLF(t, []byte(schemas.UsageErrorTriagePlanSchemaJSON))
	require.Equal(t, usageErrorTriagePlanSchemaSHA256, digest(schemaBytes))
	var schema struct {
		Defs struct {
			Group, Classification struct{ Enum []string }
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(schemaBytes, &schema))
	groups, classifications := []string{}, []string{}
	for _, raw := range []string{schemas.UsageErrorTelemetryTaxonomyJSON, schemas.UsageErrorTelemetryTaxonomy11JSON} {
		var taxonomy struct {
			Entries []struct {
				Classification string
				Coordinates    []struct {
					TaxonomyVersion string `json:"taxonomy_version"`
					Command         string `json:"command"`
					ErrorCode       string `json:"error_code"`
					ErrorStage      string `json:"error_stage"`
				}
			}
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &taxonomy))
		for _, entry := range taxonomy.Entries {
			classifications = append(classifications, entry.Classification)
			for _, c := range entry.Coordinates {
				groups = append(groups, c.TaxonomyVersion+"/"+c.Command+"/"+c.ErrorCode+"/"+c.ErrorStage)
			}
		}
	}
	require.Len(t, groups, 11)
	require.ElementsMatch(t, groups, schema.Defs.Group.Enum)
	require.Subset(t, classifications, schema.Defs.Classification.Enum)
	require.Subset(t, schema.Defs.Classification.Enum, classifications)
}
