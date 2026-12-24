package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Taxonomy 1.3 stays off by default; with it on, a waza run input failure is
// sent as schema 1.5 without changing output or exit status.
func TestUsageTelemetry_RunInputErrorsUseSchema15OnlyWhenEnabled(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	spec := writePostStartSpec(t, "")
	empty := filepath.Join(t.TempDir(), "secret-empty")
	require.NoError(t, os.MkdirAll(empty, 0o755))
	for name, tc := range map[string]struct {
		args        []string
		dir         string
		code, stage string
	}{
		"duplicate model":    {[]string{spec, "--model", "m-secret", "--model", "m-secret"}, "", "run_duplicate_model", "input"},
		"conflicting flags":  {[]string{spec, "--output", "secret.json", "--output-dir", "secret"}, "", "run_invalid_options", "input"},
		"bad reporter":       {[]string{spec, "--reporter", "secret"}, "", "run_invalid_options", "input"},
		"empty discovery":    {[]string{"--discover", empty}, "", "run_discovery_empty", "input"},
		"runner-compat flag": {[]string{"--runner-compat", "--trials", "2", spec}, "", "run_invalid_options", "input"},
		"harbor-only flag":   {[]string{spec, "--agent", "secret-agent"}, "", "run_invalid_options", "input"},
		"otel headers":       {[]string{spec, "--otel-exporter", "otlp", "--otel-headers", "secret"}, "", "run_invalid_options", "input"},
		"no workspace eval":  {nil, empty, "run_workspace_no_eval", "input"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.dir != "" {
				t.Chdir(tc.dir)
			}
			args := append([]string{"--no-update-check", "run"}, tc.args...)
			off := invokeCLI(t, args...)
			restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
			defer restore()

			shipped := invokeCLI(t, args...)
			assert.Equal(t, off, shipped)
			command := commandCompletedEvent(t, collector.take())
			assert.Equal(t, "1.0", command["schema_version"], "taxonomy 1.3 is inert by default")
			assert.NotContains(t, command, "error_code")

			defer usagetelemetry.OverrideErrorTaxonomy13ForTesting(true)()
			on := invokeCLI(t, args...)
			assert.Equal(t, off, on)
			assert.NotEqual(t, ExitSuccess, on.code)
			command = commandCompletedEvent(t, collector.take())
			assert.Equal(t, "1.5", command["schema_version"])
			assert.Equal(t, "1.3", command["taxonomy_version"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, tc.stage, command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
		})
	}
}

// A --strict rejection is run_discovery_empty only when no discovered skill
// has an eval; rejecting some of several runnable skills stays uncoded.
func TestUsageTelemetry_RunStrictDiscoveryCodesOnlyEmpty(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	writeSkill := func(root, name string, withEval bool) {
		dir := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o644))
		if withEval {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte("name: "+name+"\n"), 0o644))
		}
	}
	allMissing := t.TempDir()
	writeSkill(allMissing, "secret-a", false)
	partial := t.TempDir()
	writeSkill(partial, "secret-b", true)
	writeSkill(partial, "secret-c", false)

	restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
	defer restore()
	defer usagetelemetry.OverrideErrorTaxonomy13ForTesting(true)()
	for name, tc := range map[string]struct {
		root, code string
	}{
		"no skill has an eval":     {allMissing, "run_discovery_empty"},
		"some skills have an eval": {partial, ""},
	} {
		t.Run(name, func(t *testing.T) {
			result := invokeCLI(t, "--no-update-check", "run", "--discover", tc.root, "--strict")
			assert.NotEqual(t, ExitSuccess, result.code)
			assert.Contains(t, result.stderr, "--strict: 1 skills lack eval files")
			command := commandCompletedEvent(t, collector.take())
			if tc.code == "" {
				assert.NotContains(t, command, "error_code")
				return
			}
			assert.Equal(t, "1.5", command["schema_version"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, "input", command["error_stage"])
		})
	}
}

func commandCompletedEvent(t *testing.T, events []map[string]any) map[string]any {
	t.Helper()
	var command map[string]any
	for _, event := range events {
		if event["event"] == "command_completed" {
			command = event
		}
	}
	require.NotNil(t, command)
	return command
}
