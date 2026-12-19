package usagetelemetry

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/testutil/privacyseed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errorGroup is the collector's grouping tuple. Event and installation IDs,
// versions and durations are deliberately not part of it.
type errorGroup struct{ taxonomy, command, code, stage any }

func TestRepeatedErrorsGroupAndRetriesDoNotInflateCounts(t *testing.T) {
	collector := newFakeCollector(t, http.StatusServiceUnavailable, http.StatusAccepted,
		abortAfterRead, http.StatusAccepted, http.StatusTooManyRequests, http.StatusAccepted)
	activate(t, collector, false)
	t.Cleanup(OverrideErrorCollectionForTesting(true))
	t.Cleanup(OverrideErrorTaxonomy11ForTesting(true))
	startClient(t, nil, settingsPath(t))

	for _, elapsed := range []time.Duration{time.Millisecond, time.Second, time.Hour} {
		RecordCommandError("aggregate", CommandRuntimeError, elapsed, ErrorAggregateInvalidInput)
	}
	RecordCommandError("isolation preflight", CommandRuntimeError, time.Second, ErrorIsolationInvalidInput)
	RecordCommandError("run", CommandRuntimeError, time.Second, ErrorRunSpecInvalid)
	RecordCommandError("run", CommandRuntimeError, time.Minute, ErrorRunSpecInvalid)
	RecordCommandError("run", CommandRuntimeError, time.Second, ErrorRunSpecNotFound)
	for range 2 {
		RecordExecutionError(SurfaceRunnerUnit, ModeLive, ExecutionError, 1, time.Second, SourceRunnerRun, ErrorCopilotAuthFailed)
	}
	Shutdown(5 * time.Second)

	events := collector.events(t)
	require.Len(t, events, 9+3, "three deliveries were retried, one after the collector had stored it")

	// The collector deduplicates by event_id before counting occurrences.
	first := map[any]map[string]any{}
	groups := map[errorGroup]int{}
	for _, event := range events {
		if original, retried := first[event["event_id"]]; retried {
			assert.Equal(t, original, event, "a retry resends the identical event")
			continue
		}
		first[event["event_id"]] = event
		groups[errorGroup{event["taxonomy_version"], event["command"], event["error_code"], event["error_stage"]}]++
	}
	assert.Equal(t, map[errorGroup]int{
		{"1.0", "aggregate", "aggregate_invalid_input", "input"}:           3,
		{"1.0", "isolation preflight", "isolation_invalid_input", "input"}: 1,
		{"1.1", "run", "run_spec_invalid", "input"}:                        2,
		{"1.1", "run", "run_spec_not_found", "input"}:                      1,
		{"1.0", "runner run", "copilot_auth_failed", "initialize"}:         2,
	}, groups)
}

// Seeded values passed where callers supply only approved constants are
// never queued, sent or persisted: an unproven classification keeps only the
// closed 1.0 event, and an unapproved event is omitted entirely.
func TestSeededValuesNeverReachQueuedRecords(t *testing.T) {
	collector := newFakeCollector(t, holdUntilCanceled)
	activate(t, collector, false)
	t.Cleanup(OverrideErrorCollectionForTesting(true))
	t.Cleanup(OverrideErrorTaxonomy11ForTesting(true))
	path := settingsPath(t)
	startClient(t, nil, path)

	for _, seed := range privacyseed.Values {
		RecordCommandError(seed, CommandRuntimeError, time.Second, ErrorRunSpecInvalid)
		RecordCommandError("run", CommandRuntimeError, time.Second, ErrorCode(seed))
		RecordExecutionError(SurfaceRunnerUnit, ModeLive, ExecutionError, 1, time.Second, ErrorSource(seed), ErrorCopilotAuthFailed)
		RecordExecutionError(seed, ModeLive, ExecutionError, 1, time.Second, SourceRunnerRun, ErrorCopilotAuthFailed)
	}
	kept := 3 * len(privacyseed.Values)
	c := current()
	c.mu.Lock()
	queued := slices.Clone(c.queue)
	c.mu.Unlock()
	require.GreaterOrEqual(t, len(queued), kept-1, "at most the held delivery has left the queue")
	require.Eventually(t, func() bool {
		collector.mu.Lock()
		defer collector.mu.Unlock()
		return len(collector.bodies) == 1
	}, 5*time.Second, 10*time.Millisecond, "the periodic delivery reaches the collector and is held")
	Shutdown(100 * time.Millisecond)

	collector.mu.Lock()
	defer collector.mu.Unlock()
	ids := map[any]bool{}
	for _, body := range append(queued, collector.bodies...) {
		var event map[string]any
		require.NoError(t, json.Unmarshal(body, &event))
		ids[event["event_id"]] = true
		assert.Equal(t, "1.0", event["schema_version"])
		privacyseed.AssertAbsent(t, "queued or transmitted event", body)
	}
	assert.Len(t, ids, kept, "unapproved surfaces are omitted, not queued")
	settings, err := os.ReadFile(path)
	require.NoError(t, err)
	privacyseed.AssertAbsent(t, "settings file", settings)
}
