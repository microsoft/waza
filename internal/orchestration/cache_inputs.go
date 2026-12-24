package orchestration

import (
	"bufio"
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
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"gopkg.in/yaml.v3"
)

// WorkspaceAncestorInstructionsDigest fingerprints instruction files that an
// agent can discover above a custom workspace root.
func WorkspaceAncestorInstructionsDigest(workspaceRoot string, excludePaths ...[]string) (string, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return "", nil
	}
	var excluded *agentInspectionExclusions
	if len(excludePaths) > 0 {
		excluded = newAgentInspectionExclusions(excludePaths[0], nil)
	}
	files, err := loadWorkspaceAncestorInstructions(workspaceRoot, excluded)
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
	info, err := os.Lstat(path)
	return e.matchesEntry(path, err == nil && info.IsDir())
}

func (e *agentInspectionExclusions) matchesEntry(path string, isDir bool) bool {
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
		if entry.DirOnly && !isDir {
			continue
		}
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
		ancestorInstructions, err := loadWorkspaceAncestorInstructions(
			root,
			newAgentInspectionExclusions(r.runOutputPaths(), r.cache.RunOutputs()),
		)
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
	// directory and the eval directory, which are too broad to hash whole.
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("resolving skill working directory: %w", err)
	}
	definition, err := execution.ResolveSkillDefinitionPath(r.targetDefinitionDirs(tc, cwd), spec.SkillName)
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
	return r.appendEvalDirSkills(inputs)
}

// appendEvalDirSkills hashes each skill directly under the eval directory,
// which the SDK now lists as a skill root (#1674).
func (r *EvalRunner) appendEvalDirSkills(inputs *cache.ConsumedInputs) (*cache.ConsumedInputs, error) {
	evalDir, err := filepath.Abs(r.cfg.SpecDir())
	if err != nil {
		return nil, fmt.Errorf("resolving eval directory: %w", err)
	}
	entries, err := os.ReadDir(evalDir)
	if errors.Is(err, fs.ErrNotExist) {
		return inputs, nil
	} else if err != nil {
		return nil, fmt.Errorf("listing eval directory skills: %w", err)
	}
	for _, entry := range entries {
		dir := filepath.Join(evalDir, entry.Name())
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil && entry.IsDir() && !withinAny(dir, inputs.SkillDirs) {
			inputs.SkillDirs = append(inputs.SkillDirs, dir)
		}
	}
	return inputs, nil
}

// loadWorkspaceAncestorInstructions fingerprints repository inputs visible from
// a custom workspace. User-level inputs at the home directory are not part of
// repository discovery and form the upper boundary.
func loadWorkspaceAncestorInstructions(
	workspaceRoot string,
	exclusions ...*agentInspectionExclusions,
) ([]cache.ConsumedFile, error) {
	canonicalRoot, err := canonicalPlacementPath(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving workspace root for ancestor instructions: %w", err)
	}
	var excluded *agentInspectionExclusions
	if len(exclusions) > 0 {
		excluded = exclusions[0]
	}

	candidates := []string{
		"AGENTS.md",
		"CLAUDE.md",
		"GEMINI.md",
		filepath.Join(".claude", "CLAUDE.md"),
		filepath.Join(".github", "copilot-instructions.md"),
		filepath.Join(".copilot", "instructions.md"),
		filepath.Join(".claude", "settings.json"),
		filepath.Join(".claude", "settings.local.json"),
	}
	discoveryDirs := []string{
		filepath.Join(".github", "instructions"),
		filepath.Join(".copilot", "instructions"),
		filepath.Join(".claude", "rules"),
		filepath.Join(".agents", "skills"),
		filepath.Join(".claude", "commands"),
		filepath.Join(".github", "hooks"),
		filepath.Join(".copilot", "hooks"),
		filepath.Join(".github", "agents"),
		filepath.Join(".copilot", "agents"),
		filepath.Join(".claude", "agents"),
		filepath.Join(".github", "skills"),
		filepath.Join(".copilot", "skills"),
		filepath.Join(".claude", "skills"),
	}

	var inputs []cache.ConsumedFile
	groupIndex := 0
	for dir := canonicalRoot; ; {
		if workspaceAncestorDiscoveryBoundary(dir) {
			break
		}
		info, statErr := os.Stat(dir)
		switch {
		case statErr == nil && info.IsDir():
			ancestorInputs, err := loadWorkspaceAncestorDirectoryInputs(
				dir,
				groupIndex,
				candidates,
				discoveryDirs,
				excluded,
			)
			if err != nil {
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

func loadWorkspaceAncestorDirectoryInputs(
	ancestor string,
	groupIndex int,
	candidates, discoveryDirs []string,
	excluded *agentInspectionExclusions,
) ([]cache.ConsumedFile, error) {
	canonicalAncestor, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return nil, fmt.Errorf("resolving workspace ancestor %q: %w", ancestor, err)
	}
	ancestorRoot, err := os.OpenRoot(canonicalAncestor)
	if err != nil {
		return nil, fmt.Errorf("opening workspace ancestor %q: %w", canonicalAncestor, err)
	}
	var inputs []cache.ConsumedFile
	if err = appendWorkspaceAncestorFiles(ancestorRoot, groupIndex, candidates, &inputs); err != nil {
		return nil, errors.Join(err, ancestorRoot.Close())
	}
	if err = appendWorkspaceAncestorDirectories(
		ancestorRoot,
		canonicalAncestor,
		groupIndex,
		discoveryDirs,
		&inputs,
		excluded,
	); err != nil {
		return nil, errors.Join(err, ancestorRoot.Close())
	}
	if err = appendWorkspaceAncestorSettingsInputs(
		ancestorRoot,
		canonicalAncestor,
		groupIndex,
		&inputs,
		excluded,
	); err != nil {
		return nil, errors.Join(err, ancestorRoot.Close())
	}
	return inputs, ancestorRoot.Close()
}

// appendWorkspaceAncestorFiles fingerprints fixed repository inputs through one
// root handle so every read remains confined to the effective ancestor.
func appendWorkspaceAncestorFiles(
	ancestorRoot *os.Root,
	groupIndex int,
	candidates []string,
	inputs *[]cache.ConsumedFile,
) error {
	for _, candidate := range candidates {
		var content []byte
		var present bool
		var err error
		if isWorkspaceInstructionFile(candidate) {
			content, present, err = hashWorkspaceInstructionFile(ancestorRoot, candidate)
		} else {
			content, present, err = hashWorkspaceDiscoveryFile(ancestorRoot, candidate, false)
		}
		if err != nil {
			return fmt.Errorf("reading workspace ancestor instruction %q: %w", candidate, err)
		}
		if !present {
			continue
		}
		*inputs = append(*inputs, cache.ConsumedFile{
			Role:    "workspace_ancestor_instruction",
			Path:    fmt.Sprintf("ancestor-%d/%s", groupIndex, filepath.ToSlash(candidate)),
			Content: content,
		})
	}
	return nil
}

func isWorkspaceInstructionFile(rel string) bool {
	return rel != filepath.Join(".claude", "settings.json") &&
		rel != filepath.Join(".claude", "settings.local.json")
}

// workspaceDiscoveryDirectory names one configured repository discovery family.
type workspaceDiscoveryDirectory struct {
	key  string
	dirs []string
}

// appendWorkspaceAncestorDirectories fingerprints every regular file in the
// conventional SDK discovery trees rooted at one ancestor.
func appendWorkspaceAncestorDirectories(
	ancestorRoot *os.Root,
	ancestorPath string,
	groupIndex int,
	discoveryDirs []string,
	inputs *[]cache.ConsumedFile,
	excluded *agentInspectionExclusions,
) error {
	for _, discoveryDir := range discoveryDirs {
		present, err := workspaceDiscoveryDirectoryPresent(ancestorRoot, discoveryDir)
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		if err := appendWorkspaceDiscoveryDirectory(
			ancestorRoot,
			groupIndex,
			discoveryDir,
			discoveryDir,
			ancestorPath,
			inputs,
			workspaceDiscoveryFileSuffix(discoveryDir),
			isInstructionDiscoveryDirectory(discoveryDir),
			excluded,
		); err != nil {
			return err
		}
	}
	return nil
}

// appendWorkspaceAncestorSettingsInputs fingerprints raw repository settings
// and every effective SDK discovery directory selected by those settings.
func appendWorkspaceAncestorSettingsInputs(
	ancestorRoot *os.Root,
	ancestorPath string,
	groupIndex int,
	inputs *[]cache.ConsumedFile,
	excluded *agentInspectionExclusions,
) error {
	var effective []workspaceDiscoveryDirectory
	settingsPaths := []string{
		filepath.Join(".github", "copilot", "settings.json"),
		filepath.Join(".github", "copilot", "settings.local.json"),
	}
	for _, rel := range settingsPaths {
		content, digest, present, err := readWorkspaceAncestorSettingsFile(ancestorRoot, rel)
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		*inputs = append(*inputs, cache.ConsumedFile{
			Role:    "workspace_ancestor_instruction",
			Path:    fmt.Sprintf("ancestor-%d/%s", groupIndex, filepath.ToSlash(rel)),
			Content: digest,
		})
		dirs, err := workspaceDiscoveryDirectories(content)
		if err != nil {
			return fmt.Errorf("parsing workspace ancestor settings %q: %w", rel, err)
		}
		effective = mergeWorkspaceDiscoveryDirectories(effective, dirs)
	}
	if len(effective) == 0 {
		return nil
	}

	for _, family := range effective {
		for dirIdx, rawDir := range family.dirs {
			ok, err := workspaceSettingsDirectoryPresent(ancestorRoot, rawDir)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if err := appendWorkspaceDiscoveryDirectory(
				ancestorRoot,
				groupIndex,
				fmt.Sprintf("settings-%s-%d", family.key, dirIdx),
				rawDir,
				ancestorPath,
				inputs,
				workspaceSettingsDiscoveryFileSuffix(family.key),
				family.key == "instructionDirectories",
				excluded,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

// mergeWorkspaceDiscoveryDirectories applies each non-null local override
// independently so omitted families retain checked-in settings.
func mergeWorkspaceDiscoveryDirectories(
	effective, override []workspaceDiscoveryDirectory,
) []workspaceDiscoveryDirectory {
	if len(effective) == 0 {
		return override
	}
	for idx := range effective {
		if override[idx].dirs != nil {
			effective[idx] = override[idx]
		}
	}
	return effective
}

// workspaceDiscoveryDirectories parses all exact SDK repository directory keys.
// A nil directory list means the setting was absent or null and therefore does
// not override the corresponding inherited value.
func workspaceDiscoveryDirectories(content []byte) ([]workspaceDiscoveryDirectory, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(content, &obj); err != nil {
		return nil, err
	}
	keys := []string{"instructionDirectories", "hookDirectories", "agentDirectories", "skillDirectories"}
	result := make([]workspaceDiscoveryDirectory, 0, len(keys))
	for _, key := range keys {
		item := workspaceDiscoveryDirectory{key: key}
		raw, ok := obj[key]
		if !ok || strings.TrimSpace(string(raw)) == "null" {
			result = append(result, item)
			continue
		}
		if err := json.Unmarshal(raw, &item.dirs); err != nil {
			return nil, fmt.Errorf("%s must be an array of strings: %w", key, err)
		}
		if item.dirs == nil {
			item.dirs = []string{}
		}
		normalized := item.dirs[:0]
		for _, rawDir := range item.dirs {
			if dir := strings.TrimSpace(rawDir); dir != "" {
				normalized = append(normalized, dir)
			}
		}
		item.dirs = normalized
		result = append(result, item)
	}
	return result, nil
}

// maxWorkspaceSettingsBytes keeps malformed repository configuration from
// making the cache admission parser retain an unbounded JSON payload.
const maxWorkspaceSettingsBytes = 1 << 20

// readWorkspaceAncestorSettingsFile bounds JSON parsing while fingerprinting
// the exact settings bytes through the same ancestor root used for other reads.
func readWorkspaceAncestorSettingsFile(
	ancestorRoot *os.Root,
	rel string,
) (content, digest []byte, present bool, err error) {
	file, present, err := openWorkspaceRegularFile(ancestorRoot, rel)
	if err != nil {
		return nil, nil, present, fmt.Errorf("checking workspace ancestor settings %q: %w", rel, err)
	}
	if !present {
		return nil, nil, false, nil
	}
	content, readErr := io.ReadAll(io.LimitReader(file, maxWorkspaceSettingsBytes+1))
	closeErr := file.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return nil, nil, true, fmt.Errorf("reading workspace ancestor settings %q: %w", rel, err)
	}
	if len(content) > maxWorkspaceSettingsBytes {
		return nil, nil, true, fmt.Errorf("workspace ancestor settings %q exceeds %d bytes", rel, maxWorkspaceSettingsBytes)
	}
	hash := sha256.Sum256(content)
	return content, []byte("sha256:" + hex.EncodeToString(hash[:])), true, nil
}

func hashWorkspaceInstructionFile(ancestorRoot *os.Root, rel string) ([]byte, bool, error) {
	file, present, err := openWorkspaceRegularFile(ancestorRoot, rel)
	if err != nil || !present {
		return nil, present, err
	}
	hash := sha256.New()
	reader := bufio.NewReaderSize(io.TeeReader(file, hash), 32*1024)
	fence := instructionFenceState{}
	line := instructionLineProbe{}
	for {
		fragment, readErr := reader.ReadSlice('\n')
		for _, value := range fragment {
			if value == '\n' {
				completeErr := line.complete(&fence)
				line = instructionLineProbe{}
				if completeErr != nil {
					return nil, true, errors.Join(completeErr, file.Close())
				}
				continue
			}
			if feedErr := line.feed(value); feedErr != nil {
				return nil, true, errors.Join(feedErr, file.Close())
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				if errors.Is(readErr, bufio.ErrBufferFull) {
					continue
				}
				return nil, true, errors.Join(readErr, file.Close())
			}
			if completeErr := line.complete(&fence); completeErr != nil {
				return nil, true, errors.Join(completeErr, file.Close())
			}
			break
		}
	}
	return workspaceFileDigest(hash.Sum(nil)), true, file.Close()
}

// maxInstructionImportBytes bounds retained import state while covering normal
// repository paths; a longer whitespace-free @ token fails closed.
const maxInstructionImportBytes = 4 * 1024

// instructionFenceState tracks the active CommonMark fenced code block so a
// shorter delimiter inside a longer fence cannot close it prematurely.
type instructionFenceState struct {
	marker byte
	length int
}

// instructionLineProbe retains only the state needed to recognize a trimmed
// fence or standalone import, even when the line itself is arbitrarily large.
type instructionLineProbe struct {
	started               bool
	fenceByte             byte
	fenceByteCount        int
	fenceEnded            bool
	fenceTrailingNonSpace bool
	importCandidate       bool
	importToken           [maxInstructionImportBytes]byte
	importBytes           int
	importTrailingSpace   bool
	importInvalid         bool
}

func (p *instructionLineProbe) feed(value byte) error {
	whitespace := value == ' ' || value == '\t' || value == '\r' || value == '\v' || value == '\f'
	if !p.started {
		return p.start(value, whitespace)
	}

	p.feedFence(value, whitespace)
	return p.feedImport(value, whitespace)
}

// start records the first non-whitespace byte while ignoring indentation.
func (p *instructionLineProbe) start(value byte, whitespace bool) error {
	if whitespace {
		return nil
	}
	p.started = true
	if value == '`' || value == '~' {
		p.fenceByte = value
		p.fenceByteCount = 1
	}
	p.importCandidate = value == '@'
	return nil
}

// feedFence counts consecutive leading fence characters and records whether
// non-whitespace characters follow (valid for opening fences, invalid for
// closing fences).
func (p *instructionLineProbe) feedFence(value byte, whitespace bool) {
	if p.fenceByteCount == 0 {
		return
	}
	if !p.fenceEnded {
		if value == p.fenceByte {
			p.fenceByteCount++
			return
		}
		p.fenceEnded = true
	}
	if !whitespace {
		p.fenceTrailingNonSpace = true
	}
}

// feedImport tracks whether an @-prefixed line remains a standalone token.
func (p *instructionLineProbe) feedImport(value byte, whitespace bool) error {
	if !p.importCandidate || p.importInvalid {
		return nil
	}
	if whitespace {
		p.importTrailingSpace = true
		return nil
	}
	if p.importTrailingSpace || value == '@' {
		p.importInvalid = true
		return nil
	}
	p.importBytes++
	if p.importBytes > maxInstructionImportBytes {
		return fmt.Errorf("@-imported instruction files cannot be bound for caching/pinning: import token exceeds %d bytes", maxInstructionImportBytes)
	}
	p.importToken[p.importBytes-1] = value
	return nil
}

func (p *instructionLineProbe) complete(fence *instructionFenceState) error {
	if p.fenceByteCount >= 3 {
		if fence.marker == 0 {
			fence.marker = p.fenceByte
			fence.length = p.fenceByteCount
			return nil
		}
		if p.fenceByte == fence.marker && p.fenceByteCount >= fence.length && !p.fenceTrailingNonSpace {
			fence.marker = 0
			fence.length = 0
		}
		return nil
	}
	if fence.marker == 0 &&
		p.importCandidate &&
		!p.importInvalid &&
		isStandaloneInstructionImport("@"+string(p.importToken[:p.importBytes])) {
		return fmt.Errorf("@-imported instruction files cannot be bound for caching/pinning")
	}
	return nil
}

func isStandaloneInstructionImport(line string) bool {
	return len(line) > 1 &&
		line[0] == '@' &&
		!strings.ContainsAny(line[1:], " \t\r\n@")
}

// workspaceSettingsDirectoryPresent validates ambient path features and admits
// only an existing directory rooted at the retained ancestor handle.
func workspaceSettingsDirectoryPresent(ancestorRoot *os.Root, rawDir string) (bool, error) {
	rel, err := resolveWorkspaceSettingsDiscoveryDirectory(rawDir)
	if err != nil {
		return false, err
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return false, fmt.Errorf("configured workspace discovery directory %q escapes ancestor", rawDir)
	}
	return workspaceDiscoveryDirectoryPresent(ancestorRoot, rel)
}

func resolveWorkspaceSettingsDiscoveryDirectory(rawDir string) (string, error) {
	if err := validateWorkspaceSettingsInstructionDirectory(rawDir); err != nil {
		return "", err
	}
	rel := path.Clean(filepath.ToSlash(rawDir))
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("configured workspace discovery directory %q escapes ancestor", rawDir)
	}
	if !fs.ValidPath(rel) {
		return "", fmt.Errorf("configured workspace discovery directory %q is not a valid root-relative path", rawDir)
	}
	return rel, nil
}

func resolveWorkspaceSettingsInstructionDirectory(
	ancestor, canonicalAncestor, rawDir string,
) (string, bool, error) {
	root, err := os.OpenRoot(canonicalAncestor)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = root.Close() }()
	rel, err := resolveWorkspaceSettingsDiscoveryDirectory(rawDir)
	if err != nil {
		return "", false, err
	}
	present, err := workspaceSettingsDirectoryPresent(root, rel)
	if err != nil || !present {
		return "", present, err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(ancestor, filepath.FromSlash(rel)))
	return resolved, err == nil, err
}

func workspaceDiscoveryDirectoryPresent(ancestorRoot *os.Root, rel string) (bool, error) {
	leaf, err := ancestorRoot.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking workspace discovery directory %q: %w", rel, err)
	}
	if leaf.Mode()&fs.ModeSymlink != 0 {
		target, statErr := ancestorRoot.Stat(rel)
		if statErr != nil {
			return false, fmt.Errorf("resolving workspace discovery directory symlink %q: %w", rel, statErr)
		}
		if target.IsDir() {
			return false, fmt.Errorf("workspace discovery directory %q is a directory symlink", rel)
		}
		return false, fmt.Errorf("workspace discovery directory %q is not a directory", rel)
	}
	info, err := ancestorRoot.Stat(rel)
	if err != nil {
		return false, fmt.Errorf("checking workspace discovery directory %q: %w", rel, err)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("workspace discovery directory %q is not a directory", rel)
	}
	return true, nil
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

// appendWorkspaceDiscoveryDirectory walks through the retained ancestor root.
// Directory symlinks are rejected because their discovered subtree cannot be
// represented by a stable rooted traversal.
func appendWorkspaceDiscoveryDirectory(
	ancestorRoot *os.Root,
	groupIndex int,
	pathNamespace, walkRoot string,
	ancestorPath string,
	inputs *[]cache.ConsumedFile,
	fileSuffix string,
	scanImports bool,
	excluded *agentInspectionExclusions,
) error {
	normalizedRoot := path.Clean(filepath.ToSlash(walkRoot))
	if !fs.ValidPath(normalizedRoot) {
		return fmt.Errorf("workspace discovery directory %q is not a valid root-relative path", walkRoot)
	}
	resolvedRoot, err := filepath.EvalSymlinks(filepath.Join(ancestorPath, filepath.FromSlash(normalizedRoot)))
	if err != nil {
		return fmt.Errorf("resolving workspace discovery directory %q: %w", walkRoot, err)
	}
	err = fs.WalkDir(ancestorRoot.FS(), normalizedRoot, func(entryPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(normalizedRoot, filepath.FromSlash(entryPath))
		if err != nil {
			return fmt.Errorf("relating workspace discovery entry %q: %w", entryPath, err)
		}
		resolvedEntry := filepath.Join(resolvedRoot, rel)
		if skipWorkspaceDiscoveryEntry(excluded, resolvedEntry, entry) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		include, err := shouldIncludeWorkspaceDiscoveryEntry(ancestorRoot, entryPath, entry, fileSuffix)
		if err != nil || !include {
			return err
		}
		content, present, err := hashWorkspaceDiscoveryFile(ancestorRoot, entryPath, scanImports)
		if err != nil {
			return fmt.Errorf("reading workspace discovery entry %q: %w", entryPath, err)
		}
		if !present {
			return nil
		}
		*inputs = append(*inputs, cache.ConsumedFile{
			Role: "workspace_ancestor_instruction",
			Path: fmt.Sprintf(
				"ancestor-%d/%s/%s",
				groupIndex,
				filepath.ToSlash(pathNamespace),
				filepath.ToSlash(rel),
			),
			Content: content,
		})
		return nil
	})
	if err != nil {
		return fmt.Errorf("walking workspace ancestor discovery directory %q: %w", walkRoot, err)
	}
	return nil
}

// shouldIncludeWorkspaceDiscoveryEntry filters non-matching files while still
// rejecting directory symlinks before suffix filtering.
func shouldIncludeWorkspaceDiscoveryEntry(ancestorRoot *os.Root, entryPath string, entry fs.DirEntry, fileSuffix string) (bool, error) {
	if fileSuffix != "" && !strings.HasSuffix(entry.Name(), fileSuffix) {
		if entry.Type()&os.ModeSymlink != 0 {
			if err := validateWorkspaceDiscoveryEntry(ancestorRoot, entryPath, entry); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	if err := validateWorkspaceDiscoveryEntry(ancestorRoot, entryPath, entry); err != nil {
		return false, err
	}
	return true, nil
}

// validateWorkspaceDiscoveryEntry confines file hashing to regular files and
// rejects directory symlinks, whose subtree is not stable in a rooted walk.
func validateWorkspaceDiscoveryEntry(ancestorRoot *os.Root, entryPath string, entry fs.DirEntry) error {
	info, err := ancestorRoot.Stat(entryPath)
	if err != nil {
		// A rooted Stat refuses absolute and escaping links, including every
		// Windows junction, which os reports as ModeIrregular rather than
		// ModeSymlink. Follow the link only to pick the diagnostic.
		if entry.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			if target, statErr := os.Stat(filepath.Join(ancestorRoot.Name(), filepath.FromSlash(entryPath))); statErr == nil && target.IsDir() {
				return fmt.Errorf("workspace discovery entry %q is a directory symlink or junction", entryPath)
			}
		}
		return fmt.Errorf("checking workspace discovery entry %q: %w", entryPath, err)
	}
	if entry.Type()&fs.ModeSymlink != 0 && info.IsDir() {
		return fmt.Errorf("workspace discovery entry %q is a directory symlink or junction", entryPath)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("workspace discovery entry %q is not a regular file", entryPath)
	}
	return nil
}

// skipWorkspaceDiscoveryEntry applies the same run-owned output exclusions
// used by regular skill and agent cache-tree hashing to one rooted walk entry.
func skipWorkspaceDiscoveryEntry(
	excluded *agentInspectionExclusions,
	resolvedEntry string,
	entry fs.DirEntry,
) bool {
	return excluded != nil && excluded.matchesEntry(resolvedEntry, entry.IsDir())
}

func isInstructionDiscoveryDirectory(path string) bool {
	return slices.Contains([]string{
		filepath.Join(".github", "instructions"),
		filepath.Join(".copilot", "instructions"),
		filepath.Join(".claude", "rules"),
		filepath.Join(".claude", "commands"),
	}, path)
}

func workspaceDiscoveryFileSuffix(discoveryDir string) string {
	switch discoveryDir {
	case filepath.Join(".github", "instructions"), filepath.Join(".copilot", "instructions"):
		return ".instructions.md"
	case filepath.Join(".claude", "rules"), filepath.Join(".claude", "commands"):
		return ".md"
	default:
		return ""
	}
}

func workspaceSettingsDiscoveryFileSuffix(key string) string {
	if key == "instructionDirectories" {
		return ".instructions.md"
	}
	return ""
}

func hashWorkspaceDiscoveryFile(ancestorRoot *os.Root, rel string, scanImports bool) ([]byte, bool, error) {
	if scanImports {
		return hashWorkspaceInstructionFile(ancestorRoot, rel)
	}
	file, present, err := openWorkspaceRegularFile(ancestorRoot, rel)
	if err != nil || !present {
		return nil, present, err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return nil, false, err
	}
	return workspaceFileDigest(hash.Sum(nil)), true, nil
}

func workspaceFileDigest(sum []byte) []byte {
	return []byte("sha256:" + hex.EncodeToString(sum))
}

func openWorkspaceRegularFile(ancestorRoot *os.Root, rel string) (*os.File, bool, error) {
	_, err := ancestorRoot.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	info, err := ancestorRoot.Stat(rel)
	if err != nil {
		return nil, true, fmt.Errorf("resolving %q: %w", rel, err)
	}
	if !info.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%q is not a regular file", rel)
	}
	file, err := ancestorRoot.Open(rel)
	if err != nil {
		return nil, true, err
	}
	openedInfo, statErr := file.Stat()
	if statErr != nil || !openedInfo.Mode().IsRegular() {
		return nil, true, errors.Join(
			statErr,
			func() error {
				if statErr == nil {
					return fmt.Errorf("%q changed to a non-regular file", rel)
				}
				return nil
			}(),
			file.Close(),
		)
	}
	return file, true, nil
}

// workspaceAncestorSkillAgentRoots returns every conventional and
// settings-selected repository skill/agent root visible from a custom
// workspace. Absent conventional roots still participate in lexical overlap
// checks because creating the workspace would otherwise create a discovery
// root that was not present during admission.
func workspaceAncestorSkillAgentRoots(workspaceRoot string) ([]string, error) {
	canonicalRoot, err := canonicalPlacementPath(workspaceRoot)
	if err != nil {
		return nil, err
	}
	conventional := []string{
		filepath.Join(".github", "skills"),
		filepath.Join(".copilot", "skills"),
		filepath.Join(".claude", "skills"),
		filepath.Join(".agents", "skills"),
		filepath.Join(".github", "agents"),
		filepath.Join(".copilot", "agents"),
		filepath.Join(".claude", "agents"),
	}
	var roots []string
	for dir := canonicalRoot; ; {
		if workspaceAncestorDiscoveryBoundary(dir) {
			break
		}
		for _, rel := range conventional {
			roots = append(roots, filepath.Join(dir, rel))
		}
		info, statErr := os.Stat(dir)
		if statErr == nil && info.IsDir() {
			selected, selectErr := workspaceAncestorPlacementSkillAgentRoots(dir)
			if selectErr != nil {
				return nil, selectErr
			}
			roots = append(roots, selected...)
		} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return nil, fmt.Errorf("checking workspace ancestor %q: %w", dir, statErr)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return roots, nil
}

// workspaceAncestorPlacementSkillAgentRoots inspects settings through the same
// retained-root reader used for cache inputs. Placement admits absolute roots,
// because those values can still select the custom workspace even when cache
// fingerprinting must reject them.
func workspaceAncestorPlacementSkillAgentRoots(ancestor string) ([]string, error) {
	effective, err := workspaceAncestorPlacementEffectiveDiscoveryDirectories(ancestor)
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, family := range effective {
		if family.key != "skillDirectories" && family.key != "agentDirectories" {
			continue
		}
		for _, rawDir := range family.dirs {
			discoveryDir, err := resolveWorkspaceSettingsPlacementDirectory(ancestor, rawDir)
			if err != nil {
				return nil, err
			}
			roots = append(roots, discoveryDir)
		}
	}
	return roots, nil
}

func workspaceAncestorPlacementEffectiveDiscoveryDirectories(
	ancestor string,
) ([]workspaceDiscoveryDirectory, error) {
	canonicalAncestor, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return nil, fmt.Errorf("resolving workspace ancestor %q: %w", ancestor, err)
	}
	ancestorRoot, err := os.OpenRoot(canonicalAncestor)
	if err != nil {
		return nil, fmt.Errorf("opening workspace ancestor %q: %w", ancestor, err)
	}
	defer func() { _ = ancestorRoot.Close() }()

	var effective []workspaceDiscoveryDirectory
	for _, rel := range []string{
		filepath.Join(".github", "copilot", "settings.json"),
		filepath.Join(".github", "copilot", "settings.local.json"),
	} {
		content, _, present, err := readWorkspaceAncestorSettingsFile(ancestorRoot, rel)
		if err != nil {
			return nil, err
		}
		if !present {
			continue
		}
		dirs, err := workspaceDiscoveryDirectories(content)
		if err != nil {
			return nil, fmt.Errorf("parsing workspace ancestor settings %q for placement: %w", rel, err)
		}
		effective = mergeWorkspaceDiscoveryDirectories(effective, dirs)
	}
	return effective, nil
}

func resolveWorkspaceSettingsPlacementDirectory(ancestor, rawDir string) (string, error) {
	trimmed := strings.TrimSpace(rawDir)
	if strings.HasPrefix(trimmed, "~") || strings.ContainsAny(trimmed, "$%*?[]") {
		return "", fmt.Errorf("configured workspace discovery directory %q uses unsupported expansion syntax", rawDir)
	}
	if filepath.IsAbs(trimmed) {
		return canonicalPlacementPath(trimmed)
	}
	rel, err := resolveWorkspaceSettingsDiscoveryDirectory(trimmed)
	if err != nil {
		return "", err
	}
	return filepath.Join(ancestor, filepath.FromSlash(rel)), nil
}

func workspaceAncestorDiscoveryBoundary(path string) bool {
	clean := filepath.Clean(path)
	if filepath.Dir(clean) == clean {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(home, clean)
	return err == nil && rel == "."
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
