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
	return validateRequiredSkillConfigurationForSkillFiles(spec, baseDir, false)
}

// ValidateRequiredSkillConfigurationForSkillFiles admits only SKILL.md-backed
// directories, matching exporters that do not stage .agent.md definitions.
func ValidateRequiredSkillConfigurationForSkillFiles(spec *models.EvalSpec, baseDir string) error {
	return validateRequiredSkillConfigurationForSkillFiles(spec, baseDir, true)
}

func validateRequiredSkillConfigurationForSkillFiles(spec *models.EvalSpec, baseDir string, skillFilesOnly bool) error {
	return validateRequiredSkillConfiguration(spec, baseDir, func(paths []string, skipChild func(string) bool) (map[string]string, error) {
		var readErrors []error
		discovered, err := discoverSkillsWithReporterOptions(paths, skipChild, readSkillDefinition, func(path string, err error) {
			var readErr *definitionReadError
			if errors.As(err, &readErr) {
				readErrors = append(readErrors, err)
				return
			}
			slog.Warn("skipping malformed definition during required-skill discovery; correct its frontmatter", "path", path)
		}, skillFilesOnly)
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
	discoveredSkills, err := discover(resolvedPaths, disabledSkillChildren(spec, baseDir))
	if err != nil {
		return fmt.Errorf("discovering skills: %w", err)
	}
	if err := validateRequiredSkills(spec.Config.RequiredSkills, discoveredSkills, resolvedPaths); err != nil {
		return fmt.Errorf("skill validation failed:\n%w", err)
	}
	return nil
}

func disabledSkillChildren(spec *models.EvalSpec, baseDir string) func(string) bool {
	if spec.Scenario == "" || len(spec.Config.DisabledSkills) == 0 {
		return nil
	}
	disabled := make(map[string]bool, len(spec.Config.DisabledSkills)*2)
	for _, name := range spec.Config.DisabledSkills {
		disabled[name] = true
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(baseDir, path)
		}
		disabled[filepath.Clean(path)] = true
	}
	return func(path string) bool {
		return disabled[filepath.Clean(path)] || disabled[filepath.Base(path)]
	}
}
