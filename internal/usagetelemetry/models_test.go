package usagetelemetry

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelPresencePrivacyAndDeduplication(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	Start(Resolve(Inputs{Getenv: env(nil), SettingsPath: settingsPath(t), WorkDir: t.TempDir()}), "1.2.3")
	t.Cleanup(func() { Shutdown(0) })
	actor := WithModelRole(t.Context(), ModelRoleActor)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { RecordModel(actor, "gpt-4.1") })
	}
	wg.Wait()
	RecordModel(WithModelRole(t.Context(), ModelRoleJudge), "gpt-4.1")
	RecordModel(WithModelRole(t.Context(), ModelRoleResponder), "claude-sonnet-4.5")
	for _, private := range []string{"private/customer-model", "https://secret.example/model", "gpt-4.1\nsecret", "GPT-4.1", " gpt-4.1"} {
		RecordModel(actor, private)
	}
	RecordModel(actor, "")
	RecordModel(actor, " \t")
	RecordModel(actor, "auto")
	RecordModel(actor, " UNKNOWN ")
	RecordModel(WithModelRole(context.Background(), "private-role"), "gpt-4.1")
	settleModels(t)
	RecordCommand("run", CommandSuccess, time.Second)
	Shutdown(5 * time.Second)
	events := collector.events(t)
	require.Len(t, events, 7)
	for _, event := range events[:6] {
		require.Equal(t, "model_used", event["event"])
		require.Equal(t, "1.1", event["schema_version"])
		require.Equal(t, "sdk_assistant_usage", event["model_source"])
		body, err := json.Marshal(event)
		require.NoError(t, err)
		require.NoError(t, ValidateEvent(body))
		require.NotContains(t, string(body), "private")
		require.NotContains(t, string(body), "secret")
	}
	require.Equal(t, "other", events[3]["model"])
	require.Equal(t, "unknown", events[4]["model"])
	require.Equal(t, "other", events[5]["model_role"])
	require.Equal(t, "1.0", events[6]["schema_version"], "existing events retain the original contract")
}

func TestModelEventsRespectDenialAndRevocation(t *testing.T) {
	for _, deny := range []string{"optout", "ci", "persistent", "disable queued", "reset queued"} {
		t.Run(deny, func(t *testing.T) {
			collector := newFakeCollector(t)
			activate(t, collector, false)
			path := settingsPath(t)
			values := map[string]string{}
			switch deny {
			case "optout":
				values[OptOutEnv] = "1"
			case "ci":
				values["CI"] = "true"
			case "persistent":
				require.NoError(t, Disable(path))
			}
			Start(Resolve(Inputs{Getenv: env(values), SettingsPath: path, WorkDir: t.TempDir()}), "1.2.3")
			t.Cleanup(func() { Shutdown(0) })
			RecordModel(t.Context(), "gpt-4.1")
			settleModels(t)
			switch deny {
			case "disable queued":
				require.NoError(t, Disable(path))
			case "reset queued":
				require.NoError(t, ResetID(path))
			}
			Shutdown(5 * time.Second)
			require.Empty(t, collector.events(t))
			if deny == "optout" || deny == "ci" {
				require.NoFileExists(t, path)
			}
		})
	}
}

func TestModelContractRejectsUnapprovedFieldsAndValues(t *testing.T) {
	base := map[string]any{
		"schema_version": "1.1", "event": "model_used",
		"event_id":     "30c7ef93-0b85-4fc6-9f8a-631158455654",
		"waza_version": "1.2.3", "os": "darwin", "arch": "arm64", "distribution": "standalone",
		"ci": false, "installation_id": "ba4086f8-2494-47e7-9de9-5376d26007e3",
		"model": "gpt-4.1", "model_role": "actor", "model_source": "sdk_assistant_usage",
	}
	body, err := json.Marshal(base)
	require.NoError(t, err)
	require.NoError(t, ValidateEvent(body))
	for field, bad := range map[string]any{
		"schema_version": "1.0", "model": "customer-secret", "model_role": "customer-role",
		"model_source": "configured", "prompt": "secret", "ci": true, "event": "feature_used",
	} {
		t.Run(field, func(t *testing.T) {
			var fields map[string]any
			require.NoError(t, json.Unmarshal(body, &fields))
			fields[field] = bad
			invalid, err := json.Marshal(fields)
			require.NoError(t, err)
			require.Error(t, ValidateEvent(invalid))
		})
	}
	for _, field := range []string{"model", "model_role", "model_source", "installation_id"} {
		var fields map[string]any
		require.NoError(t, json.Unmarshal(body, &fields))
		delete(fields, field)
		invalid, err := json.Marshal(fields)
		require.NoError(t, err)
		require.Error(t, ValidateEvent(invalid))
		fields[field] = nil
		invalid, err = json.Marshal(fields)
		require.NoError(t, err)
		require.Error(t, ValidateEvent(invalid))
	}
}

// settleModels waits until handed-off model observations have been queued, so
// tests can order them against later events and settings changes.
func settleModels(t *testing.T) {
	t.Helper()
	c := current()
	if c == nil {
		return
	}
	require.Eventually(t, func() bool {
		c.modelMu.Lock()
		defer c.modelMu.Unlock()
		return len(c.modelsPending) == 0
	}, 5*time.Second, time.Millisecond)
}

func startModelHandoffWithSettingsLock(t *testing.T, path string) func() error {
	t.Helper()
	workDir := t.TempDir()
	lock := path + ".lock"
	writeFile(t, lock, "")
	release := sync.OnceValue(func() error { return os.Remove(lock) })

	Start(Resolve(Inputs{Getenv: env(nil), SettingsPath: path, WorkDir: workDir}), "1.2.3")
	c := current()
	t.Cleanup(func() {
		assert.NoError(t, release(), "release settings lock")
		Shutdown(0)
		if c == nil {
			return
		}
		// Shutdown detaches the client before waiting, and t.Context is canceled before cleanup.
		deadline, ok := t.Deadline()
		if !ok {
			deadline = time.Now().Add(5 * time.Second)
		}
		ctx, cancel := context.WithDeadline(context.WithoutCancel(t.Context()), deadline)
		defer cancel()
		select {
		case <-c.modelDone:
		case <-ctx.Done():
			t.Errorf("model handoff worker did not exit after settings lock release: %v", ctx.Err())
		}
	})
	require.NotNil(t, c, "model handoff requires an active client")
	return release
}

func TestModelHandoffShutdownHonorsTimeoutUnderContention(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	startModelHandoffWithSettingsLock(t, path)
	start := time.Now()
	RecordModel(t.Context(), "gpt-4.1")
	require.Less(t, time.Since(start), 100*time.Millisecond, "recording never waits on the settings lock")
	Shutdown(50 * time.Millisecond)
	require.Less(t, time.Since(start), 400*time.Millisecond, "shutdown does not wait past its timeout for the handoff")
	require.Empty(t, collector.events(t))
}

func TestModelObservedBeforeResetIsDroppedWhileInitializationBlocked(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	writeFile(t, path, `{"collection":"enabled"}`)
	release := startModelHandoffWithSettingsLock(t, path)

	RecordModel(WithModelRole(t.Context(), ModelRoleActor), "gpt-4.1")
	// Another process holding the lock runs reset-id while no ID exists.
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, markRevoked(path, ""))
	afterClockTick(time.Now())
	require.NoError(t, release(), "release settings lock")
	settleModels(t)
	s, err := LoadSettings(path)
	require.NoError(t, err)
	require.Empty(t, s.InstallationID, "a pre-reset observation never creates a new ID")

	RecordModel(WithModelRole(t.Context(), ModelRoleActor), "gpt-4.1")
	settleModels(t)
	Shutdown(2 * time.Second)
	events := collector.events(t)
	require.Len(t, events, 1, "an observation after the reset is still recorded")
	assert.Equal(t, "gpt-4.1", events[0]["model"])
}

func TestResetIDWithoutInstallationIDRecordsRevocation(t *testing.T) {
	path := settingsPath(t)
	writeFile(t, path, `{"collection":"enabled"}`)
	before := time.Now()
	require.False(t, revokedSince(path, before))
	require.NoError(t, ResetID(path))
	assert.True(t, revokedSince(path, before), "reset with no ID still revokes earlier observations")
	assert.False(t, revokedSince(path, afterClockTick(time.Now())), "later observations are unaffected")
	s, err := LoadSettings(path)
	require.NoError(t, err)
	assert.Equal(t, Settings{Collection: CollectionEnabled}, s)

	writeFile(t, revocationPath(path), "garbage")
	assert.True(t, revokedSince(path, time.Now()), "a malformed marker fails closed")
}

func TestPreResetModelObservationIsDroppedAfterLaterCommandCreatesID(t *testing.T) {
	collector := newFakeCollector(t)
	activate(t, collector, false)
	path := settingsPath(t)
	writeFile(t, path, `{"collection":"enabled"}`)
	Start(Resolve(Inputs{Getenv: env(nil), SettingsPath: path, WorkDir: t.TempDir()}), "1.2.3")
	t.Cleanup(func() { Shutdown(0) })

	observedAt := time.Now()
	afterClockTick(observedAt)
	require.NoError(t, ResetID(path))
	afterClockTick(time.Now())
	RecordFeature(FeatureHTTPAPI)
	s, err := LoadSettings(path)
	require.NoError(t, err)
	require.NotEmpty(t, s.InstallationID, "the post-reset command initialized a new ID")

	// The worker resumes on an observation buffered before the reset.
	c := current()
	key := modelKey{"gpt-4.1", ModelRoleActor}
	c.modelMu.Lock()
	c.modelsPending[key] = true
	c.modelMu.Unlock()
	c.modelReq <- modelObservation{key, observedAt}
	settleModels(t)
	Shutdown(2 * time.Second)

	events := collector.events(t)
	require.Len(t, events, 1, "only the post-reset command event is sent")
	assert.Equal(t, "feature_used", events[0]["event"])
}

// afterClockTick waits until the wall clock passes t, since coarse clocks
// (notably Windows) can stamp consecutive calls with the same time.
func afterClockTick(t time.Time) time.Time {
	for {
		if now := time.Now(); now.UnixNano() > t.UnixNano() {
			return now
		}
		time.Sleep(100 * time.Microsecond)
	}
}
