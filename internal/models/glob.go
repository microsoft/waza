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
	// Preserve filepath.Join(basePath, pattern) semantics: leading separators on
	// pattern do not discard basePath, and cleaning collapses internal ".."
	// before applying leading ".." segments to basePath.
	trimmed := strings.TrimLeftFunc(pattern, isPathSeparatorRune)
	if basePath == "" {
		// filepath.Join("", pattern) keeps a rooted pattern rooted.
		if trimmed != pattern || filepath.IsAbs(pattern) {
			return filepath.Glob(filepath.Clean(pattern))
		}
		basePath = "."
	}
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

	matches, err := GlobFS(os.DirFS(anchor), ".", rel)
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

// GlobFS expands pattern with fs.Glob below base, a literal slash-separated
// directory in fsys, and returns matches relative to the root of fsys. fs.Sub
// cannot replace it: its Glob joins the directory back into the pattern.
func GlobFS(fsys fs.FS, base, pattern string) ([]string, error) {
	matches, err := fs.Glob(literalBaseFS{fsys, base}, pattern)
	if err != nil {
		return nil, err
	}
	for i, match := range matches {
		matches[i] = path.Join(base, match)
	}
	return matches, nil
}

type literalBaseFS struct {
	fsys fs.FS
	base string
}

func (f literalBaseFS) Open(name string) (fs.File, error) {
	return f.fsys.Open(path.Join(f.base, name))
}

func (f literalBaseFS) Stat(name string) (fs.FileInfo, error) {
	return fs.Stat(f.fsys, path.Join(f.base, name))
}

func (f literalBaseFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(f.fsys, path.Join(f.base, name))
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
