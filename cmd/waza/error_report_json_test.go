package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/schemaloader"
	"github.com/microsoft/waza/schemas"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// JSON mode prints exactly one object for commands that used to print their
// error twice (#1648).
func TestErrorReport_JSONPrintsOneObject(t *testing.T) {
	isolateUsageTelemetry(t)
	t.Setenv(ErrorFormatEnv, "json")
	for name, tc := range map[string]struct {
		args  []string
		fault string
	}{
		"tokens":   {[]string{"tokens", "count", "--format", "xml"}, "user"},
		"coverage": {[]string{"coverage", filepath.Join(t.TempDir(), "missing")}, "user"},
		"grade":    {[]string{"grade", "eval.yaml"}, "user"},
		"new eval": {[]string{"new", "eval"}, "user"},
	} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, tc.args...)...)
		require.Equal(t, ExitError, got.code, name)
		lines := stderrLines(got.stderr)
		require.Len(t, lines, 1, "%s: %s", name, got.stderr)
		var body map[string]any
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &body), name)
		assert.NotContains(t, body["message"], "Error: ", name)
		assert.Equal(t, tc.fault, body["fault"], name)
	}
}
func TestErrorReport_JSONMatchesSchema(t *testing.T) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schemas.CLIErrorSchemaJSON))
	require.NoError(t, err)
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(schemaloader.Offline{})
	const id = "https://microsoft.github.io/waza/schemas/cli-error-1.0.schema.json"
	require.NoError(t, compiler.AddResource(id, doc))
	schema, err := compiler.Compile(id)
	require.NoError(t, err)

	isolateUsageTelemetry(t)
	t.Setenv(ErrorFormatEnv, "json")
	for args, want := range map[string]map[string]any{
		"run|" + filepath.Join(t.TempDir(), "missing.yaml"): {"error_code": "run_spec_not_found", "fault": "user", "exit_code": float64(2)},
		"definitely-not-a-command":                          {"error_code": "cli_unknown_command", "fault": "user", "hint": "Check the command name; run `waza --help` to list the available commands.", "exit_code": float64(2)},
		"preflight|--workspace=secret-canary":               {"error_code": "cli_invalid_flag_value", "fault": "user", "message": "invalid value for --workspace: expected true or false", "hint": "Give the flag a valid value; run `waza preflight --help` to see what it accepts.", "exit_code": float64(2)},
		"tokens|count|--format|xml":                         {"error_code": "tokens_invalid_options", "fault": "user", "exit_code": float64(2)},
		"tokens|count|definitely-missing-skill":             {"error_code": "tokens_skill_not_found", "fault": "user", "exit_code": float64(2)},
		"dev|definitely-missing-skill":                      {"error_code": nil, "fault": "waza", "hint": unclassifiedHint, "exit_code": float64(2)},
	} {
		got := invokeCLI(t, append([]string{"--no-update-check"}, strings.Split(args, "|")...)...)
		lines := stderrLines(got.stderr)
		require.Len(t, lines, 1, "JSON mode prints exactly one object")
		instance, err := jsonschema.UnmarshalJSON(strings.NewReader(lines[0]))
		require.NoError(t, err)
		require.NoError(t, schema.Validate(instance))
		var body map[string]any
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &body))
		for key, value := range want {
			assert.Equal(t, value, body[key], key)
		}
		assert.NotEmpty(t, body["hint"])
	}

	var verdict bytes.Buffer
	reportExitWith(&verdict, &TestFailureError{Message: "1 test failed"}, failureContext{annotate: true})
	instance, err := jsonschema.UnmarshalJSON(strings.NewReader(verdict.String()))
	require.NoError(t, err)
	require.NoError(t, schema.Validate(instance), "a verdict is a valid object with a null fault")
	assert.Contains(t, verdict.String(), `"fault":null`)
}
