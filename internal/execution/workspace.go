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

		fullPathClean, err := resolveResourcePath(baseWorkspace, res.Path)
		if err != nil {
			return err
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

// resolveResourcePath lexically validates a non-empty resource path against a
// cleaned workspace and returns its cleaned destination. It performs no I/O.
func resolveResourcePath(baseWorkspace, resourcePath string) (string, error) {
	relPath := filepath.Clean(resourcePath)
	if !IsRelativeResourcePath(resourcePath) {
		return "", fmt.Errorf("resource path %q must be relative", resourcePath)
	}

	// A filesystem or volume root keeps a trailing separator after Clean,
	// except a UNC share root (`\\server\share`), which equals its volume name.
	rootWorkspace := strings.HasSuffix(baseWorkspace, string(os.PathSeparator)) ||
		baseWorkspace == filepath.VolumeName(baseWorkspace)

	// A root workspace absorbs leading ".." during Join, so it rejects parent
	// traversal before joining. On Windows, Clean also absorbs ".." under a
	// leading separator (`\..\x` becomes `\x`), so it rejects rooted paths too.
	// Elsewhere the Rel check below decides, which keeps re-entry such as
	// `../ws/f.txt` from workspace `ws` valid.
	if rootWorkspace && (climbsParent(relPath) || os.IsPathSeparator(relPath[0])) {
		return "", fmt.Errorf("resource path %q escapes workspace", resourcePath)
	}

	fullPathClean := filepath.Clean(filepath.Join(baseWorkspace, relPath))
	if !pathWithinWorkspace(baseWorkspace, fullPathClean) {
		return "", fmt.Errorf("resource path %q escapes workspace", resourcePath)
	}
	return fullPathClean, nil
}

// IsRelativeResourcePath reports whether staging treats resourcePath as
// relative after cleaning. Preflight shares it so both reject the same paths.
func IsRelativeResourcePath(resourcePath string) bool {
	relPath := filepath.Clean(resourcePath)
	// Windows Clean can preserve a leading ".\" that masks a volume name.
	pathForVolumeCheck := strings.TrimPrefix(relPath, "."+string(filepath.Separator))
	return !filepath.IsAbs(relPath) && filepath.VolumeName(pathForVolumeCheck) == ""
}

// pathWithinWorkspace reports whether the cleaned target lies lexically inside
// the cleaned workspace, including when the workspace is a filesystem or volume
// root. It does not confine symlinks.
func pathWithinWorkspace(baseWorkspace, target string) bool {
	// filepath.Join drops a current-directory base ("." or a drive-relative
	// "C:."), so, as before, only the base itself is attributed to it.
	if baseWorkspace[len(filepath.VolumeName(baseWorkspace)):] == "." {
		return target == baseWorkspace
	}
	rel, err := filepath.Rel(baseWorkspace, target)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	// Rel folds case on Windows, but workspace directories can be case-sensitive.
	return !climbsParent(rel) && filepath.Join(baseWorkspace, rel) == target
}

// climbsParent reports whether a cleaned relative path starts with "..".
func climbsParent(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
