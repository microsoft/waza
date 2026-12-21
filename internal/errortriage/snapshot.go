// Package errortriage turns the collector's error-groups snapshot into a
// deterministic triage plan. Snapshot bytes are untrusted: only closed
// taxonomy coordinates, counts and dates survive parsing.
package errortriage

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/microsoft/waza/schemas"
)

// MaxSnapshotBytes bounds a snapshot body before any decoding.
const MaxSnapshotBytes = 8192

// Errors are fixed strings so a hostile snapshot is never echoed onward.
var (
	errSnapshotTooLarge  = fmt.Errorf("error groups snapshot exceeds %d bytes", MaxSnapshotBytes)
	errSnapshotNotStrict = errors.New("error groups snapshot is not strict JSON")
	errSnapshotDuplicate = errors.New("error groups snapshot repeats a group")
	errSnapshotDates     = errors.New("error groups snapshot dates are invalid or outside its window")
)

// Snapshot is a validated error-groups snapshot 1.0.
type Snapshot struct {
	SchemaVersion string  `json:"schema_version"`
	GeneratedAt   string  `json:"generated_at"`
	WindowDays    Count   `json:"window_days"`
	Groups        []Group `json:"groups"`
}

// Group is the deduplicated occurrence count of one taxonomy coordinate.
type Group struct {
	TaxonomyVersion string `json:"taxonomy_version"`
	Command         string `json:"command"`
	ErrorCode       string `json:"error_code"`
	ErrorStage      string `json:"error_stage"`
	Occurrences     Count  `json:"occurrences"`
	FirstSeen       string `json:"first_seen"`
	LastSeen        string `json:"last_seen"`
}

// Count accepts every JSON spelling of an integer, such as 5.0 or 1e1, so the
// parser admits exactly what schema 1.0 does. The schema check that follows
// rejects fractions and out-of-range values before any Count is used.
type Count int

// UnmarshalJSONFrom decodes any JSON number; see Count.
func (c *Count) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var value float64
	if err := jsonv2.UnmarshalDecode(dec, &value); err != nil {
		return err
	}
	*c = Count(value)
	return nil
}

// Key is the grouping tuple, the identity an issue marker carries.
func (g Group) Key() string {
	return strings.Join([]string{g.TaxonomyVersion, g.Command, g.ErrorCode, g.ErrorStage}, "/")
}

// ParseSnapshot admits a snapshot only when it is within the size bound, is
// strict JSON, satisfies schema 1.0, names each coordinate once and dates
// every group inside its window. Strict decoding runs before the schema's
// lossy decode so duplicate or case-aliased members cannot hide a value.
func ParseSnapshot(body []byte) (Snapshot, error) {
	if len(body) > MaxSnapshotBytes {
		return Snapshot{}, errSnapshotTooLarge
	}
	var snapshot Snapshot
	if jsonv2.Unmarshal(body, &snapshot, jsonv2.RejectUnknownMembers(true)) != nil {
		return Snapshot{}, errSnapshotNotStrict
	}
	if err := schemas.ValidateUsageErrorGroupsSnapshot(body); err != nil {
		return Snapshot{}, err
	}
	if err := checkGroups(snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

// checkGroups enforces what the schema cannot: unique tuples, real calendar
// dates, and the window of window_days UTC dates ending on generated_at's.
func checkGroups(snapshot Snapshot) error {
	generated, err := time.Parse(time.RFC3339, snapshot.GeneratedAt)
	if err != nil {
		return errSnapshotDates
	}
	newest := generated.Truncate(24 * time.Hour)
	oldest := newest.AddDate(0, 0, 1-int(snapshot.WindowDays))
	seen := make(map[string]bool, len(snapshot.Groups))
	for _, group := range snapshot.Groups {
		if seen[group.Key()] {
			return errSnapshotDuplicate
		}
		seen[group.Key()] = true
		first, firstErr := time.Parse(time.DateOnly, group.FirstSeen)
		last, lastErr := time.Parse(time.DateOnly, group.LastSeen)
		if firstErr != nil || lastErr != nil || first.Before(oldest) || last.Before(first) || last.After(newest) {
			return errSnapshotDates
		}
	}
	return nil
}
