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

// pathsHaveDistinctVolumes identifies paths that cannot overlap because their
// non-empty Windows volume identifiers differ.
func pathsHaveDistinctVolumes(first, second string) bool {
	return pathVolumesAreDistinct(filepath.VolumeName(first), filepath.VolumeName(second))
}

// pathVolumesAreDistinct keeps the volume comparison independent from the
// host path parser so Windows volume semantics can be unit tested everywhere.
func pathVolumesAreDistinct(first, second string) bool {
	return first != "" && second != "" && !strings.EqualFold(first, second)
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
	return validateTaskWorkspacePlacements(workspaceRoot, fixtureDir, specDir, tasks, true)
}

func validateTaskWorkspacePlacements(
	workspaceRoot, fixtureDir, specDir string,
	tasks []*models.TestCase,
	validateRepositoryDiscovery bool,
) error {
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
	if validateRepositoryDiscovery {
		return ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot)
	}
	return nil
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
	return validateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks, true)
}

func validateWorkspaceRootDiscoveryOverlap(
	workspaceRoot string,
	spec *models.EvalSpec,
	specDir string,
	tasks []*models.TestCase,
	validateRepositoryDiscovery bool,
) error {
	if workspaceRoot == "" {
		return nil
	}
	if validateRepositoryDiscovery {
		if err := ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot); err != nil {
			return err
		}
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
	return validateWorkspaceRootTriggerDiscoveryOverlap(workspaceRoot, spec, specDir, true)
}

func validateWorkspaceRootTriggerDiscoveryOverlap(
	workspaceRoot string,
	spec *models.EvalSpec,
	specDir string,
	validateRepositoryDiscovery bool,
) error {
	if workspaceRoot == "" {
		return nil
	}
	if validateRepositoryDiscovery {
		if err := ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot); err != nil {
			return err
		}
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
		taskSkillPaths = models.NormalizeSkillPaths(task.SkillPaths)
		taskAgentPaths = task.AgentPaths
	}
	if !spec.SkillsDisabledForTask(taskSkillPaths) {
		cwdKey := "cwd\x00" + filepath.Clean(cwd)
		if _, seen := checked[cwdKey]; !seen {
			if err := validateSkillWorkingDirectoryOverlap(workspaceRoot, cwd); err != nil {
				return err
			}
			checked[cwdKey] = struct{}{}
		}
		effectiveSkills, _ := spec.EffectiveSkillPathsForTask(taskSkillPaths)
		for _, skillDir := range utils.ResolvePaths(effectiveSkills, specDir) {
			if err := validateOnce(skillDir, "skill discovery directory"); err != nil {
				return err
			}
		}
		// The eval directory is the fallback root for the target definition.
		// Only it and its immediate children are read, so a workspace root
		// at either level, or an immediate child aliasing it, is rejected;
		// deeper roots are never read.
		if specDir != "" {
			if err := validateWorkspaceRootIsNotEvalDir(workspaceRoot, specDir); err != nil {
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

func validateWorkspaceRootIsNotEvalDir(workspaceRoot, specDir string) error {
	const description = "eval definition discovery directory"
	canonicalRoot, err := canonicalPlacementPath(workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolving workspace root %q: %w", workspaceRoot, err)
	}
	canonicalEval, err := canonicalPlacementPath(specDir)
	if err != nil {
		return fmt.Errorf("resolving %s %q: %w", description, specDir, err)
	}
	// Discovery reads the eval directory and its immediate children, so a
	// workspace root at either level can supply the target definition.
	for _, candidate := range []string{canonicalRoot, filepath.Dir(canonicalRoot)} {
		if samePlacementDirectory(candidate, canonicalEval) {
			return fmt.Errorf("workspace root %q cannot be or be directly inside the %s %q", workspaceRoot, description, specDir)
		}
	}
	// A root containing the eval directory lets task writes replace its definitions.
	rel, relErr := filepath.Rel(canonicalRoot, canonicalEval)
	contains := relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	if !contains {
		if contains, err = existingAncestorHasIdentity(canonicalEval, canonicalRoot); err != nil {
			return fmt.Errorf("comparing %s %q with workspace root %q: %w", description, specDir, workspaceRoot, err)
		}
	}
	if contains {
		return fmt.Errorf("workspace root %q cannot contain the %s %q", workspaceRoot, description, specDir)
	}
	return validateImmediateDiscoveryAliases(workspaceRoot, canonicalEval, description)
}

func samePlacementDirectory(a, b string) bool {
	if !pathsHaveDistinctVolumes(a, b) && a == b {
		return true
	}
	aInfo, aErr := os.Stat(a)
	bInfo, bErr := os.Stat(b)
	return aErr == nil && bErr == nil && os.SameFile(aInfo, bInfo)
}

// validateSkillWorkingDirectoryOverlap matches the SDK's use of cwd as one
// skill-discovery input without recursively treating every unrelated child as
// discovery content. Direct overlap is always invalid; only conventional roots
// and immediate directory aliases can expose additional skill locations.
func validateSkillWorkingDirectoryOverlap(workspaceRoot, cwd string) error {
	if err := validateDiscoveryTreeOverlapDirect(
		workspaceRoot,
		cwd,
		"skill discovery working directory",
	); err != nil {
		return err
	}
	for _, rel := range []string{
		filepath.Join(".github", "skills"),
		filepath.Join(".copilot", "skills"),
		filepath.Join(".claude", "skills"),
		filepath.Join(".agents", "skills"),
	} {
		root := filepath.Join(cwd, rel)
		if err := validateDiscoveryTreeOverlap(
			workspaceRoot,
			root,
			"conventional skill discovery directory",
		); err != nil {
			return err
		}
	}
	return validateImmediateDiscoveryAliases(workspaceRoot, cwd, "skill discovery working directory")
}

// validateImmediateDiscoveryAliases rejects a symlinked immediate child of a
// one-level discovery root that resolves into or over the workspace root.
func validateImmediateDiscoveryAliases(workspaceRoot, dir, description string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing %s %q: %w", description, dir, err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("checking immediate skill discovery entry %q: %w", entry.Name(), err)
		}
		entryPath := filepath.Join(dir, entry.Name())
		if info.IsDir() {
			if err := validateDefinitionFileAliases(workspaceRoot, entryPath); err != nil {
				return err
			}
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		info, err = os.Stat(entryPath)
		if errors.Is(err, os.ErrNotExist) {
			validator := discoverySymlinkValidator{
				workspaceRoot: workspaceRoot,
				description:   "immediate skill discovery alias",
			}
			if err := validator.validateDanglingSymlink(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("checking immediate skill discovery alias %q: %w", entry.Name(), err)
		}
		if !info.IsDir() {
			if err := validateDefinitionFileAlias(workspaceRoot, entryPath); err != nil {
				return err
			}
			continue
		}
		if err := validateDiscoveryTreeOverlapDirect(
			workspaceRoot,
			entryPath,
			"immediate skill discovery alias",
		); err != nil {
			return err
		}
		if err := validateDefinitionFileAliases(workspaceRoot, entryPath); err != nil {
			return err
		}
	}
	return nil
}

// validateDefinitionFileAliases checks the SKILL.md and .agent.md symlinks that
// definition discovery reads directly inside dir.
func validateDefinitionFileAliases(workspaceRoot, dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		// Discovery cannot list such a directory either.
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing skill discovery entry %q: %w", dir, err)
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		if err := validateDefinitionFileAlias(workspaceRoot, filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// validateDefinitionFileAlias rejects a definition-file symlink whose live or
// future target lies in or over the workspace root. Names match
// case-insensitively because Windows discovery opens SKILL.md that way.
func validateDefinitionFileAlias(workspaceRoot, path string) error {
	name := strings.ToLower(filepath.Base(path))
	if name != "skill.md" && !strings.HasSuffix(name, ".agent.md") {
		return nil
	}
	target, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		validator := discoverySymlinkValidator{workspaceRoot: workspaceRoot, description: "skill definition"}
		return validator.validateDanglingSymlink(path)
	}
	if err != nil {
		return fmt.Errorf("resolving skill definition symlink %q: %w", path, err)
	}
	return validateDiscoveryTreeOverlapDirect(workspaceRoot, target, "skill definition symlink")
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
	differentVolumes := pathsHaveDistinctVolumes(canonicalRoot, canonicalDiscovery)
	if !differentVolumes {
		rel, err := filepath.Rel(canonicalDiscovery, canonicalRoot)
		if err != nil {
			return fmt.Errorf("comparing workspace root %q with %s %q: %w", workspaceRoot, description, discoveryRoot, err)
		}
		if rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("workspace root %q cannot be inside %s %q", workspaceRoot, description, discoveryRoot)
		}
	}
	inside, err := existingAncestorHasIdentity(canonicalRoot, canonicalDiscovery)
	if err != nil {
		return fmt.Errorf("comparing workspace root %q with %s %q: %w", workspaceRoot, description, discoveryRoot, err)
	}
	if inside {
		return fmt.Errorf("workspace root %q cannot be inside %s %q", workspaceRoot, description, discoveryRoot)
	}
	if differentVolumes {
		return validateWorkspaceInsideDiscoveryRootDifferentVolume(
			canonicalRoot,
			canonicalDiscovery,
			workspaceRoot,
			discoveryRoot,
			description,
		)
	}
	return nil
}

// validateWorkspaceInsideDiscoveryRootDifferentVolume projects missing tails
// onto a shared existing ancestor so differently spelled Windows volumes
// (such as ordinary and extended-length paths) still catch workspace overlap.
func validateWorkspaceInsideDiscoveryRootDifferentVolume(
	canonicalRoot, canonicalDiscovery, workspaceRoot, discoveryRoot, description string,
) error {
	rootBase, rootTail, err := deepestExistingAncestor(canonicalRoot)
	if err != nil {
		return fmt.Errorf("finding existing ancestor of workspace root %q: %w", workspaceRoot, err)
	}
	discoveryBase, discoveryTail, err := deepestExistingAncestor(canonicalDiscovery)
	if err != nil {
		return fmt.Errorf("finding existing ancestor of %s %q: %w", description, discoveryRoot, err)
	}
	rootInfo, err := os.Stat(rootBase)
	if err != nil {
		return err
	}
	discoveryInfo, err := os.Stat(discoveryBase)
	if err != nil {
		return err
	}
	if !os.SameFile(rootInfo, discoveryInfo) {
		return nil
	}
	projectedRoot := filepath.Join(append([]string{rootBase}, rootTail...)...)
	projectedDiscovery := filepath.Join(append([]string{rootBase}, discoveryTail...)...)
	rel, err := filepath.Rel(projectedDiscovery, projectedRoot)
	if err != nil {
		return fmt.Errorf("comparing workspace root %q with %s %q: %w", workspaceRoot, description, discoveryRoot, err)
	}
	if rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("workspace root %q cannot be inside %s %q", workspaceRoot, description, discoveryRoot)
	}
	return nil
}

// maxDiscoveryAliasExpansions bounds symlinked directory traversal while
// leaving ordinary checkout size unconstrained.
const maxDiscoveryAliasExpansions = 100000

// discoverySymlinkValidator retains one admission traversal state so cycles and
// repeated aliases share an identity set and entry budget.
type discoverySymlinkValidator struct {
	workspaceRoot string
	root          string
	description   string
	visited       map[string]struct{}
	aliases       int
	aliasLimit    int
}

// validateDiscoveryTreeSymlinkOverlap follows directory symlinks under a
// discovery root so aliases cannot hide a generated workspace from admission.
// Identity tracking keeps cycles bounded without treating unrelated external
// symlink targets as repository-local cache inputs.
func validateDiscoveryTreeSymlinkOverlap(workspaceRoot, discoveryDir, description string) error {
	validator := discoverySymlinkValidator{
		workspaceRoot: workspaceRoot,
		root:          discoveryDir,
		description:   description,
		visited:       make(map[string]struct{}),
		aliasLimit:    maxDiscoveryAliasExpansions,
	}
	info, err := os.Stat(discoveryDir)
	if errors.Is(err, os.ErrNotExist) {
		// A dangling symlink at the discovery root itself still becomes live if
		// workspace allocation creates its target.
		if lstatInfo, lstatErr := os.Lstat(discoveryDir); lstatErr == nil && lstatInfo.Mode()&os.ModeSymlink != 0 {
			return validator.validateDanglingSymlink(discoveryDir)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking %s %q: %w", description, discoveryDir, err)
	}
	if !info.IsDir() {
		return nil
	}
	return validator.visit(discoveryDir, 0)
}

func (v *discoverySymlinkValidator) visit(path string, aliasDepth int) error {
	// A depth limit complements cycle identity tracking for pathological alias
	// chains whose resolution remains acyclic.
	if aliasDepth > 128 {
		return fmt.Errorf("%s %q exceeds maximum symlink traversal depth", v.description, v.root)
	}
	identityPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("resolving %s %q: %w", v.description, path, err)
	}
	identity := filepath.Clean(identityPath)
	if _, ok := v.visited[identity]; ok {
		return nil
	}
	v.visited[identity] = struct{}{}
	children, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("reading %s %q: %w", v.description, path, err)
	}
	for _, child := range children {
		if err := v.visitChild(path, child, aliasDepth); err != nil {
			return err
		}
	}
	return nil
}

func (v *discoverySymlinkValidator) visitChild(path string, child fs.DirEntry, depth int) error {
	childPath := filepath.Join(path, child.Name())
	childType := child.Type()
	isLink := childType&os.ModeSymlink != 0
	isDir := childType.IsDir()
	if !isLink && !isDir {
		// ReadDir already classified ordinary files. Only directory candidates
		// and symlinks need a filesystem identity lookup.
		return nil
	}
	if isLink {
		childInfo, err := os.Stat(childPath)
		if errors.Is(err, os.ErrNotExist) {
			return v.validateDanglingSymlink(childPath)
		}
		if err != nil {
			return fmt.Errorf("checking %s entry %q: %w", v.description, childPath, err)
		}
		if !childInfo.IsDir() {
			return nil
		}
	}
	// Repository-local skill discovery skips these dependency and VCS trees.
	// A configured root inside one of them is still inspected as the root itself.
	switch child.Name() {
	case ".git", "node_modules", "vendor":
		return nil
	}
	nextDepth := depth
	if isLink {
		target, err := filepath.EvalSymlinks(childPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("resolving %s symlink %q: %w", v.description, childPath, err)
		}
		if err := validateDiscoveryTreeOverlapDirect(
			v.workspaceRoot,
			target,
			v.description+" symlink",
		); err != nil {
			return err
		}
		v.aliases++
		nextDepth++
		if v.aliases > v.aliasLimit {
			return fmt.Errorf("%s %q exceeds maximum symlink alias expansions", v.description, v.root)
		}
	}
	return v.visit(childPath, nextDepth)
}

// validateDanglingSymlink prevents a future target from overlapping a
// workspace root that admission allows and execution later creates.
func (v *discoverySymlinkValidator) validateDanglingSymlink(linkPath string) error {
	current := filepath.Clean(linkPath)
	seen := make(map[string]struct{})
	for hop := 0; hop <= 128; hop++ {
		if _, cycle := seen[current]; cycle {
			return nil
		}
		seen[current] = struct{}{}
		target, err := os.Readlink(current)
		if err != nil {
			return fmt.Errorf("reading %s symlink %q: %w", v.description, current, err)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(current), target)
		}
		next := filepath.Clean(target)
		info, lstatErr := os.Lstat(next)
		if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			current = next
			continue
		}
		canonicalTarget, err := canonicalPlacementPath(next)
		if err != nil {
			return fmt.Errorf("resolving %s symlink %q: %w", v.description, linkPath, err)
		}
		return validateDiscoveryTreeOverlapDirect(
			v.workspaceRoot,
			canonicalTarget,
			v.description+" symlink",
		)
	}
	return fmt.Errorf("%s %q exceeds maximum symlink traversal depth", v.description, v.root)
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
