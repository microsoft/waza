package lintbaseline

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
)

const (
	Algorithm     = "github.com/fzipp/gocyclo@v0.6.0"
	Threshold     = 15
	BaselinePath  = ".github/complexity-baseline.json"
	BootstrapBase = "ed7f940dd7364e7c4193a2745dac0eac1c5903a7"
	ShrinkCommand = "make complexity-shrink"
)

var targets = []string{"linux/amd64", "windows/amd64"}
var functionIdentity = regexp.MustCompile(`^(\(\*?[\p{L}_][\p{L}\p{Nd}_]*\)\.)?[\p{L}_][\p{L}\p{Nd}_]*$`)

type Entry struct {
	File       string `json:"file"`
	Function   string `json:"function"`
	Complexity int    `json:"complexity"`
}

type Baseline struct {
	Algorithm string   `json:"algorithm"`
	Threshold int      `json:"threshold"`
	Targets   []string `json:"targets"`
	Entries   []Entry  `json:"entries"`
}

func key(e Entry) string {
	return e.File + ":" + e.Function
}

func Decode(data []byte) (Baseline, error) {
	var baseline Baseline
	if err := rejectDuplicateKeys(data); err != nil {
		return baseline, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&baseline); err != nil {
		return baseline, fmt.Errorf("decode complexity baseline: %w", err)
	}
	if err := validate(baseline); err != nil {
		return baseline, err
	}
	return baseline, nil
}

func validate(b Baseline) error {
	if b.Algorithm != Algorithm || b.Threshold != Threshold || strings.Join(b.Targets, ",") != strings.Join(targets, ",") {
		return fmt.Errorf("complexity baseline must use %s, threshold %d and targets %v", Algorithm, Threshold, targets)
	}
	if b.Entries == nil {
		return fmt.Errorf("complexity baseline entries must be an array")
	}
	seen := map[string]bool{}
	for _, e := range b.Entries {
		if !validEntry(e) {
			return fmt.Errorf("malformed complexity entry: %+v", e)
		}
		if seen[key(e)] {
			return fmt.Errorf("duplicate complexity identity %s", key(e))
		}
		seen[key(e)] = true
	}
	return nil
}

func validEntry(e Entry) bool {
	return e.File != "." && path.Clean(e.File) == e.File && !strings.HasPrefix(e.File, "/") &&
		!strings.HasPrefix(e.File, "../") && !strings.ContainsAny(e.File, "\\:\r\n\t") &&
		strings.HasSuffix(e.File, ".go") && functionIdentity.MatchString(e.Function) && e.Complexity > Threshold
}

func Snapshot(entries []Entry) Baseline {
	high := make([]Entry, 0)
	for _, e := range entries {
		if e.Complexity > Threshold {
			high = append(high, e)
		}
	}
	sort.Slice(high, func(i, j int) bool { return key(high[i]) < key(high[j]) })
	return Baseline{Algorithm: Algorithm, Threshold: Threshold, Targets: append([]string(nil), targets...), Entries: high}
}

func Check(current []Entry, baseline Baseline) error {
	if err := validate(baseline); err != nil {
		return err
	}
	actual := Snapshot(current)
	expected := entryMap(baseline.Entries)
	for _, e := range actual.Entries {
		old, found := expected[key(e)]
		if !found {
			return fmt.Errorf("new over-threshold function %s: %d", key(e), e.Complexity)
		}
		if old != e.Complexity {
			return fmt.Errorf("complexity %s: recorded %d, measured %d; refactor increases, shrink improved entries with %s", key(e), old, e.Complexity, ShrinkCommand)
		}
		delete(expected, key(e))
	}
	if len(expected) != 0 {
		return fmt.Errorf("removed or below-threshold functions remain in complexity baseline: %v; retire them with %s", sortedKeys(expected), ShrinkCommand)
	}
	return nil
}

// Shrink regenerates the baseline from current measurements. It refuses any
// addition or increase, so regeneration can only retire recorded debt.
func Shrink(current []Entry, baseline Baseline) (Baseline, error) {
	proposed := Snapshot(current)
	if err := CheckGrowth(proposed, baseline); err != nil {
		return Baseline{}, fmt.Errorf("%w; refactor the function instead of regenerating the baseline", err)
	}
	return proposed, nil
}

func CheckGrowth(current, base Baseline) error {
	if err := validate(current); err != nil {
		return err
	}
	if err := validate(base); err != nil {
		return err
	}
	previous := entryMap(base.Entries)
	for _, e := range current.Entries {
		old, exists := previous[key(e)]
		if !exists || e.Complexity > old {
			return fmt.Errorf("baseline growth forbidden for %s: base %d, proposed %d", key(e), old, e.Complexity)
		}
	}
	return nil
}

func entryMap(entries []Entry) map[string]int {
	result := make(map[string]int, len(entries))
	for _, e := range entries {
		result[key(e)] = e.Complexity
	}
	return result
}

func sortedKeys(entries map[string]int) []string {
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func rejectDuplicateKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeJSON(decoder); err != nil {
		return err
	}
	token, err := decoder.Token()
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("complexity baseline has trailing JSON: %w", err)
	}
	return fmt.Errorf("complexity baseline has trailing JSON token %v", token)
}

func consumeJSON(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("read complexity JSON: %w", err)
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	}
	seen := map[string]bool{}
	for decoder.More() {
		if delim == '{' {
			name, err := decoder.Token()
			if err != nil {
				return fmt.Errorf("read complexity JSON key: %w", err)
			}
			nameString, ok := name.(string)
			if !ok || !canonicalField(nameString) || seen[nameString] {
				return fmt.Errorf("invalid or duplicate complexity JSON key %v", name)
			}

			seen[nameString] = true
		}
		if err := consumeJSON(decoder); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("close complexity JSON: %w", err)
	}
	return nil
}

func canonicalField(name string) bool {
	switch name {
	case "algorithm", "threshold", "targets", "entries", "file", "function", "complexity":
		return true
	default:
		return false
	}
}
