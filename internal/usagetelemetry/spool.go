package usagetelemetry

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/randname"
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

// spoolOnShutdown gates writing the spool at shutdown. It stays off until the
// next run can replay the spool, so no release writes events that nothing reads.
var spoolOnShutdown bool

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
	// Each writer stages under its own name, so its cleanup can never remove a
	// successor's file; disable and reset remove every staged copy.
	name := path + stagingInfix + randname.Text()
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

// stagingInfix precedes the random suffix of a spool staging file.
const stagingInfix = ".tmp-"

func removeSpool(settings string) error {
	spool := spoolPath(settings)
	names := []string{spool}
	entries, err := os.ReadDir(filepath.Dir(spool))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	errs := []error{err}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), filepath.Base(spool)+stagingInfix) {
			names = append(names, filepath.Join(filepath.Dir(spool), entry.Name()))
		}
	}
	for _, name := range names {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
