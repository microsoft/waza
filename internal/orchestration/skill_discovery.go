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

// discoverSkillsWithReporter resolves configured declarations with runtime precedence.
func discoverSkillsWithReporter(directories, required []string, skipChild func(string) bool, readFile func(string) ([]byte, error), warn func(string, error)) (map[string]string, error) {
	discovery := skillDiscovery{
		required: required, skipChild: skipChild, readFile: readFile, warn: warn,
		skills: make(map[string]string),
	}
	for _, dir := range directories {
		if err := discovery.discoverDirectory(dir); err != nil {
			return nil, err
		}
	}
	return discovery.skills, nil
}

// skillDiscovery shares readers, diagnostics, and precedence across configured directories.
type skillDiscovery struct {
	required  []string
	skipChild func(string) bool
	readFile  func(string) ([]byte, error)
	warn      func(string, error)
	skills    map[string]string
}

// discoverDirectory applies direct-definition precedence before scanning immediate children.
func (d *skillDiscovery) discoverDirectory(dir string) error {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	if handled, err := d.discoverDirectSkill(dir); handled {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	agentName, invalidAgent, err := d.discoverDirectAgent(dir, entries)
	if err != nil {
		return err
	}
	if invalidAgent || d.requiresOnlyAgent(agentName) {
		return nil
	}
	return d.discoverChildren(dir, entries, agentName)
}

// discoverDirectSkill reports whether a direct SKILL.md blocks collection fallback.
func (d *skillDiscovery) discoverDirectSkill(dir string) (bool, error) {
	path := filepath.Join(dir, "SKILL.md")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return true, d.report(path, "skill", &definitionReadError{path: path, err: err})
	}
	name, err := parseSkillNameWithReader(path, d.readFile)
	if err != nil {
		return true, d.report(path, "skill", err)
	}
	d.remember(name, path)
	return true, nil
}

// discoverDirectAgent retains the first readable agent and any malformed-candidate barrier.
func (d *skillDiscovery) discoverDirectAgent(dir string, entries []os.DirEntry) (string, bool, error) {
	invalid := false
	for _, entry := range entries {
		if entry.IsDir() || !skill.IsAgentFile(entry.Name()) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		name, err := parseAgentNameWithReader(path, d.readFile)
		if err != nil {
			invalid = true
			if err := d.report(path, "agent", err); err != nil {
				return "", invalid, err
			}
			continue
		}
		d.remember(name, path)
		return name, invalid, nil
	}
	return "", invalid, nil
}

// requiresOnlyAgent avoids reading children when the direct agent satisfies every declaration.
func (d *skillDiscovery) requiresOnlyAgent(agentName string) bool {
	return agentName != "" && len(d.required) != 0 &&
		!slices.ContainsFunc(d.required, func(name string) bool { return name != agentName })
}

// discoverChildren scans one collection level without replacing the selected direct agent.
func (d *skillDiscovery) discoverChildren(dir string, entries []os.DirEntry, agentName string) error {
	for _, entry := range entries {
		if !isSkillCollectionChild(entry) {
			continue
		}
		child := filepath.Join(dir, entry.Name())
		if d.skipChild != nil && d.skipChild(child) {
			continue
		}
		path := filepath.Join(child, "SKILL.md")
		name, err := d.collectionSkillName(path)
		if err != nil {
			if err := d.report(path, "skill", err); err != nil {
				return err
			}
			continue
		}
		if name != agentName {
			d.remember(name, path)
		}
	}
	return nil
}

// isSkillCollectionChild excludes hidden directories and dependency trees from discovery.
func isSkillCollectionChild(entry os.DirEntry) bool {
	name := entry.Name()
	return entry.IsDir() && !strings.HasPrefix(name, ".") && name != "node_modules" && name != "vendor"
}

// collectionSkillName follows regular-file links and reports metadata errors without opening special files.
func (d *skillDiscovery) collectionSkillName(path string) (string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("skill definition %q is not a regular file", path)
	}
	if err != nil {
		return "", &definitionReadError{path: path, err: err}
	}
	return parseSkillNameWithReader(path, d.readFile)
}

// report preserves diagnostics while returning parsing errors when no reporter is configured.
func (d *skillDiscovery) report(path, kind string, err error) error {
	if d.warn == nil {
		return fmt.Errorf("parsing %s definition: %w", kind, err)
	}
	d.warn(path, err)
	return nil
}

// remember records named declarations in configured-directory order.
func (d *skillDiscovery) remember(name, path string) {
	if name != "" {
		d.skills[name] = path
	}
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
