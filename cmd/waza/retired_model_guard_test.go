package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	retiredModelPrefix = "claude-sonnet-4-"
	retiredModelSuffix = "20250514"
)

type retiredModelReference struct {
	path string
	line int
	text string
}

func TestRetiredModelReferencesAreAbsentFromActiveShippedPaths(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", ".."))
	references, err := findActiveRetiredModelReferences(root)
	require.NoError(t, err)
	for _, ref := range references {
		t.Errorf("%s:%d contains retired default %q: %s", ref.path, ref.line, retiredModelID(), strings.TrimSpace(ref.text))
	}
}

func TestRetiredModelReferenceAllowlistIsNarrow(t *testing.T) {
	id := retiredModelID()
	tests := []struct {
		name string
		path string
		line string
		want bool
	}{
		{name: "changelog history", path: "CHANGELOG.md", line: "- Fixed the retired " + id + " default.", want: true},
		{name: "pricing lookup", path: "internal/pricing/pricing_test.go", line: `{"` + id + `", "claude-sonnet-4"},`, want: true},
		{name: "active README", path: "README.md", line: "model: " + id},
		{name: "active schema", path: "schemas/eval.schema.json", line: `"` + id + `",`},
		{name: "near miss pricing lookup", path: "internal/pricing/pricing_test.go", line: `{"` + id + `", "unrelated-family"}`},
		{name: "similarly named history", path: "docs/history.md", line: "model: " + id},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, retiredModelReferenceAllowed(tt.path, tt.line))
		})
	}
}

func TestRetiredModelGuardRejectsUnreleasedChangelogRecommendation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "CHANGELOG.md")
	contents := strings.Join([]string{
		"# Changelog",
		"",
		"## [Unreleased]",
		"",
		"- Recommend `" + retiredModelID() + "` for new evaluations.",
		"",
	}, "\n")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))

	var references []retiredModelReference
	require.NoError(t, scanRetiredModelReferenceFile(path, "CHANGELOG.md", &references))
	require.Len(t, references, 1)
	require.Equal(t, 5, references[0].line)
}

func retiredModelID() string {
	return retiredModelPrefix + retiredModelSuffix
}

func findActiveRetiredModelReferences(root string) ([]retiredModelReference, error) {
	var references []retiredModelReference
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".squad", "node_modules", "dist", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return scanActiveRetiredModelReference(path, filepath.ToSlash(relative), &references)
	}); err != nil {
		return nil, err
	}
	return references, nil
}

func scanActiveRetiredModelReference(path, relative string, references *[]retiredModelReference) error {
	if relative != "internal/pricing/pricing_test.go" {
		if strings.HasSuffix(relative, "_test.go") || strings.HasPrefix(relative, "site/tests/") || strings.HasPrefix(relative, "site/e2e/") {
			return nil
		}
	}
	extensions := map[string]bool{
		".go": true, ".js": true, ".json": true, ".md": true, ".mdx": true, ".mjs": true,
		".ps1": true, ".sh": true, ".toml": true, ".ts": true, ".tsx": true,
		".yaml": true, ".yml": true,
	}
	extension := filepath.Ext(relative)
	if extension == "" && relative != ".waza.yaml" {
		return nil
	}
	if extension != "" && !extensions[extension] {
		return nil
	}
	return scanRetiredModelReferenceFile(path, relative, references)
}

func scanRetiredModelReferenceFile(path, relative string, references *[]retiredModelReference) error {
	contents, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(contents) == 0 || strings.Contains(string(contents), "\x00") {
		return nil
	}
	for number, line := range strings.Split(string(contents), "\n") {
		if !strings.Contains(line, retiredModelID()) || retiredModelReferenceAllowed(filepath.ToSlash(relative), line) {
			continue
		}
		*references = append(*references, retiredModelReference{
			path: filepath.ToSlash(relative),
			line: number + 1,
			text: line,
		})
	}
	return nil
}

func retiredModelReferenceAllowed(path, line string) bool {
	switch filepath.ToSlash(path) {
	case "CHANGELOG.md":
		switch strings.TrimSpace(line) {
		case "- Fixed the retired " + retiredModelID() + " default.",
			"`" + retiredModelID() + "`, and leaves the model unset for a custom provider":
			return true
		default:
			return false
		}
	case "internal/pricing/pricing_test.go":
		return strings.TrimSpace(line) == `{"`+retiredModelID()+`", "claude-sonnet-4"},`
	default:
		return false
	}
}
