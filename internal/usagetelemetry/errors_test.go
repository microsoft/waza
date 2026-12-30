package usagetelemetry

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestErrorCollectionShipsEnabled(t *testing.T) {
	assert.True(t, shippedErrorCollectionOn, "the deployed collector accepts schema 1.2 (#1256)")
	assert.True(t, shippedErrorTaxonomy11On, "the deployed collector accepts schema 1.3 (#1256)")
	assert.True(t, shippedErrorTaxonomy12On, "the deployed collector accepts schema 1.4 (#1256)")
}

func errorFieldsOf(event map[string]any) []any {
	return []any{event["taxonomy_version"], event["error_code"], event["error_stage"]}
}

func TestErrorClassificationIsInertWhenGateIsOff(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	t.Cleanup(OverrideErrorCollectionForTesting(false))
	startClient(t, nil, settingsPath(t))

	RecordCommandError("aggregate", CommandRuntimeError, time.Second, ErrorAggregateInvalidInput)
	RecordExecutionError(SurfaceRunnerUnit, ModeLive, ExecutionError, 1, time.Second, SourceRunnerRun, ErrorCopilotAuthFailed)
	Shutdown(5 * time.Second)

	events := collector.events(t)
	require.Len(t, events, 2)
	for _, event := range events {
		assert.Equal(t, "1.0", event["schema_version"])
		assert.Equal(t, []any{nil, nil, nil}, errorFieldsOf(event))
	}
	assert.NotContains(t, events[1], "command", "execution events gain provenance only in schema 1.2")
}

func TestClassifiedEventsUseSchema12(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	t.Cleanup(OverrideErrorCollectionForTesting(true))
	path := settingsPath(t)
	startClient(t, nil, path)

	RecordCommandError("aggregate", CommandRuntimeError, time.Second, ErrorAggregateInvalidInput)
	RecordExecutionError(SurfaceRunnerUnit, ModeLive, ExecutionError, 1, time.Second, SourceRunnerRun, ErrorCopilotAuthFailed)
	RecordExecutionError(SurfaceRunnerUnit, ModeLive, ExecutionError, 1, time.Second, SourceRunnerRun, ErrorCopilotSessionSendFailed)
	Shutdown(5 * time.Second)

	events := collector.events(t)
	require.Len(t, events, 3)
	s, err := LoadSettings(path)
	require.NoError(t, err)
	for _, event := range events {
		assert.Equal(t, "1.2", event["schema_version"])
		assert.Equal(t, s.InstallationID, event["installation_id"], "1.2 keeps the 1.0 identity rule")
	}
	assert.Equal(t, []any{"1.0", "aggregate_invalid_input", "input"}, errorFieldsOf(events[0]))
	assert.Equal(t, "aggregate", events[0]["command"])
	assert.Equal(t, []any{"1.0", "copilot_auth_failed", "initialize"}, errorFieldsOf(events[1]))
	assert.Equal(t, "runner run", events[1]["command"])
	assert.Equal(t, []any{"1.0", "copilot_session_send_failed", "execute"}, errorFieldsOf(events[2]))
	assert.NotEqual(t, events[1]["event_id"], events[2]["event_id"], "distinct occurrences are distinct events")
}

// Every unproven classification falls back to the unchanged 1.0 event, so a
// contract rejection never drops usage evidence.
func TestUnprovenClassificationsKeepTheUnchangedEvent(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	t.Cleanup(OverrideErrorCollectionForTesting(true))
	startClient(t, nil, settingsPath(t))

	RecordCommandError("aggregate", CommandRuntimeError, time.Second, NoErrorCode)
	RecordCommandError("run", CommandRuntimeError, time.Second, ErrorAggregateInvalidInput)
	RecordCommandError("aggregate", CommandSuccess, time.Second, ErrorAggregateInvalidInput)
	RecordCommandError("aggregate", CommandRuntimeError, time.Second, ErrorCode("free text: C:\\Users\\secret"))
	RecordExecutionError(SurfaceRunnerUnit, ModeLive, ExecutionError, 1, time.Second, "", ErrorCopilotAuthFailed)
	RecordExecutionError(SurfaceRunnerUnit, ModeMock, ExecutionError, 1, time.Second, SourceRunnerRun, ErrorCopilotAuthFailed)
	RecordExecutionError(SurfaceRunnerUnit, ModeLive, ExecutionFailed, 1, time.Second, SourceRunnerRun, ErrorCopilotAuthFailed)
	Shutdown(5 * time.Second)

	events := collector.events(t)
	require.Len(t, events, 7, "no usage event is lost")
	for i, event := range events {
		assert.Equal(t, "1.0", event["schema_version"], i)
		assert.Equal(t, []any{nil, nil, nil}, errorFieldsOf(event), i)
	}
	for _, event := range events[4:] {
		assert.NotContains(t, event, "command")
	}
}

func TestClassifiedRetryReusesExactBody(t *testing.T) {
	collector := newFakeCollector(t, http.StatusServiceUnavailable)
	activate(t, collector, false)
	t.Cleanup(OverrideErrorCollectionForTesting(true))
	startClient(t, nil, settingsPath(t))

	RecordCommandError("isolation preflight", CommandRuntimeError, time.Second, ErrorIsolationInvalidInput)
	Shutdown(5 * time.Second)

	collector.mu.Lock()
	defer collector.mu.Unlock()
	require.Len(t, collector.bodies, 2)
	assert.Equal(t, collector.bodies[0], collector.bodies[1], "a retry resends identical bytes and event_id")
}

func TestCIEventsAreNeverClassified(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, true)
	t.Cleanup(OverrideErrorCollectionForTesting(true))
	startClient(t, map[string]string{"GITHUB_ACTIONS": "true"}, settingsPath(t))

	RecordCommandError("aggregate", CommandRuntimeError, time.Second, ErrorAggregateInvalidInput)
	Shutdown(5 * time.Second)

	events := collector.events(t)
	require.Len(t, events, 1)
	assert.Equal(t, "1.0", events[0]["schema_version"])
	assert.Equal(t, []any{nil, nil, nil}, errorFieldsOf(events[0]))
}

func TestErrorSourceIsTypedContextOnly(t *testing.T) {
	assert.Empty(t, ErrorSourceFrom(context.Background()))
	//nolint:staticcheck // A plain string key must not satisfy the typed key.
	assert.Empty(t, ErrorSourceFrom(context.WithValue(context.Background(), "usagetelemetry.errorSource", SourceRunnerRun)))
	assert.Equal(t, SourceRunnerRun, ErrorSourceFrom(WithErrorSource(context.Background(), SourceRunnerRun)))
}
