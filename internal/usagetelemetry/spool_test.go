package usagetelemetry

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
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
				Events: []spoolEvent{{At: earlier, Body: []byte("earlier")}}}, soon(), publishAlways))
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
	err := writeSpool(path, eventSpool{InstallationID: foreignID}, time.Now().Add(-time.Millisecond), publishAlways)
	assert.True(t, errors.Is(err, os.ErrDeadlineExceeded))
	assert.NoFileExists(t, path)
	assert.True(t, errors.Is(writeSpool(path, eventSpool{InstallationID: foreignID}, time.Time{}, publishAlways), os.ErrDeadlineExceeded),
		"a zero deadline publishes nothing")
	assert.NoFileExists(t, path)
	require.NoError(t, writeSpool(path, eventSpool{InstallationID: foreignID}, soon(), publishAlways))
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

// A writer whose settings lock was taken over must not publish after the
// revocation it raced is durable.
func TestRevokedWriterDoesNotPublish(t *testing.T) {
	for name, optOut := range map[string]func(string) error{"disable": Disable, "reset": ResetID} {
		t.Run(name, func(t *testing.T) {
			path := settingsPath(t)
			since := time.Now().Add(-time.Second)
			id, err := loadInstallID(path, since)
			require.NoError(t, err)
			p := Policy{settingsPath: path}
			require.NoError(t, optOut(path))
			publish := func() bool { return permitted(p, id, since) }
			require.NoError(t, writeSpool(spoolPath(path), eventSpool{InstallationID: id}, soon(), publish))
			assert.NoFileExists(t, spoolPath(path))
			assertNoStagedSpool(t, path)
		})
	}
}

func TestOptOutToleratesUnlistableDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix directory permissions and a non-root user")
	}
	path := settingsPath(t)
	_, err := loadInstallID(path, time.Now())
	require.NoError(t, err)
	writeFile(t, spoolPath(path), "{}")
	dir := filepath.Dir(path)
	require.NoError(t, os.Chmod(dir, 0o300))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err = os.ReadDir(dir)
	require.Error(t, err, "the directory must be unlistable")
	require.NoError(t, Disable(path))
	assert.NoFileExists(t, spoolPath(path))
}

func publishAlways() bool { return true }

func soon() time.Time { return time.Now().Add(time.Minute) }

func assertNoStagedSpool(t *testing.T, settings string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(settings))
	require.NoError(t, err)
	for _, entry := range entries {
		assert.NotContains(t, entry.Name(), stagingInfix)
	}
}
