package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/microsoft/waza/internal/hooks"
	"github.com/microsoft/waza/internal/mcpmock"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/rootedfile"
)

const maxClearEntryBytes = 16 << 20

// Cache provides caching for evaluation results
type Cache struct {
	dir string
	mu  sync.Mutex
	// runOutputs are per-run output names, written outside the runner, that
	// must not enter the key when they sit beneath a skill directory.
	runOutputs []ExcludeEntry
}

// New creates a new cache instance with the specified directory
func New(dir string) *Cache {
	return &Cache{dir: dir}
}

// ExcludeRunOutputs records generated output names, such as timestamped
// result directories and session logs, to skip when fingerprinting skill
// directories for this cache.
func (c *Cache) ExcludeRunOutputs(entries ...ExcludeEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runOutputs = append(c.runOutputs, entries...)
}

// RunOutputs returns the entries recorded by ExcludeRunOutputs; a nil cache
// has none.
func (c *Cache) RunOutputs() []ExcludeEntry {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.runOutputs)
}

// Dir returns the directory cache entries are written to.
func (c *Cache) Dir() string {
	return c.dir
}

// CacheKey generates a unique cache key for a test case run
// The key is based on:
// - spec content (name, config, graders)
// - task content (test case definition)
// - model ID
// - fixture file hashes
// - the task's effective MCP mocks, with fixture contents resolved
// - lifecycle hooks and eval inputs when hooks are configured
// - consumed skill, agent, instruction and context bytes (CacheKeyWithInputs)
// MCP fixtures use fixtureDir as their base; use CacheKeyWithSpecDir when the
// eval and task resource directories differ.
func CacheKey(spec *models.EvalSpec, task *models.TestCase, fixtureDir string) (string, error) {
	return CacheKeyWithSpecDir(spec, task, fixtureDir, fixtureDir)
}

// CacheKeyWithSpecDir resolves MCP fixtures relative to the eval directory,
// independently of the task resource directory.
func CacheKeyWithSpecDir(spec *models.EvalSpec, task *models.TestCase, fixtureDir, specDir string) (string, error) {
	return CacheKeyWithInputs(spec, task, fixtureDir, specDir, nil)
}

// ConsumedInputs are the bytes request construction reads beyond the
// declarations hashed by CacheKeyWithSpecDir: context fixtures, instruction
// files, the selected skill or agent definition, and skill/agent directory trees.
type ConsumedInputs struct {
	// CustomWorkspaceRoot separates custom-root runs from default temp runs
	// without exposing or fingerprinting the selected absolute path. Callers
	// also populate Files with effective workspace_ancestor_instruction entries
	// for custom roots.
	CustomWorkspaceRoot bool
	// Files are fingerprinted in order, since order can change the request.
	Files []ConsumedFile
	// SkillDirs are hashed recursively, in precedence order.
	SkillDirs []string
	// AgentDirs are hashed recursively in SDK discovery order.
	AgentDirs []string
	// ExcludePaths are run outputs (cache, transcripts, snapshots) that may
	// live beneath a skill or agent directory and must not feed back into the key.
	ExcludePaths []string
	// ExcludeEntries are run outputs whose names are generated per run (such
	// as timestamped results), matched by name only within one directory.
	ExcludeEntries []ExcludeEntry
}

// ExcludeEntry skips selected entries directly inside Dir, leaving other
// content in Dir hashed.
type ExcludeEntry struct {
	Dir string
	// NamePattern selects entries by filepath.Match within Dir.
	NamePattern string
	// DirOnly limits NamePattern to directories.
	DirOnly bool
}

// treeExclusions are the resolved run outputs skipped while hashing skill trees.
type treeExclusions struct {
	paths   map[string]bool
	entries map[string][]ExcludeEntry
}

func newTreeExclusions(inputs *ConsumedInputs) *treeExclusions {
	ex := &treeExclusions{paths: map[string]bool{}, entries: map[string][]ExcludeEntry{}}
	for _, path := range inputs.ExcludePaths {
		if path != "" {
			ex.paths[canonicalPath(path)] = true
		}
	}
	for _, entry := range inputs.ExcludeEntries {
		if entry.Dir != "" && entry.NamePattern != "" {
			dir := canonicalPath(entry.Dir)
			ex.entries[dir] = append(ex.entries[dir], entry)
		}
	}
	return ex
}

func (ex *treeExclusions) skip(dir, name string, isDir bool) bool {
	if ex.paths[filepath.Join(dir, name)] {
		return true
	}
	for _, entry := range ex.entries[dir] {
		if entry.DirOnly && !isDir {
			continue
		}
		if ok, err := filepath.Match(entry.NamePattern, name); err == nil && ok {
			return true
		}
	}
	return false
}

// ConsumedFile is one file's content as consumed by request construction.
type ConsumedFile struct {
	Role    string
	Path    string
	Content []byte
}

// skipSkillTreeDir reports directories not fingerprinted inside skill trees.
// Only VCS metadata is skipped: it changes with ordinary git use and is not
// skill content. Run outputs are excluded by path instead.
func skipSkillTreeDir(name string) bool {
	return name == ".git"
}

// CacheKeyWithInputs extends CacheKeyWithSpecDir with the content of consumed
// inputs, so editing a skill, instruction file or context fixture in place
// does not reuse an outcome produced from the previous bytes. Any unreadable
// input returns an error, which callers treat as "do not cache".
func CacheKeyWithInputs(spec *models.EvalSpec, task *models.TestCase, fixtureDir, specDir string, inputs *ConsumedInputs) (string, error) {
	h := sha256.New()

	// Include spec identity
	if err := writeString(h, spec.Name); err != nil {
		return "", err
	}
	if err := writeString(h, spec.SkillName); err != nil {
		return "", err
	}

	// Include config (model, engine, timeout, runs)
	if err := writeString(h, spec.Config.ModelID); err != nil {
		return "", err
	}
	if err := writeString(h, spec.Config.ReasoningEffort); err != nil {
		return "", err
	}
	if err := writeString(h, spec.Config.JudgeModel); err != nil {
		return "", err
	}
	if err := writeString(h, spec.Config.JudgeReasoningEffort); err != nil {
		return "", err
	}
	if err := writeString(h, spec.Config.EngineType); err != nil {
		return "", err
	}
	mode := spec.Config.WorkspaceCapture
	switch mode {
	case "", "full":
		mode = "full"
	case "none":
	default:
		return "", fmt.Errorf("invalid workspace capture mode %q", mode)
	}
	// Older keys did not distinguish capture modes and may contain no-capture
	// results, so neither mode can safely reuse them.
	if err := writeString(h, "workspace-capture-v1"); err != nil {
		return "", err
	}
	if err := writeString(h, mode); err != nil {
		return "", err
	}
	if err := writeInt(h, spec.Config.TimeoutSec); err != nil {
		return "", err
	}
	if err := writeInt(h, spec.Config.TrialsPerTask); err != nil {
		return "", err
	}
	if err := writeInt(h, spec.Config.MaxAttempts); err != nil {
		return "", err
	}
	// Skill disabling changes request construction even when normalized skill
	// declarations are otherwise identical.
	if err := writeSkillRoutingFlags(
		h,
		spec.Config.TriggerSkillRouting,
		spec.SkillsDisabledForTask(task.SkillPaths),
	); err != nil {
		return "", err
	}
	// Written only when enabled so existing cache keys stay unchanged.
	if spec.Config.NativeUserInput {
		if err := writeString(h, "native_user_input"); err != nil {
			return "", err
		}
	}

	// Include skill and optional agent paths. Agent declarations are salted only
	// when present so existing skill-only cache keys stay byte-identical.
	discoveryJSON, err := marshalDiscoveryPaths(spec.Config.SkillPaths, spec.Config.AgentPaths)
	if err != nil {
		return "", err
	}
	if _, err := h.Write(discoveryJSON); err != nil {
		return "", err
	}

	// Include graders configuration, including exact frozen-evidence fixture
	// declarations. Task-level declarations are covered by taskJSON below.
	gradersJSON, err := json.Marshal(spec.Graders)
	if err != nil {
		return "", fmt.Errorf("marshaling graders: %w", err)
	}
	if _, err := h.Write(gradersJSON); err != nil {
		return "", err
	}

	if len(spec.Hooks.BeforeRun)+len(spec.Hooks.AfterRun)+len(spec.Hooks.BeforeTask)+len(spec.Hooks.AfterTask) > 0 {
		if err := writeString(h, "hook-inputs-v1"); err != nil {
			return "", err
		}
		hookContextJSON, err := json.Marshal(struct {
			Hooks  hooks.HooksConfig `json:"hooks"`
			Inputs map[string]string `json:"inputs"`
		}{
			Hooks:  spec.Hooks,
			Inputs: spec.Inputs,
		})
		if err != nil {
			return "", fmt.Errorf("marshaling hook cache context: %w", err)
		}
		if _, err := h.Write(hookContextJSON); err != nil {
			return "", err
		}
	}

	// Include task definition
	cacheTask := *task
	cacheTask.SkillPaths = models.NormalizeSkillPaths(task.SkillPaths)
	taskJSON, err := json.Marshal(&cacheTask)
	if err != nil {
		return "", fmt.Errorf("marshaling task: %w", err)
	}
	if _, err := h.Write(taskJSON); err != nil {
		return "", err
	}

	// Include fixture files from resources
	var fixtures []string
	for _, res := range task.Stimulus.Resources {
		if res.Location != "" {
			fixtures = append(fixtures, res.Location)
		}
	}
	if err := hashFixtures(h, fixtureDir, fixtures); err != nil {
		return "", fmt.Errorf("hashing fixtures: %w", err)
	}

	// Hash each task's effective mocks (task overrides applied), so an edited
	// task or inherited eval mock does not reuse an outcome from different responses.
	if effective := models.EffectiveMCPMocks(spec, task); len(effective) > 0 {
		resolved := make(map[string]*mcpmock.Config, len(effective))
		for _, mock := range effective {
			cfg, err := mcpmock.FromEvalConfigOfflineWithVersion(mock, specDir, spec.SchemaVersion)
			if err != nil {
				return "", fmt.Errorf("resolving MCP mock %q for cache: %w", mock.Name, err)
			}
			resolved[cfg.Name] = cfg
		}
		// Earlier keys omitted MCP mocks, so salt only MCP-backed keys to
		// invalidate entries that could not reflect their mock configuration.
		if err := writeString(h, "mcp-mock-attempt-v1"); err != nil {
			return "", err
		}
		mocksJSON, err := json.Marshal(resolved)
		if err != nil {
			return "", fmt.Errorf("marshaling MCP mocks for cache: %w", err)
		}
		if _, err := h.Write(mocksJSON); err != nil {
			return "", err
		}
	}

	// Always salted: earlier keys ignored consumed inputs (including eval-level
	// instruction files), so no earlier entry can be shown to match them.
	if err := hashConsumedInputs(h, inputs); err != nil {
		return "", fmt.Errorf("hashing consumed inputs: %w", err)
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashConsumedInputs(h io.Writer, inputs *ConsumedInputs) error {
	if err := writeString(h, "consumed-inputs-v1"); err != nil {
		return err
	}
	if inputs == nil {
		return nil
	}
	if inputs.CustomWorkspaceRoot {
		for _, s := range []string{"workspace-root-mode-v1", "custom"} {
			if err := writeString(h, s); err != nil {
				return err
			}
		}
	}
	for _, file := range inputs.Files {
		sum := sha256.Sum256(file.Content)
		for _, s := range []string{"file", file.Role, file.Path, hex.EncodeToString(sum[:])} {
			if err := writeString(h, s); err != nil {
				return err
			}
		}
	}
	excluded := newTreeExclusions(inputs)
	if err := hashConsumedDirectories(h, excluded, inputs.SkillDirs, "skill"); err != nil {
		return err
	}
	return hashConsumedDirectories(h, excluded, inputs.AgentDirs, "agent")
}

// hashConsumedDirectories fingerprints one ordered discovery tree kind while
// keeping skill and agent hash ordering distinct in cache input bytes.
func hashConsumedDirectories(h io.Writer, excluded *treeExclusions, dirs []string, kind string) error {
	for i, dir := range dirs {
		if err := writeString(h, kind+"-dir"); err != nil {
			return err
		}
		if err := writeInt(h, i); err != nil {
			return err
		}
		if err := hashSkillTree(h, dir, excluded); err != nil {
			return fmt.Errorf("%s directory %s: %w", kind, dir, err)
		}
	}
	return nil
}

// marshalDiscoveryPaths preserves the historical skill declaration bytes and
// appends a versioned agent declaration only when agent discovery is enabled.
func marshalDiscoveryPaths(skillPaths []string, agentPaths models.AgentPathList) ([]byte, error) {
	encoded, err := json.Marshal(models.NormalizeSkillPaths(skillPaths))
	if err != nil {
		return nil, fmt.Errorf("marshaling skill paths: %w", err)
	}
	if len(agentPaths) == 0 {
		return encoded, nil
	}
	agents, err := json.Marshal(agentPaths)
	if err != nil {
		return nil, fmt.Errorf("marshaling agent paths: %w", err)
	}
	encoded = append(encoded, "agent-paths-v1\x00"...)
	return append(encoded, agents...), nil
}

// canonicalPath resolves symlinks when the path exists, so exclusions match
// the resolved paths visited by hashSkillTree.
func canonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return filepath.Clean(abs)
}

// hashSkillTree writes each entry's slash-separated relative path and file
// content digest in lexical order. Symlinks are followed, with directory
// cycles recorded rather than revisited, so linked content is fingerprinted.
func hashSkillTree(h io.Writer, root string, excluded *treeExclusions) error {
	resolved, err := filepath.EvalSymlinks(root)
	if os.IsNotExist(err) {
		return writeString(h, "missing")
	}
	if err != nil {
		return err
	}
	resolved = canonicalPath(resolved)
	info, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if err := writeString(h, "file"); err != nil {
			return err
		}
		return hashFileDigest(h, resolved)
	}
	return hashSkillDir(h, resolved, "", map[string]bool{resolved: true}, excluded)
}

func hashSkillDir(h io.Writer, dir, rel string, active map[string]bool, excluded *treeExclusions) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		entryRel := entry.Name()
		if rel != "" {
			entryRel = rel + "/" + entry.Name()
		}
		if excluded.skip(dir, entry.Name(), entry.IsDir()) {
			continue
		}
		target := path
		if entry.Type()&fs.ModeSymlink != 0 {
			target, err = filepath.EvalSymlinks(path)
			if os.IsNotExist(err) {
				if err := writeString(h, entryRel); err != nil {
					return err
				}
				if err := writeString(h, "dangling-symlink"); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
		}
		info, err := os.Stat(target)
		if err != nil {
			return err
		}
		if skipResolvedHashEntry(excluded, dir, entry, target, info.IsDir()) {
			continue
		}
		// Directories are not recorded on their own: run outputs may create
		// them (and their ancestors) after the first run, while every
		// retained file still enters the key under its relative path.
		if info.IsDir() {
			if active[target] {
				if err := writeString(h, entryRel); err != nil {
					return err
				}
				if err := writeString(h, "symlink-cycle"); err != nil {
					return err
				}
				continue
			}
			active[target] = true
			err := hashSkillDir(h, target, entryRel, active, excluded)
			delete(active, target)
			if err != nil {
				return err
			}
			continue
		}
		if err := writeString(h, entryRel); err != nil {
			return err
		}
		switch {
		case info.Mode().IsRegular():
			if err := hashFileDigest(h, target); err != nil {
				return err
			}
		default:
			if err := writeString(h, "irregular"); err != nil {
				return err
			}
		}
	}
	return nil
}

// skipResolvedHashEntry applies exclusions that require the resolved file kind
// and preserves the VCS-directory omission for direct and symlinked entries.
func skipResolvedHashEntry(excluded *treeExclusions, dir string, entry fs.DirEntry, target string, isDir bool) bool {
	if excluded.skip(dir, entry.Name(), isDir) {
		return true
	}
	if entry.Type()&fs.ModeSymlink != 0 && excluded.skip(filepath.Dir(target), filepath.Base(target), isDir) {
		return true
	}
	return isDir && skipSkillTreeDir(entry.Name())
}

func hashFileDigest(h io.Writer, path string) error {
	digest := sha256.New()
	if err := hashFile(digest, path); err != nil {
		return err
	}
	return writeString(h, hex.EncodeToString(digest.Sum(nil)))
}

// RecordedMCPMocksMatch reports whether a cached outcome is safe to reuse for
// the given effective MCP mocks. Keys written before MCP mocks were hashed
// ignored eval-level mocks, so a mocked outcome can sit under the key a task
// without mocks now computes. An outcome whose runs record a mocked MCP
// dependency that is not currently mocked must be re-run. Runs that predate
// recorded dependency modes cannot be checked.
func RecordedMCPMocksMatch(outcome *models.TestOutcome, effective []models.MCPMockConfig) bool {
	if outcome == nil {
		return true
	}
	mocked := make(map[string]bool, len(effective))
	for _, mock := range effective {
		mocked[strings.TrimSpace(mock.Name)] = true
	}
	for _, run := range outcome.Runs {
		for _, mode := range run.DependencyModes {
			if mode.Kind == "mcp" && mode.Mode == "mocked" && !mocked[mode.Name] {
				return false
			}
		}
	}
	return true
}

// Get retrieves a cached test outcome if it exists
func (c *Cache) Get(key string) (*models.TestOutcome, bool) {
	if c.dir == "" {
		return nil, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	path := c.cachePath(key)
	data, err := os.ReadFile(path)
	if err != nil {
		// Cache miss
		return nil, false
	}

	var outcome models.TestOutcome
	if err := json.Unmarshal(data, &outcome); err != nil {
		// Invalid cache entry, treat as miss
		return nil, false
	}

	return &outcome, true
}

// Put stores a test outcome in the cache
func (c *Cache) Put(key string, outcome *models.TestOutcome) error {
	if c.dir == "" {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// Ensure cache directory exists
	if err := os.MkdirAll(c.dir, 0755); err != nil {
		return fmt.Errorf("creating cache directory: %w", err)
	}

	data, err := json.MarshalIndent(outcome, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling outcome: %w", err)
	}

	path := c.cachePath(key)
	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("writing cache file: %w", err)
	}

	return nil
}

// Clear removes all cached results
func (c *Cache) Clear() error {
	return c.clear(removeClearEntries)
}

func (c *Cache) clear(removeEntries func(*os.Root) error) error {
	if c.dir == "" {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	root, err := os.OpenRoot(c.dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("opening cache directory: %w", err)
	}
	if err := errors.Join(clearRoot(root, c.dir, removeEntries), root.Close()); err != nil {
		return fmt.Errorf("clearing cache directory: %w", err)
	}

	return os.Remove(c.dir)
}

func clearRoot(root *os.Root, path string, removeEntries func(*os.Root) error) error {
	info, err := root.Stat(".")
	if err != nil {
		return err
	}
	if err := confirmClearDirectory(path, info); err != nil {
		return err
	}
	if err := removeEntries(root); err != nil {
		return err
	}
	return confirmClearDirectory(path, info)
}

func confirmClearDirectory(path string, original fs.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) {
		return fmt.Errorf("cache directory %q changed - refusing to delete for safety", path)
	}
	return nil
}

func removeClearEntries(root *os.Root) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return fmt.Errorf("reading cache directory: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return fmt.Errorf("cache directory contains subdirectories - refusing to delete for safety")
		}
		if filepath.Ext(entry.Name()) != ".json" {
			return fmt.Errorf("cache directory contains non-cache files - refusing to delete for safety")
		}
		info := validCacheEntry(root, entry.Name())
		if info == nil {
			return fmt.Errorf("cache directory contains non-cache JSON file %q - refusing to delete for safety", entry.Name())
		}
		if err := removeClearEntry(root, entry.Name(), info); err != nil {
			return err
		}
	}
	return nil
}

func removeClearEntry(root *os.Root, name string, validated fs.FileInfo) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(validated, info) || info.Size() != validated.Size() || !info.ModTime().Equal(validated.ModTime()) {
		return fmt.Errorf("cache file %q changed - refusing to delete for safety", name)
	}
	return root.Remove(name)
}

// validCacheEntry accepts only bounded, regular files containing a Waza TestOutcome.
func validCacheEntry(root *os.Root, name string) fs.FileInfo {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxClearEntryBytes {
		return nil
	}
	file, err := rootedfile.Open(root, name)
	if err != nil {
		return nil
	}
	defer file.Close() //nolint:errcheck // read-only handle
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, maxClearEntryBytes+1))
	if err != nil || len(data) > maxClearEntryBytes || !isCacheOutcome(data) {
		return nil
	}
	return info
}

func isCacheOutcome(data []byte) bool {
	if err := models.ValidateCacheOutcomeJSON(data); err != nil {
		return false
	}
	var outcome models.TestOutcome
	if err := json.Unmarshal(data, &outcome); err != nil || outcome.TestID == "" {
		return false
	}
	switch outcome.Status {
	case models.StatusPassed, models.StatusFailed, models.StatusError, models.StatusSkipped, models.StatusNA:
		return true
	default:
		return false
	}
}

// cachePath returns the file path for a cache key
func (c *Cache) cachePath(key string) string {
	return filepath.Join(c.dir, key+".json")
}

// HasNonDeterministicGraders checks if any graders are non-deterministic
// Non-deterministic graders include: behavior and prompt
func HasNonDeterministicGraders(spec *models.EvalSpec) bool {
	for _, g := range spec.Graders {
		if isNonDeterministicGrader(g.Kind) {
			return true
		}
	}
	return false
}

// HasNonDeterministicTaskGraders checks task and checkpoint graders that must
// be run each time instead of reusing a cached outcome.
func HasNonDeterministicTaskGraders(task *models.TestCase) bool {
	if task == nil {
		return false
	}
	if task.Expectation.BehaviorRules.HasRules() {
		return true
	}
	for _, grader := range task.Validators {
		if isNonDeterministicGrader(grader.Kind) {
			return true
		}
	}
	for _, checkpoint := range task.Checkpoints {
		for _, grader := range checkpoint.Graders {
			if isNonDeterministicGrader(grader.Kind) {
				return true
			}
		}
	}
	return false
}

func isNonDeterministicGrader(kind models.GraderKind) bool {
	return kind == models.GraderKindBehavior || kind == models.GraderKindPrompt
}

// Helper functions

func writeString(w io.Writer, s string) error {
	// Write string with null byte delimiter to prevent hash collisions
	_, err := w.Write([]byte(s + "\x00"))
	return err
}

func writeInt(w io.Writer, i int) error {
	// Write int with null byte delimiter to prevent hash collisions
	_, err := fmt.Fprintf(w, "%d\x00", i)
	return err
}

func writeBool(w io.Writer, value bool) error {
	_, err := fmt.Fprintf(w, "%t\x00", value)
	return err
}

const skillRoutingAvailabilityVersion = "trigger_skill_routing_availability:skill_md_v1"

// writeSkillRoutingFlags serializes execution policy flags as one cache-key
// field without increasing the cache-key function's control-flow complexity.
func writeSkillRoutingFlags(w io.Writer, triggerRouting, skillsDisabled bool) error {
	if err := writeBool(w, triggerRouting); err != nil {
		return err
	}
	// Routing availability now requires a SKILL.md in the session skill roots
	// (#1688), so results cached under the old check are not reused. Written
	// only when routing is configured so every other key stays unchanged.
	if triggerRouting {
		if err := writeString(w, skillRoutingAvailabilityVersion); err != nil {
			return err
		}
	}
	return writeBool(w, skillsDisabled)
}

func hashFixtures(h io.Writer, fixtureDir string, fixtures []string) error {
	if len(fixtures) == 0 {
		return nil
	}

	// Sort fixtures for deterministic hashing
	sortedFixtures := make([]string, len(fixtures))
	copy(sortedFixtures, fixtures)
	sort.Strings(sortedFixtures)

	for _, fixture := range sortedFixtures {
		// Resolve fixture path
		fixturePath := fixture
		if !filepath.IsAbs(fixturePath) && fixtureDir != "" {
			fixturePath = filepath.Join(fixtureDir, fixture)
		}

		// Hash the file content
		if err := hashFile(h, fixturePath); err != nil {
			// If file doesn't exist, include the path in hash anyway
			// This ensures cache invalidation if fixtures are added/removed
			if os.IsNotExist(err) {
				if err := writeString(h, fixture); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("hashing fixture %s: %w", fixture, err)
		}
	}

	return nil
}

func hashFile(h io.Writer, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // read-only handle; io.Copy already reports any read failure

	if _, err := io.Copy(h, f); err != nil {
		return err
	}

	return nil
}
