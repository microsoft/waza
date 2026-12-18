package optimizer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
)

// Split is one disjoint, pinned set of task IDs.
type Split struct {
	Name    string   `json:"name"`
	Tags    []string `json:"tags"`
	TestIDs []string `json:"test_ids"`
}

// ConfigPin records the harness settings that must not change mid-run.
type ConfigPin struct {
	Executor        string `json:"executor"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	TrialsPerTask   int    `json:"trials_per_task"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
}

// SuitePin fixes the evaluation suite for the whole optimization run. It is
// recomputed before every evaluation; any drift fails with suite_changed.
type SuitePin struct {
	SpecPath                    string    `json:"spec_path"`
	SpecDigest                  string    `json:"spec_dir_digest"`
	ContextDir                  string    `json:"context_dir,omitempty"`
	ContextDigest               string    `json:"context_dir_digest,omitempty"`
	WorkspaceRoot               string    `json:"workspace_root,omitempty"`
	WorkspaceInstructionsDigest string    `json:"workspace_instructions_digest,omitempty"`
	Config                      ConfigPin `json:"config"`
	WazaVersion                 string    `json:"waza_version"`
	Optimization                Split     `json:"optimization"`
	Qualification               Split     `json:"qualification"`
}

// SuiteOptions selects the suite and its splits.
type SuiteOptions struct {
	SpecPath          string
	ContextDir        string
	WorkspaceRoot     string
	Target            Target
	OptimizationTags  []string
	QualificationTags []string
	// ExcludeDirs are skipped when digesting the spec directory (for example
	// the optimizer output directory when it lives beside the suite).
	ExcludeDirs []string
	WazaVersion string
	ModelID     string
	Now         time.Time
}

// PinSuite admits a suite for optimization and returns its pin. Admission is
// conservative: features that could leak state between candidates or splits,
// or that would bypass candidate materialization, are rejected.
func PinSuite(opts SuiteOptions) (*SuitePin, error) {
	if len(opts.OptimizationTags) == 0 || len(opts.QualificationTags) == 0 {
		return nil, newError(CategoryInvalidConfig, "--optimization-tag and --qualification-tag are both required")
	}
	specPath, err := filepath.Abs(opts.SpecPath)
	if err != nil {
		return nil, wrapError(CategoryInvalidConfig, err, "resolving spec path")
	}
	spec, err := models.LoadEvalSpecOffline(specPath)
	if err != nil {
		return nil, wrapError(CategoryInvalidSuite, err, "loading %s", opts.SpecPath)
	}
	specDir := filepath.Dir(specPath)
	if err := admitSpec(spec, opts.Target); err != nil {
		return nil, err
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	cases, err := orchestration.LoadSelectedTestCasesOffline(spec, specDir, now)
	if err != nil {
		return nil, wrapError(CategoryInvalidSuite, err, "loading tasks")
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		if strings.TrimSpace(tc.TestID) == "" {
			return nil, newError(CategoryInvalidSuite, "task %q has no id; optimizer splits require explicit task ids", tc.DisplayName)
		}
		if seen[tc.TestID] {
			return nil, newError(CategoryInvalidSuite, "duplicate task id %q", tc.TestID)
		}
		seen[tc.TestID] = true
		if err := admitTask(tc, opts.Target); err != nil {
			return nil, err
		}
	}
	opt := selectSplit(SplitOptimization, cases, opts.OptimizationTags)
	qual := selectSplit(SplitQualification, cases, opts.QualificationTags)
	if len(opt.TestIDs) == 0 {
		return nil, newError(CategoryInvalidSuite, "no active tasks match --optimization-tag %v", opts.OptimizationTags)
	}
	if len(qual.TestIDs) == 0 {
		return nil, newError(CategoryInvalidSuite, "no active tasks match --qualification-tag %v", opts.QualificationTags)
	}
	for _, id := range opt.TestIDs {
		if slices.Contains(qual.TestIDs, id) {
			return nil, newError(CategoryInvalidSuite, "task %q is in both the optimization and qualification splits", id)
		}
	}
	selected := make([]*models.TestCase, 0, len(opt.TestIDs)+len(qual.TestIDs))
	for _, tc := range cases {
		if slices.Contains(opt.TestIDs, tc.TestID) || slices.Contains(qual.TestIDs, tc.TestID) {
			selected = append(selected, tc)
		}
	}
	if err := models.ValidateWorkspaceCapture(spec, selected); err != nil {
		return nil, wrapError(CategoryInvalidSuite, err, "workspace capture admission")
	}

	contextDir := opts.ContextDir
	if contextDir == "" {
		if def := filepath.Join(specDir, "fixtures"); dirExists(def) {
			contextDir = def
		}
	}
	if contextDir != "" {
		if contextDir, err = filepath.Abs(contextDir); err != nil {
			return nil, wrapError(CategoryInvalidConfig, err, "resolving context dir")
		}
	}
	if opts.Target == TargetContextOverlay && contextDir == "" {
		return nil, newError(CategoryInvalidConfig, "the context-overlay target needs a context directory (--context-dir or <spec-dir>/fixtures)")
	}
	if err := admitDependencies(spec, cases, specDir, contextDir); err != nil {
		return nil, err
	}
	if err := validateOptimizerWorkspaceAdmission(opts, spec, specDir, contextDir, selected); err != nil {
		return nil, err
	}
	model := spec.Config.ModelID
	if opts.ModelID != "" {
		model = opts.ModelID
	}
	pin := &SuitePin{
		SpecPath:      specPath,
		WorkspaceRoot: opts.WorkspaceRoot,
		Config: ConfigPin{
			Executor:        spec.Config.EngineType,
			Model:           model,
			ReasoningEffort: spec.Config.ReasoningEffort,
			TrialsPerTask:   spec.Config.TrialsPerTask,
			TimeoutSeconds:  spec.Config.TimeoutSec,
		},
		WazaVersion:   opts.WazaVersion,
		ContextDir:    contextDir,
		Optimization:  opt,
		Qualification: qual,
	}
	if err := pin.digest(opts.ExcludeDirs, false); err != nil {
		return nil, err
	}
	return pin, nil
}

// validateOptimizerWorkspaceAdmission keeps optimizer candidate workspaces
// outside pinned fixtures and every effective SDK discovery tree.
func validateOptimizerWorkspaceAdmission(
	opts SuiteOptions,
	spec *models.EvalSpec,
	specDir, contextDir string,
	selected []*models.TestCase,
) error {
	if opts.Target == TargetSkillDirectory {
		if err := admitNoAmbientSkill(spec.SkillName); err != nil {
			return err
		}
	}
	fixturePlacementDir := contextDir
	if fixturePlacementDir == "" {
		fixturePlacementDir = specDir
	}
	if err := orchestration.ValidateTaskWorkspacePlacements(
		opts.WorkspaceRoot,
		fixturePlacementDir,
		specDir,
		selected,
	); err != nil {
		return wrapError(CategoryInvalidSuite, err, "workspace placement admission")
	}
	if err := orchestration.ValidateWorkspaceRootDiscoveryOverlap(
		opts.WorkspaceRoot,
		spec,
		specDir,
		selected,
	); err != nil {
		return wrapError(CategoryInvalidSuite, err, "workspace discovery placement admission")
	}
	if opts.WorkspaceRoot != "" {
		if err := orchestration.ValidateWorkspaceRootOverlap(opts.WorkspaceRoot, specDir); err != nil {
			return wrapError(
				CategoryInvalidSuite,
				err,
				"workspace root overlaps pinned spec directory",
			)
		}
	}
	return nil
}

// candidateSkillDisabled reports whether the suite's skill filtering would drop
// the candidate directory, which the evaluator materializes as ".../skill".
func candidateSkillDisabled(cfg models.Config) bool {
	cfg.SkillPaths = []string{filepath.Join("candidate", candidateSkillDirName)}
	return len(cfg.FilteredSkillPaths()) != 1
}

func admitSpec(spec *models.EvalSpec, target Target) error {
	h := spec.Hooks
	if len(h.BeforeRun)+len(h.AfterRun)+len(h.BeforeTask)+len(h.AfterTask) > 0 {
		return newError(CategoryInvalidSuite, "suites with hooks are not supported by the optimizer (hooks can carry state between candidates)")
	}
	if spec.Baseline {
		return newError(CategoryInvalidSuite, "baseline suites are not supported by the optimizer")
	}
	if spec.Scenario != "" {
		return newError(CategoryInvalidSuite, "scenario suites are not supported by the optimizer")
	}
	if len(spec.Config.AgentPaths) > 0 {
		return newError(CategoryInvalidSuite, "agent_directories is not supported by the optimizer (pin coverage does not yet hash resolved agent directories)")
	}
	if spec.Config.MaxAttempts > 1 {
		return newError(CategoryInvalidSuite, "max_attempts %d is not supported by the optimizer: the runner keeps only the final attempt, so an operational error followed by a passing retry would be lost; set max_attempts to 1", spec.Config.MaxAttempts)
	}
	if target == TargetSkillDirectory && candidateSkillDisabled(spec.Config) {
		return newError(CategoryInvalidSuite, "disabled_skills would remove the candidate skill directory, so every candidate would be evaluated without its skill; remove that entry for the skill-directory target")
	}
	for _, g := range spec.Graders {
		if reason := graderAdmissionIssue(g.Parameters); reason != "" {
			return newError(CategoryInvalidSuite, "grader %q %s", g.Identifier, reason)
		}
	}
	return nil
}

// graderAdmissionIssue explains why a grader cannot be used under the pin, or
// returns "" when it can.
func graderAdmissionIssue(p models.GraderParameters) string {
	if updatesSnapshots(p) {
		return "sets update_snapshots, which can rewrite pinned suite files during optimization"
	}
	if programTimeoutUnset(p) {
		return "has no positive timeout, so its limit would come from a .waza.yaml outside the pin; set config.timeout"
	}
	if key, value, ok := cwdRelativeDependency(p); ok {
		return fmt.Sprintf("sets %s %q, which graders read relative to the working directory rather than the pinned suite; use an absolute path inside the suite or an inline value", key, value)
	}
	return ""
}

// cwdRelativeDependency finds grader files that the graders resolve against
// the process working directory: json_schema schema_file, a prompt rubric
// file and trigger skill_path. Those files are outside the pin, so they could
// change between candidates without suite_changed.
func cwdRelativeDependency(p models.GraderParameters) (string, string, bool) {
	data, err := json.Marshal(p)
	if err != nil {
		return "", "", false
	}
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil {
		return "", "", false
	}
	for _, key := range []string{"schema_file", "skill_path", "rubric", "context_dir"} {
		value, _ := fields[key].(string)
		value = strings.TrimSpace(value)
		if value == "" || filepath.IsAbs(value) {
			continue
		}
		if key == "rubric" && !rubricFileRef(value) {
			continue // a built-in rubric name
		}
		return key, value, true
	}
	// Without a grader context_dir, diff snapshots resolve against the
	// working directory.
	if ctx, _ := fields["context_dir"].(string); strings.TrimSpace(ctx) == "" {
		expected, _ := fields["expected_files"].([]any)
		for _, item := range expected {
			entry, _ := item.(map[string]any)
			snapshot, _ := entry["snapshot"].(string)
			if snapshot = strings.TrimSpace(snapshot); snapshot != "" && !filepath.IsAbs(snapshot) {
				return "snapshot", snapshot, true
			}
		}
	}
	for _, ref := range programFileRefs(p) {
		if !filepath.IsAbs(ref) {
			return "program input", ref, true
		}
	}
	return "", "", false
}

// rubricFileRef mirrors how prompt graders tell a rubric file from a built-in
// rubric name.
func rubricFileRef(ref string) bool {
	return strings.HasSuffix(ref, ".md") || strings.HasPrefix(ref, ".") || strings.HasPrefix(ref, "~") || strings.ContainsAny(ref, `/\`)
}

// absoluteGraderRefs returns the absolute files a grader reads that the
// path-key walk does not cover: rubric files and program inputs.
func absoluteGraderRefs(p models.GraderParameters) []string {
	var refs []string
	if data, err := json.Marshal(p); err == nil {
		var fields map[string]any
		if json.Unmarshal(data, &fields) == nil {
			if rubric, _ := fields["rubric"].(string); filepath.IsAbs(strings.TrimSpace(rubric)) {
				refs = append(refs, strings.TrimSpace(rubric))
			}
		}
	}
	for _, ref := range programFileRefs(p) {
		if filepath.IsAbs(ref) {
			refs = append(refs, ref)
		}
	}
	return refs
}

func programTimeoutUnset(p models.GraderParameters) bool {
	switch v := p.(type) {
	case models.ProgramGraderParameters:
		return v.Timeout <= 0
	case *models.ProgramGraderParameters:
		return v != nil && v.Timeout <= 0
	}
	return false
}

var programScriptExts = []string{".py", ".js", ".mjs", ".cjs", ".ts", ".sh", ".bash", ".ps1", ".rb", ".pl", ".php", ".lua", ".jar", ".exe", ".bat", ".cmd"}

// programFileRefs returns the files a program grader runs or reads: a command
// given as a path, and arguments that are paths, script files or files present
// in the working directory. A command name resolved from PATH is not a file
// reference.
func programFileRefs(p models.GraderParameters) []string {
	var command string
	var args []string
	switch v := p.(type) {
	case models.ProgramGraderParameters:
		command, args = v.Command, v.Args
	case *models.ProgramGraderParameters:
		if v == nil {
			return nil
		}
		command, args = v.Command, v.Args
	default:
		return nil
	}
	var refs []string
	if command = strings.TrimSpace(command); filepath.IsAbs(command) || strings.ContainsAny(command, `/\`) {
		refs = append(refs, command)
	}
	for _, arg := range args {
		arg = strings.TrimSpace(arg)
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		if filepath.IsAbs(arg) || strings.ContainsAny(arg, `/\`) || slices.Contains(programScriptExts, strings.ToLower(filepath.Ext(arg))) {
			refs = append(refs, arg)
			continue
		}
		if _, err := os.Stat(arg); err == nil {
			refs = append(refs, arg)
		}
	}
	return refs
}

func updatesSnapshots(p models.GraderParameters) bool {
	switch v := p.(type) {
	case models.DiffGraderParameters:
		return v.UpdateSnapshots
	case *models.DiffGraderParameters:
		return v != nil && v.UpdateSnapshots
	case models.GenericGraderParameters:
		b, _ := v["update_snapshots"].(bool)
		return b
	}
	return false
}

// admitNoAmbientSkill rejects runs where a same-named skill is discoverable
// from the working directory: the runner and the Copilot executor search it
// before the candidate skill directory, so scores could reflect the ambient
// skill instead of the candidate.
func admitNoAmbientSkill(skillName string) error {
	if strings.TrimSpace(skillName) == "" {
		return nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return wrapError(CategoryInfrastructureFailure, err, "resolving working directory")
	}
	if execution.IsSkillAvailable([]string{cwd}, skillName) {
		return newError(CategoryInvalidSuite, "skill %q is discoverable from the working directory %s, which would shadow the candidate; run waza optimize from a directory without it", skillName, cwd)
	}
	return nil
}

func admitTask(tc *models.TestCase, target Target) error {
	if tc.AgentPaths != nil && len(*tc.AgentPaths) > 0 {
		return newError(CategoryInvalidSuite, "agent_directories is not supported by the optimizer (pin coverage does not yet hash resolved agent directories)")
	}
	graders := slices.Clone(tc.Validators)
	for _, cp := range tc.Checkpoints {
		graders = append(graders, cp.Graders...)
	}
	for _, g := range graders {
		if reason := graderAdmissionIssue(g.Parameters); reason != "" {
			return newError(CategoryInvalidSuite, "task %q grader %q %s", tc.TestID, g.Identifier, reason)
		}
	}
	if len(tc.Stimulus.Repos) > 0 {
		return newError(CategoryInvalidSuite, "task %q uses inputs.repos, which the pin cannot cover (repository contents and refs can change between evaluations)", tc.TestID)
	}
	switch target {
	case TargetSkillDirectory:
		if len(tc.SkillPaths) > 0 {
			return newError(CategoryInvalidSuite, "task %q sets skill_directories, which would bypass the candidate skill", tc.TestID)
		}
		if tc.ContextRoot != "" && !filepath.IsAbs(tc.ContextRoot) {
			return newError(CategoryInvalidSuite, "task %q sets a relative context_dir %q, which the runner resolves from the working directory rather than the pinned suite; use an absolute path inside the suite", tc.TestID, tc.ContextRoot)
		}
	case TargetContextOverlay:
		if tc.ContextRoot != "" {
			return newError(CategoryInvalidSuite, "task %q sets context_dir, which would bypass the candidate overlay", tc.TestID)
		}
		if _, ok := tc.Stimulus.Metadata["fixture"]; ok {
			return newError(CategoryInvalidSuite, "task %q sets inputs.context.fixture, which is read from the suite directory rather than the candidate overlay", tc.TestID)
		}
	}
	return nil
}

// admitDependencies keeps every file the suite can read inside the pinned
// suite and context directories, so the pin digests cover them. Task files
// must live under the suite directory, and path-valued fields must not use
// ".." or absolute paths outside the pinned roots.
func admitDependencies(spec *models.EvalSpec, cases []*models.TestCase, specDir, contextDir string) error {
	roots := []string{specDir}
	if contextDir != "" {
		roots = append(roots, contextDir)
	}
	files, err := spec.ResolveTestFiles(specDir)
	if err != nil {
		return wrapError(CategoryInvalidSuite, err, "resolving task files")
	}
	for _, f := range files {
		if !withinAny(f, roots[:1]) {
			return newError(CategoryInvalidSuite, "task file %s is outside the suite directory, so it cannot be pinned", f)
		}
	}
	if err := checkPathFields("suite", spec, roots); err != nil {
		return err
	}
	for _, g := range spec.Graders {
		if err := checkGraderRefs("suite", g.Identifier, g.Parameters, roots); err != nil {
			return err
		}
	}
	for _, tc := range cases {
		owner := fmt.Sprintf("task %q", tc.TestID)
		if err := checkPathFields(owner, tc, roots); err != nil {
			return err
		}
		graders := slices.Clone(tc.Validators)
		for _, cp := range tc.Checkpoints {
			graders = append(graders, cp.Graders...)
		}
		for _, g := range graders {
			if err := checkGraderRefs(owner, g.Identifier, g.Parameters, roots); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkGraderRefs keeps rubric files and program grader scripts inside the
// pinned roots, so changing a file outside the suite cannot change scores
// silently.
func checkGraderRefs(owner, name string, params models.GraderParameters, roots []string) error {
	for _, ref := range absoluteGraderRefs(params) {
		if !withinAny(ref, roots) {
			return newError(CategoryInvalidSuite, "%s grader %q reads %q outside the pinned suite and context directories", owner, name, ref)
		}
	}
	return nil
}

func checkPathFields(owner string, v any, roots []string) error {
	data, err := json.Marshal(v)
	if err != nil {
		return wrapError(CategoryInvalidSuite, err, "inspecting %s", owner)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return wrapError(CategoryInvalidSuite, err, "inspecting %s", owner)
	}
	var walk func(key string, node any) error
	walk = func(key string, node any) error {
		switch n := node.(type) {
		case map[string]any:
			for k, child := range n {
				if err := walk(k, child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range n {
				if err := walk(key, child); err != nil {
					return err
				}
			}
		case string:
			if isPathKey(key) && !pinnedPath(n, roots) {
				return newError(CategoryInvalidSuite, "%s field %q references %q outside the pinned suite and context directories", owner, key, n)
			}
		}
		return nil
	}
	return walk("", doc)
}

func isPathKey(key string) bool {
	switch key {
	case "path", "file", "files", "script", "snapshot", "fixture", "fixtures", "location":
		return true
	}
	for _, suffix := range []string{"_path", "_paths", "_file", "_files", "_dir", "_dirs", "_root"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

func pinnedPath(p string, roots []string) bool {
	if p == "" || strings.Contains(p, "://") {
		return true
	}
	if filepath.IsAbs(p) {
		return withinAny(p, roots)
	}
	for _, part := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}

func withinAny(p string, roots []string) bool {
	for _, root := range roots {
		if rel, err := filepath.Rel(root, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

func selectSplit(name string, cases []*models.TestCase, patterns []string) Split {
	ids := []string{}
	for _, tc := range cases {
		if matchesAnyTag(tc.Tags, patterns) {
			ids = append(ids, tc.TestID)
		}
	}
	sort.Strings(ids)
	tags := slices.Clone(patterns)
	sort.Strings(tags)
	return Split{Name: name, Tags: tags, TestIDs: ids}
}

func matchesAnyTag(tags, patterns []string) bool {
	for _, tag := range tags {
		for _, p := range patterns {
			if ok, err := filepath.Match(p, tag); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func (p *SuitePin) digest(exclude []string, verifying bool) error {
	abs := make([]string, 0, len(exclude))
	for _, e := range exclude {
		if a, err := filepath.Abs(e); err == nil {
			abs = append(abs, filepath.Clean(a))
		}
	}
	skip := func(path string) bool { return slices.Contains(abs, filepath.Clean(path)) }
	var err error
	if p.SpecDigest, err = treeDigest(filepath.Dir(p.SpecPath), skip); err != nil {
		return wrapError(CategoryInvalidSuite, err, "digesting suite directory")
	}
	if p.ContextDir != "" {
		if p.ContextDigest, err = treeDigest(p.ContextDir, skip); err != nil {
			return wrapError(CategoryInvalidSuite, err, "digesting context directory")
		}
	}
	if p.WorkspaceRoot != "" {
		category, action := CategoryInvalidSuite, "digesting workspace ancestor instructions"
		if verifying {
			category, action = CategorySuiteChanged, "verifying workspace ancestor instructions"
		}
		if p.WorkspaceInstructionsDigest, err = orchestration.WorkspaceAncestorInstructionsDigest(p.WorkspaceRoot, abs); err != nil {
			return wrapError(category, err, "%s", action)
		}
	}
	return nil
}

// Verify recomputes digests and fails with suite_changed on drift.
func (p *SuitePin) Verify(exclude []string) error {
	current := *p
	if err := current.digest(exclude, true); err != nil {
		return err
	}
	if current.SpecDigest != p.SpecDigest {
		return newError(CategorySuiteChanged, "suite directory changed during optimization")
	}
	if current.ContextDigest != p.ContextDigest {
		return newError(CategorySuiteChanged, "context directory changed during optimization")
	}
	if current.WorkspaceInstructionsDigest != p.WorkspaceInstructionsDigest {
		return newError(CategorySuiteChanged, "workspace ancestor instructions changed during optimization")
	}
	return nil
}

// Digest identifies the whole pin.
func (p *SuitePin) Digest() string {
	data, _ := json.Marshal(p)
	return "sha256:" + sha256Hex(data)
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func (s Split) String() string {
	return fmt.Sprintf("%s(%d tasks)", s.Name, len(s.TestIDs))
}
