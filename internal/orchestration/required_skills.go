package orchestration

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/utils"
)

// ValidateRequiredSkillConfiguration uses runtime declaration discovery without
// initializing an engine. Malformed definitions are warned and skipped like
// runtime discovery, without exposing their parsing payloads. Read failures
// are returned so offline validation cannot hide an unreadable definition.
func ValidateRequiredSkillConfiguration(spec *models.EvalSpec, baseDir string) error {
	return validateRequiredSkillConfiguration(spec, baseDir, func(paths []string, skipChild func(string) bool) (map[string]string, error) {
		var readErrors []error
		discovered, err := discoverSkillsWithReporter(paths, spec.Config.RequiredSkills, skipChild, readSkillDefinition, func(path string, err error) {
			var readErr *definitionReadError
			if errors.As(err, &readErr) {
				readErrors = append(readErrors, err)
				return
			}
			slog.Warn("skipping malformed definition during required-skill discovery; correct its frontmatter", "path", path)
		})
		return discovered, errors.Join(err, errors.Join(readErrors...))
	})
}

func validateRequiredSkillConfiguration(spec *models.EvalSpec, baseDir string, discover func([]string, func(string) bool) (map[string]string, error)) error {
	if len(spec.Config.RequiredSkills) == 0 || (spec.Scenario == "" && spec.Config.AllSkillsDisabled()) {
		return nil
	}
	if baseDir == "" {
		baseDir = "."
	}
	skillPaths := spec.Config.SkillPaths
	if spec.Scenario != "" {
		skillPaths = spec.Config.FilteredSkillPaths()
	}
	resolvedPaths := utils.ResolvePaths(skillPaths, baseDir)
	if len(resolvedPaths) == 0 {
		if spec.Scenario != "" {
			return fmt.Errorf("required_skills specified but no skill_directories remain enabled; configure a directory not excluded by disabled_skills")
		}
		return fmt.Errorf("required_skills specified but no skill_directories configured")
	}
	// The configured parent can remain enabled while an individual child is
	// disabled. Do not count that child toward a required-skill declaration.
	var skipChild func(string) bool
	if len(spec.Config.DisabledSkills) != 0 {
		disabled := make(map[string]bool, len(spec.Config.DisabledSkills))
		for _, name := range spec.Config.DisabledSkills {
			disabled[name] = true
			path := name
			if !filepath.IsAbs(path) {
				path = filepath.Join(baseDir, path)
			}
			disabled[filepath.Clean(path)] = true
		}
		skipChild = func(path string) bool {
			return disabled[path] || disabled[filepath.Base(path)]
		}
	}
	discoveredSkills, err := discover(resolvedPaths, skipChild)
	if err != nil {
		return fmt.Errorf("discovering skills: %w", err)
	}
	if err := validateRequiredSkills(spec.Config.RequiredSkills, discoveredSkills, resolvedPaths); err != nil {
		return fmt.Errorf("skill validation failed:\n%w", err)
	}
	return nil
}
