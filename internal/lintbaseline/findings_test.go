package lintbaseline

import (
	"encoding/json"
	"testing"
)

func TestExactGocycloAdmissionKeepsOtherLinters(t *testing.T) {
	root := fixtureDirectory(t)
	writeFixture(t, root, "example.go", "package example\nfunc Existing() "+branchBody(15))
	base := Snapshot([]Entry{{"example.go", "Existing", 16}})
	for _, tc := range []struct {
		name, linter, text string
		wantRemaining      int
		wantErr            bool
	}{
		{"exact", "gocyclo", "cyclomatic complexity 16 of func `Existing` is high (> 15)", 0, false},
		{"other-linter", "errcheck", "cyclomatic complexity 16 of func `Existing` is high (> 15)", 1, false},
		{"near-function", "gocyclo", "cyclomatic complexity 16 of func `ExistingExtra` is high (> 15)", 1, false},
		{"increase", "gocyclo", "cyclomatic complexity 17 of func `Existing` is high (> 15)", 1, false},
		{"near-message", "gocyclo", "cyclomatic complexity 16 of func `Existing` is high (> 15) extra", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finding := Finding{FromLinter: tc.linter, Text: tc.text}
			finding.Pos.Filename = "example.go"
			report, err := json.Marshal(map[string]any{"Issues": []Finding{finding}})
			if err != nil {
				t.Fatal(err)
			}
			remaining, err := Filter(root, report, base)
			if (err != nil) != tc.wantErr || len(remaining) != tc.wantRemaining {
				t.Fatalf("filter returned %v, %v", remaining, err)
			}
		})
	}
	if _, err := Filter(root, []byte(`{}`), base); err == nil {
		t.Fatal("absent Issues treated as a passing report")
	}
}
