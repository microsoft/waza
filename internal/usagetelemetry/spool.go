package usagetelemetry

import (
	"encoding/json"
	"errors"
	"os"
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

func (c *client) savePending(deadline time.Time) {
	c.mu.Lock()
	pending := append([]spoolEvent(nil), c.retry...)
	now := time.Now()
	if c.inFlight != nil {
		pending = append(pending, spoolEvent{At: now, Body: c.inFlight})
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
	// A fixed staging name, created exclusively under the settings lock, lets
	// disable and reset remove a copy left by a process that exited mid-write.
	name := path + ".tmp"
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := createSpoolFile(name)
	if err != nil {
		return err
	}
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
	var errs []error
	for _, name := range []string{spoolPath(settings), spoolPath(settings) + ".tmp"} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
