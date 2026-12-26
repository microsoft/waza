package schemas_test

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/schemas"
	"github.com/stretchr/testify/require"
)

func TestUsageErrorTaxonomy13ProjectConfigCoordinates(t *testing.T) {
	want := map[string][]string{
		"run_config_invalid":                 {"run"},
		"results_config_invalid":             {"results list", "results compare"},
		"check_config_invalid":               {"check"},
		"init_config_invalid":                {"init"},
		"registry_search_config_invalid":     {"registry search"},
		"quality_config_invalid":             {"quality"},
		"adversarial_project_config_invalid": {"adversarial"},
	}
	var taxonomy taxonomy13
	require.NoError(t, json.Unmarshal([]byte(schemas.UsageErrorTelemetryTaxonomy13JSON), &taxonomy))
	got := map[string][]string{}
	for _, e := range taxonomy.Entries {
		if _, ok := want[e.ErrorCode]; !ok {
			continue
		}
		require.Equal(t, "project_config", e.Category, e.ErrorCode)
		require.Equal(t, "error", e.Severity, e.ErrorCode)
		require.Equal(t, "expected_configuration", e.Classification, e.ErrorCode)
		require.Equal(t, "input", e.ErrorStage, e.ErrorCode)
		for _, c := range e.Coordinates {
			require.Equal(t, "runtime_error", c.Outcome, e.ErrorCode)
			got[e.ErrorCode] = append(got[e.ErrorCode], c.Command)
		}
		spec, ok := usagetelemetry.LookupError(usagetelemetry.ErrorCode(e.ErrorCode))
		require.True(t, ok, e.ErrorCode)
		require.Equal(t, "1.3", spec.Taxonomy, e.ErrorCode)
		require.Equal(t, "1.5", spec.Schema, e.ErrorCode)
		require.Equal(t, e.ErrorStage, spec.Stage, e.ErrorCode)
	}
	require.Equal(t, want, got)
}
