package orchestration

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
)

func taskUsesDynamicCopilotModel(spec *models.EvalSpec, tc *models.TestCase) bool {
	if spec.Config.EngineType != "copilot-sdk" {
		return false
	}
	if execution.IsDynamicCopilotModel(spec.Config.ModelID) {
		return true
	}
	if responder := tc.Stimulus.Responder; responder != nil && responder.Model != "" {
		return execution.IsDynamicCopilotModel(responder.Model)
	}
	return false
}

func taskRequiresFreshEvidenceOrModel(spec *models.EvalSpec, tc *models.TestCase) bool {
	return models.UsesJudgeEvidence(spec.Graders, tc) || taskUsesDynamicCopilotModel(spec, tc)
}

// taskCacheKey fingerprints the declarations and the consumed input bytes of
// one ordinary task. An error means the task must not use the cache.
func (r *EvalRunner) taskCacheKey(spec *models.EvalSpec, tc *models.TestCase) (string, error) {
	inputs, err := r.consumedCacheInputs(tc)
	if err != nil {
		return "", err
	}
	fixtureDir := r.cfg.FixtureDir()
	if tc.ContextRoot != "" {
		fixtureDir = tc.ContextRoot
	}
	return cache.CacheKeyWithInputs(spec, tc, fixtureDir, r.cfg.SpecDir(), inputs)
}

// consumedCacheInputs reuses the request loaders and skill resolver so the key
// covers the same bytes request construction reads.
func (r *EvalRunner) consumedCacheInputs(tc *models.TestCase) (*cache.ConsumedInputs, error) {
	inputs := &cache.ConsumedInputs{CustomWorkspaceRoot: r.cfg.WorkspaceRoot() != ""}
	if root := r.cfg.WorkspaceRoot(); root != "" {
		ancestorInstructions, err := loadWorkspaceAncestorInstructions(root)
		if err != nil {
			return nil, err
		}
		inputs.Files = append(inputs.Files, ancestorInstructions...)
	}
	fixtures, err := r.loadContextFixtureResources(tc)
	if err != nil {
		return nil, err
	}
	for _, f := range fixtures {
		inputs.Files = append(inputs.Files, cache.ConsumedFile{Role: "context_fixture", Path: f.Path, Content: f.Content})
	}
	instructions, _, err := r.loadInstructionFiles(tc)
	if err != nil {
		return nil, err
	}
	for _, f := range instructions {
		inputs.Files = append(inputs.Files, cache.ConsumedFile{Role: "instruction", Path: f.Path, Content: f.Content})
	}

	spec := r.cfg.Spec()
	if spec.SkillsDisabledForTask(tc.SkillPaths) {
		return inputs, nil
	}
	skillPaths := r.taskSkillPaths(tc)
	inputs.SkillDirs = append([]string{}, skillPaths...)
	inputs.ExcludePaths = r.runOutputPaths()
	inputs.ExcludeEntries = r.cache.RunOutputs()
	// The engine also discovers the target skill or agent in the working
	// directory, which is too broad to hash as a whole tree.
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("resolving skill working directory: %w", err)
	}
	definition, err := execution.ResolveSkillDefinitionPath(append([]string{cwd}, skillPaths...), spec.SkillName)
	if err != nil {
		return nil, err
	}
	if definition != "" {
		content, err := os.ReadFile(definition)
		if err != nil {
			return nil, fmt.Errorf("reading skill definition %q: %w", definition, err)
		}
		// The absolute directory is injected into the system message.
		absDefinition, err := filepath.Abs(definition)
		if err != nil {
			return nil, fmt.Errorf("resolving skill definition %q: %w", definition, err)
		}
		inputs.Files = append(inputs.Files, cache.ConsumedFile{Role: "skill_definition", Path: absDefinition, Content: content})
		if dir := filepath.Dir(absDefinition); !withinAny(dir, skillPaths) {
			inputs.SkillDirs = append(inputs.SkillDirs, dir)
		}
	}
	return inputs, nil
}

// loadWorkspaceAncestorInstructions fingerprints the instruction files an
// agent can discover by walking from a custom workspace toward the filesystem root.
func loadWorkspaceAncestorInstructions(workspaceRoot string) ([]cache.ConsumedFile, error) {
	canonicalRoot, err := canonicalPlacementPath(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving workspace root for ancestor instructions: %w", err)
	}

	candidates := []string{
		"AGENTS.md",
		"CLAUDE.md",
		"GEMINI.md",
		filepath.Join(".github", "copilot-instructions.md"),
		filepath.Join(".copilot", "instructions.md"),
	}
	instructionDirs := []string{
		filepath.Join(".github", "instructions"),
		filepath.Join(".copilot", "instructions"),
	}

	var inputs []cache.ConsumedFile
	groupIndex := 0
	for dir := canonicalRoot; ; {
		info, statErr := os.Stat(dir)
		switch {
		case statErr == nil && info.IsDir():
			var ancestorInputs []cache.ConsumedFile
			if err := appendWorkspaceAncestorFiles(dir, groupIndex, candidates, &ancestorInputs); err != nil {
				return nil, err
			}
			if err := appendWorkspaceAncestorDirectories(dir, groupIndex, instructionDirs, &ancestorInputs); err != nil {
				return nil, err
			}
			if len(ancestorInputs) > 0 {
				inputs = append(inputs, ancestorInputs...)
				groupIndex++
			}
		case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
			return nil, fmt.Errorf("checking workspace ancestor %q: %w", dir, statErr)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return inputs, nil
}

// appendWorkspaceAncestorFiles adds fixed instruction filenames from one
// effective ancestor while preserving the agent discovery order.
func appendWorkspaceAncestorFiles(ancestor string, groupIndex int, candidates []string, inputs *[]cache.ConsumedFile) error {
	for _, candidate := range candidates {
		path := filepath.Join(ancestor, candidate)
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) || err == nil && info.IsDir() {
			continue
		}
		if err != nil {
			return fmt.Errorf("checking workspace ancestor instruction %q: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("workspace ancestor instruction %q is not a regular file", path)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading workspace ancestor instruction %q: %w", path, err)
		}
		*inputs = append(*inputs, cache.ConsumedFile{
			Role:    "workspace_ancestor_instruction",
			Path:    fmt.Sprintf("ancestor-%d/%s", groupIndex, filepath.ToSlash(candidate)),
			Content: content,
		})
	}
	return nil
}

// appendWorkspaceAncestorDirectories adds scoped instructions from one
// ancestor without following directory symlinks during traversal.
func appendWorkspaceAncestorDirectories(ancestor string, groupIndex int, instructionDirs []string, inputs *[]cache.ConsumedFile) error {
	for _, instructionDir := range instructionDirs {
		path := filepath.Join(ancestor, instructionDir)
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("checking workspace ancestor instruction directory %q: %w", path, err)
		}
		if !info.IsDir() {
			continue
		}
		walkRoot, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("resolving workspace ancestor instruction directory %q: %w", path, err)
		}
		err = filepath.WalkDir(walkRoot, func(entryPath string, entry fs.DirEntry, walkErr error) error {
			return appendWorkspaceInstructionEntry(
				walkRoot,
				instructionDir,
				entryPath,
				entry,
				groupIndex,
				walkErr,
				inputs,
			)
		})
		if err != nil {
			return fmt.Errorf("walking workspace ancestor instruction directory %q: %w", path, err)
		}
	}
	return nil
}

// appendWorkspaceInstructionEntry records one regular scoped instruction file;
// symbolic links to regular files are admitted through os.Stat.
func appendWorkspaceInstructionEntry(walkRoot, instructionDir, entryPath string, entry fs.DirEntry, groupIndex int, walkErr error, inputs *[]cache.ConsumedFile) error {
	if walkErr != nil {
		return walkErr
	}
	if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".instructions.md") {
		return nil
	}
	info, err := os.Stat(entryPath)
	if err != nil {
		return fmt.Errorf("checking workspace instruction entry %q: %w", entryPath, err)
	}
	if info.IsDir() {
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("workspace instruction entry %q is not a regular file", entryPath)
	}
	content, err := os.ReadFile(entryPath)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(walkRoot, entryPath)
	if err != nil {
		return err
	}
	*inputs = append(*inputs, cache.ConsumedFile{
		Role: "workspace_ancestor_instruction",
		Path: fmt.Sprintf(
			"ancestor-%d/%s",
			groupIndex,
			filepath.ToSlash(filepath.Join(instructionDir, rel)),
		),
		Content: content,
	})
	return nil
}

// runOutputPaths lists locations this run writes that may sit beneath a skill
// directory; they must not change the key of the next lookup.
func (r *EvalRunner) runOutputPaths() []string {
	var paths []string
	if r.cache != nil {
		paths = append(paths, r.cache.Dir())
	}
	paths = append(paths, r.cfg.TranscriptDir(), r.cfg.OutputPath())
	if r.snapshotWriter != nil {
		paths = append(paths, r.snapshotWriter.Root())
	}
	return paths
}

func withinAny(path string, roots []string) bool {
	for _, root := range roots {
		rel, err := filepath.Rel(root, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
