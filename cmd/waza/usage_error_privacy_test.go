package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/privacyseed"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rawCollector keeps the exact transmitted bytes, including bodies it then
// rejects or never answers.
type rawCollector struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies [][]byte
	first  time.Time
}

func newRawCollector(t *testing.T, respond func(http.ResponseWriter, *http.Request)) *rawCollector {
	t.Helper()
	c := &rawCollector{}
	c.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		if len(c.bodies) == 0 {
			c.first = time.Now()
		}
		c.bodies = append(c.bodies, body)
		c.mu.Unlock()
		respond(w, r)
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *rawCollector) take() (bodies [][]byte, first time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	bodies, first, c.bodies = c.bodies, c.first, nil
	return bodies, first
}

// Seeded paths, credentials and a multiline provider payload reach the user's
// own error output, but never the wire or the settings file, and telemetry
// adds no output of its own.
func TestUsageTelemetry_SeededSecretsStayLocal(t *testing.T) {
	settings := isolateUsageTelemetry(t)
	collector := newRawCollector(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	t.Cleanup(usagetelemetry.OverrideErrorTaxonomy11ForTesting(true))
	dir := filepath.Join(t.TempDir(), "seeded-alice-"+privacyseed.Values[2])
	require.NoError(t, os.MkdirAll(dir, 0o700))
	invalid := filepath.Join(dir, "eval.yaml")
	valid := "name: " + privacyseed.Values[2] + "\ndescription: |\n  " + strings.ReplaceAll(privacyseed.ProviderPayload, "\n", "\n  ") +
		"\ngraders:\n  - type: prompt\n    name: judge\n    config:\n      prompt: " + privacyseed.Values[8] + "\n"
	// The spec fails validation only after every seed, the prompt included, is decoded.
	decoded, err := models.ParseEvalSpec([]byte(valid+"config: {trials_per_task: 1, timeout_seconds: 60}\n"), invalid)
	require.NoError(t, err)
	require.Equal(t, models.PromptGraderParameters{Prompt: privacyseed.Values[8]}, decoded.Graders[0].Parameters)
	_, err = models.ParseEvalSpec([]byte(valid), invalid)
	require.ErrorContains(t, err, "trials_per_task must be at least 1")
	require.NoError(t, os.WriteFile(invalid, []byte(valid), 0o600))

	for name, tc := range map[string]struct {
		args []string
		code string
		// Validation, runner-compat and aggregate errors omit their inputs, so
		// only a missing spec can show the seeds in local output.
		echoes bool
	}{
		"missing spec":          {[]string{"run", filepath.Join(dir, "missing.yaml")}, "run_spec_not_found", true},
		"invalid spec":          {[]string{"run", invalid}, "run_spec_invalid", false},
		"runner-compat invalid": {[]string{"run", "--runner-compat", invalid}, "run_spec_invalid", false},
		"aggregate":             {[]string{"aggregate", "--store", filepath.Join(dir, "store"), privacyseed.Values[3]}, "aggregate_invalid_input", false},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"--no-update-check"}, tc.args...)
			off := invokeCLI(t, args...)
			restore := usagetelemetry.OverrideActivationForTesting(collector.server.URL, collector.server.Client(), true, false)
			on := invokeCLI(t, args...)
			restore()

			assert.Equal(t, off, on, "telemetry adds no output")
			assert.Equal(t, tc.echoes, len(privacyseed.Leaks([]byte(on.stdout+on.stderr), dir)) > 0, "seeds in local output")
			bodies, _ := collector.take()
			require.NotEmpty(t, bodies)
			classified := false
			for _, body := range bodies {
				privacyseed.AssertAbsent(t, "transmitted event", body, dir)
				classified = classified || bytes.Contains(body, []byte(`"error_code":"`+tc.code+`"`))
			}
			assert.True(t, classified, "the seeded failure was classified")
		})
	}
	data, err := os.ReadFile(settings)
	require.NoError(t, err)
	privacyseed.AssertAbsent(t, "settings file", data, dir)
}

// A collector that fails, refuses or stalls never changes a classified
// failure's output or exit status, never reports its own failure, and costs at
// most the shutdown deadline, both over an adjacent run without telemetry and
// after the collector first receives the event. The slack stays under the gap
// to the request timeout, so waiting out a stall fails.
func TestUsageTelemetry_CollectorFailuresKeepClassifiedOutcome(t *testing.T) {
	const slack = 500 * time.Millisecond
	isolateUsageTelemetry(t)
	t.Cleanup(usagetelemetry.OverrideErrorTaxonomy11ForTesting(true))
	args := []string{"--no-update-check", "run", filepath.Join(t.TempDir(), "missing.yaml")}
	failing := newRawCollector(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	stalled := newRawCollector(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	refused := newRawCollector(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	refused.server.Close()
	for name, tc := range map[string]struct {
		collector *rawCollector
		optOut    bool
		min, max  int
	}{
		"opted out":    {failing, true, 0, 0},
		"server error": {failing, false, 2, 2},
		"refused":      {refused, false, 0, 0},
		// A periodic flush may start one attempt before shutdown cancels it.
		"stalled": {stalled, false, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.optOut {
				t.Setenv("DO_NOT_TRACK", "1")
			}
			started := time.Now()
			off := invokeCLI(t, args...)
			baseline := time.Since(started)
			restore := usagetelemetry.OverrideActivationForTesting(tc.collector.server.URL, tc.collector.server.Client(), true, false)
			defer restore()
			started = time.Now()
			on := invokeCLI(t, args...)
			returned := time.Now()

			assert.Less(t, returned.Sub(started)-baseline, usagetelemetry.ShutdownTimeout+slack)
			assert.Equal(t, off, on)
			bodies, first := tc.collector.take()
			assert.True(t, len(bodies) >= tc.min && len(bodies) <= tc.max, "%d deliveries", len(bodies))
			if len(bodies) > 0 {
				assert.Less(t, returned.Sub(first), usagetelemetry.ShutdownTimeout+slack)
			}
			for _, body := range bodies {
				assert.Equal(t, bodies[0], body, "only the one classified event and its retry are sent")
				assert.Contains(t, string(body), `"error_code":"run_spec_not_found"`)
			}
		})
	}
}
