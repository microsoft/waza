package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateWorkspaceRoot resolves a configured workspace parent without creating
// it. An empty value preserves the operating system temporary-directory mode.
func ValidateWorkspaceRoot(root string) (string, error) {
	if root == "" {
		return "", nil
	}
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("workspace root must not be whitespace-only")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolving workspace root %q: %w", root, err)
	}
	info, err := os.Stat(abs)
	switch {
	case err == nil && !info.IsDir():
		return "", fmt.Errorf("workspace root %q is not a directory", abs)
	case err == nil:
		return abs, nil
	case os.IsNotExist(err):
		return abs, nil
	default:
		return "", fmt.Errorf("checking workspace root %q: %w", abs, err)
	}
}

// EnsureWorkspaceRoot validates the configured parent and creates it lazily
// when a run actually needs a private temporary child workspace.
func EnsureWorkspaceRoot(root string) (string, error) {
	abs, err := ValidateWorkspaceRoot(root)
	if err != nil || abs == "" {
		return abs, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", fmt.Errorf("creating workspace root %q: %w", abs, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("checking workspace root %q after creation: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace root %q is not a directory", abs)
	}
	return abs, nil
}
