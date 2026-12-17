package utils

import (
	"path/filepath"
	"strings"
)

// ResolvePaths resolves a list of paths relative to a base directory.
// Absolute paths are returned unchanged, relative paths are resolved
// relative to the base directory.
func ResolvePaths(paths []string, baseDir string) []string {
	if len(paths) == 0 {
		return nil
	}

	resolved := make([]string, 0, len(paths))
	for _, rawPath := range paths {
		path := strings.TrimSpace(rawPath)
		if path == "" {
			continue
		}
		if filepath.IsAbs(path) {
			resolved = append(resolved, strings.TrimSpace(path))
		} else {
			// Cleaning a relative path can expose whitespace that was internal
			// to the declared value (for example, "../skills /."). The SDK
			// trims the final directory argument, so normalize that boundary.
			resolved = append(resolved, strings.TrimSpace(filepath.Join(baseDir, path)))
		}
	}
	return resolved
}
