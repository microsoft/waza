package generate

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// SkillFrontmatter holds parsed SKILL.md YAML frontmatter fields.
type SkillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// ErrInvalidFrontmatter matches a ParseSkillMD failure caused by the file's
// frontmatter, as opposed to an open or read failure.
var ErrInvalidFrontmatter = errors.New("invalid SKILL.md frontmatter")

// frontmatterError marks a frontmatter failure without changing its text.
type frontmatterError struct{ err error }

func (e *frontmatterError) Error() string        { return e.err.Error() }
func (e *frontmatterError) Unwrap() error        { return e.err }
func (e *frontmatterError) Is(target error) bool { return target == ErrInvalidFrontmatter }

func invalidFrontmatter(err error) error { return &frontmatterError{err: err} }

// ParseSkillMD reads a SKILL.md file and extracts the YAML frontmatter.
func ParseSkillMD(path string) (fm *SkillFrontmatter, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening skill file: %w", err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

	// First line must be "---"
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("reading skill file: %w", err)
		}
		return nil, invalidFrontmatter(errors.New("skill file is empty"))
	}
	if strings.TrimSpace(scanner.Text()) != "---" {
		return nil, invalidFrontmatter(errors.New("skill file missing YAML frontmatter delimiter (---)"))
	}

	// Collect lines until closing "---"
	var lines []string
	found := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			found = true
			break
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading skill file: %w", err)
	}
	if !found {
		return nil, invalidFrontmatter(errors.New("skill file missing closing frontmatter delimiter (---)"))
	}

	raw := strings.Join(lines, "\n")
	var parsed SkillFrontmatter

	// We explicitly *don't* use KnownFields here because we want to allow extra fields in
	// the frontmatter that might be used for other purposes (e.g. by skill registry or
	// other tools) without causing errors in Waza.
	decoder := yaml.NewDecoder(strings.NewReader(raw))
	if err := decoder.Decode(&parsed); err != nil {
		return nil, invalidFrontmatter(fmt.Errorf("parsing frontmatter YAML: %w", err))
	}

	if parsed.Name == "" {
		return nil, invalidFrontmatter(errors.New("skill frontmatter missing required 'name' field"))
	}

	if err := sanitizeSkillName(parsed.Name); err != nil {
		return nil, invalidFrontmatter(err)
	}

	return &parsed, nil
}

// sanitizeSkillName rejects names that could cause path traversal or are empty.
func sanitizeSkillName(name string) error {
	if name == "" {
		return fmt.Errorf("skill name must not be empty")
	}
	if strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return fmt.Errorf("skill name %q contains invalid path characters", name)
	}
	return nil
}
