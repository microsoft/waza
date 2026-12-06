package orchestration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/workspace"
)

func discoverSkills(directories []string, skipChild func(string) bool) (map[string]string, error) {
	return discoverSkillsWithReporter(directories, skipChild, readSkillDefinition, func(path string, err error) {
		var readErr *definitionReadError
		if errors.As(err, &readErr) {
			fmt.Fprintf(os.Stderr, "warning: %v\n", readErr)
			return
		}
		fmt.Fprintf(os.Stderr, "warning: skipping malformed skill definition %s\n", path)
	})
}

type skillDiscovery struct {
	discovered map[string]string
	skipChild  func(string) bool
	readFile   func(string) ([]byte, error)
	warn       func(string, error)
}

func discoverSkillsWithReporter(directories []string, skipChild func(string) bool, readFile func(string) ([]byte, error), warn func(string, error)) (map[string]string, error) {
	scan := skillDiscovery{
		discovered: make(map[string]string),
		skipChild:  skipChild,
		readFile:   readFile,
		warn:       warn,
	}
	if err := skill.WalkDirectories(directories, scan.visit); err != nil {
		return nil, err
	}
	return scan.discovered, nil
}

func (d *skillDiscovery) visit(dir string, child bool) (skill.WalkAction, error) {
	if child && d.skipChild != nil && d.skipChild(dir) {
		return skill.WalkSkipChildren, nil
	}
	path := filepath.Join(dir, "SKILL.md")
	present, err := regularDefinition(path)
	if err != nil {
		return d.report(path, err)
	}
	if !present {
		return d.agents(dir)
	}
	name, err := parseSkillNameWithReader(path, d.readFile)
	if err != nil {
		return d.report(path, err)
	}
	if name == "" {
		name = filepath.Base(dir)
	}
	if name != "" {
		d.discovered[name] = path
	}
	return skill.AfterDefinition(path), nil
}

func (d *skillDiscovery) agents(dir string) (skill.WalkAction, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return skill.WalkSkipChildren, nil
	}
	if err != nil {
		return d.report(dir, &definitionReadError{path: dir, err: err})
	}
	var lastAgent string
	hadAgentError := false
	for _, entry := range entries {
		if entry.IsDir() || !skill.IsAgentFile(entry.Name()) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		present, err := regularDefinition(path)
		if err != nil {
			if _, reportErr := d.report(path, err); reportErr != nil {
				return skill.WalkStop, reportErr
			}
			hadAgentError = true
			continue
		}
		if !present {
			if _, reportErr := d.report(path, &definitionReadError{path: path, err: os.ErrNotExist}); reportErr != nil {
				return skill.WalkStop, reportErr
			}
			hadAgentError = true
			continue
		}
		name, err := parseAgentNameWithReader(path, d.readFile)
		if err != nil {
			if _, reportErr := d.report(path, err); reportErr != nil {
				return skill.WalkStop, reportErr
			}
			hadAgentError = true
			continue
		}
		if name != "" {
			d.discovered[name] = path
		}
		lastAgent = path
	}
	if hadAgentError {
		return skill.WalkSkipChildren, nil
	}
	return skill.AfterDefinition(lastAgent), nil
}

func (d *skillDiscovery) report(path string, err error) (skill.WalkAction, error) {
	if d.warn == nil {
		return skill.WalkStop, fmt.Errorf("parsing skill definition: %w", err)
	}
	d.warn(path, err)
	return skill.WalkSkipChildren, nil
}

func regularDefinition(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		_, linkErr := os.Lstat(path)
		if errors.Is(linkErr, os.ErrNotExist) {
			return false, nil
		}
		if linkErr != nil {
			err = linkErr
		}
	}
	if err != nil {
		return false, &definitionReadError{path: path, err: err}
	}
	if !info.Mode().IsRegular() {
		err = fmt.Errorf("skill definition %q is not a regular file", path)
		return false, &definitionReadError{path: path, err: err}
	}
	return true, nil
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
		if !containsSkillName(discoveredSkills, required) {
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

func containsSkillName(discovered map[string]string, required string) bool {
	for name := range discovered {
		if strings.EqualFold(name, required) {
			return true
		}
	}
	return false
}
