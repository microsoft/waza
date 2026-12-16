package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// setupWorkspaceResources writes resource files into workspaceDir with path-traversal protection.
// Both CopilotEngine and MockEngine share this logic to keep sandbox behavior consistent.
func setupWorkspaceResources(workspaceDir string, resources []ResourceFile) error {
	baseWorkspace := filepath.Clean(workspaceDir)
	if baseWorkspace == "" {
		return fmt.Errorf("workspace is not set")
	}

	// This cache is confined to one synchronous staging call. No reference
	// escapes, and no caller or resource write can mutate it.
	createdDirs := make(map[string]struct{})

	for _, res := range resources {
		if res.Path == "" {
			continue
		}

		relPath := filepath.Clean(res.Path)

		if filepath.IsAbs(relPath) {
			return fmt.Errorf("resource path %q must be relative", res.Path)
		}

		// A root workspace absorbs leading ".." during Join, so reject
		// parent traversal before joining.
		if climbsParent(relPath) {
			return fmt.Errorf("resource path %q escapes workspace", res.Path)
		}

		fullPath := filepath.Join(baseWorkspace, relPath)

		fullPathClean := filepath.Clean(fullPath)

		if !pathWithinWorkspace(baseWorkspace, fullPathClean) {
			return fmt.Errorf("resource path %q escapes workspace", res.Path)
		}

		dir := filepath.Dir(fullPathClean)

		if _, ok := createdDirs[dir]; !ok {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return fmt.Errorf("creating directory for resource %q: %w", res.Path, err)
			}
			createdDirs[dir] = struct{}{}
		}

		if err := os.WriteFile(fullPathClean, res.Content, 0644); err != nil {
			return fmt.Errorf("writing resource %q: %w", res.Path, err)
		}
	}

	return nil
}

// pathWithinWorkspace reports whether the cleaned target lies lexically inside
// the cleaned workspace, including when the workspace is a filesystem or volume
// root. It does not confine symlinks.
func pathWithinWorkspace(baseWorkspace, target string) bool {
	// An unset workspace cleans to ".", which filepath.Join drops, so no
	// resource can be attributed to it.
	if baseWorkspace == "." {
		return false
	}
	rel, err := filepath.Rel(baseWorkspace, target)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return !climbsParent(rel)
}

// climbsParent reports whether a cleaned relative path starts with "..".
func climbsParent(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
