package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/testutil/privacyseed"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A typed Copilot startup failure through the real `runner run` command is
// classified only when the gate is on, and never changes the terminal result.
func TestUsageTelemetry_RunnerRunClassifiesTypedCopilotFailure(t *testing.T) {
	request := copilotRunnerRequest(t)
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	t.Cleanup(usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false))

	run := func(gate bool) (int, string, []map[string]any) {
		t.Cleanup(usagetelemetry.OverrideErrorCollectionForTesting(gate))
		policy := usagetelemetry.Resolve(usagetelemetry.Inputs{Getenv: func(string) string { return "" },
			SettingsPath: filepath.Join(t.TempDir(), "telemetry.json"), WorkDir: t.TempDir()})
		require.True(t, policy.Enabled, "%v", policy.Reasons)
		usagetelemetry.Start(policy, "1.0.0")
		service, _ := runnerSDKService(t, "startup-payload")
		envelope := runCopilotCLI(t, t.Context(), service, request)
		usagetelemetry.Shutdown(5 * time.Second)
		return envelope.ExitCode, string(envelope.Outcome), collector.take()
	}

	offCode, offOutcome, offEvents := run(false)
	onCode, onOutcome, onEvents := run(true)

	assert.Equal(t, offCode, onCode)
	assert.Equal(t, offOutcome, onOutcome)
	require.Len(t, offEvents, 1)
	assert.Equal(t, "1.0", offEvents[0]["schema_version"])
	assert.NotContains(t, offEvents[0], "error_code")
	require.Len(t, onEvents, 1)
	event := onEvents[0]
	assert.Equal(t, "1.2", event["schema_version"])
	assert.Equal(t, "execution_completed", event["event"])
	assert.Equal(t, "runner_unit", event["surface"])
	assert.Equal(t, "live", event["execution_mode"])
	assert.Equal(t, "error", event["outcome"])
	assert.Equal(t, "runner run", event["command"])
	assert.Equal(t, "copilot_start_failed", event["error_code"])
	assert.Equal(t, "initialize", event["error_stage"])
	// The SDK's startup error carried a provider payload; no seed reaches either event.
	for _, event := range append(offEvents, onEvents...) {
		body, err := json.Marshal(event)
		require.NoError(t, err)
		privacyseed.AssertAbsent(t, "runner run event", body)
	}
}
