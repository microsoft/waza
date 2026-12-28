package usagetelemetry

import (
	"context"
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

// spoolOnShutdown gates writing the spool at shutdown. It is on now that the
// next run replays the spool (claimSpool).
var spoolOnShutdown = true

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
// and deletes the spool. It never mints an installation ID. A spool no current
// installation may replay, including a corrupt one, is removed silently; a
// usable spool is left for another process when this client cannot claim it.
func (c *client) claimSpool(ctx context.Context) {
	settings := c.policy.settingsPath
	if c.policy.CI {
		return
	}
	if _, err := os.Lstat(spoolPath(settings)); err != nil {
		return
	}
	// claimMu orders the claim with the shutdown snapshot in savePending.
	c.claimMu.Lock()
	defer c.claimMu.Unlock()
	c.mu.Lock()
	known, ready, since := c.installID, c.idReady, c.permissionAt
	c.mu.Unlock()
	var id string
	var claimed []spoolEvent
	_ = withSettingsLock(settings, func() error {
		var err error
		id, claimed, err = c.takeSpool(ctx, known, ready, since)
		return err
	})
	if len(claimed) == 0 {
		return
	}
	c.mu.Lock()
	adopted := !c.idReady || c.installID == id
	if adopted {
		c.installID, c.idReady = id, true
		c.replay = append(claimed, c.replay...)
	}
	c.mu.Unlock()
	if !adopted {
		_ = restoreSpool(settings, id, claimed)
	}
}

// restoreSpool returns claimed events to id's spool when this client adopted
// another ID meanwhile, unless id is no longer the enabled, unrevoked ID.
func restoreSpool(settings, id string, claimed []spoolEvent) error {
	return withSettingsLock(settings, func() error {
		owned := func() bool { return spoolOwnerCurrent(settings, id) }
		if !owned() {
			return nil
		}
		// The deadline starts once the lock is held, keeping this writer
		// inside the lock's lease like the shutdown writer.
		return mergeSpool(spoolPath(settings), id, claimed, time.Now().Add(ShutdownTimeout), owned)
	})
}

// takeSpool runs under the settings lock. It returns events only after the
// spool file was actually removed.
func (c *client) takeSpool(ctx context.Context, known string, ready bool, since time.Time) (string, []spoolEvent, error) {
	settings := c.policy.settingsPath
	spool := loadSpool(spoolPath(settings))
	id := spool.InstallationID
	if !spoolOwnerCurrent(settings, id) {
		return "", nil, removeSpool(settings)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if (ready && known != id) || !permitted(c.policy, id, since) {
		return "", nil, nil
	}
	if err := os.Remove(spoolPath(settings)); err != nil {
		return "", nil, err
	}
	_ = removeSpool(settings) // only the staging file can remain
	return id, spool.replayable(id, time.Now()), nil
}

// spoolOwnerCurrent reports whether id is the enabled, unrevoked installation ID.
func spoolOwnerCurrent(settings, id string) bool {
	s, err := LoadSettings(settings)
	if err != nil || id == "" || s.Collection == CollectionDisabled || s.InstallationID != id {
		return false
	}
	revoked, err := installationIDRevoked(settings, id)
	return err == nil && !revoked
}

// mergeSpool adds events to id's spool, replacing a spool another ID owns. Every
// spool writer goes through it, so each publication is deadline-bound and
// fenced by publish.
func mergeSpool(path, id string, events []spoolEvent, deadline time.Time, publish func() bool) error {
	spool := loadSpool(path)
	if spool.InstallationID != id {
		spool = eventSpool{InstallationID: id}
	}
	spool.Events = append(spool.Events, events...)
	spool.trim(time.Now())
	return writeSpool(path, spool, deadline, publish)
}

func (c *client) savePending(deadline time.Time) {
	c.claimMu.Lock()
	defer c.claimMu.Unlock()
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
	publish := func() bool { return permitted(c.policy, id, since) }
	// No contention wait at exit. The settings lock serializes this writer with
	// reset and opt-out; the deadline keeps it inside that lock's lease, and
	// the publish check stops a writer that a revocation already reached.
	_ = withSettingsLockWait(c.policy.settingsPath, 0, func() error {
		if !publish() {
			return nil
		}
		return mergeSpool(path, id, pending, deadline, publish)
	})
}

// writeSpool stages spool under a private name and renames it into place only
// before deadline and while publish reports true. A zero deadline publishes
// nothing. Disable and ResetID save the revocation before removeSpool, so a
// writer checking after that removes its own staged file.
func writeSpool(path string, spool eventSpool, deadline time.Time, publish func() bool) error {
	if !time.Now().Before(deadline) {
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
	// A writer past this check still holds a lock no cleaner can break: its
	// deadline is within ShutdownTimeout, far short of staleLockAge.
	if !time.Now().Before(deadline) {
		return errors.Join(os.ErrDeadlineExceeded, os.Remove(name))
	}
	if !publish() {
		return os.Remove(name)
	}
	if err := os.Rename(name, path); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	return nil
}

// stagingInfix precedes the random suffix of a spool staging file.
const stagingInfix = ".tmp-"

// removeSpool deletes staged copies before the spool, so a writer that passed
// its publish check just before revocation either renamed already, and its
// spool is deleted here, or finds its staged file gone. An unlistable
// directory is not an error: the opt-out is already saved, and any writer
// that has not renamed yet fails its publish check.
func removeSpool(settings string) error {
	spool := spoolPath(settings)
	var names []string
	entries, _ := os.ReadDir(filepath.Dir(spool))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), filepath.Base(spool)+stagingInfix) {
			names = append(names, filepath.Join(filepath.Dir(spool), entry.Name()))
		}
	}
	var errs []error
	for _, name := range append(names, spool) {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
