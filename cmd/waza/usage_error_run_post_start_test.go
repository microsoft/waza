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

func writePostStartSpec(t *testing.T, extra string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "task.yaml"), []byte("id: only\ninputs:\n  prompt: hi\n"), 0o600))
	spec := "name: secret-eval\nskill: test-skill\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 60\n  executor: mock\n  model: test-model\ntasks:\n  - \"tasks/*.yaml\"\n" + extra
	path := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(path, []byte(spec), 0o600))
	return path
}

// Taxonomy 1.2 ships on: a waza run failure after the spec loads is sent as
// schema 1.4, and with the gate forced off it keeps the 1.0 event. Neither
// changes output or exit status.
func TestUsageTelemetry_RunPostStartErrorsUseSchema14(t *testing.T) {
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	for name, tc := range map[string]struct {
		args        []string
		code, stage string
	}{
		"before_run hook": {[]string{writePostStartSpec(t, "hooks:\n  before_run:\n    - command: waza-secret-missing-hook\n      error_on_fail: true\n")}, "run_setup_hook_failed", "initialize"},
		"no tasks":        {[]string{writePostStartSpec(t, ""), "--task", "no-such-task"}, "run_no_tasks_selected", "input"},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--no-update-check", "run"}, tc.args...)
			off := invokeCLI(t, args...)
			restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
			defer restore()

			shipped := invokeCLI(t, args...)
			assert.Equal(t, off, shipped)
			assert.NotEqual(t, ExitSuccess, shipped.code)
			command := lastCommandCompleted(t, collector.take())
			assert.Equal(t, "1.4", command["schema_version"])
			assert.Equal(t, "1.2", command["taxonomy_version"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, tc.stage, command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")

			defer usagetelemetry.OverrideErrorTaxonomy12ForTesting(false)()
			gated := invokeCLI(t, args...)
			assert.Equal(t, off, gated)
			command = lastCommandCompleted(t, collector.take())
			assert.Equal(t, "1.0", command["schema_version"])
			assert.NotContains(t, command, "error_code")
		})
	}
}

func lastCommandCompleted(t *testing.T, events []map[string]any) map[string]any {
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
