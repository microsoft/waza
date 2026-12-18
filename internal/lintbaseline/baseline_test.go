package lintbaseline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/testutil/fixturedir"
)

func TestComplexityRatchet(t *testing.T) {
	high := Entry{File: "example.go", Function: "Existing", Complexity: 18}
	base := Snapshot([]Entry{high})
	for _, tc := range []struct {
		name    string
		current []Entry
		entries []Entry
		wantErr bool
	}{
		{"unchanged", []Entry{high}, []Entry{high}, false},
		{"new", []Entry{high, {"new.go", "New", 16}}, []Entry{high}, true},
		{"increase", []Entry{{"example.go", "Existing", 19}}, []Entry{high}, true},
		{"stale-improvement", []Entry{{"example.go", "Existing", 16}}, []Entry{high}, true},
		{"removed", nil, []Entry{high}, true},
		{"below-threshold", []Entry{{"example.go", "Existing", 15}}, []Entry{high}, true},
		{"shrink", []Entry{{"example.go", "Existing", 16}}, []Entry{{"example.go", "Existing", 16}}, false},
		{"remove", []Entry{{"example.go", "Existing", 15}}, []Entry{}, false},
		{"duplicate", []Entry{high}, []Entry{high, high}, true},
		{"malformed", []Entry{high}, []Entry{{"../example.go", "Existing", 18}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proposed := base
			proposed.Entries = tc.entries
			err := Check(tc.current, proposed)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Check = %v, want error %t", err, tc.wantErr)
			}
		})
	}
}

func TestBaselineGrowth(t *testing.T) {
	base := Snapshot([]Entry{{"example.go", "Existing", 18}})
	for _, tc := range []struct {
		name    string
		entries []Entry
		wantErr bool
	}{
		{"same", base.Entries, false},
		{"shrink", []Entry{{"example.go", "Existing", 16}}, false},
		{"remove", []Entry{}, false},
		{"add", []Entry{{"example.go", "New", 16}}, true},
		{"increase", []Entry{{"example.go", "Existing", 19}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckGrowth(Snapshot(tc.entries), base)
			if (err != nil) != tc.wantErr {
				t.Fatalf("CheckGrowth = %v, want error %t", err, tc.wantErr)
			}
		})
	}
}

func TestDecodeBaseline(t *testing.T) {
	valid, err := json.Marshal(Snapshot([]Entry{{"example.go", "Existing", 16}}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(valid); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []string{
		strings.Replace(string(valid), `"complexity":16`, `"complexity":16,"complexity":17`, 1),
		strings.Replace(string(valid), `"complexity":16`, `"complexity":16,"Complexity":16`, 1),
		strings.Replace(string(valid), `"complexity":16`, `"complexity":15`, 1),
		strings.Replace(string(valid), `"complexity":16`, `"complexity":16.5`, 1),
		strings.Replace(string(valid), `"function":"Existing"`, `"function":null`, 1),
		strings.Replace(string(valid), `"function":"Existing"`, `"Function":"Existing"`, 1),
		strings.Replace(string(valid), `"threshold":15`, `"threshold":15,"extra":true`, 1),
		string(valid) + `{}`,
	} {
		if mutation == string(valid) {
			t.Fatal("decode mutation did not change input")
		}
		if _, err := Decode([]byte(mutation)); err == nil {
			t.Fatalf("accepted malformed baseline: %s", mutation)
		}
	}
}

func fixtureDirectory(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".complexity-controls-")
	if err != nil {
		t.Fatal(err)
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := fixturedir.RemoveAll(absolute); err != nil {
			t.Errorf("remove owned complexity fixture: %v", err)
		}
	})
	return absolute
}

func writeFixture(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func branchBody(count int) string {
	return "{\n" + strings.Repeat("if true {}\n", count) + "}\n"
}
