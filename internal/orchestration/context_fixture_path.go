package orchestration

import (
	"fmt"
	"path/filepath"
	"strings"
)

// resolveContextFixturePath applies the runtime fixture path contract before
// callers join spec-relative input with the spec directory.
func resolveContextFixturePath(baseDir, fixturePath string) (string, string, error) {
	if fixturePath == "" {
		return "", "", fmt.Errorf("inputs.context.fixture must not be empty")
	}
	if filepath.IsAbs(fixturePath) || strings.HasPrefix(fixturePath, "/") || strings.HasPrefix(fixturePath, "\\") || filepath.VolumeName(fixturePath) != "" {
		return "", "", fmt.Errorf("inputs.context.fixture path %q must be relative", fixturePath)
	}
	if containsPathTraversal(fixturePath) {
		return "", "", fmt.Errorf("inputs.context.fixture path %q must not contain path traversal", fixturePath)
	}

	if baseDir == "" {
		baseDir = "."
	}
	cleanFixturePath := filepath.Clean(fixturePath)
	if cleanFixturePath == "." {
		return "", "", fmt.Errorf("inputs.context.fixture path %q must not refer to the spec directory itself", fixturePath)
	}
	fullPath := filepath.Join(baseDir, cleanFixturePath)
	absBaseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", "", fmt.Errorf("resolving spec directory: %w", err)
	}
	absFullPath, err := filepath.Abs(fullPath)
	if err != nil {
		return "", "", fmt.Errorf("resolving inputs.context.fixture path %q: %w", fixturePath, err)
	}
	rel, err := filepath.Rel(absBaseDir, absFullPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("inputs.context.fixture path %q escapes spec directory", fixturePath)
	}
	return cleanFixturePath, fullPath, nil
}
