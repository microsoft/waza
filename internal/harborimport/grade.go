package harborimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/rootedfile"
)

// rewardKind marks verifier rewards that have no matching configured grader.
const rewardKind models.GraderKind = "harbor_reward"

const aggregateRewardKey = "aggregate"

// unsupportedGrader records a configured grader the import could not
// evaluate faithfully, with the reason it was not run.
type unsupportedGrader struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Reason string `json:"reason"`
}

// trialEvidence is what one Harbor trial makes available to graders.
type trialEvidence struct {
	traj       *trajectoryEvidence
	usage      *models.UsageStats
	durationMs int64
	hasDur     bool
	multiStep  bool
	prompt     string
}

type gradeOptions struct {
	judgeModel string
	executor   graders.Executor
	// programsDir is the absolute base for program grader commands and file
	// arguments. Program graders run host-side only when it is set.
	programsDir string
}

// gradeOutcome is the merged grading of one Harbor trial.
type gradeOutcome struct {
	results     map[string]models.GraderResults
	unsupported []unsupportedGrader
	// judgeSessions records model usage spent by host-side prompt judges.
	judgeSessions []models.SessionDigest
}

// gradeTrial merges verifier rewards with host-side grading of the
// transcript-dependent graders and returns the unsupported ones separately.
// Grader results that report an operational or evaluation error are kept in
// the outcome but returned as an error, never scored as a verdict.
func gradeTrial(ctx context.Context, tg *taskGraders, taskName string, rewards map[string]float64, ev trialEvidence, opts gradeOptions) (gradeOutcome, error) {
	out, err := gradeTrialResults(ctx, tg, taskName, rewards, ev, opts)
	if opErr := operationalErrors(out.results); opErr != nil {
		err = errors.Join(err, opErr)
	}
	return out, err
}

func gradeTrialResults(ctx context.Context, tg *taskGraders, taskName string, rewards map[string]float64, ev trialEvidence, opts gradeOptions) (gradeOutcome, error) {
	var out gradeOutcome
	results := map[string]models.GraderResults{}
	out.results = results
	configured := map[string]bool{}
	var host []models.GraderConfig
	var unsupported []unsupportedGrader

	if tg != nil {
		for _, g := range tg.Graders {
			cfg := g.config
			configured[cfg.Identifier] = true
			if score, ok := rewards[cfg.Identifier]; ok {
				results[cfg.Identifier] = verifierGraderResult(cfg.Identifier, cfg.Kind, score, cfg.EffectiveWeight())
				continue
			}
			if g.decodeErr != nil {
				unsupported = append(unsupported, unsupportedGrader{cfg.Identifier, string(cfg.Kind), "configuration could not be decoded offline: " + g.decodeErr.Error()})
				continue
			}
			if g.verifier {
				unsupported = append(unsupported, unsupportedGrader{cfg.Identifier, string(cfg.Kind), "Harbor verifier reported no reward for this grader"})
				continue
			}
			if reason := hostSupport(cfg, ev, opts); reason != "" {
				unsupported = append(unsupported, unsupportedGrader{cfg.Identifier, string(cfg.Kind), reason})
				continue
			}
			resolved, err := resolveHostPaths(cfg, opts.programsDir)
			if err != nil {
				unsupported = append(unsupported, unsupportedGrader{cfg.Identifier, string(cfg.Kind), err.Error()})
				continue
			}
			host = append(host, resolved)
		}
	}
	for name, score := range rewards {
		if name == aggregateRewardKey || configured[name] {
			continue
		}
		results[name] = verifierGraderResult(name, rewardKind, score, 1)
	}

	var expectation models.TaskExpectation
	if tg != nil {
		expectation = tg.Expectation
	}
	expectation, hasExpectations, unsupported := admitExpectations(expectation, ev, unsupported)
	if len(host) == 0 && !hasExpectations {
		out.unsupported = unsupported
		return out, nil
	}

	tc := &models.TestCase{TestID: taskName, Expectation: expectation, Stimulus: models.TaskStimulus{Message: ev.prompt}}
	gCtx := graderContext(tc, ev, opts)
	var mu sync.Mutex
	gCtx.RecordUsage = func(digest models.SessionDigest) {
		mu.Lock()
		defer mu.Unlock()
		out.judgeSessions = append(out.judgeSessions, digest)
	}
	gCtx.RecordResponseUsage = func(resp *execution.ExecutionResponse) {
		mu.Lock()
		defer mu.Unlock()
		out.judgeSessions = append(out.judgeSessions, models.SessionDigest{SessionID: resp.SessionID, Usage: resp.Usage})
	}
	workspace := ""
	if hasProgram(host) {
		// Harbor does not capture the agent workspace; programs get an empty
		// directory rather than inheriting the importer's working directory.
		var err error
		workspace, err = os.MkdirTemp("", "waza-harbor-import-")
		if err != nil {
			out.unsupported = unsupported
			return out, fmt.Errorf("creating program grader workspace: %w", err)
		}
		defer func() { _ = os.RemoveAll(workspace) }()
		gCtx.WorkspaceDir = workspace
	}
	hostResults, err := graders.RunAll(ctx, host, tc, gCtx, opts.judgeModel, "", false)
	for name, r := range hostResults {
		if r.Type == models.GraderKindProgram {
			redactProgramResult(&r, opts.programsDir, workspace)
		}
		results[name] = r
	}
	out.unsupported = unsupported
	return out, err
}

func admitExpectations(exp models.TaskExpectation, ev trialEvidence, unsupported []unsupportedGrader) (models.TaskExpectation, bool, []unsupportedGrader) {
	hasText := len(exp.MustInclude)+len(exp.MustExclude)+len(exp.MayInclude) > 0
	if hasText && (ev.traj == nil || ev.multiStep || !ev.traj.OutputPresent) {
		reason := "the trajectory has no usable agent text output, so expectations cannot be checked"
		if ev.traj == nil || ev.multiStep {
			reason = noTrajectoryReason(ev)
		}
		unsupported = append(unsupported, unsupportedGrader{"_expectations", "expectations", reason})
		exp.MustInclude, exp.MustExclude, exp.MayInclude = nil, nil, nil
		hasText = false
	}
	if rules := exp.BehaviorRules; rules.HasRules() {
		if reason := behaviorSupport(ev, rules.MaxTokens, rules.MaxRounds, rules.MaxResponseTimeMs, "max_response_time_ms"); reason != "" {
			unsupported = append(unsupported, unsupportedGrader{"_behavior", string(models.GraderKindBehavior), reason})
			exp.BehaviorRules = models.BehaviorRules{}
		}
	}
	return exp, hasText || exp.BehaviorRules.HasRules(), unsupported
}

// operationalErrors reports grader results whose details carry an
// operational or evaluation error. Those runs did not produce a verdict, so
// they must surface as grading errors rather than ordinary failures.
func operationalErrors(results map[string]models.GraderResults) error {
	var errs []error
	for _, name := range sortedKeys(results) {
		details := results[name].Details
		for _, key := range []string{graders.ProgramOperationalErrorKey, "evaluation_errors"} {
			if value, ok := details[key]; ok && !emptyDetail(value) {
				errs = append(errs, fmt.Errorf("grader %q: %s: %v", name, key, value))
			}
		}
	}
	return errors.Join(errs...)
}

func emptyDetail(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.String, reflect.Slice, reflect.Map, reflect.Array:
		return v.Len() == 0
	case reflect.Pointer, reflect.Interface:
		return v.IsNil()
	}
	return false
}

func verifierGraderResult(name string, kind models.GraderKind, score, weight float64) models.GraderResults {
	return models.GraderResults{
		Name:     name,
		Type:     kind,
		Score:    score,
		Weight:   weight,
		Passed:   score >= 1-1e-9,
		Feedback: fmt.Sprintf("Harbor verifier reward %s", formatScore(score)),
		Details:  map[string]any{"source": "harbor_verifier"},
	}
}

func formatScore(score float64) string {
	if math.Trunc(score) == score {
		return fmt.Sprintf("%.1f", score)
	}
	return fmt.Sprintf("%g", score)
}

func noTrajectoryReason(ev trialEvidence) string {
	if ev.multiStep {
		return "multi-step Harbor trials are not supported for host-side grading"
	}
	return "no ATIF trajectory was recorded for this trial"
}

// hostSupport returns "" when cfg can be graded faithfully from the imported
// evidence, otherwise the reason it cannot. Missing evidence is never treated
// as a pass: limits that need usage or duration require those values.
func hostSupport(cfg models.GraderConfig, ev trialEvidence, opts gradeOptions) string {
	if cfg.Ref != "" {
		return "grader references are not resolved during import"
	}
	switch cfg.Kind {
	case models.GraderKindFile, models.GraderKindDiff, models.GraderKindInlineScript:
		return "requires the agent workspace and Harbor verifier reported no reward for it"
	case models.GraderKindProgram:
		if opts.programsDir == "" {
			return "program graders execute local commands; pass --eval or --programs-dir to run them host-side"
		}
	case models.GraderKindTrigger:
		return "trigger graders need skill-routing evaluation that Harbor does not record"
	}
	if ev.multiStep || ev.traj == nil {
		return noTrajectoryReason(ev)
	}
	switch cfg.Kind {
	case models.GraderKindText, models.GraderKindJSONSchema, models.GraderKindPrompt, models.GraderKindProgram:
		if !ev.traj.OutputPresent {
			return "the trajectory has no usable agent text output, so output-dependent grading cannot run"
		}
	}
	switch cfg.Kind {
	case models.GraderKindJSONSchema:
		return schemaFileSupport(cfg, opts)
	case models.GraderKindText, models.GraderKindActionSequence,
		models.GraderKindToolConstraint, models.GraderKindToolCalls, models.GraderKindProgram:
		return ""
	case models.GraderKindSkillInvocation:
		return skillSupport(cfg, ev.traj)
	case models.GraderKindBehavior:
		p, ok := behaviorParams(cfg.Parameters)
		if !ok {
			return "unexpected behavior grader parameters"
		}
		return behaviorSupport(ev, p.MaxTokens, 0, p.MaxDurationMS, "max_duration_ms")
	case models.GraderKindPrompt:
		return promptSupport(cfg, opts)
	default:
		return fmt.Sprintf("grader type %q is not supported for Harbor imports", cfg.Kind)
	}
}

func behaviorSupport(ev trialEvidence, maxTokens, maxRounds int, maxDuration int64, durationField string) string {
	switch {
	case ev.multiStep || ev.traj == nil:
		return noTrajectoryReason(ev)
	case maxTokens > 0 && ev.usage == nil:
		return "max_tokens needs token usage, which Harbor did not report"
	case maxRounds > 0 && (ev.usage == nil || ev.usage.Turns == 0):
		// ATIF reports zero turns when llm_call_count is incomplete.
		return "max_iterations needs agent turn counts, which Harbor did not report"
	case maxDuration > 0 && !ev.hasDur:
		return durationField + " needs agent execution timing, which Harbor did not report"
	default:
		return ""
	}
}

// skillSupport allows only positive "was observed" skill assertions. Harbor's
// ATIF converters can drop skill.invoked events, so skill coverage is always
// partial: absence (forbidden skills), exact sequences and allow_extra=false
// could pass or fail on missing evidence and are reported unsupported.
func skillSupport(cfg models.GraderConfig, traj *trajectoryEvidence) string {
	var p models.SkillInvocationGraderParameters
	switch v := cfg.Parameters.(type) {
	case models.SkillInvocationGraderParameters:
		p = v
	case *models.SkillInvocationGraderParameters:
		if v == nil {
			return "unexpected skill_invocation grader parameters"
		}
		p = *v
	default:
		return "unexpected skill_invocation grader parameters"
	}
	switch {
	case len(p.ForbiddenSkills) > 0:
		return "forbidden_skills checks absence, but Harbor trajectories may omit skill invocations"
	case p.Mode == models.SkillMatchingModeExact:
		return "exact_match needs complete skill coverage, which Harbor trajectories do not guarantee"
	case p.AllowExtra != nil && !*p.AllowExtra:
		return "allow_extra: false needs complete skill coverage, which Harbor trajectories do not guarantee"
	case p.Mode != models.SkillMatchingModeInOrder && p.Mode != models.SkillMatchingModeAnyOrder:
		return fmt.Sprintf("skill_invocation mode %q is not supported for Harbor imports", p.Mode)
	case len(traj.SkillInvocations) == 0:
		return "the trajectory records no explicit skill invocation; Harbor's converter may have dropped it, so a missing skill cannot be graded"
	case !observedSkillsProveMatch(p, traj.SkillInvocations):
		return "the observed skill invocations do not satisfy required_skills, but Harbor's converter may have dropped invocations, so the check cannot fail on partial evidence"
	}
	return ""
}

// observedSkillsProveMatch reports whether the observed invocations already
// satisfy every required skill. Dropped invocations can only add evidence, so
// a positive match is conclusive while a mismatch is not.
func observedSkillsProveMatch(p models.SkillInvocationGraderParameters, observed []models.SkillInvocation) bool {
	if p.Mode == models.SkillMatchingModeInOrder {
		next := 0
		for _, inv := range observed {
			if next < len(p.RequiredSkills) && inv.Name == p.RequiredSkills[next] {
				next++
			}
		}
		return next == len(p.RequiredSkills)
	}
	counts := make(map[string]int, len(observed))
	for _, inv := range observed {
		counts[inv.Name]++
	}
	for _, name := range p.RequiredSkills {
		if counts[name] == 0 {
			return false
		}
		counts[name]--
	}
	return true
}

func hasProgram(cfgs []models.GraderConfig) bool {
	for _, c := range cfgs {
		if c.Kind == models.GraderKindProgram {
			return true
		}
	}
	return false
}

// resolveHostPaths anchors eval-relative program commands, existing program
// file arguments, and json_schema schema files at base, matching how
// `waza export harbor` bundles them. A schema file that cannot be loaded
// is an error, never a path handed to the grader.
func resolveHostPaths(cfg models.GraderConfig, base string) (models.GraderConfig, error) {
	switch v := cfg.Parameters.(type) {
	case models.JSONSchemaGraderParameters:
		p, err := resolveSchemaFile(v, base)
		cfg.Parameters = p
		return cfg, err
	case *models.JSONSchemaGraderParameters:
		if v != nil {
			p, err := resolveSchemaFile(*v, base)
			cfg.Parameters = p
			return cfg, err
		}
		return cfg, nil
	}
	if cfg.Kind != models.GraderKindProgram {
		return cfg, nil
	}
	var p models.ProgramGraderParameters
	switch v := cfg.Parameters.(type) {
	case models.ProgramGraderParameters:
		p = v
	case *models.ProgramGraderParameters:
		p = *v
	default:
		return cfg, nil
	}
	if strings.ContainsAny(p.Command, `/\`) && !filepath.IsAbs(p.Command) {
		p.Command = filepath.Join(base, p.Command)
	}
	p.Args = slices.Clone(p.Args)
	for i, arg := range p.Args {
		if arg == "" || filepath.IsAbs(arg) {
			continue
		}
		candidate := filepath.Join(base, arg)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			p.Args[i] = candidate
		}
	}
	cfg.Parameters = p
	return cfg, nil
}

// resolveSchemaFile inlines a confined schema file so the grader never
// opens a host path itself.
func resolveSchemaFile(p models.JSONSchemaGraderParameters, base string) (models.JSONSchemaGraderParameters, error) {
	if p.Schema != nil || p.SchemaFile == "" {
		return p, nil
	}
	schema, err := loadSchemaFile(base, p.SchemaFile)
	if err != nil {
		return p, errors.New("schema_file could not be loaded inside the --eval or --programs-dir directory")
	}
	p.Schema = schema
	p.SchemaFile = ""
	return p, nil
}

// maxSchemaFileBytes bounds how much of a schema file the importer reads.
const maxSchemaFileBytes = 10 << 20

var errSchemaOutsideBase = errors.New("schema_file must be a relative path inside the --eval or --programs-dir directory")

// loadSchemaFile reads a relative schema file as a regular file through an
// os.Root anchored at base, so absolute paths, traversal and symlinks that
// leave base are rejected.
func loadSchemaFile(base, rel string) (map[string]any, error) {
	if base == "" || filepath.IsAbs(rel) || !filepath.IsLocal(rel) {
		return nil, errSchemaOutsideBase
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	// Open nonblocking so a FIFO cannot hang the import before the
	// regular-file check. On Windows rootedfile.Open is a stat precheck.
	f, err := rootedfile.Open(root, rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("schema_file %q is not a regular file", rel)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSchemaFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSchemaFileBytes {
		return nil, fmt.Errorf("schema_file %q exceeds %d bytes", rel, maxSchemaFileBytes)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, fmt.Errorf("schema_file %q is not valid JSON: %w", rel, err)
	}
	if schema == nil {
		return nil, fmt.Errorf("schema_file %q is not a JSON object", rel)
	}
	return schema, nil
}

// schemaFileSupport returns "" unless a json_schema grader reads a schema
// file that cannot be resolved from a trusted local base. Relative schema
// files would otherwise resolve against the importer's working directory.
func schemaFileSupport(cfg models.GraderConfig, opts gradeOptions) string {
	var p models.JSONSchemaGraderParameters
	switch v := cfg.Parameters.(type) {
	case models.JSONSchemaGraderParameters:
		p = v
	case *models.JSONSchemaGraderParameters:
		if v == nil {
			return ""
		}
		p = *v
	default:
		return ""
	}
	if p.Schema != nil || p.SchemaFile == "" {
		return ""
	}
	if opts.programsDir == "" {
		return "schema_file is resolved relative to the eval; pass --eval or --programs-dir so it can be found"
	}
	_, err := loadSchemaFile(opts.programsDir, p.SchemaFile)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errSchemaOutsideBase):
		return "schema_file must stay inside the --eval or --programs-dir directory"
	case errors.Is(err, fs.ErrNotExist):
		return "schema_file was not found under the --eval or --programs-dir directory"
	default:
		return "schema_file could not be read inside the --eval or --programs-dir directory as a regular JSON file"
	}
}

// redactProgramResult keeps importer-local paths out of results: the
// workspace was a deleted temp directory, and resolved commands, arguments,
// feedback and error text are reported relative to the programs directory.
func redactProgramResult(r *models.GraderResults, base, workspace string) {
	details := r.Details
	inside := func(dir, p string) (string, bool) {
		if dir == "" {
			return "", false
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", false
		}
		return rel, true
	}
	rel := func(p string) string {
		if !filepath.IsAbs(p) {
			return p
		}
		if r, ok := inside(base, p); ok {
			return filepath.ToSlash(r)
		}
		return filepath.Base(p)
	}
	// Absolute command and arg values outside the programs directory and
	// the workspace are host paths that redactPaths cannot recognize, so
	// rewrite them to their basenames wherever they appear.
	var hostPaths []string
	addHostPath := func(p string) {
		if !filepath.IsAbs(p) {
			return
		}
		if _, ok := inside(base, p); ok {
			return
		}
		if _, ok := inside(workspace, p); ok {
			return
		}
		hostPaths = append(hostPaths, p)
	}
	cmd, hasCmd := details["command"].(string)
	if hasCmd {
		addHostPath(cmd)
	}
	args, hasArgs := details["args"].([]string)
	for _, a := range args {
		addHostPath(a)
	}
	// Longest first so a path is not partially rewritten by its prefix.
	sort.Slice(hostPaths, func(i, j int) bool { return len(hostPaths[i]) > len(hostPaths[j]) })
	scrub := func(s string) string {
		for _, p := range hostPaths {
			b := filepath.Base(p)
			s = strings.ReplaceAll(s, strings.ReplaceAll(p, `\`, `\\`), b)
			s = strings.ReplaceAll(s, p, b)
		}
		return redactPaths(s, base, workspace)
	}
	r.Feedback = scrub(r.Feedback)
	if details == nil {
		return
	}
	delete(details, "workspace_dir")
	if hasCmd {
		details["command"] = rel(cmd)
	}
	if hasArgs {
		out := make([]string, len(args))
		for i, a := range args {
			out[i] = rel(a)
		}
		details["args"] = out
	}
	for key, value := range details {
		if s, ok := value.(string); ok && key != "command" {
			details[key] = scrub(s)
		}
	}
}

// redactPaths rewrites occurrences of the programs directory and the
// temporary workspace in free text, including Go-quoted forms where path
// separators are escaped (as exec errors print them).
func redactPaths(s, base, workspace string) string {
	replace := func(s, dir, prefix, bare string) string {
		if dir == "" {
			return s
		}
		for _, form := range []string{strings.ReplaceAll(dir, `\`, `\\`), dir} {
			for _, sep := range []string{`\\`, string(filepath.Separator), "/"} {
				s = strings.ReplaceAll(s, form+sep, prefix)
			}
			s = strings.ReplaceAll(s, form, bare)
		}
		return s
	}
	s = replace(s, workspace, "<workspace>/", "<workspace>")
	return replace(s, base, "", ".")
}

func behaviorParams(p models.GraderParameters) (models.BehaviorGraderParameters, bool) {
	switch v := p.(type) {
	case models.BehaviorGraderParameters:
		return v, true
	case *models.BehaviorGraderParameters:
		if v != nil {
			return *v, true
		}
	}
	return models.BehaviorGraderParameters{}, false
}

func promptSupport(cfg models.GraderConfig, opts gradeOptions) string {
	var p models.PromptGraderParameters
	switch v := cfg.Parameters.(type) {
	case models.PromptGraderParameters:
		p = v
	case *models.PromptGraderParameters:
		if v == nil {
			return "unexpected prompt grader parameters"
		}
		p = *v
	default:
		return "unexpected prompt grader parameters"
	}
	switch {
	case p.Mode == models.PromptGraderModePairwise:
		return "pairwise prompt grading needs a baseline run, which Harbor does not record"
	case p.ContinueSession:
		return "continue_session cannot resume a Harbor agent session"
	case p.EvidenceContext != nil:
		return "evidence_context is not available for Harbor imports"
	case strings.ContainsAny(p.Rubric, `/\`) || strings.HasSuffix(strings.ToLower(p.Rubric), ".md"):
		return "rubric files are not resolved during import"
	case opts.executor == nil:
		return "prompt graders need a judge; pass --judge-model to grade the imported final output"
	}
	return ""
}

func graderContext(tc *models.TestCase, ev trialEvidence, opts gradeOptions) *graders.Context {
	traj := ev.traj
	skills := make([]execution.SkillInvocation, 0, len(traj.SkillInvocations))
	for _, s := range traj.SkillInvocations {
		skills = append(skills, execution.SkillInvocation{Name: s.Name, Path: s.Path})
	}
	return &graders.Context{
		TestCase:           tc,
		Transcript:         traj.Transcript,
		Output:             traj.FinalOutput,
		OutputPresent:      traj.OutputPresent,
		DurationMS:         ev.durationMs,
		DurationPresent:    ev.hasDur,
		Metadata:           map[string]any{},
		Session:            sessionDigest(traj, ev.usage),
		ToolEvents:         traj.ToolEvents,
		SkillInvocations:   skills,
		SessionID:          traj.SessionID,
		Executor:           opts.executor,
		JudgeModelFallback: opts.judgeModel,
	}
}

func sessionDigest(traj *trajectoryEvidence, usage *models.UsageStats) *models.SessionDigest {
	digest := &models.SessionDigest{Errors: []string{}, ToolsUsed: []string{}, Usage: usage}
	if traj == nil {
		return digest
	}
	digest.ToolCallCount = len(traj.ToolCalls)
	digest.ToolsUsed = append(digest.ToolsUsed, traj.ToolsUsed...)
	digest.ToolCalls = traj.ToolCalls
	digest.SessionID = traj.SessionID
	return digest
}

// knownSuccessTools returns the persisted tool records, dropping calls whose
// success the producer never reported so they are not recorded as failures.
func knownSuccessTools(traj *trajectoryEvidence) ([]models.ToolEvent, []models.ToolCall) {
	var events []models.ToolEvent
	var calls []models.ToolCall
	for i, known := range traj.SuccessKnown {
		if known {
			events = append(events, traj.ToolEvents[i])
			calls = append(calls, traj.ToolCalls[i])
		}
	}
	return events, calls
}

func sortedUnsupported(u []unsupportedGrader) []unsupportedGrader {
	sort.SliceStable(u, func(i, j int) bool { return u[i].Name < u[j].Name })
	return u
}

func describeUnsupported(u []unsupportedGrader) string {
	parts := make([]string, 0, len(u))
	for _, g := range u {
		parts = append(parts, fmt.Sprintf("%s (%s): %s", g.Name, g.Type, g.Reason))
	}
	return "unsupported graders for Harbor import: " + strings.Join(parts, "; ")
}
