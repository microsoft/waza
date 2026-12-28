package usagetelemetry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Persistent collection choices stored by `waza telemetry enable|disable`.
const (
	CollectionEnabled  = "enabled"
	CollectionDisabled = "disabled"
)

const (
	maxSettingsBytes      = 4096
	maxProjectConfigBytes = 1 << 20
	settingsLockWait      = 500 * time.Millisecond
	staleLockAge          = 10 * time.Second
)

// A spool writer's deadline must expire well inside the stale-lock age, so its
// lock cannot be broken while it may still publish. Fails to compile otherwise.
const _ = uint64(staleLockAge/2 - ShutdownTimeout)

var errSettingsLocked = errors.New("telemetry settings are locked by another process")
var errSettingsLockDeleting = errors.New("telemetry settings lock deletion is pending")

// readRegularFile reads at most limit bytes from a regular file. Policy files
// are read before every command, so FIFOs, devices, and directories are
// rejected before opening; opening them could block startup indefinitely.
func readRegularFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	file, err := os.Open(path) //nolint:gosec // fixed policy file path
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck // read-only handle; every returned byte is read before Close, so its error cannot invalidate the result
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is too large", path)
	}
	return data, nil
}

// withSettingsLock serializes read-modify-write updates across waza processes
// so a concurrent installation-ID write cannot overwrite a disable.
func withSettingsLock(path string, fn func() error) error {
	return withSettingsLockWait(path, settingsLockWait, fn)
}

func withSettingsLockWait(path string, wait time.Duration, fn func() error) error {
	if path == "" {
		return errors.New("telemetry settings path is unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock := path + ".lock"
	deadline := time.Now().Add(wait)
	for {
		f, err := openSettingsLock(lock)
		if err == nil {
			closeErr := f.Close()
			fnErr := fn()
			return errors.Join(fnErr, closeErr, os.Remove(lock))
		}
		if !errors.Is(err, fs.ErrExist) && !errors.Is(err, errSettingsLockDeleting) {
			return err
		}
		if errors.Is(err, fs.ErrExist) {
			removed, removeErr := removeStaleSettingsLock(lock)
			if removeErr != nil {
				return removeErr
			}
			if removed {
				continue
			}
		}
		if time.Now().After(deadline) {
			return errSettingsLocked
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func removeStaleSettingsLock(lock string) (bool, error) {
	info, err := os.Stat(lock)
	if errors.Is(err, fs.ErrNotExist) || settingsLockRemovalContended(lock, err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if time.Since(info.ModTime()) <= staleLockAge {
		return false, nil
	}
	err = os.Remove(lock)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if settingsLockRemovalContended(lock, err) {
		return false, nil
	}
	return false, err
}

// Settings is the local-only persistent telemetry state.
type Settings struct {
	Collection     string `json:"collection,omitempty"`
	InstallationID string `json:"installationId,omitempty"`
}

// DefaultSettingsPath returns ~/.waza/telemetry.json, or "" when the home
// directory is unknown (which leaves collection inactive).
func DefaultSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".waza", "telemetry.json")
}

// LoadSettings reads the settings file. A missing file yields defaults; any
// unreadable, oversized, malformed, or unknown content is an error, which the
// policy treats as denial.
func LoadSettings(path string) (Settings, error) {
	if path == "" {
		return Settings{}, errors.New("telemetry settings path is unavailable")
	}
	data, err := readRegularFile(path, maxSettingsBytes)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	s, err := decodeSettings(data)
	if err != nil {
		return Settings{}, fmt.Errorf("parsing telemetry settings: %w", err)
	}
	switch s.Collection {
	case "", CollectionEnabled, CollectionDisabled:
	default:
		return Settings{}, fmt.Errorf("unsupported telemetry collection value")
	}
	if s.InstallationID != "" && !validUUIDv4(s.InstallationID) {
		return Settings{}, errors.New("telemetry installation ID is not a UUIDv4")
	}
	if s.Collection == CollectionDisabled && s.InstallationID != "" {
		return Settings{}, errors.New("disabled telemetry settings must not hold an installation ID")
	}
	return s, nil
}

// decodeSettings accepts exactly one JSON object whose known keys appear at
// most once with string values; null, duplicates, and other types are errors.
func decodeSettings(data []byte) (Settings, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('{') {
		return Settings{}, errors.New("settings must be a JSON object")
	}
	var s Settings
	seen := map[string]bool{}
	for decoder.More() {
		keyTok, err := decoder.Token()
		if err != nil {
			return Settings{}, err
		}
		key, _ := keyTok.(string)
		if seen[key] {
			return Settings{}, fmt.Errorf("duplicate key %q", key)
		}
		seen[key] = true
		valueTok, err := decoder.Token()
		if err != nil {
			return Settings{}, err
		}
		value, ok := valueTok.(string)
		if !ok {
			return Settings{}, fmt.Errorf("key %q must be a string", key)
		}
		switch key {
		case "collection":
			s.Collection = value
		case "installationId":
			s.InstallationID = value
		default:
			return Settings{}, fmt.Errorf("unknown key %q", key)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return Settings{}, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Settings{}, errors.New("trailing data")
	}
	return s, nil
}

// SaveSettings atomically replaces the settings file.
func SaveSettings(path string, s Settings) error {
	if path == "" {
		return errors.New("telemetry settings path is unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".telemetry-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, writeErr := tmp.Write(append(data, '\n'))
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return errors.Join(err, os.Remove(tmpName))
	}
	if err := os.Rename(tmpName, path); err != nil {
		return errors.Join(err, os.Remove(tmpName))
	}
	return nil
}

// Disable persists the disabled choice, deletes the installation ID, and
// discards pending events, including the spool. It never sends anything.
func Disable(path string) error {
	discardPending()
	// Waiting past staleLockAge lets a disable break an abandoned lock without
	// ever racing a live installation-ID writer.
	return withSettingsLockWait(path, staleLockAge+settingsLockWait, func() error {
		s, loadErr := LoadSettings(path) // Disable replaces invalid settings too.
		markErr := markRevoked(path, s.InstallationID)
		saveErr := SaveSettings(path, Settings{Collection: CollectionDisabled})
		if loadErr != nil && saveErr != nil {
			// An unread ID may survive without a fingerprint.
			markErr = errors.Join(markErr, writeRevocationFile(revocationPath(path), incompleteRevocationMarker))
		}
		return errors.Join(markErr, saveErr, removeSpool(path))
	})
}

// Enable persists the enabled choice. It does not create an installation ID.
func Enable(path string) error {
	return withSettingsLock(path, func() error {
		s, err := LoadSettings(path)
		if err != nil {
			s = Settings{}
		}
		if s.InstallationID != "" {
			revoked, err := installationIDRevoked(path, s.InstallationID)
			if err != nil {
				return err
			}
			if revoked {
				s.InstallationID = ""
			}
		}
		s.Collection = CollectionEnabled
		return SaveSettings(path, s)
	})
}

// ResetID deletes the installation ID; a new random one is created only when
// an event is next sent by an active, non-CI client. It always records a
// revocation, even when no ID exists, so other processes still initializing an
// ID drop events observed before the reset.
func ResetID(path string) error {
	return withSettingsLock(path, func() error {
		s, err := LoadSettings(path)
		if err != nil {
			return err
		}
		markErr := markRevoked(path, s.InstallationID)
		if s.InstallationID == "" {
			return errors.Join(markErr, removeSpool(path))
		}
		s.InstallationID = ""
		// Save before removing the spool, as Disable does, so any writer whose
		// staged copy the removal misses sees the cleared ID at its publish check.
		saveErr := SaveSettings(path, s)
		return errors.Join(markErr, saveErr, removeSpool(path))
	})
}

// revocationPath is a sidecar rather than a settings key because older
// releases reject unknown settings keys.
func revocationPath(path string) string { return path + ".revoked" }

const incompleteRevocationMarker = "incomplete"

// Keep the timestamp format readable by older releases.
func revocationIDPath(path string) string { return path + ".revoked-id" }

// markRevoked records the latest reset/disable time and, if present, the
// invalidated ID's fingerprint. Callers hold the settings lock.
func markRevoked(path, id string) error {
	marker := strconv.FormatInt(time.Now().UnixNano(), 10)
	var idErr error
	if id != "" {
		idErr = writeRevocationFile(revocationIDPath(path), fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
	} else if _, err := installationIDRevoked(path, ""); err != nil {
		// No ID remains to protect, so clear an unreadable fingerprint
		// instead of letting it reject every future ID.
		idErr = os.Remove(revocationIDPath(path))
	}
	if idErr != nil {
		// Without the fingerprint a restart could reuse id if settings
		// replacement also fails. A malformed marker fails closed in every
		// release until a later reset or disable succeeds.
		marker = incompleteRevocationMarker
	}
	markErr := writeRevocationFile(revocationPath(path), marker)
	if markErr != nil && id == "" {
		// With no ID to fingerprint, the sidecar records the failure instead.
		markErr = errors.Join(markErr, writeRevocationFile(revocationIDPath(path), incompleteRevocationMarker))
	}
	return errors.Join(idErr, markErr)
}

func writeRevocationFile(path, value string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".telemetry-revoked-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, writeErr := tmp.WriteString(value + "\n")
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return errors.Join(err, os.Remove(tmpName))
	}
	if err := os.Rename(tmpName, path); err != nil {
		return errors.Join(err, os.Remove(tmpName))
	}
	return nil
}

// revokedSince reports whether a reset or disable was recorded at or after
// observedAt. An unreadable or malformed marker fails closed.
func revokedSince(path string, observedAt time.Time) bool {
	revokedAt, err := readRevocation(path)
	return err != nil || !revokedAt.IsZero() && !revokedAt.Before(observedAt)
}

func readRevocation(path string) (time.Time, error) {
	data, err := readRegularFile(revocationPath(path), 64)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	at, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("parsing telemetry revocation: %w", err)
	}
	return time.Unix(0, at), nil
}

// revocationIncomplete reports whether a reset or disable left the revoked ID
// or an unreadable revocation record behind.
func revocationIncomplete(path, id string) bool {
	if _, err := readRevocation(path); err != nil {
		return true
	}
	revoked, err := installationIDRevoked(path, id)
	return err != nil || revoked
}

func installationIDRevoked(path, id string) (bool, error) {
	data, err := readRegularFile(revocationIDPath(path), 2*sha256.Size+1)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fingerprint := strings.TrimSpace(string(data))
	if len(fingerprint) != 2*sha256.Size || strings.Trim(fingerprint, "0123456789abcdef") != "" {
		return false, errors.New("invalid telemetry revocation fingerprint")
	}
	return fingerprint == fmt.Sprintf("%x", sha256.Sum256([]byte(id))), nil
}

func validUUIDv4(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.Version() == 4 && id.Variant() == uuid.RFC4122 && id.String() == value
}
