package orchestration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/workspace"
)

// discoverSkills scans the provided directories for SKILL.md and .agent.md
// files and returns a map of skill/agent names to their file paths.
// SKILL.md takes priority over .agent.md when both exist in the same directory.
func discoverSkills(directories []string, skipChild func(string) bool) (map[string]string, error) {
	return discoverSkillsWithReporter(directories, nil, skipChild, os.ReadFile, func(path string, err error) {
		fmt.Fprintf(os.Stderr, "warning: failed to parse %s: %v\n", path, err)
	})
}

func discoverSkillsWithReporter(directories, required []string, skipChild func(string) bool, readFile func(string) ([]byte, error), warn func(string, error)) (map[string]string, error) {
	discovered := make(map[string]string)

	for _, dir := range directories {
		// Check if directory exists
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}

		// Look for SKILL.md first (takes priority)
		skillPath := filepath.Join(dir, "SKILL.md")
		if _, err := os.Stat(skillPath); err == nil {
			skillName, err := parseSkillNameWithReader(skillPath, readFile)
			if err != nil {
				if warn == nil {
					return nil, fmt.Errorf("parsing skill definition: %w", err)
				}
				warn(skillPath, err)
				continue
			}
			if skillName != "" {
				discovered[skillName] = skillPath
			}
			continue
		}

		// Look for .agent.md files
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var directAgentName string
		invalidDirectAgent := false
		for _, entry := range entries {
			if !entry.IsDir() && skill.IsAgentFile(entry.Name()) {
				agentPath := filepath.Join(dir, entry.Name())
				agentName, err := parseAgentNameWithReader(agentPath, readFile)
				if err != nil {
					if warn == nil {
						return nil, fmt.Errorf("parsing agent definition: %w", err)
					}
					invalidDirectAgent = true
					warn(agentPath, err)
					continue
				}
				directAgentName = agentName
				if agentName != "" {
					discovered[agentName] = agentPath
				}
				break // only one agent per directory
			}
		}
		if invalidDirectAgent {
			continue
		}
		// A direct agent satisfies its own name without examining children. For
		// other required names, the runtime falls back to the collection.
		if directAgentName != "" && len(required) != 0 &&
			!slices.ContainsFunc(required, func(name string) bool { return name != directAgentName }) {
			continue
		}

		// Collection directories expose ordinary child skills at the same depth
		// as runtime discovery.
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				continue
			}
			child := filepath.Join(dir, name)
			if skipChild != nil && skipChild(child) {
				continue
			}
			path := filepath.Join(child, "SKILL.md")
			info, err := os.Stat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err == nil && !info.Mode().IsRegular() {
				err = fmt.Errorf("skill definition %q is not a regular file", path)
			}
			var skillName string
			if err != nil {
				err = &definitionReadError{path: path, err: err}
			} else {
				skillName, err = parseSkillNameWithReader(path, readFile)
			}
			if err != nil {
				if warn == nil {
					return nil, fmt.Errorf("parsing skill definition: %w", err)
				}
				warn(path, err)
				continue
			}
			if skillName != "" && skillName != directAgentName {
				discovered[skillName] = path
			}
		}
	}

	return discovered, nil
}

// parseSkillName reads a SKILL.md file and extracts the skill name from frontmatter.
func parseSkillName(path string) (string, error) {
	return parseSkillNameWithReader(path, os.ReadFile)
}

func parseSkillNameWithReader(path string, readFile func(string) ([]byte, error)) (string, error) {
	data, err := readFile(path)
	if err != nil {
		return "", err
	}

	var s skill.Skill
	if err := s.UnmarshalTextWithoutTokenCount(data); err != nil {
		return "", fmt.Errorf("parsing SKILL.md: %w", err)
	}

	return strings.TrimSpace(s.Frontmatter.Name), nil
}

// parseAgentName reads an .agent.md file and extracts the agent name from frontmatter.
func parseAgentName(path string) (string, error) {
	return parseAgentNameWithReader(path, os.ReadFile)
}

func parseAgentNameWithReader(path string, readFile func(string) ([]byte, error)) (string, error) {
	data, err := readFile(path)
	if err != nil {
		return "", err
	}

	fm, _, err := skill.ParseAgentFrontmatter(string(data))
	if err != nil {
		return "", fmt.Errorf("parsing agent frontmatter: %w", err)
	}

	name := strings.TrimSpace(fm.Name)
	if name == "" {
		base := filepath.Base(path)
		name = strings.TrimSuffix(base, ".agent.md")
	}
	return name, nil
}

type definitionReadError struct {
	path string
	err  error
}

func (e *definitionReadError) Error() string {
	return fmt.Sprintf("reading skill definition %q: %v", e.path, e.err)
}

func (e *definitionReadError) Unwrap() error { return e.err }

func readSkillDefinition(path string) ([]byte, error) {
	data, err := workspace.ReadSkillDefinition(path)
	if err != nil {
		return nil, &definitionReadError{path: path, err: err}
	}
	return data, nil
}

// validateRequiredSkills checks that all required skills are discovered.
// Returns nil if validation passes, or an error describing what's missing.
func validateRequiredSkills(requiredSkills []string, discoveredSkills map[string]string, searchedDirs []string) error {
	if len(requiredSkills) == 0 {
		// No required skills specified, validation passes
		return nil
	}

	var missing []string
	for _, required := range requiredSkills {
		if _, found := discoveredSkills[required]; !found {
			missing = append(missing, required)
		}
	}

	if len(missing) > 0 {
		// Build error message
		var sb strings.Builder
		sb.WriteString("required skills not found:\n")
		for _, skillName := range missing {
			fmt.Fprintf(&sb, "  - %s\n", skillName)
		}
		sb.WriteString("\nSearched directories:\n")
		for _, dir := range searchedDirs {
			fmt.Fprintf(&sb, "  - %s\n", dir)
		}
		if len(discoveredSkills) > 0 {
			sb.WriteString("\nFound skills:\n")
			for skillName := range discoveredSkills {
				fmt.Fprintf(&sb, "  - %s\n", skillName)
			}
		} else {
			sb.WriteString("\nNo skills were found in the searched directories.\n")
		}
		return errors.New(sb.String())
	}

	return nil
}
