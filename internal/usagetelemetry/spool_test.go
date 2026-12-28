package usagetelemetry

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spoolOneEvent runs a client whose collector fails every attempt, so the
// event is spooled at shutdown. It returns the spooled body.
func spoolOneEvent(t *testing.T, collector *fakeCollector, path string) []byte {
	t.Helper()
	collector.mu.Lock()
	collector.status = []int{http.StatusServiceUnavailable, http.StatusServiceUnavailable}
	collector.mu.Unlock()
	startClient(t, nil, path)
	RecordFeature(FeatureDashboard)
	Shutdown(ShutdownTimeout)
	spool := loadSpool(spoolPath(path))
	require.Len(t, spool.Events, 1)
	collector.mu.Lock()
	collector.bodies = nil
	collector.mu.Unlock()
	return spool.Events[0].Body
}

func TestReplaySendsSpooledBytesBeforeNewEvents(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	spooled := spoolOneEvent(t, collector, path)

	startClient(t, nil, path)
	RecordFeature(FeatureHTTPAPI)
	Shutdown(ShutdownTimeout)

	collector.mu.Lock()
	bodies := append([][]byte(nil), collector.bodies...)
	collector.mu.Unlock()
	require.Len(t, bodies, 2)
	assert.Equal(t, spooled, bodies[0], "replay must send the identical bytes")
	events := collector.events(t)
	assert.Equal(t, FeatureDashboard, events[0]["feature"])
	assert.Equal(t, FeatureHTTPAPI, events[1]["feature"])
	assert.NoFileExists(t, spoolPath(path))
}

func TestReplayRefusedAfterConsentOrIDChange(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, path string){
		"changed ID": func(t *testing.T, path string) {
			require.NoError(t, SaveSettings(path, Settings{InstallationID: "c672ae24-95c1-4820-aaa7-4bf7db5dea69"}))
		},
		"disabled then enabled": func(t *testing.T, path string) {
			require.NoError(t, Disable(path))
			require.NoError(t, Enable(path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			collector := newFakeCollector(t)
			activate(t, collector, false)
			path := settingsPath(t)
			spoolOneEvent(t, collector, path)
			raw, err := os.ReadFile(spoolPath(path))
			require.NoError(t, err)
			change(t, path)
			// Restore the spool so only the replay-side check can refuse it.
			writeFile(t, spoolPath(path), string(raw))

			startClient(t, nil, path)
			Shutdown(ShutdownTimeout)
			assert.Empty(t, collector.events(t))
			assert.NoFileExists(t, spoolPath(path))
		})
	}
}

func TestReplayRefusedForRevokedID(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	spoolOneEvent(t, collector, path)
	raw, err := os.ReadFile(spoolPath(path))
	require.NoError(t, err)
	s, err := LoadSettings(path)
	require.NoError(t, err)
	require.NoError(t, ResetID(path))
	require.NoError(t, SaveSettings(path, s))
	writeFile(t, spoolPath(path), string(raw))

	c := &client{policy: Policy{settingsPath: path}, permissionAt: time.Now()}
	c.claimSpool()
	assert.Empty(t, c.replay)
	assert.NoFileExists(t, spoolPath(path))
}

func TestStaleClientLeavesNewerSpool(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	spoolOneEvent(t, collector, path)

	c := &client{policy: Policy{settingsPath: path}, permissionAt: time.Now(),
		installID: "c672ae24-95c1-4820-aaa7-4bf7db5dea69", idReady: true}
	c.claimSpool()
	assert.Empty(t, c.replay)
	assert.FileExists(t, spoolPath(path))
}

func TestCorruptSpoolIsRemovedSilently(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	require.NoError(t, SaveSettings(path, Settings{InstallationID: "c672ae24-95c1-4820-aaa7-4bf7db5dea69"}))
	writeFile(t, spoolPath(path), "{not json")

	startClient(t, nil, path)
	Shutdown(ShutdownTimeout)
	assert.Empty(t, collector.events(t))
	assert.NoFileExists(t, spoolPath(path))
}

func TestSpoolCapsDropOldestFirst(t *testing.T) {
	now := time.Now()
	spool := eventSpool{Events: []spoolEvent{
		{At: now.Add(-spoolMaxAge - time.Minute), Body: []byte("expired")},
		{At: now.Add(time.Hour), Body: []byte("future")},
	}}
	for i := maxQueuedEvents + 5; i > 0; i-- {
		spool.Events = append(spool.Events, spoolEvent{At: now.Add(-time.Duration(i) * time.Minute), Body: []byte{byte(i)}})
	}
	spool.trim(now)
	require.Len(t, spool.Events, maxQueuedEvents)
	assert.Equal(t, []byte{byte(maxQueuedEvents)}, spool.Events[0].Body, "the oldest entries are dropped")
	assert.Equal(t, []byte{1}, spool.Events[maxQueuedEvents-1].Body)
}

func TestReplayableDropsInvalidAndForeignBodies(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	spooled := spoolOneEvent(t, collector, path)
	s, err := LoadSettings(path)
	require.NoError(t, err)
	foreign := json.RawMessage(spooled)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(foreign, &fields))
	fields["installation_id"] = "c672ae24-95c1-4820-aaa7-4bf7db5dea69"
	now := time.Now()
	spool := eventSpool{InstallationID: s.InstallationID, Events: []spoolEvent{
		{At: now, Body: []byte(mustJSON(t, fields))},
		{At: now, Body: []byte(`{"event":"feature_used"}`)},
		{At: now, Body: spooled},
	}}
	kept := spool.replayable(s.InstallationID, now)
	require.Len(t, kept, 1)
	assert.Equal(t, spooled, kept[0].Body)
	assert.Empty(t, spool.replayable("c672ae24-95c1-4820-aaa7-4bf7db5dea69", now))
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return string(data)
}
