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
			if !entry.IsDir() || isExcludedSkillChild(name) {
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

// SkillFileDirectories returns the direct skill directory or its globbed
// immediate children, matching exporters that stage only SKILL.md definitions.
// A present but non-regular direct SKILL.md, including a dangling symlink, is
// returned as the candidate so callers report it instead of falling back.
func SkillFileDirectories(directory string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(directory, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		return []string{directory}, nil
	}
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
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
		if _, err := os.Lstat(filepath.Join(child, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
			candidates = append(candidates, child)
		}
	}
	return candidates, nil
}

func isExcludedSkillChild(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor"
}
