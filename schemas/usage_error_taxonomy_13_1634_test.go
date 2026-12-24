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
	"run_cwd_unavailable":                  "run|input|workspace_input",
	"check_invalid_options":                "check|input|command_options",
	"check_cwd_unavailable":                "check|input|workspace_input",
	"check_skill_not_found":                "check|input|skill_lookup",
	"check_skill_invalid":                  "check|input|skill_definition",
	"check_input_unreadable":               "check|input|input_access",
	"check_output_write_failed":            "check|execute|result_output",
	"spec_invalid_options":                 "spec verify|input|command_options",
	"spec_judge_model_missing":             "spec verify|input|command_options",
	"spec_cwd_unavailable":                 "spec verify|input|workspace_input",
	"spec_skill_not_found":                 "spec verify|input|skill_lookup",
	"spec_skill_ambiguous":                 "spec verify|input|skill_lookup",
	"spec_skill_invalid":                   "spec verify|input|skill_definition",
	"spec_eval_not_found":                  "spec verify|input|eval_spec",
	"spec_eval_invalid":                    "spec verify|input|eval_spec",
	"spec_tasks_missing":                   "spec verify|input|task_selection",
	"spec_task_invalid":                    "spec verify|input|task_definition",
	"spec_dataset_invalid":                 "spec verify|input|task_definition",
	"spec_input_unreadable":                "spec verify|input|input_access",
	"spec_copilot_provider_failed":         "spec verify|initialize|copilot_provider",
	"spec_copilot_start_failed":            "spec verify|initialize|copilot_start",
	"spec_copilot_auth_failed":             "spec verify|initialize|copilot_authentication",
	"spec_copilot_session_create_failed":   "spec verify|execute|copilot_session_create",
	"spec_output_write_failed":             "spec verify|execute|result_output",
	"coverage_invalid_options":             "coverage|input|command_options",
	"coverage_cwd_unavailable":             "coverage|input|workspace_input",
	"coverage_root_invalid":                "coverage|input|workspace_input",
	"coverage_config_invalid":              "coverage|input|project_config",
	"coverage_no_skills":                   "coverage|input|skill_lookup",
	"coverage_input_unreadable":            "coverage|input|input_access",
	"coverage_output_write_failed":         "coverage|execute|result_output",
	"tokens_invalid_options":               "tokens count,tokens check,tokens compare,tokens profile,tokens suggest|input|command_options",
	"tokens_cwd_unavailable":               "tokens count,tokens check,tokens compare,tokens profile,tokens suggest|input|workspace_input",
	"tokens_path_not_found":                "tokens count,tokens check,tokens profile|input|skill_lookup",
	"tokens_skill_not_found":               "tokens count,tokens check,tokens profile,tokens suggest|input|skill_lookup",
	"tokens_config_invalid":                "tokens count,tokens check,tokens profile,tokens suggest|input|project_config",
	"tokens_limits_config_invalid":         "tokens count,tokens check|input|project_config",
	"tokens_input_unreadable":              "tokens count,tokens check,tokens profile,tokens suggest|input|input_access",
	"tokens_compare_not_git":               "tokens compare|input|git_input",
	"tokens_git_unavailable":               "tokens compare|input|git_input",
	"tokens_git_ref_invalid":               "tokens compare|input|git_input",
	"tokens_copilot_provider_failed":       "tokens suggest|initialize|copilot_provider",
	"tokens_copilot_start_failed":          "tokens suggest|initialize|copilot_start",
	"tokens_copilot_auth_failed":           "tokens suggest|initialize|copilot_authentication",
	"tokens_copilot_session_create_failed": "tokens suggest|execute|copilot_session_create",
	"tokens_output_write_failed":           "tokens count,tokens check,tokens compare,tokens profile|execute|result_output",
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
	require.Len(t, issue1634Coordinates, 46)
	require.Equal(t, issue1634Coordinates, got)
}
