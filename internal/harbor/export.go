package harbor

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/discovery"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/hooks"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/projectconfig"
	"github.com/microsoft/waza/internal/rootedfile"
	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/utils"
)

type Options struct {
	// EvalSpec optionally supplies the caller's validated effective configuration,
	// including workspace defaults (see ApplyWorkspaceSkillDefaults) and
	// immutable locked grader expansions. Export does not re-resolve it.
	// SourceEval/SourceBytes remain original provenance, not runtime overrides.
	EvalSpec           *models.EvalSpec
	OutDir             string
	ContextDir         string
	VerifierBinary     string
	OutputFile         string
	SolutionsDir       string
	FilesystemPrograms bool
}

var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// Export never changes the eval, skill, or fixtures, and refuses existing output.
func Export(specPath string, opts Options) (_ Metadata, resultErr error) {
	spec := opts.EvalSpec
	if spec == nil {
		var err error
		spec, err = loadExportSpec(specPath)
		if err != nil {
			return Metadata{}, err
		}
	}
	if err := supportedEval(spec); err != nil {
		return Metadata{}, err
	}
	specDir := filepath.Dir(specPath)
	if err := orchestration.ValidateRequiredSkillConfigurationForSkillFiles(spec, specDir); err != nil {
		return Metadata{}, err
	}
	tasks, err := orchestration.LoadSelectedTestCasesOffline(spec, specDir, time.Unix(0, 0))
	if err != nil {
		return Metadata{}, err
	}
	if len(tasks) == 0 {
		return Metadata{}, errors.New("no active tasks to export")
	}
	if opts.OutputFile != "" && !safeRelative(opts.OutputFile) {
		return Metadata{}, errors.New("--output-file must be a workspace-relative path without traversal")
	}
	platform, err := binaryPlatform(opts.VerifierBinary)
	if err != nil {
		return Metadata{}, fmt.Errorf("static Linux verifier required (cross-compile waza and pass --verifier-binary): %w", err)
	}
	out, err := filepath.Abs(opts.OutDir)
	if err != nil || opts.OutDir == "" {
		return Metadata{}, errors.New("--out is required")
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		return Metadata{}, fmt.Errorf("output must not exist: %s", out)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return Metadata{}, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(out), ".waza-harbor-")
	if err != nil {
		return Metadata{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(stage)) }()
	meta := Metadata{
		SchemaVersion: SchemaVersion, SourceEval: filepath.ToSlash(specPath),
		Skill: spec.SkillName, EvalYAML: string(spec.SourceBytes()),
		Graders: []map[string]any{}, DeferredGraders: []DeferredGrader{},
	}
	seen := map[string]bool{}
	for _, task := range tasks {
		if !safeName.MatchString(task.TestID) || strings.Contains(task.TestID, "..") || seen[strings.ToLower(task.TestID)] {
			return Metadata{}, fmt.Errorf("unsafe or duplicate Harbor task ID %q", task.TestID)
		}
		seen[strings.ToLower(task.TestID)] = true
		tm := meta
		tm.Tasks = nil
		tm.TaskID = task.TestID
		tm.TaskYAML = string(task.SourceBytes())
		// Selection preserves source bytes, including prompt_file and grader refs.
		tm.SourceTask, err = sourceTask(spec, specDir, task.TestID)
		if err != nil {
			return Metadata{}, err
		}
		tm.OutputFile = filepath.ToSlash(opts.OutputFile)
		tm.FilesystemPrograms = opts.FilesystemPrograms
		if err := exportTask(filepath.Join(stage, task.TestID), out, specDir, spec, task, &tm, opts, platform); err != nil {
			return Metadata{}, fmt.Errorf("task %q: %w", task.TestID, err)
		}
		meta.Tasks = append(meta.Tasks, task.TestID)
	}
	if err := writeMetadata(filepath.Join(stage, MetadataFile), meta); err != nil {
		return Metadata{}, err
	}
	if err := publish(stage, out); err != nil {
		return Metadata{}, err
	}
	return meta, nil
}

func loadExportSpec(specPath string) (*models.EvalSpec, error) {
	spec, err := models.LoadEvalSpecOffline(specPath)
	if err != nil {
		return nil, err
	}
	specDir := filepath.Dir(specPath)
	defaults := func() ([]string, error) { return WorkspaceSkillDirectories(specDir) }
	if err := ApplyWorkspaceSkillDefaults(spec, specDir, defaults); err != nil {
		return nil, err
	}
	return spec, nil
}

func publish(stage, out string) (resultErr error) {
	if err := os.Mkdir(out, 0o755); err != nil {
		return fmt.Errorf("reserving output: %w", err)
	}
	// Windows Lstat may resolve identity lazily by path, after a replacement.
	directory, err := os.Open(out)
	if err != nil {
		return err
	}
	owner, statErr := directory.Stat()
	if err := errors.Join(statErr, directory.Close()); err != nil {
		return err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, removeOwnedDirectory(out, owner))
		}
	}()
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.Rename(filepath.Join(stage, entry.Name()), filepath.Join(out, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func removeOwnedDirectory(path string, owner fs.FileInfo) error {
	// Quarantine atomically before checking identity; never recursively remove
	// the public name. The output parent must be trusted against concurrent writes.
	discard, err := os.MkdirTemp(filepath.Dir(path), ".waza-export-discard-")
	if err != nil {
		return err
	}
	if err := os.Remove(discard); err != nil {
		return err
	}
	err = os.Rename(path, discard)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	current, err := os.Lstat(discard)
	if err != nil {
		return fmt.Errorf("checking quarantined output %s: %w", discard, err)
	}
	if !os.SameFile(owner, current) {
		ownershipErr := fmt.Errorf("output ownership changed; preserving directory %s", discard)
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return errors.Join(ownershipErr, err)
		}
		return errors.Join(ownershipErr, os.Rename(discard, path))
	}
	return os.RemoveAll(discard)
}

func supportedEval(s *models.EvalSpec) error {
	if s.TasksFrom != "" || s.Baseline || s.Adversarial != nil || len(s.MCPMocks)+len(s.CommandMocks) > 0 ||
		len(s.Config.ServerConfigs)+len(s.Config.InstructionFiles)+len(s.Config.DisabledSkills) > 0 ||
		len(s.Config.AgentPaths) > 0 ||
		s.Config.NativeUserInput || s.Config.TriggerSkillRouting ||
		!reflect.DeepEqual(s.Hooks, hooks.HooksConfig{}) {
		return errors.New("harbor export does not support agent directories, CSV tasks, baseline, adversarial packs, mocks, hooks, native user input, MCP servers, instruction files, or skill routing overrides")
	}
	return nil
}

func expectationDeferralReason(exp models.TaskExpectation) string {
	if exp.BehaviorRules.HasRules() {
		return "requires actor execution evidence; preserved in task_yaml"
	}
	if len(exp.MustInclude)+len(exp.MustExclude)+len(exp.MayInclude) != 0 {
		return "requires final actor output; preserved in task_yaml"
	}
	return ""
}

func exportTask(dir, out, base string, spec *models.EvalSpec, task *models.TestCase, m *Metadata, opts Options, platform string) error {
	if task.FirstEventTimeoutSec != nil && *task.FirstEventTimeoutSec != 0 {
		return errors.New("task first_event_timeout_seconds is not supported by Harbor")
	}
	if len(task.Stimulus.FollowUps)+len(task.Stimulus.Repos)+len(task.Checkpoints)+len(task.Requirements)+len(task.InstructionFiles)+len(task.MCPMocks) > 0 ||
		task.Stimulus.Responder != nil || harborTaskCommandMocksOrAgentDirectories(task) || task.UserInputResponses != nil ||
		task.Stimulus.WorkDir != "" {
		return errors.New("multi-turn tasks, repositories, checkpoints, requirements, instruction files, mocks, agent_directories, and workdir overrides are not supported")
	}

	for _, sub := range []string{"environment/fixtures", "environment/skills", "tests/assets"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o755); err != nil {
			return err
		}
	}
	fixtures := opts.ContextDir
	if fixtures == "" {
		if task.ContextRoot != "" {
			fixtures = resolve(base, task.ContextRoot)
		} else if info, err := os.Stat(filepath.Join(base, "fixtures")); err == nil && info.IsDir() {
			fixtures = filepath.Join(base, "fixtures")
		}
	}
	var additionalFixtures []string
	if value, ok := task.Stimulus.Metadata["fixture"]; ok {
		path, ok := value.(string)
		if !ok || !safeRelative(filepath.ToSlash(path)) {
			return errors.New("inputs.context.fixture must be a nonempty relative path without traversal")
		}
		source, err := sourceWithin(base, filepath.FromSlash(path))
		if err != nil {
			return err
		}
		additionalFixtures = append(additionalFixtures, source)
	}
	var privateAssets []fs.FileInfo
	configs := append([]models.GraderConfig{}, spec.Graders...)
	for _, g := range task.Validators {
		configs = append(configs, models.GraderConfig{Kind: g.Kind, Identifier: g.Identifier, Weight: g.Weight, Parameters: g.Parameters})
	}
	names := map[string]bool{"aggregate": true}
	for i, g := range configs {
		if g.Identifier == "" || names[g.Identifier] {
			return fmt.Errorf("empty, duplicate, or reserved grader name %q", g.Identifier)
		}
		names[g.Identifier] = true
		reason := deferredReason(g.Kind, opts.OutputFile)
		if g.Kind == models.GraderKindProgram && !opts.FilesystemPrograms {
			reason = "program graders may require actor output and trajectory context; opt in with --filesystem-programs only for filesystem-only programs"
		}
		if reason == "" {
			var err error
			g, err = bundleGrader(g, i, base, fixtures, filepath.Join(dir, "tests", "assets"), out, &privateAssets, additionalFixtures...)
			if err != nil {
				return err
			}
		}
		object, err := graderObject(g)
		if err != nil {
			return err
		}
		if reason != "" {
			m.DeferredGraders = append(m.DeferredGraders, DeferredGrader{Grader: object, Reason: reason})
		} else {
			m.Graders = append(m.Graders, object)
		}
	}
	dest := filepath.Join(dir, "environment", "fixtures")
	if fixtures != "" {
		if err := copyTree(fixtures, dest, out, privateAssets...); err != nil {
			return err
		}
	}
	for _, source := range additionalFixtures {
		info, err := os.Stat(source)
		if err != nil {
			return err
		}
		if info.IsDir() {
			err = copyTree(source, dest, out, privateAssets...)
		} else {
			err = copyFile(source, filepath.Join(dest, filepath.Base(source)), privateAssets...)
		}
		if err != nil {
			return err
		}
	}
	for _, ref := range task.Stimulus.Resources {
		if !safeRelative(ref.Location) {
			return fmt.Errorf("unsafe resource path %q", ref.Location)
		}
		content := []byte(ref.Body)
		if ref.Body == "" {
			resourceBase := fixtures
			if resourceBase == "" {
				resourceBase = filepath.Join(base, "fixtures")
			}
			source := resolve(resourceBase, ref.Location)
			if err := copyFile(source, filepath.Join(dest, ref.Location), privateAssets...); err != nil {
				return err
			}
			continue
		}
		if err := writeFile(filepath.Join(dest, ref.Location), content, 0o644); err != nil {
			return err
		}
	}
	if err := copySkills(spec, task, base, filepath.Join(dir, "environment", "skills"), out, privateAssets...); err != nil {
		return err
	}
	if reason := expectationDeferralReason(task.Expectation); reason != "" {
		m.DeferredGraders = append(m.DeferredGraders, DeferredGrader{
			Grader: map[string]any{"name": "_expectations", "type": "expectations", "config": task.Expectation},
			Reason: reason,
		})
	}
	timeout := spec.Config.TimeoutSec
	if task.TimeoutSec != nil {
		timeout = *task.TimeoutSec
	}
	toml := fmt.Sprintf("schema_version = \"1.4\"\n\n[metadata]\ncategory = \"programming\"\n\n[agent]\ntimeout_sec = %d\n\n[verifier]\ntimeout_sec = %d\nenvironment_mode = \"shared\"\n\n[environment]\nskills_dir = \"/skills\"\nworkdir = \"/app\"\n", timeout, timeout)
	dockerfile := fmt.Sprintf("ARG TARGETPLATFORM=%s\nFROM --platform=${TARGETPLATFORM} ubuntu:24.04\nRUN apt-get update && apt-get install -y --no-install-recommends bash ca-certificates git python3 nodejs && rm -rf /var/lib/apt/lists/*\nWORKDIR /app\nCOPY fixtures/ /app/\nCOPY skills/ /skills/\n", platform)
	for path, content := range map[string]string{
		"instruction.md": task.Stimulus.Message + "\n", "task.toml": toml, "environment/Dockerfile": dockerfile,
		"tests/test.sh": "#!/bin/bash\nset -euo pipefail\ncd /app\nmkdir -p /logs/verifier\nchmod +x /tests/waza\nexec /tests/waza --no-telemetry --no-update-check grade harbor /tests/waza-export.json --workspace /app --reward /logs/verifier/reward.json\n",
	} {
		mode := fs.FileMode(0o644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0o755
		}
		if err := writeFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(content), mode); err != nil {
			return err
		}
	}
	if err := copyFile(opts.VerifierBinary, filepath.Join(dir, "tests", "waza")); err != nil {
		return err
	}
	if opts.SolutionsDir != "" {
		solution := filepath.Join(opts.SolutionsDir, task.TestID)
		if _, err := os.Stat(filepath.Join(solution, "solve.sh")); err == nil {
			if err := copyTree(solution, filepath.Join(dir, "solution"), out); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if err := writeMetadata(filepath.Join(dir, MetadataFile), *m); err != nil {
		return err
	}
	return writeMetadata(filepath.Join(dir, "tests", MetadataFile), *m)
}

// harborTaskCommandMocksOrAgentDirectories groups unsupported task-level
// declarations without changing Harbor's existing admission decision order.
func harborTaskCommandMocksOrAgentDirectories(task *models.TestCase) bool {
	return task.CommandMocks != nil || (task.AgentPaths != nil && len(*task.AgentPaths) > 0)
}

func deferredReason(kind models.GraderKind, outputFile string) string {
	switch kind {
	case models.GraderKindFile, models.GraderKindDiff, models.GraderKindProgram:
		return ""
	case models.GraderKindText, models.GraderKindJSONSchema, models.GraderKindInlineScript:
		if outputFile != "" {
			return ""
		}
		return "requires final actor output; use --output-file for a filesystem artifact"
	default:
		return "requires host-side trajectory grading"
	}
}

func sourceTask(spec *models.EvalSpec, base, id string) (string, error) {
	paths, err := spec.ResolveTestFiles(base)
	if err != nil {
		return "", err
	}
	for _, path := range paths {
		task, err := models.LoadTestCaseOffline(path)
		if err != nil {
			return "", err
		}
		if task.TestID == id && (task.Active == nil || *task.Active) {
			rel, err := filepath.Rel(base, path)
			return filepath.ToSlash(rel), err
		}
	}
	return "", fmt.Errorf("source for task %q not found", id)
}

func binaryPlatform(path string) (_ string, resultErr error) {
	f, err := elf.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { resultErr = errors.Join(resultErr, f.Close()) }()
	for _, prog := range f.Progs {
		if prog.Type == elf.PT_INTERP || prog.Type == elf.PT_DYNAMIC {
			return "", errors.New("verifier must be statically linked: build this revision with CGO_ENABLED=0 go build -tags copilot_no_inprocess -buildmode=exe -o waza-linux ./cmd/waza and pass --verifier-binary waza-linux")
		}
	}
	switch f.Machine {
	case elf.EM_X86_64:
		return "linux/amd64", nil
	case elf.EM_AARCH64:
		return "linux/arm64", nil
	default:
		return "", fmt.Errorf("unsupported ELF machine %s", f.Machine)
	}
}

func hasLocalSkillFallback(specDir, skillName string) (bool, error) {
	// copySkills only falls back to "." for a named skill.
	if skillName == "" {
		return false, nil
	}
	candidates, err := skill.SkillFileDirectories(specDir)
	if err != nil {
		return false, err
	}
	cleanSpecDir := filepath.Clean(specDir)
	for _, candidate := range candidates {
		cleanCandidate := filepath.Clean(candidate)
		name := filepath.Base(cleanCandidate)
		if cleanCandidate == cleanSpecDir {
			name = skillName
		}
		if name == skillName {
			return true, nil
		}
	}
	return false, nil
}

// ApplyWorkspaceSkillDefaults appends the workspace skill directories returned
// by defaults when the eval configures none and copySkills would not fall back
// to the eval's own skill. Export and `waza run --engine harbor` both use it, so
// an eval exports the same skills whichever path builds its EvalSpec.
func ApplyWorkspaceSkillDefaults(spec *models.EvalSpec, specDir string, defaults func() ([]string, error)) error {
	if spec.Config.AllSkillsDisabled() || len(spec.Config.SkillPaths) > 0 ||
		(spec.Scenario != "" && strings.TrimSpace(spec.SkillName) == "") {
		return nil
	}
	hasLocal, err := hasLocalSkillFallback(specDir, spec.SkillName)
	if err != nil {
		return err
	}
	if hasLocal {
		return nil
	}
	skillFolders, err := defaults()
	if err != nil {
		return err
	}
	spec.Config.SkillPaths = append(spec.Config.SkillPaths, skillFolders...)
	return nil
}

// WorkspaceSkillDirectories returns the skill directories under paths.skills of
// the .waza.yaml workspace that contains specDir.
func WorkspaceSkillDirectories(specDir string) ([]string, error) {
	cfg, err := projectconfig.Load(specDir)
	if err != nil {
		return nil, err
	}
	if cfg.Dir == "" {
		return nil, nil
	}
	skillsPath := filepath.Join(cfg.Dir, cfg.Paths.Skills)
	stat, err := os.Stat(skillsPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect workspace skills directory %s: %w", skillsPath, err)
	}
	if !stat.IsDir() {
		return nil, nil
	}
	return discovery.SkillDirectories(skillsPath)
}

func copySkills(spec *models.EvalSpec, task *models.TestCase, base, dest, out string, privateAssets ...fs.FileInfo) error {
	if spec.SkillsDisabledForTask(task.SkillPaths) {
		return nil
	}
	paths, override := spec.EffectiveSkillPathsForTask(task.SkillPaths)
	if len(paths) == 0 && spec.SkillName != "" && !override {
		paths = []string{"."}
	}
	copied := map[string]bool{}
	for _, path := range utils.ResolvePaths(paths, base) {
		candidates, err := skill.SkillFileDirectories(path)
		if err != nil {
			return err
		}
		for _, candidate := range candidates {
			name := filepath.Base(filepath.Clean(candidate))
			if candidate == filepath.Clean(base) && spec.SkillName != "" {
				name = spec.SkillName
			}
			if !safeName.MatchString(name) || copied[name] {
				return fmt.Errorf("unsafe or duplicate skill directory %q", name)
			}
			if _, err := readRegular(filepath.Join(candidate, "SKILL.md")); err != nil {
				return err
			}
			if err := copyTree(candidate, filepath.Join(dest, name), out, privateAssets...); err != nil {
				return err
			}
			copied[name] = true
		}
	}
	if spec.SkillName != "" && !copied[spec.SkillName] && !override {
		return fmt.Errorf("skill %q not found; configure skill_directories", spec.SkillName)
	}
	return nil
}

func resolve(base, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

func safeRelative(path string) bool {
	return path != "" && path != "." && !strings.ContainsAny(path, "\\:") &&
		!strings.HasPrefix(path, "/") && filepath.IsLocal(path) &&
		!strings.Contains("/"+filepath.ToSlash(path)+"/", "/../")
}

func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file (symlinks are unsupported): %s", path)
	}
	file, err := rootedfile.OpenPath(path)
	if err != nil {
		return nil, err
	}
	opened, statErr := file.Stat()
	if statErr != nil || !opened.Mode().IsRegular() {
		return nil, errors.Join(fmt.Errorf("not a regular file: %s", path), statErr, file.Close())
	}
	data, readErr := io.ReadAll(file)
	return data, errors.Join(readErr, file.Close())
}

func sourceWithin(root, relative string) (string, error) {
	if !filepath.IsLocal(relative) {
		return "", fmt.Errorf("asset escapes source root: %s", relative)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	for current := relative; current != "."; current = filepath.Dir(current) {
		info, err := os.Lstat(filepath.Join(canonical, current))
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symlinks are unsupported beneath source root: %s", relative)
		}
	}
	return filepath.Join(canonical, relative), nil
}

func copyFile(src, dst string, privateAssets ...fs.FileInfo) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	for _, private := range privateAssets {
		if os.SameFile(info, private) {
			return fmt.Errorf("agent-visible file %s aliases a private verifier dependency", src)
		}
	}
	data, err := readRegular(src)
	if err != nil {
		return err
	}
	return writeFile(dst, data, info.Mode().Perm())
}

func copyTree(src, dst, out string, privateAssets ...fs.FileInfo) error {
	canonical, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(canonical)
	if err != nil {
		return err
	}
	outParent, err := filepath.EvalSymlinks(filepath.Dir(out))
	if err != nil {
		return err
	}
	outParent, err = filepath.Abs(outParent)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(abs, filepath.Join(outParent, filepath.Base(out)))
	if err == nil && (rel == "." || filepath.IsLocal(rel)) {
		return fmt.Errorf("output must be outside copied source %s", src)
	}
	return filepath.WalkDir(abs, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are unsupported: %s", path)
		}
		rel, err := filepath.Rel(abs, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target, privateAssets...)
	})
}

func writeFile(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}

func writeMetadata(path string, m Metadata) error {
	data, err := encodeMetadata(m)
	if err != nil {
		return err
	}
	return writeFile(path, data, 0o644)
}

func bundleGrader(g models.GraderConfig, index int, base, fixtures, dest, out string, privateAssets *[]fs.FileInfo, additionalFixtures ...string) (models.GraderConfig, error) {
	assetIndex := 0
	asset := func(source string) (string, error) {
		evalRoot, err := filepath.Abs(base)
		if err != nil {
			return "", err
		}
		sourcePath, err := filepath.Abs(source)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(evalRoot, sourcePath)
		if err != nil || !filepath.IsLocal(rel) {
			return "", fmt.Errorf("grader asset must stay inside the eval directory: %s", source)
		}
		confinedSource, err := sourceWithin(evalRoot, rel)
		if err != nil {
			return "", err
		}
		if privateAssets != nil {
			file, err := rootedfile.OpenPath(confinedSource)
			if err != nil {
				return "", err
			}
			info, statErr := file.Stat()
			if err := errors.Join(statErr, file.Close()); err != nil {
				return "", err
			}
			*privateAssets = append(*privateAssets, info)
		}
		for _, fixture := range append([]string{fixtures}, additionalFixtures...) {
			if fixture == "" {
				continue
			}
			fixtureRoot, err := filepath.EvalSymlinks(fixture)
			if err != nil {
				return "", err
			}
			fixtureRoot, err = filepath.Abs(fixtureRoot)
			if err != nil {
				return "", err
			}
			sourcePath, err := filepath.Abs(confinedSource)
			if err != nil {
				return "", err
			}
			if rel, err := filepath.Rel(fixtureRoot, sourcePath); err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return "", fmt.Errorf("verifier dependency %s overlaps agent-visible fixtures; move it outside the fixture directory", source)
			}
		}
		assetIndex++
		name := fmt.Sprintf("grader-%d/%d-%s", index, assetIndex, filepath.Base(source))
		target := filepath.Join(dest, filepath.FromSlash(name))
		if err := copyFile(confinedSource, target); err != nil {
			return "", err
		}
		return "/tests/assets/" + name, nil
	}
	switch p := g.Parameters.(type) {
	case models.DiffGraderParameters:
		p.ExpectedFiles = slices.Clone(p.ExpectedFiles)
		context := base
		if fixtures != "" {
			context = fixtures
		}
		if p.ContextDir != "" {
			if !safeRelative(filepath.ToSlash(p.ContextDir)) {
				return g, fmt.Errorf("grader context_dir must be eval-relative without traversal: %s", p.ContextDir)
			}
			context = resolve(base, p.ContextDir)
		}
		for i := range p.ExpectedFiles {
			if p.ExpectedFiles[i].Snapshot == "" {
				continue
			}
			if !safeRelative(filepath.ToSlash(p.ExpectedFiles[i].Snapshot)) {
				return g, fmt.Errorf("snapshot must be relative without traversal: %s", p.ExpectedFiles[i].Snapshot)
			}
			src, err := graders.ResolveSnapshotPath(context, p.ExpectedFiles[i].Snapshot)
			if err != nil {
				return g, err
			}
			path, err := asset(src)
			if err != nil {
				return g, err
			}
			p.ExpectedFiles[i].Snapshot = filepath.Base(path)
		}
		p.ContextDir = fmt.Sprintf("/tests/assets/grader-%d", index)
		p.UpdateSnapshots = false
		g.Parameters = p
	case models.JSONSchemaGraderParameters:
		if p.SchemaFile != "" && p.Schema == nil {
			if !safeRelative(filepath.ToSlash(p.SchemaFile)) {
				return g, fmt.Errorf("schema_file must be eval-relative without traversal: %s", p.SchemaFile)
			}
			path, err := asset(resolve(base, p.SchemaFile))
			if err != nil {
				return g, err
			}
			p.SchemaFile = path
		}
		g.Parameters = p
	case models.ProgramGraderParameters:
		p.Args = slices.Clone(p.Args)
		if strings.ContainsAny(p.Command, "/\\") {
			if !safeRelative(filepath.ToSlash(p.Command)) {
				return g, fmt.Errorf("program command asset must be eval-relative without traversal: %s", p.Command)
			}
			path, err := asset(resolve(base, p.Command))
			if err != nil {
				return g, err
			}
			p.Command = path
		}
		for i, arg := range p.Args {
			src := resolve(base, arg)
			if info, err := os.Stat(src); err == nil && info.Mode().IsRegular() {
				if !safeRelative(filepath.ToSlash(arg)) {
					return g, fmt.Errorf("program argument asset must be eval-relative without traversal: %s", arg)
				}
				path, err := asset(src)
				if err != nil {
					return g, err
				}
				p.Args[i] = path
			}
		}
		g.Parameters = p
	}
	return g, graders.ValidateConfig(g.Identifier, g.Parameters)
}
