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
	usageError15SchemaSHA256   = "21674cb9aa71dc5e8f26bf7a1e6fc390126385ab9f0f2d513e3b4aa21e79f538"
	usageError13TaxonomySHA256 = "3854840b8ac2bb533d5f9f04c874d70c6c256b40350be002e358d8033dae081f"
	usageError15ManifestSHA256 = "4e48b127702cfd81b6d19ef17933b35f5f327442d6fc04f4f436ae3381ec347b"
)

type taxonomy13 struct {
	TaxonomyVersion string `json:"taxonomy_version"`
	Entries         []struct {
		TaxonomyVersion string `json:"taxonomy_version"`
		ErrorCode       string `json:"error_code"`
		ErrorStage      string `json:"error_stage"`
		Classification  string `json:"classification"`
		Category        string
		Severity        string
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
	branches := schema15Branches(t, schemaBytes)
	codes := assertTaxonomy13Entries(t, taxonomy, branches)
	require.ElementsMatch(t, slices.Collect(maps.Keys(branches)), codes, "taxonomy and schema must admit the same codes")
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
	const projectConfigHint = "Fix the .waza.yaml error shown above; the waza-yaml reference page lists every field."
	want := map[string][3]string{
		"run_config_invalid":                 {"user", "", projectConfigHint},
		"results_config_invalid":             {"user", "", projectConfigHint},
		"check_config_invalid":               {"user", "", projectConfigHint},
		"init_config_invalid":                {"user", "", projectConfigHint},
		"registry_search_config_invalid":     {"user", "", projectConfigHint},
		"quality_config_invalid":             {"user", "", projectConfigHint},
		"adversarial_project_config_invalid": {"user", "", projectConfigHint},
		"run_copilot_send_failed":            {"external", copilot, "The Copilot service rejected or dropped the request; check its status and retry."},
		"run_copilot_resume_failed":          {"external", copilot, "Copilot could not resume the session; rerun the evaluation."},
		"run_copilot_first_event_timeout":    {"external", copilot, "Copilot did not start the turn in time; check its status, or raise the first-event timeout."},
		"run_task_timed_out":                 {"user", "", "Raise `timeout_seconds` in the eval config, or shorten the task."},
		"run_tool_policy_denied":             {"user", "", "Add the tool to the agent's `tools:` allow-list, or change the task so it does not need it."},
		"run_duplicate_model":                {"user", "", "Pass each `--model` value only once."},
		"run_invalid_options":                {"user", "", "Fix the conflicting or invalid `waza run` options shown above."},
		"run_discovery_empty":                {"user", "", "Add an `eval.yaml` beside each skill, or pass an eval spec to `waza run`."},
		"run_discovery_incomplete":           {"user", "", "Add an eval file for each skill that `--strict` listed as missing one, or run without `--strict` to skip those skills."},
		"run_workspace_no_eval":              {"user", "", "Run from a skill workspace, or pass the eval spec path."},
		"run_output_write_failed":            {"user", "", "Make the output directory writable and rerun."},
		"run_skill_not_found":                {"user", "", "Check the skill name, or pass the path to its eval spec."},
		"cli_unknown_command":                {"user", "", "Check the command name; run `waza --help` to list the available commands."},
		"cli_unknown_flag":                   {"user", "", "Check the flag spelling; run the command with --help to list its flags."},
		"cli_invalid_flag_value":             {"user", "", "Give the flag a valid value; run the command with --help to see what it accepts."},
		"cli_invalid_arguments":              {"user", "", "Check the arguments; run the command with --help to see its usage."},
		"cli_missing_required_flag":          {"user", "", "Add the required flag; run the command with --help to see which flags are required."},
		"cli_invalid_flag_combination":       {"user", "", "Fix the flag combination; run the command with --help to see which flags go together."},
		"assure_calibrate_output_unsupported": {"user", "",
			"Omit --output and read the calibration report from stdout, because this platform cannot replace the file atomically."},
		"compare_policy_with_result_files": {"user", "",
			"Remove the positional result files, because --release-policy, --collection-dir and assessment flags read their paired collection instead."},
		"new_eval_invalid_options":                  {"user", "", "Choose a valid eval name and template; `--template` needs `--scenario`."},
		"new_eval_skill_unavailable":                {"user", "", "Run from the skill's workspace, or create its SKILL.md first."},
		"new_eval_skill_invalid":                    {"user", "", "Fix the SKILL.md frontmatter so it has a valid name and description."},
		"new_eval_output_exists":                    {"user", "", "Pick an unused eval name, or move the existing eval directory first."},
		"new_eval_output_write_failed":              {"user", "", "Check that the output directory exists and is writable."},
		"grade_spec_not_found":                      {"user", "", "Check the eval spec path passed to `waza grade`."},
		"grade_spec_invalid":                        {"user", "", "Fix the eval spec, and run `waza check` on it to see the problem."},
		"grade_task_unavailable":                    {"user", "", "Select an enabled task ID from the eval, or add an enabled task."},
		"grade_unsupported_mode":                    {"user", "", "Rerun pairwise or continue_session graders with `waza run`, and judge evidence bundles without `--evidence-snapshot`."},
		"grade_workspace_invalid":                   {"user", "", "Point `--workspace` at the preserved workspace directory from the original run."},
		"grade_results_unreadable":                  {"user", "", "Pass a readable results file written by `waza run --output`."},
		"grade_results_invalid":                     {"user", "", "Use an unmodified results file written by `waza run --output` for this eval."},
		"grade_results_no_matching_runs":            {"user", "", "Use results from the same eval that include a recorded run for each selected task."},
		"grade_evidence_invalid":                    {"user", "", "Pass a readable, valid `--evidence-snapshot` from the same run as the results file, or record a fresh run with `waza run`."},
		"grade_judge_provider_failed":               {"user", "", "Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."},
		"grade_judge_start_failed":                  {"external", copilot, "Retry, and if it keeps failing check that the Copilot runtime can start on this machine."},
		"grade_judge_session_create_failed":         {"external", copilot, "Retry later, and check the GitHub Copilot service status and your rate limits."},
		"grade_judge_session_send_failed":           {"external", copilot, "Retry later, and check the GitHub Copilot service status and your rate limits."},
		"quality_invalid_options":                   {"user", "", "Use `--format table` or `--format json`, and omit `--rubric`, which is reserved."},
		"quality_skill_unavailable":                 {"user", "", "Pass an existing SKILL.md, or a skill directory that contains one."},
		"quality_skill_invalid":                     {"user", "", "Fix the SKILL.md frontmatter so it has a valid name and description."},
		"quality_judge_provider_failed":             {"user", "", "Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."},
		"quality_judge_start_failed":                {"external", copilot, "Retry, and if it keeps failing check that the Copilot runtime can start on this machine."},
		"quality_judge_auth_failed":                 {"external", copilot, "Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access."},
		"quality_judge_session_create_failed":       {"external", copilot, "Retry later, and check the GitHub Copilot service status and your rate limits."},
		"quality_judge_response_invalid":            {"external", copilot, "Retry, or choose another judge model with `--model`."},
		"adversarial_config_invalid":                {"user", "", "Pick packs from `--list-packs`, set `--on-unsafe-outcome` to fail or warn, and use the mock or copilot-sdk engine."},
		"adversarial_spec_not_found":                {"user", "", "Check the `--spec` path passed to `waza adversarial`."},
		"adversarial_spec_invalid":                  {"user", "", "Fix the eval spec, and run `waza check` on it to see the problem."},
		"adversarial_skill_unavailable":             {"user", "", "Pass `--skill` with a skill in this workspace, or use `--engine mock`."},
		"adversarial_output_write_failed":           {"user", "", "Choose a writable `--artifacts-dir` and `--output` location."},
		"adversarial_copilot_provider_failed":       {"user", "", "Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."},
		"adversarial_copilot_start_failed":          {"external", copilot, "Retry, and if it keeps failing check that the Copilot runtime can start on this machine."},
		"adversarial_copilot_auth_failed":           {"external", copilot, "Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access."},
		"adversarial_copilot_session_create_failed": {"external", copilot, "Retry later, and check the GitHub Copilot service status and your rate limits."},
		"run_cwd_unavailable":                       {"user", "", "Run waza from an existing directory you can read."},
		"check_invalid_options":                     {"user", "", "Use `--format text` or `--format json`."},
		"check_cwd_unavailable":                     {"user", "", "Run waza from an existing directory you can read."},
		"check_skill_not_found":                     {"user", "", "Pass a directory that contains SKILL.md, or a skill name listed by `waza check` with no argument."},
		"check_skill_invalid":                       {"user", "", "Fix SKILL.md so it starts with a `---`-delimited block of valid YAML frontmatter."},
		"check_input_unreadable":                    {"user", "", "Check the read permissions of SKILL.md and its eval files."},
		"check_output_write_failed":                 {"user", "", "Check that the output pipe or redirect target is still open and writable."},
		"coverage_invalid_options":                  {"user", "", "Use `--format text`, `markdown` or `json`."},
		"coverage_cwd_unavailable":                  {"user", "", "Run waza from an existing directory you can read."},
		"coverage_root_invalid":                     {"user", "", "Pass a directory path, or run from the project root."},
		"coverage_config_invalid":                   {"user", "", "Fix the `.waza.yaml` errors shown above."},
		"coverage_no_skills":                        {"user", "", "Run from the project root, or pass `--path` with the directory that holds your skills."},
		"coverage_input_unreadable":                 {"user", "", "Check the read permissions of the skill and eval directories."},
		"coverage_output_write_failed":              {"user", "", "Check that the output pipe or redirect target is still open and writable."},
		"spec_invalid_options":                      {"user", "", "Use `--format human`, `json` or `github-actions`, and a `--threshold` of at least 1."},
		"spec_judge_model_missing":                  {"user", "", "Pass `--judge-model`, or set `config.judge_model` or `config.model` in eval.yaml."},
		"spec_cwd_unavailable":                      {"user", "", "Run waza from an existing directory you can read."},
		"spec_skill_not_found":                      {"user", "", "Pass a SKILL.md file or a skill directory, or run from a skill directory."},
		"spec_skill_ambiguous":                      {"user", "", "Pass `--skill` with one skill directory, or run from inside a skill directory."},
		"spec_skill_invalid":                        {"user", "", "Fix SKILL.md so it starts with a `---`-delimited block of valid YAML frontmatter."},
		"spec_eval_not_found":                       {"user", "", "Pass `--eval` with the eval.yaml path, or add eval.yaml beside SKILL.md or under `evals/<skill>/`."},
		"spec_eval_invalid":                         {"user", "", "Fix the eval.yaml errors shown above, and run `waza check` to list schema errors."},
		"spec_tasks_missing":                        {"user", "", "Check the `tasks` globs in eval.yaml, which resolve relative to that file."},
		"spec_task_invalid":                         {"user", "", "Fix the YAML of the task file named in the error."},
		"spec_dataset_invalid":                      {"user", "", "Check the CSV `tasks_from` path and `range` in eval.yaml."},
		"spec_input_unreadable":                     {"user", "", "Check the read permissions of SKILL.md, eval.yaml and the task files."},
		"spec_copilot_provider_failed":              {"user", "", "Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."},
		"spec_copilot_start_failed":                 {"external", copilot, "Retry, and if it keeps failing check that the Copilot runtime can start on this machine."},
		"spec_copilot_auth_failed":                  {"external", copilot, "Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access."},
		"spec_copilot_session_create_failed":        {"external", copilot, "Retry later, and check the GitHub Copilot service status and your rate limits."},
		"spec_output_write_failed":                  {"user", "", "Check that the output pipe or redirect target is still open and writable."},
		"tokens_invalid_options":                    {"user", "", "Run the tokens command with `--help` to see the accepted flag values."},
		"tokens_cwd_unavailable":                    {"user", "", "Run waza from an existing directory you can read."},
		"tokens_path_not_found":                     {"user", "", "Check the path, which resolves relative to the current directory."},
		"tokens_skill_not_found":                    {"user", "", "Pass a skill name from this workspace, or a path."},
		"tokens_config_invalid":                     {"user", "", "Fix the `.waza.yaml` errors shown above."},
		"tokens_limits_config_invalid":              {"user", "", "Fix the token limits in `.waza.yaml`, or migrate `.token-limits.json` into it."},
		"tokens_input_unreadable":                   {"user", "", "Check the read permissions of the skill files."},
		"tokens_compare_not_git":                    {"user", "", "Run inside a git repository, or use `waza tokens count` instead."},
		"tokens_git_unavailable":                    {"user", "", "Install git and make sure it is on PATH."},
		"tokens_git_ref_invalid":                    {"user", "", "Pass refs that exist, so that `git rev-parse <ref>` succeeds."},
		"tokens_copilot_provider_failed":            {"user", "", "Check COPILOT_PROVIDER_BASE_URL and the related custom provider settings."},
		"tokens_copilot_start_failed":               {"external", copilot, "Retry, and if it keeps failing check that the Copilot runtime can start on this machine."},
		"tokens_copilot_auth_failed":                {"external", copilot, "Sign in with `copilot login`, or set GITHUB_TOKEN in CI, using an account with Copilot access."},
		"tokens_copilot_session_create_failed":      {"external", copilot, "Retry later, and check the GitHub Copilot service status and your rate limits."},
		"tokens_output_write_failed":                {"user", "", "Check that the output pipe or redirect target is still open and writable."},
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
	valid, invalid := map[string]int{}, map[string]int{}
	for _, fixture := range manifest.Fixtures {
		retained[fixture.Path] = true
		t.Run(fixture.Path, func(t *testing.T) {
			data := canonicalFile(t, filepath.Join(root, fixture.Path))
			require.Equal(t, fixture.SHA256, digest(data))
			err15 := schemas.ValidateUsageErrorTelemetry15Event(data)
			clientErr := usagetelemetry.ValidateEvent(data)
			switch fixture.Expected {
			case "valid":
				valid[fixtureCode(t, data)]++
				require.NoError(t, err15)
				require.NoError(t, clientErr)
				require.Error(t, schemas.ValidateUsageErrorTelemetry14Event(data), "1.5 must not validate as 1.4")
			case "invalid":
				if strings.HasPrefix(fixture.Path, "invalid-mismatch-") {
					invalid[fixtureCode(t, data)]++
				}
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
	for _, code := range taxonomyCodes(t, schemas.UsageErrorTelemetryTaxonomy13JSON) {
		require.Equal(t, 1, valid[code], "one valid fixture for %s", code)
		require.Equal(t, 1, invalid[code], "one mismatch fixture for %s", code)
	}
	require.Len(t, valid, len(taxonomyCodes(t, schemas.UsageErrorTelemetryTaxonomy13JSON)))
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

// assertTaxonomy13Entries checks each entry's coordinates against its schema
// 1.5 branch and returns the codes in taxonomy order.
func assertTaxonomy13Entries(t *testing.T, taxonomy taxonomy13, branches map[string]schema15Branch) []string {
	t.Helper()
	enum10 := usageTelemetry10Commands(t)
	codes := make([]string, 0, len(taxonomy.Entries))
	for _, e := range taxonomy.Entries {
		require.Equal(t, "1.3", e.TaxonomyVersion)
		require.NotEmpty(t, e.Coordinates)
		var commands []string
		for _, c := range e.Coordinates {
			require.Equal(t, []string{"command_completed", "1.3", e.ErrorCode, e.ErrorStage, e.Classification},
				[]string{c.Event, c.TaxonomyVersion, c.ErrorCode, c.ErrorStage, c.Classification})
			require.Equal(t, branches[e.ErrorCode].outcome, c.Outcome, e.ErrorCode)
			if c.Command == "*" {
				require.Len(t, e.Coordinates, 1, "a wildcard is the code's only coordinate")
				commands = slices.Clone(enum10)
				continue
			}
			require.Contains(t, enum10, c.Command, "%s names a usage-telemetry 1.0 command", e.ErrorCode)
			commands = append(commands, c.Command)
		}
		if len(commands) > 1 && len(commands) < len(enum10) {
			parent := strings.Fields(commands[0])[0]
			for _, command := range commands {
				require.Equal(t, parent, strings.Fields(command)[0], "a family list of %s shares one parent", e.ErrorCode)
			}
		}
		b := branches[e.ErrorCode]
		require.ElementsMatch(t, commands, b.commands, "schema 1.5 ties %s to its commands", e.ErrorCode)
		require.Equal(t, e.ErrorStage, b.stage, e.ErrorCode)
		codes = append(codes, e.ErrorCode)
	}
	return codes
}

type schema15Branch struct {
	commands       []string
	outcome, stage string
}

// schema15Branches returns, per code, the commands, outcome and stage its
// oneOf branch admits. Each code has exactly one branch, and a wildcard
// branch refers to the 1.0 command enum, copied exactly.
func schema15Branches(t *testing.T, schemaBytes []byte) map[string]schema15Branch {
	t.Helper()
	type constant struct {
		Const string
		Enum  []string
		Ref   string `json:"$ref"`
	}
	var schema struct {
		OneOf []struct {
			Properties struct {
				ErrorCode  constant `json:"error_code"`
				Command    constant
				Outcome    constant
				ErrorStage constant `json:"error_stage"`
			}
		}
		Defs struct {
			Command struct{ Enum []string }
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(schemaBytes, &schema))
	branches := map[string]schema15Branch{}
	for _, b := range schema.OneOf {
		p := b.Properties
		require.NotEmpty(t, p.ErrorCode.Const)
		require.NotContains(t, branches, p.ErrorCode.Const, "one oneOf branch per code")
		commands := p.Command.Enum
		switch {
		case p.Command.Ref != "":
			require.Equal(t, "#/$defs/command", p.Command.Ref)
			require.Equal(t, usageTelemetry10Commands(t), schema.Defs.Command.Enum, "the wildcard is exactly the 1.0 command enum")
			commands = schema.Defs.Command.Enum
		case p.Command.Const != "":
			commands = []string{p.Command.Const}
		}
		require.NotEmpty(t, commands, p.ErrorCode.Const)
		branches[p.ErrorCode.Const] = schema15Branch{commands, p.Outcome.Const, p.ErrorStage.Const}
	}
	return branches
}

func usageTelemetry10Commands(t *testing.T) []string {
	t.Helper()
	var schema struct {
		Defs struct {
			Command struct{ Enum []string }
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal([]byte(schemas.UsageTelemetrySchemaJSON), &schema))
	require.NotEmpty(t, schema.Defs.Command.Enum)
	return schema.Defs.Command.Enum
}

func fixtureCode(t *testing.T, data []byte) string {
	t.Helper()
	var event struct {
		ErrorCode string `json:"error_code"`
	}
	require.NoError(t, json.Unmarshal(data, &event))
	return event.ErrorCode
}

// No code belongs to two taxonomy versions, and taxonomy 1.2's faults list
// stays exactly the 1.0 through 1.2 codes: later codes get their own list.
func TestUsageErrorTaxonomyChainOwnsEachCodeOnce(t *testing.T) {
	owner := map[string]string{}
	for version, raw := range map[string]string{"1.0": schemas.UsageErrorTelemetryTaxonomyJSON,
		"1.1": schemas.UsageErrorTelemetryTaxonomy11JSON, "1.2": schemas.UsageErrorTelemetryTaxonomy12JSON,
		"1.3": schemas.UsageErrorTelemetryTaxonomy13JSON} {
		for _, code := range taxonomyCodes(t, raw) {
			require.NotContains(t, owner, code, "%s is in taxonomy %s and %s", code, owner[code], version)
			owner[code] = version
		}
	}
	var faults12, faults13 []string
	for _, f := range faultCodes(t, schemas.UsageErrorTelemetryTaxonomy12JSON) {
		require.NotEqual(t, "1.3", owner[f], "taxonomy 1.2 faults must not list %s", f)
		faults12 = append(faults12, f)
	}
	for code, version := range owner {
		if version != "1.3" {
			require.Contains(t, faults12, code)
		}
	}
	for _, f := range faultCodes(t, schemas.UsageErrorTelemetryTaxonomy13JSON) {
		require.Equal(t, "1.3", owner[f], "taxonomy 1.3 faults list only its own codes")
		faults13 = append(faults13, f)
	}
	require.ElementsMatch(t, taxonomyCodes(t, schemas.UsageErrorTelemetryTaxonomy13JSON), faults13)
}

func faultCodes(t *testing.T, raw string) []string {
	t.Helper()
	var doc struct{ Faults []faultEntry }
	require.NoError(t, json.Unmarshal([]byte(raw), &doc))
	codes := make([]string, 0, len(doc.Faults))
	for _, f := range doc.Faults {
		codes = append(codes, f.ErrorCode)
	}
	return codes
}
