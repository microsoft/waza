package orchestration

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"gopkg.in/yaml.v3"
)

// WorkspaceAncestorInstructionsDigest fingerprints instruction files that an
// agent can discover above a custom workspace root.
func WorkspaceAncestorInstructionsDigest(workspaceRoot string) (string, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return "", nil
	}
	files, err := loadWorkspaceAncestorInstructions(workspaceRoot)
	if err != nil {
		return "", err
	}

	hash := sha256.New()
	_, _ = hash.Write([]byte("workspace-ancestor-instructions-v1"))
	_ = binary.Write(hash, binary.BigEndian, uint64(len(files)))
	for _, file := range files {
		writeWorkspaceInstructionDigestField(hash, []byte(file.Role))
		writeWorkspaceInstructionDigestField(hash, []byte(file.Path))
		writeWorkspaceInstructionDigestField(hash, file.Content)
	}
	sum := hash.Sum(nil)
	return "sha256:" + hex.EncodeToString(sum), nil
}

func writeWorkspaceInstructionDigestField(hash interface{ Write([]byte) (int, error) }, value []byte) {
	_ = binary.Write(hash, binary.BigEndian, uint64(len(value)))
	_, _ = hash.Write(value)
}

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

// taskAgentModelsCacheSafe reports whether the effective helper-agent
// declarations permit cache reuse without depending on ambient model routing.
func (r *EvalRunner) taskAgentModelsCacheSafe(spec *models.EvalSpec, tc *models.TestCase) bool {
	if spec.Config.EngineType != "copilot-sdk" {
		return true
	}
	agentPaths, err := r.taskAgentPaths(tc)
	if err != nil || len(agentPaths) == 0 {
		return err == nil
	}
	excluded := newAgentInspectionExclusions(r.runOutputPaths(), r.cache.RunOutputs())
	for _, root := range agentPaths {
		safe, err := inspectAgentDirectoryExcluding(root, excluded)
		if err != nil || !safe {
			return false
		}
	}
	return true
}

// agentInspectionExclusions mirrors cache tree exclusions so an omitted profile
// is treated as changing runtime model discovery without fingerprinting it.
type agentInspectionExclusions struct {
	paths   []string
	entries []cache.ExcludeEntry
}

func newAgentInspectionExclusions(paths []string, entries []cache.ExcludeEntry) *agentInspectionExclusions {
	excluded := &agentInspectionExclusions{}
	for _, path := range paths {
		if path != "" {
			excluded.paths = append(excluded.paths, canonicalAgentPath(path))
		}
	}
	for _, entry := range entries {
		if entry.Dir != "" && entry.NamePattern != "" {
			entry.Dir = canonicalAgentPath(entry.Dir)
			excluded.entries = append(excluded.entries, entry)
		}
	}
	return excluded
}

func (e *agentInspectionExclusions) matches(path string) bool {
	if e == nil {
		return false
	}
	// Cache hashing applies name exclusions to the visible entry, so keep this
	// lexical path intact; callers check resolved symlink targets separately.
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if withinAny(path, e.paths) {
		return true
	}
	for _, entry := range e.entries {
		rel, err := filepath.Rel(entry.Dir, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		name := strings.SplitN(rel, string(filepath.Separator), 2)[0]
		if matched, err := filepath.Match(entry.NamePattern, name); err == nil && matched {
			return true
		}
	}
	return false
}

func canonicalAgentPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved
	}
	return filepath.Clean(abs)
}

func inspectAgentDirectory(root string) (bool, error) {
	return inspectAgentDirectoryExcluding(root, nil)
}

func inspectAgentDirectoryExcluding(root string, excluded *agentInspectionExclusions) (bool, error) {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return false, err
	}
	rootExcluded := excluded.matches(root)
	if isAgentProfileName(filepath.Base(root)) && rootExcluded {
		return false, nil
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return false, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return false, nil
	}
	resolved = canonicalAgentPath(resolved)
	resolvedExcluded := excluded.matches(resolved)
	if rootInfo.Mode()&fs.ModeSymlink != 0 && isAgentProfileName(filepath.Base(root)) {
		if resolvedExcluded {
			return false, nil
		}
		return inspectAgentFile(resolved, filepath.Base(root), info)
	}
	if !info.IsDir() {
		if isAgentProfileName(filepath.Base(root)) && resolvedExcluded {
			return false, nil
		}
		return inspectAgentFile(resolved, filepath.Base(root), info)
	}
	return inspectAgentEntries(
		resolved,
		map[string]bool{resolved: true},
		excluded,
		rootExcluded || resolvedExcluded,
	)
}

func inspectAgentEntries(
	dir string,
	active map[string]bool,
	excluded *agentInspectionExclusions,
	ancestorExcluded bool,
) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		safe, err := inspectAgentEntry(dir, entry, active, excluded, ancestorExcluded)
		if err != nil || !safe {
			return false, err
		}
	}
	return true, nil
}

func inspectAgentEntry(
	dir string,
	entry fs.DirEntry,
	active map[string]bool,
	excluded *agentInspectionExclusions,
	ancestorExcluded bool,
) (bool, error) {
	entryPath := filepath.Join(dir, entry.Name())
	entryExcluded := excluded.matches(entryPath)
	if agentProfileExcluded(entry.Name(), ancestorExcluded, entryExcluded) {
		return false, nil
	}
	target, info, isSymlink, skip, err := resolveAgentEntry(entryPath, entry)
	if err != nil {
		return false, err
	}
	if skip {
		return true, nil
	}
	targetExcluded := excluded.matches(target)
	// hashSkillDir omits this built-in directory by its visible entry name.
	// Profiles below it still participate in runtime discovery, so they make
	// an otherwise matching cache key unsafe to reuse.
	cacheSkippedDirectory := info.IsDir() && entry.Name() == ".git"
	descendantExcluded := ancestorExcluded || entryExcluded || targetExcluded || cacheSkippedDirectory
	if agentProfileExcluded(entry.Name(), descendantExcluded) {
		return false, nil
	}
	if info.IsDir() && isSymlink && isAgentProfileName(entry.Name()) {
		return inspectAgentFile(target, entry.Name(), info)
	}
	if info.IsDir() {
		return inspectAgentEntryDirectory(target, active, excluded, descendantExcluded)
	}
	return inspectAgentFile(target, entry.Name(), info)
}

// agentProfileExcluded applies exclusions only to Markdown agent profiles.
// Other entries remain inspectable even when a containing directory is omitted
// from the cache fingerprint.
func agentProfileExcluded(name string, exclusions ...bool) bool {
	for _, excluded := range exclusions {
		if excluded && isAgentProfileName(name) {
			return true
		}
	}
	return false
}

// resolveAgentEntry resolves symlinks once for consistent classification and
// inspection. A dangling non-profile symlink cannot affect agent discovery, so
// callers skip it without failing the enclosing scan.
func resolveAgentEntry(entryPath string, entry fs.DirEntry) (string, fs.FileInfo, bool, bool, error) {
	isSymlink := entry.Type()&fs.ModeSymlink != 0
	info, err := os.Stat(entryPath)
	if err != nil {
		if isSymlink && errors.Is(err, os.ErrNotExist) && !isAgentProfileName(entry.Name()) {
			return entryPath, nil, true, true, nil
		}
		return entryPath, nil, isSymlink, false, err
	}
	if !isSymlink {
		return entryPath, info, false, false, nil
	}
	target, err := filepath.EvalSymlinks(entryPath)
	return target, info, true, false, err
}

func inspectAgentEntryDirectory(
	path string,
	active map[string]bool,
	excluded *agentInspectionExclusions,
	ancestorExcluded bool,
) (bool, error) {
	path = canonicalAgentPath(path)
	if active[path] {
		return true, nil
	}
	active[path] = true
	safe, err := inspectAgentEntries(path, active, excluded, ancestorExcluded)
	delete(active, path)
	return safe, err
}

func inspectAgentFile(path, visibleName string, info fs.FileInfo) (bool, error) {
	if !isAgentProfileName(visibleName) {
		return true, nil
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	frontmatter, found, err := agentFrontmatter(data)
	if err != nil {
		return false, err
	}
	if !found {
		return true, nil
	}
	return agentFrontmatterModelPinned(frontmatter)
}

func isAgentProfileName(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".md")
}

func agentFrontmatter(data []byte) ([]byte, bool, error) {
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	lines := bytes.Split(data, []byte{'\n'})
	if len(lines) == 0 || !bytes.Equal(bytes.TrimSuffix(lines[0], []byte{'\r'}), []byte("---")) {
		return nil, false, nil
	}
	for i := 1; i < len(lines); i++ {
		if bytes.Equal(bytes.TrimSuffix(lines[i], []byte{'\r'}), []byte("---")) {
			return bytes.Join(lines[1:i], []byte{'\n'}), true, nil
		}
	}
	return nil, false, fmt.Errorf("agent frontmatter is missing its closing delimiter")
}

func agentFrontmatterModelPinned(frontmatter []byte) (bool, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(frontmatter, &document); err != nil {
		return false, err
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return false, fmt.Errorf("agent frontmatter must be a mapping")
	}
	var fields map[string]yaml.Node
	if err := document.Content[0].Decode(&fields); err != nil {
		return false, err
	}
	model, found := fields["model"]
	if !found {
		return true, nil
	}
	return agentModelNodePinned(&model), nil
}

func agentModelNodePinned(node *yaml.Node) bool {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node != nil &&
		node.Kind == yaml.ScalarNode &&
		node.Tag == "!!str" &&
		!execution.IsDynamicCopilotModel(strings.ToLower(strings.TrimSpace(node.Value)))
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
	agentPaths, err := r.taskAgentPaths(tc)
	if err != nil {
		return nil, err
	}
	inputs.AgentDirs = append([]string{}, agentPaths...)
	inputs.ExcludePaths = r.runOutputPaths()
	inputs.ExcludeEntries = r.cache.RunOutputs()
	if spec.SkillsDisabledForTask(tc.SkillPaths) {
		return inputs, nil
	}
	skillPaths := r.taskSkillPaths(tc)
	inputs.SkillDirs = append([]string{}, skillPaths...)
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
			if err := appendWorkspaceAncestorSettingsInstructions(dir, groupIndex, &ancestorInputs); err != nil {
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

// appendWorkspaceAncestorSettingsInstructions fingerprints repository settings
// and the effective instruction directories discovered through those settings.
func appendWorkspaceAncestorSettingsInstructions(ancestor string, groupIndex int, inputs *[]cache.ConsumedFile) error {
	var effective []string
	settingsPaths := []string{
		filepath.Join(".github", "copilot", "settings.json"),
		filepath.Join(".github", "copilot", "settings.local.json"),
	}
	for _, rel := range settingsPaths {
		content, present, err := readWorkspaceAncestorSettingsFile(filepath.Join(ancestor, rel))
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		*inputs = append(*inputs, cache.ConsumedFile{
			Role:    "workspace_ancestor_instruction",
			Path:    fmt.Sprintf("ancestor-%d/%s", groupIndex, filepath.ToSlash(rel)),
			Content: content,
		})
		dirs, ok, err := workspaceInstructionDirectories(content)
		if err != nil {
			return fmt.Errorf("parsing workspace ancestor settings %q: %w", filepath.Join(ancestor, rel), err)
		}
		if ok {
			effective = dirs
		}
	}
	if len(effective) == 0 {
		return nil
	}

	canonicalAncestor, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return fmt.Errorf("resolving workspace ancestor %q for configured instructions: %w", ancestor, err)
	}
	ancestorRoot, err := os.OpenRoot(canonicalAncestor)
	if err != nil {
		return fmt.Errorf("opening workspace ancestor %q for configured instructions: %w", canonicalAncestor, err)
	}
	defer func() { _ = ancestorRoot.Close() }()
	for dirIdx, rawDir := range effective {
		walkRoot, ok, err := resolveWorkspaceSettingsInstructionDirectory(ancestor, canonicalAncestor, rawDir)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := appendWorkspaceSettingsInstructionDirectory(ancestorRoot, canonicalAncestor, walkRoot, groupIndex, dirIdx, inputs); err != nil {
			return err
		}
	}
	return nil
}

// workspaceInstructionDirectories extracts only the exact, case-sensitive
// repository setting so a local file replaces inherited directories.
func workspaceInstructionDirectories(content []byte) ([]string, bool, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(content, &obj); err != nil {
		return nil, false, err
	}
	raw, ok := obj["instructionDirectories"]
	if !ok || strings.TrimSpace(string(raw)) == "null" {
		return nil, false, nil
	}
	var dirs []string
	if err := json.Unmarshal(raw, &dirs); err != nil {
		return nil, false, fmt.Errorf("instructionDirectories must be an array of strings: %w", err)
	}
	return dirs, true, nil
}

// readWorkspaceAncestorSettingsFile admits the same regular-file cases as
// fixed ancestor instruction files while preserving bytes for cache identity.
func readWorkspaceAncestorSettingsFile(path string) ([]byte, bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && info.IsDir() {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("checking workspace ancestor settings %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("workspace ancestor settings %q is not a regular file", path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("reading workspace ancestor settings %q: %w", path, err)
	}
	return content, true, nil
}

// resolveWorkspaceSettingsInstructionDirectory rejects ambient path features
// and resolves only literal directories that remain inside the checkout.
func resolveWorkspaceSettingsInstructionDirectory(ancestor, canonicalAncestor, rawDir string) (string, bool, error) {
	if err := validateWorkspaceSettingsInstructionDirectory(rawDir); err != nil {
		return "", false, err
	}
	joined := filepath.Join(ancestor, rawDir)
	rel, err := filepath.Rel(ancestor, joined)
	if err != nil {
		return "", false, fmt.Errorf("comparing configured workspace instruction directory %q with ancestor %q: %w", rawDir, ancestor, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, fmt.Errorf("configured workspace instruction directory %q escapes ancestor %q", rawDir, ancestor)
	}
	info, err := os.Stat(joined)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("checking configured workspace instruction directory %q: %w", joined, err)
	}
	walkRoot, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", false, fmt.Errorf("resolving configured workspace instruction directory %q: %w", joined, err)
	}
	if !withinRoot(canonicalAncestor, walkRoot) {
		return "", false, fmt.Errorf("configured workspace instruction directory %q resolves outside ancestor %q", rawDir, ancestor)
	}
	return walkRoot, true, nil
}

// validateWorkspaceSettingsInstructionDirectory rejects path syntax whose
// interpretation could depend on the platform, shell, or current volume.
func validateWorkspaceSettingsInstructionDirectory(rawDir string) error {
	switch {
	case strings.TrimSpace(rawDir) == "":
		return fmt.Errorf("configured workspace instruction directory is empty")
	case filepath.IsAbs(rawDir):
		return fmt.Errorf("configured workspace instruction directory %q is absolute", rawDir)
	case strings.HasPrefix(rawDir, "/"), strings.HasPrefix(rawDir, "\\"):
		return fmt.Errorf("configured workspace instruction directory %q is rooted", rawDir)
	case filepath.VolumeName(rawDir) != "", len(rawDir) >= 2 && rawDir[1] == ':':
		return fmt.Errorf("configured workspace instruction directory %q has a volume prefix", rawDir)
	case strings.HasPrefix(rawDir, "~"):
		return fmt.Errorf("configured workspace instruction directory %q uses home expansion", rawDir)
	case strings.ContainsAny(rawDir, "$%*?[]"):
		return fmt.Errorf("configured workspace instruction directory %q uses unsupported expansion syntax", rawDir)
	}
	return nil
}

// appendWorkspaceSettingsInstructionDirectory records instruction files from
// one configured directory without admitting symlink targets outside checkout.
func appendWorkspaceSettingsInstructionDirectory(
	ancestorRoot *os.Root,
	canonicalAncestor, walkRoot string,
	groupIndex, dirIndex int,
	inputs *[]cache.ConsumedFile,
) error {
	err := filepath.WalkDir(walkRoot, func(entryPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".instructions.md") {
			return nil
		}
		resolvedEntry, err := filepath.EvalSymlinks(entryPath)
		if err != nil {
			return fmt.Errorf("resolving configured workspace instruction entry %q: %w", entryPath, err)
		}
		if !withinRoot(canonicalAncestor, resolvedEntry) {
			return fmt.Errorf("configured workspace instruction entry %q resolves outside ancestor %q", entryPath, canonicalAncestor)
		}
		relToAncestor, err := filepath.Rel(canonicalAncestor, resolvedEntry)
		if err != nil {
			return fmt.Errorf("relating configured workspace instruction entry %q with ancestor %q: %w", entryPath, canonicalAncestor, err)
		}
		content, ok, err := readWorkspaceSettingsInstructionEntry(ancestorRoot, relToAncestor)
		if err != nil {
			return fmt.Errorf("reading configured workspace instruction entry %q: %w", entryPath, err)
		}
		if !ok {
			return nil
		}
		rel, err := filepath.Rel(walkRoot, entryPath)
		if err != nil {
			return fmt.Errorf("relating configured workspace instruction entry %q: %w", entryPath, err)
		}
		*inputs = append(*inputs, cache.ConsumedFile{
			Role: "workspace_ancestor_instruction",
			Path: fmt.Sprintf(
				"ancestor-%d/settings-instruction-dir-%d/%s",
				groupIndex,
				dirIndex,
				filepath.ToSlash(rel),
			),
			Content: content,
		})
		return nil
	})
	if err != nil {
		return fmt.Errorf("walking configured workspace instruction directory %q: %w", walkRoot, err)
	}
	return nil
}

// readWorkspaceSettingsInstructionEntry keeps file admission and reads tied to
// the ancestor root so path replacement cannot escape the checkout.
func readWorkspaceSettingsInstructionEntry(ancestorRoot *os.Root, relToAncestor string) ([]byte, bool, error) {
	preInfo, err := ancestorRoot.Stat(relToAncestor)
	if err != nil {
		return nil, false, err
	}
	if preInfo.IsDir() {
		return nil, false, nil
	}
	if !preInfo.Mode().IsRegular() {
		return nil, false, fmt.Errorf("configured workspace instruction entry is not a regular file")
	}
	file, err := ancestorRoot.Open(relToAncestor)
	if err != nil {
		return nil, false, err
	}
	info, statErr := file.Stat()
	if statErr != nil {
		return nil, false, errors.Join(statErr, file.Close())
	}
	if info.IsDir() {
		return nil, false, file.Close()
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.Join(
			fmt.Errorf("configured workspace instruction entry is not a regular file"),
			file.Close(),
		)
	}
	content, readErr := io.ReadAll(file)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, false, err
	}
	return content, true, nil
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

// withinRoot reports whether a resolved path remains within a canonical root.
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil &&
		rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		!filepath.IsAbs(rel)
}
