//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A denied --runner-compat --output location is coded like every other
// waza run result writer.
func TestUsageTelemetry_RunCompatOutputDeniedIsCoded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	isolateUsageTelemetry(t)
	collector := newUsageCollector(t)
	spec, _, _, _ := adapterCommandInputs(t)
	t.Chdir(filepath.Dir(spec))
	denied := filepath.Join(t.TempDir(), "secret-denied")
	require.NoError(t, os.MkdirAll(denied, 0o500))
	t.Cleanup(func() { _ = os.Chmod(denied, 0o700) })
	restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
	defer restore()
	defer usagetelemetry.OverrideErrorTaxonomy13ForTesting(true)()

	result := invokeCLI(t, "--no-update-check", "run", spec, "--runner-compat", "--no-summary",
		"--output", filepath.Join(denied, "secret.json"))
	assert.NotEqual(t, ExitSuccess, result.code)
	command := commandCompletedEvent(t, collector.take())
	assert.Equal(t, "run_output_write_failed", command["error_code"])
	assert.Equal(t, "execute", command["error_stage"])
}
