package usagetelemetry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const foreignID = "c672ae24-95c1-4820-aaa7-4bf7db5dea69"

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
	defer collector.mu.Unlock()
	require.Len(t, collector.bodies, maxAttempts)
	assert.Equal(t, collector.bodies[0], spool.Events[0].Body, "the spool keeps the identical bytes")
	collector.bodies = nil
	return spool.Events[0].Body
}

func TestShutdownSpoolsExhaustedRetries(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	spoolOneEvent(t, collector, path)
	s, err := LoadSettings(path)
	require.NoError(t, err)
	assert.Equal(t, s.InstallationID, loadSpool(spoolPath(path)).InstallationID)
	assertNoStagedSpool(t, path)
}

func TestCIShutdownDoesNotSpool(t *testing.T) {
	collector := newFakeCollector(t, http.StatusServiceUnavailable, http.StatusServiceUnavailable)
	activate(t, collector, true)
	path := settingsPath(t)
	startClient(t, map[string]string{"GITHUB_ACTIONS": "true"}, path)
	RecordCommand("run", CommandSuccess, time.Second)
	Shutdown(ShutdownTimeout)
	assert.Len(t, collector.events(t), maxAttempts)
	assert.NoFileExists(t, spoolPath(path))
}

func TestSpoolCapsDropOldestFirst(t *testing.T) {
	now := time.Now()
	spool := eventSpool{Events: []spoolEvent{
		{At: now.Add(-spoolMaxAge - time.Nanosecond), Body: []byte("expired")},
		{At: now.Add(time.Nanosecond), Body: []byte("future")},
		{At: now, Body: make([]byte, MaxEventBytes+1)},
		{At: now.Add(-spoolMaxAge), Body: []byte("at cutoff")},
	}}
	for i := maxQueuedEvents - 2; i > 0; i-- {
		spool.Events = append(spool.Events, spoolEvent{At: now.Add(-time.Duration(i) * time.Minute), Body: []byte{byte(i)}})
	}
	spool.Events = append(spool.Events, spoolEvent{At: now, Body: []byte("now")})
	spool.trim(now)
	require.Len(t, spool.Events, maxQueuedEvents)
	assert.Equal(t, "at cutoff", string(spool.Events[0].Body))
	assert.Equal(t, "now", string(spool.Events[maxQueuedEvents-1].Body))

	spool.Events = append(spool.Events, spoolEvent{At: now, Body: []byte("newest")})
	spool.trim(now)
	require.Len(t, spool.Events, maxQueuedEvents)
	assert.Equal(t, []byte{byte(maxQueuedEvents - 2)}, spool.Events[0].Body, "the oldest entry is evicted")
	assert.Equal(t, "newest", string(spool.Events[maxQueuedEvents-1].Body))
}

func TestSavePendingMergesOnlySameInstallation(t *testing.T) {
	path := settingsPath(t)
	id, err := loadInstallID(path, time.Now())
	require.NoError(t, err)
	earlier := time.Now().Add(-time.Hour)
	for name, tc := range map[string]struct {
		owner string
		want  []string
	}{
		"same ID":    {owner: id, want: []string{"earlier", "queued"}},
		"foreign ID": {owner: foreignID, want: []string{"queued"}},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, writeSpool(spoolPath(path), eventSpool{InstallationID: tc.owner,
				Events: []spoolEvent{{At: earlier, Body: []byte("earlier")}}}, time.Time{}))
			c := &client{policy: Policy{settingsPath: path}, installID: id, permissionAt: earlier,
				queue: [][]byte{[]byte("queued")}}
			c.savePending(time.Now().Add(time.Second))
			spool := loadSpool(spoolPath(path))
			assert.Equal(t, id, spool.InstallationID)
			var got []string
			for _, event := range spool.Events {
				got = append(got, string(event.Body))
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWriteSpoolHonorsDeadlineAndOwnership(t *testing.T) {
	path := spoolPath(settingsPath(t))
	other := path + stagingInfix + "successor"
	writeFile(t, other, "successor")
	err := writeSpool(path, eventSpool{InstallationID: foreignID}, time.Now().Add(-time.Millisecond))
	assert.True(t, errors.Is(err, os.ErrDeadlineExceeded))
	assert.NoFileExists(t, path)
	require.NoError(t, writeSpool(path, eventSpool{InstallationID: foreignID}, time.Time{}))
	assert.FileExists(t, path)
	assert.FileExists(t, other, "a writer never removes another writer's staging file")
}

func TestOptOutRemovesStagedSpool(t *testing.T) {
	for name, optOut := range map[string]func(string) error{"disable": Disable, "reset": ResetID} {
		t.Run(name, func(t *testing.T) {
			path := settingsPath(t)
			require.NoError(t, SaveSettings(path, Settings{}))
			writeFile(t, spoolPath(path), "{}")
			writeFile(t, spoolPath(path)+stagingInfix+"interrupted", "interrupted")
			require.NoError(t, optOut(path))
			assert.NoFileExists(t, spoolPath(path))
			assertNoStagedSpool(t, path)
		})
	}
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
			require.NoError(t, SaveSettings(path, Settings{InstallationID: foreignID}))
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
	c.claimSpool(context.Background())
	assert.Empty(t, c.replay)
	assert.NoFileExists(t, spoolPath(path))
}

// ownedSpool writes a spool owned by the current installation ID, holding one
// valid event produced by the client's own enqueue path.
func ownedSpool(t *testing.T, path string) {
	t.Helper()
	producer := &client{policy: Policy{settingsPath: path, distribution: "standalone"}, version: "1.2.3"}
	producer.enqueue(map[string]any{"event": "feature_used", "feature": FeatureDashboard})
	require.Len(t, producer.queue, 1)
	require.NoError(t, writeSpool(spoolPath(path), eventSpool{InstallationID: producer.installID,
		Events: []spoolEvent{{At: time.Now(), Body: producer.queue[0]}}}, time.Time{}))
}

func TestUnclaimableClientLeavesUsableSpool(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, path string) *client{
		"other ID": func(t *testing.T, path string) *client {
			ownedSpool(t, path)
			return &client{policy: Policy{settingsPath: path}, permissionAt: time.Now(), installID: foreignID, idReady: true}
		},
		"started before reset": func(t *testing.T, path string) *client {
			c := &client{policy: Policy{settingsPath: path}, permissionAt: time.Now()}
			require.NoError(t, ResetID(path))
			ownedSpool(t, path)
			return c
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := settingsPath(t)
			c := setup(t, path)
			c.claimSpool(context.Background())
			assert.Empty(t, c.replay)
			assert.FileExists(t, spoolPath(path))
		})
	}
	path := settingsPath(t)
	ownedSpool(t, path)
	control := &client{policy: Policy{settingsPath: path}, permissionAt: time.Now()}
	control.claimSpool(context.Background())
	assert.Len(t, control.replay, 1, "a current client claims the spool")
	assert.NoFileExists(t, spoolPath(path))
}

func TestClaimCancelledDuringLockWaitLeavesSpool(t *testing.T) {
	path := settingsPath(t)
	ownedSpool(t, path)
	c := &client{policy: Policy{settingsPath: path}, permissionAt: time.Now()}
	held, release, claimed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_ = withSettingsLock(path, func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(claimed)
		c.claimSpool(ctx)
	}()
	cancel()
	close(release)
	<-claimed
	assert.Empty(t, c.replay)
	assert.FileExists(t, spoolPath(path))
}

func TestCorruptSpoolIsRemovedSilently(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	require.NoError(t, SaveSettings(path, Settings{InstallationID: foreignID}))
	writeFile(t, spoolPath(path), "{not json")

	startClient(t, nil, path)
	Shutdown(ShutdownTimeout)
	assert.Empty(t, collector.events(t))
	assert.NoFileExists(t, spoolPath(path))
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
	fields["installation_id"] = foreignID
	now := time.Now()
	spool := eventSpool{InstallationID: s.InstallationID, Events: []spoolEvent{
		{At: now, Body: []byte(mustJSON(t, fields))},
		{At: now, Body: []byte(`{"event":"feature_used"}`)},
		{At: now, Body: spooled},
	}}
	kept := spool.replayable(s.InstallationID, now)
	require.Len(t, kept, 1)
	assert.Equal(t, spooled, kept[0].Body)
	assert.Empty(t, spool.replayable(foreignID, now))
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return string(data)
}

func assertNoStagedSpool(t *testing.T, settings string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(settings))
	require.NoError(t, err)
	for _, entry := range entries {
		assert.NotContains(t, entry.Name(), stagingInfix)
	}
}
