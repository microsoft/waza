package skill

import (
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
			if !entry.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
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
