package orchestration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/models"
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
	return nil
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
