package skill

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// WalkAction controls discovery of the immediate children of a skill directory.
type WalkAction uint8

const (
	WalkContinue WalkAction = iota
	WalkSkipChildren
	WalkStop
)

// AfterDefinition preserves direct skill precedence while allowing agent fallbacks.
func AfterDefinition(path string) WalkAction {
	if path != "" && !IsAgentFile(path) {
		return WalkSkipChildren
	}
	return WalkContinue
}

// WalkDirectories visits configured directories and their eligible immediate children.
func WalkDirectories(directories []string, visit func(string, bool) (WalkAction, error)) error {
	for _, dir := range directories {
		action, err := visit(dir, false)
		if err != nil || action == WalkStop {
			return err
		}
		if action == WalkSkipChildren {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || IsExcludedDiscoveryChild(name) {
				continue
			}
			action, err := visit(filepath.Join(dir, name), true)
			if err != nil || action == WalkStop {
				return err
			}
		}
	}
	return nil
}

// SkillFileDirectories returns the direct skill directory or its literal
// immediate children, matching exporters that stage only SKILL.md definitions.
// Definition names match the exact directory entry "SKILL.md", even on
// case-insensitive filesystems. A present but non-regular direct SKILL.md,
// including a dangling symlink, is returned as the candidate so callers report
// it instead of falling back.
func SkillFileDirectories(directory string) ([]string, error) {
	directory = filepath.Clean(directory)
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		if info, statErr := os.Stat(directory); statErr == nil && !info.IsDir() {
			return nil, nil
		}
		return nil, err
	}
	if hasSkillFileEntry(entries) {
		return []string{directory}, nil
	}
	var candidates []string
	for _, entry := range entries {
		child := filepath.Join(directory, entry.Name())
		if !entry.IsDir() {
			info, statErr := os.Stat(child)
			if statErr != nil || !info.IsDir() {
				continue
			}
		}
		childEntries, readErr := os.ReadDir(child)
		if readErr == nil && hasSkillFileEntry(childEntries) {
			candidates = append(candidates, child)
			continue
		}
		// An unlistable child that still exposes SKILL.md is staged so its
		// copy error is reported instead of silently omitting the skill.
		if readErr != nil {
			if _, err := os.Lstat(filepath.Join(child, "SKILL.md")); err == nil {
				candidates = append(candidates, child)
			}
		}
	}
	return candidates, nil
}

func hasSkillFileEntry(entries []os.DirEntry) bool {
	for _, entry := range entries {
		if entry.Name() == "SKILL.md" {
			return true
		}
	}
	return false
}

// IsExcludedDiscoveryChild reports whether WalkDirectories skips a child
// directory with this name.
func IsExcludedDiscoveryChild(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor"
}
