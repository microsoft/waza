package usagetelemetry

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	spoolMaxAge   = 7 * 24 * time.Hour
	spoolMaxBytes = maxQueuedEvents * (2 * MaxEventBytes)
)

type spoolEvent struct {
	At   time.Time `json:"at"`
	Body []byte    `json:"body"`
}

type eventSpool struct {
	InstallationID string       `json:"installationId"`
	Events         []spoolEvent `json:"events"`
}

func spoolPath(settings string) string { return settings + ".spool" }

func loadSpool(path string) eventSpool {
	data, err := readRegularFile(path, spoolMaxBytes)
	var spool eventSpool
	if err != nil || json.Unmarshal(data, &spool) != nil {
		return eventSpool{}
	}
	return spool
}

func (s *eventSpool) trim(now time.Time) {
	cutoff := now.Add(-spoolMaxAge)
	kept := s.Events[:0]
	for _, event := range s.Events {
		if !event.At.Before(cutoff) && !event.At.After(now) && len(event.Body) <= MaxEventBytes {
			kept = append(kept, event)
		}
	}
	slices.SortStableFunc(kept, func(a, b spoolEvent) int { return a.At.Compare(b.At) })
	s.Events = kept[max(0, len(kept)-maxQueuedEvents):]
}

// replayable keeps the capped, schema-valid events that belong to id.
func (s eventSpool) replayable(id string, now time.Time) []spoolEvent {
	if s.InstallationID != id {
		return nil
	}
	s.trim(now)
	kept := s.Events[:0]
	for _, event := range s.Events {
		var fields struct {
			InstallationID string `json:"installation_id"`
		}
		if ValidateEvent(event.Body) == nil && json.Unmarshal(event.Body, &fields) == nil && fields.InstallationID == id {
			kept = append(kept, event)
		}
	}
	return kept
}

// claimSpool moves replayable events into the worker, ahead of new events,
// and deletes the spool. It never mints an installation ID; anything not
// permitted for the current ID, including a corrupt spool, is removed silently.
func (c *client) claimSpool() {
	if c.policy.CI {
		return
	}
	if _, err := os.Lstat(spoolPath(c.policy.settingsPath)); err != nil {
		return
	}
	c.mu.Lock()
	known, ready := c.installID, c.idReady
	c.mu.Unlock()
	var id string
	var claimed []spoolEvent
	_ = withSettingsLock(c.policy.settingsPath, func() error {
		s, err := LoadSettings(c.policy.settingsPath)
		if err == nil && ready && s.InstallationID != "" && s.InstallationID != known {
			// This client is stale; leave the spool for a process using the current ID.
			return nil
		}
		if err == nil && s.InstallationID != "" && permitted(c.policy, s.InstallationID, c.permissionAt) {
			id = s.InstallationID
			claimed = loadSpool(spoolPath(c.policy.settingsPath)).replayable(id, time.Now())
		}
		return removeSpool(c.policy.settingsPath)
	})
	if len(claimed) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.idReady && c.installID != id {
		return
	}
	c.installID, c.idReady = id, true
	c.replay = append(claimed, c.replay...)
}

func (c *client) savePending(deadline time.Time) {
	c.mu.Lock()
	pending := append(append([]spoolEvent(nil), c.replay...), c.retry...)
	now := time.Now()
	if c.inFlight != nil {
		pending = append(pending, spoolEvent{At: c.inFlightAt, Body: c.inFlight})
	}
	for _, body := range c.queue {
		pending = append(pending, spoolEvent{At: now, Body: body})
	}
	id, since := c.installID, c.permissionAt
	c.mu.Unlock()

	if len(pending) == 0 || id == "" || !time.Now().Before(deadline) {
		return
	}
	path := spoolPath(c.policy.settingsPath)
	// No contention wait at exit. The settings lock serializes publication with reset and opt-out.
	_ = withSettingsLockWait(c.policy.settingsPath, 0, func() error {
		if !permitted(c.policy, id, since) {
			return nil
		}
		spool := loadSpool(path)
		if spool.InstallationID != id {
			spool = eventSpool{InstallationID: id}
		}
		spool.Events = append(spool.Events, pending...)
		spool.trim(time.Now())
		return writeSpool(path, spool, deadline)
	})
}

func writeSpool(path string, spool eventSpool, deadline time.Time) error {
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return os.ErrDeadlineExceeded
	}
	data, err := json.Marshal(spool)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".telemetry-spool-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return errors.Join(os.ErrDeadlineExceeded, os.Remove(name))
	}
	if err := os.Rename(name, path); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	return nil
}

func removeSpool(settings string) error {
	err := os.Remove(spoolPath(settings))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
