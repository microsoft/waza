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

// Taxonomy 1.2 stays off by default; with it on, a waza run failure after the
// spec loads is sent as schema 1.4 without changing output or exit status.
func TestUsageTelemetry_RunPostStartErrorsUseSchema14OnlyWhenEnabled(t *testing.T) {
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
			for _, event := range collector.take() {
				assert.NotEqual(t, "1.4", event["schema_version"], "taxonomy 1.2 is inert by default")
			}

			defer usagetelemetry.OverrideErrorTaxonomy12ForTesting(true)()
			on := invokeCLI(t, args...)
			assert.Equal(t, off, on)
			assert.NotEqual(t, ExitSuccess, on.code)
			var command map[string]any
			for _, event := range collector.take() {
				if event["event"] == "command_completed" {
					command = event
				}
			}
			require.NotNil(t, command)
			assert.Equal(t, "1.4", command["schema_version"])
			assert.Equal(t, "1.2", command["taxonomy_version"])
			assert.Equal(t, tc.code, command["error_code"])
			assert.Equal(t, tc.stage, command["error_stage"])
			body, err := json.Marshal(command)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "secret")
		})
	}
}
