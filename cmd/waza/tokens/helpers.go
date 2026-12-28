package tokens

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/checks"
	"github.com/microsoft/waza/internal/projectconfig"
	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/workspace"
)

// FileResult holds token count results for a single file.
type FileResult struct {
	Path       string
	Tokens     int
	Characters int
	Lines      int
}

// nowISO returns the current time in ISO 8601 format.
func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

var excludedDirs = map[string]bool{
	"node_modules": true,
	".git":         true,
	"dist":         true,
	"coverage":     true,
}

// findMarkdownFiles takes a user-provided path (file or directory) and
// returns a list of markdown file paths. If paths is empty, scans rootDir.
func findMarkdownFiles(paths []string, rootDir string) ([]string, error) {
	statBoundary := boundaryPathArg
	if len(paths) == 0 {
		statBoundary = 0
		paths = []string{rootDir}
	}

	var result []string
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(rootDir, p)
		}

		info, err := os.Stat(p)
		if err != nil {
			return nil, &tokensInputError{err: fmt.Errorf("stat %q: %w", p, err), boundary: statBoundary}
		}

		if !info.IsDir() {
			result = append(result, p)
			continue
		}

		err = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && excludedDirs[d.Name()] {
				return filepath.SkipDir
			}
			if !d.IsDir() {
				switch strings.ToLower(filepath.Ext(d.Name())) {
				case ".md", ".mdx":
					result = append(result, path)
				}
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walking %q: %w", p, err)
		}
	}

	return result, nil
}

// resolveSkillArg resolves a first argument that does not look like a path.
// A skill with that name takes precedence and its directory is returned.
// When no such skill exists but the argument names an existing file or
// directory relative to rootDir, isPath is true and the caller should treat
// the arguments as paths. Otherwise the skill lookup error is returned.
func resolveSkillArg(rootDir, arg string, opts ...workspace.DetectOption) (skillDir string, isPath bool, err error) {
	ctx, err := workspace.DetectContext(rootDir, opts...)
	if err != nil {
		return "", false, fmt.Errorf("detecting workspace: %w", err)
	}
	si, findErr := workspace.FindSkill(ctx, arg)
	if findErr == nil {
		return si.Dir, false, nil
	}
	if _, statErr := os.Stat(filepath.Join(rootDir, arg)); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", false, findErr
		}
		return "", false, fmt.Errorf("inspecting %q: %w", arg, statErr)
	}
	return "", true, nil
}

// loadProjectConfig loads .waza.yaml from dir upward. A file that cannot be
// parsed or validated is marked as tokens_config_invalid, never skipped.
func loadProjectConfig(dir string) (*projectconfig.ProjectConfig, error) {
	cfg, err := projectconfig.Load(dir)
	if loadErr := new(projectconfig.LoadError); errors.As(err, &loadErr) {
		return nil, &configInvalidError{err: err}
	}
	return cfg, err
}

// tokensWorkspace returns the working directory and the workspace
// DetectOptions from its .waza.yaml.
func tokensWorkspace() (string, []workspace.DetectOption, error) {
	rootDir, err := os.Getwd()
	if err != nil {
		return "", nil, fmt.Errorf("getting current directory: %w", err)
	}
	opts, err := ConfigDetectOptions(rootDir)
	return rootDir, opts, err
}

// ConfigDetectOptions loads .waza.yaml from dir upward and returns workspace
// DetectOptions derived from the configured paths, or the load error.
func ConfigDetectOptions(dir string) ([]workspace.DetectOption, error) {
	cfg, err := loadProjectConfig(dir)
	if err != nil {
		return nil, err
	}
	return []workspace.DetectOption{
		workspace.WithSkillsDir(cfg.Paths.Skills),
		workspace.WithEvalsDir(cfg.Paths.Evals),
		workspace.WithEvalFile(cfg.Files.EvalFile),
	}, nil
}

// resolveLimitsConfig returns a TokenLimitsConfig using .waza.yaml as the
// primary source and a flag indicating whether the deprecated .token-limits.json
// was used as fallback. When usedLegacy is true the caller should emit a
// deprecation warning. Falls back to built-in defaults (via Check()) when
// neither source provides limits.
//
// Priority:
//  1. .waza.yaml tokens.limits (primary)
//  2. .token-limits.json (deprecated; migrate to .waza.yaml)
//  3. Built-in defaults
func resolveLimitsConfig(skillDir string) (cfg checks.TokenLimitsConfig, usedLegacy bool, err error) {
	// Primary: .waza.yaml tokens.limits
	pcfg, err := loadProjectConfig(skillDir)
	if err != nil {
		return checks.TokenLimitsConfig{}, false, err
	}
	if hasConfiguredTokenLimits(pcfg.Tokens.Limits) {
		defaults := pcfg.Tokens.Limits.Defaults
		if defaults == nil {
			defaults = make(map[string]int)
		}
		overrides := pcfg.Tokens.Limits.Overrides
		if overrides == nil {
			overrides = make(map[string]int)
		}
		return checks.TokenLimitsConfig{
			Defaults:  defaults,
			Overrides: overrides,
		}, false, nil
	}

	// Legacy fallback: .token-limits.json — let Check() load it.
	if _, statErr := os.Stat(filepath.Join(skillDir, ".token-limits.json")); statErr == nil {
		return checks.TokenLimitsConfig{}, true, nil
	}

	// Neither source has limits — Check() will apply built-in defaults.
	return checks.TokenLimitsConfig{}, false, nil
}

// skillLimits resolves the token limits for rootDir and checks its files,
// warning on errW when the deprecated .token-limits.json supplies the limits.
func skillLimits(rootDir string, paths []string, workspaceRelPrefix string, errW io.Writer) (*checks.TokenLimitsData, error) {
	cfg, usedLegacy, err := resolveLimitsConfig(rootDir)
	// Only a .waza.yaml load fails here, already coded tokens_config_invalid;
	// .token-limits.json is parsed by checker.Limits below and wrapped there.
	if err != nil {
		return nil, err
	}
	if usedLegacy {
		_, _ = fmt.Fprintf(errW, "⚠️  Using legacy .token-limits.json — consider moving limits to .waza.yaml\n")
	}
	checker := &checks.TokenLimitsChecker{
		Config:             cfg,
		Paths:              paths,
		WorkspaceRelPrefix: workspaceRelPrefix,
	}
	data, err := checker.Limits(skill.Skill{Path: filepath.Join(rootDir, "SKILL.md")})
	if err != nil {
		return nil, limitsInputError(err, len(paths) > 0)
	}
	return data, nil
}

// limitsInputError marks a token limits check failure with the boundary it
// belongs to: the limits load, a path argument stat, or a file read. A stat
// of the scanned root, a walk or an unreadable limits file stays unmarked.
func limitsInputError(err error, hasPaths bool) error {
	var fileErr *checks.TokenLimitsFileError
	switch {
	case errors.Is(err, checks.ErrInvalidLimitsConfig):
		return &tokensInputError{err: err, boundary: boundaryLimits}
	case !errors.As(err, &fileErr):
		return err
	case !fileErr.Stat:
		return &tokensInputError{err: err, boundary: boundaryFileRead}
	case hasPaths:
		return &tokensInputError{err: err, boundary: boundaryPathArg}
	}
	return err
}

// hasConfiguredTokenLimits reports whether the user declared a token limits
// section in .waza.yaml. A non-nil pointer means the section is present and
// authoritative — even if both maps are empty (e.g. `tokens.limits: {}`).
// This prevents fallback to the deprecated .token-limits.json.
func hasConfiguredTokenLimits(limits *projectconfig.TokenLimitsConfig) bool {
	return limits != nil
}

// computeWorkspaceRelPrefix returns the forward-slash-separated path from
// workspaceRoot to skillDir, or "" when they are the same or the relation
// cannot be computed.
func computeWorkspaceRelPrefix(workspaceRoot, skillDir string) string {
	if workspaceRoot == "" || skillDir == "" || workspaceRoot == skillDir {
		return ""
	}
	rel, err := filepath.Rel(workspaceRoot, skillDir)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}
