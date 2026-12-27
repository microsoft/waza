package models

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// GlobFromBase expands pattern as a filepath.Glob pattern relative to basePath
// while treating basePath as a literal directory path. Workspaces whose path
// contains glob metacharacters (such as "[", "]", "*", "?", or "\") therefore
// resolve reliably while preserving filepath.Join(basePath, pattern) semantics
// for relative paths, ".." traversal, leading separators, and
// filepath.ErrBadPattern.
func GlobFromBase(basePath, pattern string) ([]string, error) {
	if basePath == "" {
		return filepath.Glob(pattern)
	}

	// Preserve filepath.Join(basePath, pattern) semantics: leading separators on
	// pattern do not discard basePath, and cleaning collapses internal ".."
	// before applying leading ".." segments to basePath.
	trimmed := strings.TrimLeftFunc(pattern, isPathSeparatorRune)
	rel := filepath.ToSlash(filepath.Clean(trimmed))
	anchor := filepath.Clean(basePath)
	for rel == ".." || strings.HasPrefix(rel, "../") {
		anchor = filepath.Join(anchor, "..")
		if rel == ".." {
			rel = "."
			break
		}
		rel = strings.TrimPrefix(rel, "../")
	}

	if _, err := filepath.Match(filepath.FromSlash(rel), ""); err != nil {
		return nil, err
	}
	if !hasGlobMeta(rel) {
		target := filepath.Join(anchor, filepath.FromSlash(rel))
		if _, err := os.Lstat(target); err == nil {
			return []string{target}, nil
		}
		return nil, nil
	}

	matches, err := fs.Glob(os.DirFS(anchor), rel)
	if err != nil {
		if errors.Is(err, path.ErrBadPattern) {
			return nil, filepath.ErrBadPattern
		}
		return nil, err
	}
	if len(matches) == 0 {
		return nil, nil
	}
	resolved := make([]string, len(matches))
	for i, match := range matches {
		resolved[i] = filepath.Join(anchor, filepath.FromSlash(match))
	}
	return resolved, nil
}

func isPathSeparatorRune(r rune) bool {
	return r == '/' || r == filepath.Separator
}

func hasGlobMeta(pattern string) bool {
	magicChars := `*?[\`
	if runtime.GOOS == "windows" {
		magicChars = `*?[`
	}
	return strings.ContainsAny(pattern, magicChars)
}
