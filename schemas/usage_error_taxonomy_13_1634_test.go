package schemas_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/microsoft/waza/schemas"
)

// issue1634Coordinates is transcribed from the final #1634 table, plus
// run_cwd_unavailable, independently of the generated contract. Each value is
// "commands|stage|category"; every code's outcome is runtime_error.
var issue1634Coordinates = map[string]string{
	"run_cwd_unavailable":          "run|input|workspace_input",
	"check_invalid_options":        "check|input|command_options",
	"check_cwd_unavailable":        "check|input|workspace_input",
	"check_skill_not_found":        "check|input|skill_lookup",
	"check_skill_invalid":          "check|input|skill_definition",
	"check_input_unreadable":       "check|input|input_access",
	"check_output_write_failed":    "check|execute|result_output",
	"coverage_invalid_options":     "coverage|input|command_options",
	"coverage_cwd_unavailable":     "coverage|input|workspace_input",
	"coverage_root_invalid":        "coverage|input|workspace_input",
	"coverage_config_invalid":      "coverage|input|project_config",
	"coverage_no_skills":           "coverage|input|skill_lookup",
	"coverage_input_unreadable":    "coverage|input|input_access",
	"coverage_output_write_failed": "coverage|execute|result_output",
}

func TestUsageErrorTaxonomy13MatchesIssue1634Table(t *testing.T) {
	var taxonomy struct {
		Entries []struct {
			ErrorCode   string `json:"error_code"`
			ErrorStage  string `json:"error_stage"`
			Category    string
			Coordinates []struct{ Command, Outcome string }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(schemas.UsageErrorTelemetryTaxonomy13JSON), &taxonomy))
	got := map[string]string{}
	for _, e := range taxonomy.Entries {
		if _, ok := issue1634Coordinates[e.ErrorCode]; !ok {
			continue
		}
		commands := make([]string, 0, len(e.Coordinates))
		for _, c := range e.Coordinates {
			require.Equal(t, "runtime_error", c.Outcome, e.ErrorCode)
			commands = append(commands, c.Command)
		}
		got[e.ErrorCode] = strings.Join(commands, ",") + "|" + e.ErrorStage + "|" + e.Category
	}
	require.Equal(t, issue1634Coordinates, got)
}
