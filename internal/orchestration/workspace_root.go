package orchestration

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/utils"
)

// ValidateWorkspaceRootOverlap rejects overlap between workspace and fixture trees.
func ValidateWorkspaceRootOverlap(workspaceRoot, fixtureDir string) error {
	if workspaceRoot == "" {
		return nil
	}
	canonicalRoot, err := canonicalPlacementPath(workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolving workspace root: %w", err)
	}
	canonicalFixture, err := canonicalPlacementPath(fixtureDir)
	if err != nil {
		return fmt.Errorf("resolving fixture directory: %w", err)
	}
	differentVolumes, err := validateWorkspaceRootLexicalOverlap(canonicalRoot, canonicalFixture, workspaceRoot, fixtureDir)
	if err != nil {
		return err
	}
	overlaps, err := existingAncestorHasIdentity(canonicalRoot, canonicalFixture)
	if err != nil {
		return fmt.Errorf("comparing workspace root %q with fixture directory %q: %w", workspaceRoot, fixtureDir, err)
	}
	if overlaps {
		return fmt.Errorf("workspace root %q cannot be inside fixture directory %q", workspaceRoot, fixtureDir)
	}
	overlaps, err = existingAncestorHasIdentity(canonicalFixture, canonicalRoot)
	if err != nil {
		return fmt.Errorf("comparing fixture directory %q with workspace root %q: %w", fixtureDir, workspaceRoot, err)
	}
	if overlaps {
		return fmt.Errorf("fixture directory %q cannot be inside workspace root %q", fixtureDir, workspaceRoot)
	}
	if differentVolumes {
		return validateWorkspaceRootDifferentVolumeOverlap(canonicalRoot, canonicalFixture, workspaceRoot, fixtureDir)
	}
	return nil
}

// validateWorkspaceRootLexicalOverlap rejects paths placed under each other
// before either directory must exist. Different volumes require filesystem
// identity comparison because Windows extended-length paths use another volume spelling.
func validateWorkspaceRootLexicalOverlap(canonicalRoot, canonicalFixture, workspaceRoot, fixtureDir string) (bool, error) {
	rel, err := filepath.Rel(canonicalFixture, canonicalRoot)
	if err != nil {
		if !strings.EqualFold(filepath.VolumeName(canonicalFixture), filepath.VolumeName(canonicalRoot)) {
			return true, nil
		}
		return false, fmt.Errorf("comparing workspace root %q with fixture directory %q: %w", workspaceRoot, fixtureDir, err)
	}
	if rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, fmt.Errorf("workspace root %q cannot be inside fixture directory %q", workspaceRoot, fixtureDir)
	}
	revRel, err := filepath.Rel(canonicalRoot, canonicalFixture)
	if err != nil {
		return false, fmt.Errorf("comparing fixture directory %q with workspace root %q: %w", fixtureDir, workspaceRoot, err)
	}
	if revRel == "." || revRel != ".." && !strings.HasPrefix(revRel, ".."+string(filepath.Separator)) {
		return false, fmt.Errorf("fixture directory %q cannot be inside workspace root %q", fixtureDir, workspaceRoot)
	}
	return false, nil
}

// validateWorkspaceRootDifferentVolumeOverlap projects both missing tails onto
// the same existing ancestor after verifying that the ancestors identify one
// directory. This closes overlap gaps between ordinary and extended Windows
// paths when neither complete path exists yet.
func validateWorkspaceRootDifferentVolumeOverlap(canonicalRoot, canonicalFixture, workspaceRoot, fixtureDir string) error {
	rootBase, rootTail, err := deepestExistingAncestor(canonicalRoot)
	if err != nil {
		return fmt.Errorf("finding existing ancestor of workspace root %q: %w", workspaceRoot, err)
	}
	fixBase, fixTail, err := deepestExistingAncestor(canonicalFixture)
	if err != nil {
		return fmt.Errorf("finding existing ancestor of fixture directory %q: %w", fixtureDir, err)
	}
	rootInfo, err := os.Stat(rootBase)
	if err != nil {
		return err
	}
	fixInfo, err := os.Stat(fixBase)
	if err != nil {
		return err
	}
	if !os.SameFile(rootInfo, fixInfo) {
		return nil
	}
	projectedRoot := filepath.Join(append([]string{rootBase}, rootTail...)...)
	projectedFixture := filepath.Join(append([]string{rootBase}, fixTail...)...)
	_, err = validateWorkspaceRootLexicalOverlap(projectedRoot, projectedFixture, workspaceRoot, fixtureDir)
	return err
}

// deepestExistingAncestor splits a path into the closest directory that exists
// and the missing components below it in top-down order.
func deepestExistingAncestor(path string) (existing string, rel []string, err error) {
	current := path
	for {
		_, err = os.Stat(current)
		if err == nil {
			for left, right := 0, len(rel)-1; left < right; left, right = left+1, right-1 {
				rel[left], rel[right] = rel[right], rel[left]
			}
			return current, rel, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", nil, err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", nil, err
		}
		rel = append(rel, filepath.Base(current))
		current = parent
	}
}

// existingAncestorHasIdentity compares an existing path with every existing
// ancestor of candidate. This closes case-only aliases that filepath.Rel
// cannot recognize on case-insensitive filesystems.
func existingAncestorHasIdentity(candidate, ancestor string) (bool, error) {
	ancestorInfo, err := os.Stat(ancestor)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for current := candidate; ; current = filepath.Dir(current) {
		info, statErr := os.Stat(current)
		if statErr == nil && os.SameFile(info, ancestorInfo) {
			return true, nil
		}
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return false, statErr
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false, nil
		}
	}
}

// ValidateTaskWorkspacePlacements checks directories selected by tasks.
func ValidateTaskWorkspacePlacements(workspaceRoot, fixtureDir, specDir string, tasks []*models.TestCase) error {
	if workspaceRoot == "" {
		return nil
	}
	if err := ValidateWorkspaceRootOverlap(workspaceRoot, fixtureDir); err != nil {
		return err
	}
	for _, task := range tasks {
		if err := validateTaskWorkspacePlacement(workspaceRoot, specDir, task); err != nil {
			return err
		}
	}
	return ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot)
}

// ValidateWorkspaceRootRepositoryDiscoveryOverlap rejects workspaces beneath
// repository skill/agent roots visible while walking workspace ancestors.
func ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot string) error {
	if workspaceRoot == "" {
		return nil
	}
	roots, err := workspaceAncestorSkillAgentRoots(workspaceRoot)
	if err != nil {
		return fmt.Errorf("inspecting ancestor repository discovery roots: %w", err)
	}
	for _, root := range roots {
		if err := validateWorkspaceRootDiscoveryTreeOverlap(
			workspaceRoot,
			root,
			"repository discovery directory",
		); err != nil {
			return err
		}
	}
	return nil
}

// ValidateWorkspaceRootDiscoveryOverlap prevents generated task workspaces from
// becoming ambient skill or agent discovery inputs in later tasks.
func ValidateWorkspaceRootDiscoveryOverlap(
	workspaceRoot string,
	spec *models.EvalSpec,
	specDir string,
	tasks []*models.TestCase,
) error {
	if workspaceRoot == "" {
		return nil
	}
	if err := ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot); err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolving skill discovery working directory: %w", err)
	}
	checked := make(map[string]struct{})
	if len(tasks) == 0 {
		return validateWorkspaceRootTaskDiscoveryOverlap(workspaceRoot, cwd, spec, specDir, nil, checked)
	}
	for _, task := range tasks {
		if err := validateWorkspaceRootTaskDiscoveryOverlap(workspaceRoot, cwd, spec, specDir, task, checked); err != nil {
			return err
		}
	}
	return nil
}

// ValidateWorkspaceRootTriggerDiscoveryOverlap validates the source and
// spec-level discovery directories used by trigger requests without consulting
// the caller's working directory.
func ValidateWorkspaceRootTriggerDiscoveryOverlap(
	workspaceRoot string,
	spec *models.EvalSpec,
	specDir string,
) error {
	if workspaceRoot == "" {
		return nil
	}
	if err := ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot); err != nil {
		return err
	}
	if !spec.Config.AllSkillsDisabled() {
		if err := validateDiscoveryTreeOverlap(
			workspaceRoot,
			specDir,
			"trigger skill discovery source directory",
		); err != nil {
			return err
		}
		for _, skillDir := range utils.ResolvePaths(spec.Config.FilteredSkillPaths(), specDir) {
			if err := validateDiscoveryTreeOverlap(
				workspaceRoot,
				skillDir,
				"trigger skill discovery directory",
			); err != nil {
				return err
			}
		}
	}
	agentPaths, err := models.ResolveAgentPaths(spec.EffectiveAgentPaths(nil), specDir)
	if err != nil {
		return fmt.Errorf("resolving trigger agent discovery directories: %w", err)
	}
	for _, agentDir := range agentPaths {
		if err := validateDiscoveryTreeOverlap(
			workspaceRoot,
			agentDir,
			"trigger agent discovery directory",
		); err != nil {
			return err
		}
	}
	return nil
}

// validateWorkspaceRootTaskDiscoveryOverlap applies one task's exact override
// semantics for skill and agent discovery, deduplicating already-walked roots
// within a single batch validation call.
func validateWorkspaceRootTaskDiscoveryOverlap(
	workspaceRoot, cwd string,
	spec *models.EvalSpec,
	specDir string,
	task *models.TestCase,
	checked map[string]struct{},
) error {
	validateOnce := func(dir, description string) error {
		key := filepath.Clean(dir)
		if _, seen := checked[key]; seen {
			return nil
		}
		if err := validateDiscoveryTreeOverlap(workspaceRoot, dir, description); err != nil {
			return err
		}
		checked[key] = struct{}{}
		return nil
	}
	var taskSkillPaths []string
	var taskAgentPaths *models.AgentPathList
	if task != nil {
		taskSkillPaths = task.SkillPaths
		taskAgentPaths = task.AgentPaths
	}
	if !spec.SkillsDisabledForTask(taskSkillPaths) {
		if err := validateOnce(cwd, "skill discovery working directory"); err != nil {
			return err
		}
		effectiveSkills := spec.Config.FilteredSkillPaths()
		if task != nil && (len(task.SkillPaths) > 0 || spec.Scenario != "" && task.SkillPaths != nil) {
			effectiveSkills = task.SkillPaths
		}
		for _, skillDir := range utils.ResolvePaths(effectiveSkills, specDir) {
			if err := validateOnce(skillDir, "skill discovery directory"); err != nil {
				return err
			}
		}
	}
	agentPaths, err := models.ResolveAgentPaths(spec.EffectiveAgentPaths(taskAgentPaths), specDir)
	if err != nil {
		return fmt.Errorf("resolving agent discovery directories: %w", err)
	}
	for _, agentDir := range agentPaths {
		if err := validateOnce(agentDir, "agent discovery directory"); err != nil {
			return err
		}
	}
	return nil
}

// validateDiscoveryTreeOverlap adds discovery-specific context to the shared
// bidirectional path overlap check.
func validateDiscoveryTreeOverlap(workspaceRoot, discoveryDir, description string) error {
	if err := validateDiscoveryTreeOverlapDirect(workspaceRoot, discoveryDir, description); err != nil {
		return err
	}
	return validateDiscoveryTreeSymlinkOverlap(workspaceRoot, discoveryDir, description)
}

func validateDiscoveryTreeOverlapDirect(workspaceRoot, discoveryDir, description string) error {
	if err := ValidateWorkspaceRootOverlap(workspaceRoot, discoveryDir); err != nil {
		return fmt.Errorf("workspace root overlaps %s %q: %w", description, discoveryDir, err)
	}
	return nil
}

func validateWorkspaceRootDiscoveryTreeOverlap(
	workspaceRoot, discoveryRoot, description string,
) error {
	if err := validateWorkspaceInsideDiscoveryRoot(
		workspaceRoot,
		discoveryRoot,
		description,
	); err != nil {
		return err
	}
	return validateDiscoveryTreeSymlinkOverlap(workspaceRoot, discoveryRoot, description)
}

func validateWorkspaceInsideDiscoveryRoot(workspaceRoot, discoveryRoot, description string) error {
	canonicalRoot, err := canonicalPlacementPath(workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolving workspace root %q: %w", workspaceRoot, err)
	}
	canonicalDiscovery, err := canonicalPlacementPath(discoveryRoot)
	if err != nil {
		return fmt.Errorf("resolving %s %q: %w", description, discoveryRoot, err)
	}
	rel, err := filepath.Rel(canonicalDiscovery, canonicalRoot)
	if err != nil {
		return fmt.Errorf("comparing workspace root %q with %s %q: %w", workspaceRoot, description, discoveryRoot, err)
	}
	if rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("workspace root %q cannot be inside %s %q", workspaceRoot, description, discoveryRoot)
	}
	inside, err := existingAncestorHasIdentity(canonicalRoot, canonicalDiscovery)
	if err != nil {
		return fmt.Errorf("comparing workspace root %q with %s %q: %w", workspaceRoot, description, discoveryRoot, err)
	}
	if inside {
		return fmt.Errorf("workspace root %q cannot be inside %s %q", workspaceRoot, description, discoveryRoot)
	}
	return nil
}

// maxDiscoveryTreeEntries bounds alias traversal before an adversarial tree can
// make admission proportional to an unbounded generated workspace.
const maxDiscoveryTreeEntries = 100000

// discoverySymlinkValidator retains one admission traversal state so cycles and
// repeated aliases share an identity set and entry budget.
type discoverySymlinkValidator struct {
	workspaceRoot string
	root          string
	description   string
	visited       map[string]struct{}
	entries       int
}

// validateDiscoveryTreeSymlinkOverlap follows directory symlinks under a
// discovery root so aliases cannot hide a generated workspace from admission.
// Identity tracking keeps cycles bounded without treating unrelated external
// symlink targets as repository-local cache inputs.
func validateDiscoveryTreeSymlinkOverlap(workspaceRoot, discoveryDir, description string) error {
	info, err := os.Stat(discoveryDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking %s %q: %w", description, discoveryDir, err)
	}
	if !info.IsDir() {
		return nil
	}
	validator := discoverySymlinkValidator{
		workspaceRoot: workspaceRoot,
		root:          discoveryDir,
		description:   description,
		visited:       make(map[string]struct{}),
	}
	return validator.visit(discoveryDir, 0)
}

func (v *discoverySymlinkValidator) visit(path string, depth int) error {
	// A depth limit complements cycle identity tracking for pathological alias
	// chains whose resolution remains acyclic.
	if depth > 128 {
		return fmt.Errorf("%s %q exceeds maximum symlink traversal depth", v.description, v.root)
	}
	identityPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("resolving %s %q: %w", v.description, path, err)
	}
	info, err := os.Stat(identityPath)
	if err != nil {
		return fmt.Errorf("checking %s %q: %w", v.description, path, err)
	}
	identity := fmt.Sprintf("%d:%d:%s", info.ModTime().UnixNano(), info.Size(), identityPath)
	if _, ok := v.visited[identity]; ok {
		return nil
	}
	v.visited[identity] = struct{}{}
	children, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("reading %s %q: %w", v.description, path, err)
	}
	for _, child := range children {
		if err := v.visitChild(path, child, depth); err != nil {
			return err
		}
	}
	return nil
}

func (v *discoverySymlinkValidator) visitChild(path string, child fs.DirEntry, depth int) error {
	v.entries++
	if v.entries > maxDiscoveryTreeEntries {
		return fmt.Errorf("%s %q exceeds maximum entry count", v.description, v.root)
	}
	childPath := filepath.Join(path, child.Name())
	childInfo, err := os.Stat(childPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s contains dangling symlink %q", v.description, childPath)
	}
	if err != nil {
		return fmt.Errorf("checking %s entry %q: %w", v.description, childPath, err)
	}
	if !childInfo.IsDir() {
		return nil
	}
	if child.Type()&os.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(childPath)
		if err != nil {
			return fmt.Errorf("resolving %s symlink %q: %w", v.description, childPath, err)
		}
		if err := validateDiscoveryTreeOverlapDirect(
			v.workspaceRoot,
			target,
			v.description+" symlink",
		); err != nil {
			return err
		}
	}
	return v.visit(childPath, depth+1)
}

func validateTaskWorkspacePlacement(workspaceRoot, specDir string, task *models.TestCase) error {
	if task.ContextRoot != "" {
		fixtureDir := task.ContextRoot
		if !filepath.IsAbs(fixtureDir) {
			abs, err := filepath.Abs(fixtureDir)
			if err != nil {
				return fmt.Errorf("resolving task context directory %q: %w", fixtureDir, err)
			}
			fixtureDir = abs
		}
		if err := ValidateWorkspaceRootOverlap(workspaceRoot, fixtureDir); err != nil {
			return err
		}
	}
	fixture, ok := task.Stimulus.Metadata["fixture"].(string)
	if !ok {
		return nil
	}
	_, path, err := resolveContextFixturePath(specDir, fixture)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		return nil
	}
	return ValidateWorkspaceRootOverlap(workspaceRoot, path)
}

func canonicalPlacementPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	existing, rest := abs, ""
	for {
		if resolved, err := filepath.EvalSymlinks(existing); err == nil {
			return filepath.Join(resolved, rest), nil
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
}
