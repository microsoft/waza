package scripts

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCodeOwnersScopeCIPrivilegedPaths(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "CODEOWNERS"))
	if err != nil {
		t.Fatal(err)
	}

	var paths []string
	for line := range bytes.Lines(source) {
		text, _, _ := strings.Cut(string(line), "#")
		fields := strings.Fields(text)
		if len(fields) == 0 {
			continue
		}
		if !slices.Contains(fields[1:], "@spboyer") {
			t.Fatalf("CI-privileged path is missing its existing owner: %q", fields[0])
		}
		paths = append(paths, fields[0])
	}
	want := []string{
		"/.docs/requirements.txt",
		"/.github/CODEOWNERS",
		"/.github/actions/",
		"/.github/independent-review/",
		"/.github/scripts/",
		"/.github/workflows/",
		"/.golangci.yml",
		"/.squad/templates/ralph-triage.js",
		"/Makefile",
		"/web/src/lib/strictJson.ts",
	}
	slices.Sort(paths)
	if !slices.Equal(paths, want) {
		t.Fatalf("CODEOWNERS paths = %q, want only %q", paths, want)
	}
}
