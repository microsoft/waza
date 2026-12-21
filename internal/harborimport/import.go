package harborimport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
)

// EngineType is recorded in imported results so they are distinguishable
// from runs executed by a native waza engine.
const EngineType = "harbor"

// Options configures a Harbor job import.
type Options struct {
	// JobDir is the Harbor job directory (contains lock.json and result.json).
	JobDir string
	// EvalPath is the original eval.yaml used to resolve graders. Optional.
	EvalPath string
	// EvalSpec supplies an already validated effective eval with locked graders
	// expanded. EvalPath still anchors local dependencies and source provenance.
	EvalSpec *models.EvalSpec
	// DatasetDir is the `waza export harbor` dataset directory whose per-task
	// waza-export.json supplies graders. Optional; used when EvalPath is empty.
	DatasetDir string
	// SkipUnsupported drops graders that cannot be evaluated from Harbor
	// evidence instead of marking the run as an error.
	SkipUnsupported bool
	// JudgeModel is the model for prompt graders that do not declare one.
	JudgeModel string
	// JudgeExecutor runs prompt graders. Prompt graders are unsupported
	// without it.
	JudgeExecutor graders.Executor
	// ProgramsDir is the base directory for program grader commands and file
	// arguments. Program graders execute local commands, so they run
	// host-side only when this is set; it defaults to the --eval directory.
	ProgramsDir string
	// Now overrides the clock for deterministic tests.
	Now func() time.Time
}

// Result is the imported outcome plus non-fatal warnings.
type Result struct {
	Outcome  *models.EvaluationOutcome
	Warnings []string
}

// harborMetadata is recorded under outcome.metadata.harbor.
type harborMetadata struct {
	JobID          string              `json:"job_id,omitempty"`
	HarborVersion  string              `json:"harbor_version,omitempty"`
	Agent          string              `json:"agent,omitempty"`
	AgentVersion   string              `json:"agent_version,omitempty"`
	Model          string              `json:"model,omitempty"`
	Sandbox        string              `json:"sandbox,omitempty"`
	Skills         []skillLock         `json:"skills,omitempty"`
	GraderSource   string              `json:"grader_source"`
	SkippedGraders []unsupportedGrader `json:"skipped_graders,omitempty"`
	// ExpectedTrials and Incomplete flag jobs whose trial directories do not
	// match Harbor's planned n_total_trials (for example, interrupted jobs).
	ExpectedTrials *int            `json:"expected_trials,omitempty"`
	Incomplete     bool            `json:"incomplete,omitempty"`
	Trials         []trialMetadata `json:"trials"`
}

type trialMetadata struct {
	TrialName  string             `json:"trial_name"`
	TaskName   string             `json:"task_name"`
	TaskDigest string             `json:"task_digest,omitempty"`
	RunNumber  int                `json:"run_number"`
	Aggregate  *float64           `json:"verifier_aggregate,omitempty"`
	Rewards    map[string]float64 `json:"verifier_rewards,omitempty"`
	CostUSD    *float64           `json:"cost_usd,omitempty"`
	UsageFrom  string             `json:"usage_source,omitempty"`
	Exception  string             `json:"exception,omitempty"`
	// StepRewards holds per-step verifier rewards for multi-step trials; the
	// trial-level rewards are Harbor's selection under the reward strategy.
	StepRewards map[string]map[string]float64 `json:"step_rewards,omitempty"`
	// ToolEventsOmitted counts tool calls whose success Harbor did not
	// report; they are graded but excluded from tool_events and tool metrics.
	ToolEventsOmitted int `json:"tool_events_omitted,omitempty"`
}

// Import converts a Harbor job directory into a waza evaluation outcome.
func Import(ctx context.Context, opts Options) (*Result, error) {
	if opts.JobDir == "" {
		return nil, errors.New("harbor job directory is required")
	}
	root, err := os.OpenRoot(opts.JobDir)
	if err != nil {
		return nil, fmt.Errorf("opening Harbor job directory: %w", err)
	}
	defer root.Close() //nolint:errcheck // the job root is only read; reads report their own errors
	lock, job, trials, err := loadJob(root)
	if err != nil {
		return nil, err
	}

	res := &Result{}
	src, sourceName, err := resolveGraderSource(opts, &res.Warnings)
	if err != nil {
		return nil, err
	}

	meta := harborMetadata{JobID: job.ID, HarborVersion: lock.Harbor.Version, GraderSource: sourceName}
	if n := job.NTotalTrials; n != nil && *n != len(trials) {
		meta.ExpectedTrials = n
		meta.Incomplete = true
		res.Warnings = append(res.Warnings, fmt.Sprintf("Harbor job planned %d trial(s) but %d trial result(s) were found; the import is incomplete", *n, len(trials)))
	}
	byTask := map[string]*models.TestOutcome{}
	var order []string
	var totalDuration int64
	gopts := gradeOptions{judgeModel: opts.JudgeModel, executor: opts.JudgeExecutor}
	if gopts.judgeModel == "" && src != nil {
		gopts.judgeModel = src.judge
	}
	programsDir := opts.ProgramsDir
	if programsDir == "" && opts.EvalPath != "" {
		programsDir = filepath.Dir(opts.EvalPath)
	}
	if programsDir != "" {
		if gopts.programsDir, err = filepath.Abs(programsDir); err != nil {
			return nil, fmt.Errorf("resolving programs directory: %w", err)
		}
	}

	for i := range trials {
		t := &trials[i]
		r := &t.result

		to, ok := byTask[r.TaskName]
		if !ok {
			to = &models.TestOutcome{TestID: r.TaskName, DisplayName: r.TaskName}
			byTask[r.TaskName] = to
			order = append(order, r.TaskName)
		}
		tg, err := src.lookup(r.TaskName)
		if err != nil {
			return nil, err
		}
		if tg == nil && src != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("task %s: no grader configuration found; importing verifier rewards only", r.TaskName))
		}
		if tg != nil {
			if tg.DisplayName != "" {
				to.DisplayName = tg.DisplayName
			}
			to.Golden = tg.Golden
		}

		run, tm, skipped, err := importTrial(ctx, t, tg, len(to.Runs)+1, gopts, opts.SkipUnsupported, &res.Warnings)
		if err != nil {
			return nil, err
		}
		tagRun(&meta, t, &res.Warnings)
		meta.SkippedGraders = append(meta.SkippedGraders, skipped...)
		meta.Trials = append(meta.Trials, tm)
		totalDuration += run.DurationMs
		to.Runs = append(to.Runs, run)
	}

	outcomes := make([]models.TestOutcome, 0, len(order))
	runsPerTest := 0
	for _, name := range order {
		to := byTask[name]
		to.Status = orchestration.OverallStatus(to.Runs)
		to.Stats = orchestration.ComputeTestStats(to.Runs)
		runsPerTest = max(runsPerTest, len(to.Runs))
		outcomes = append(outcomes, *to)
	}

	// Job result.json uses zone-less local times; trial times carry a zone, so
	// the earliest trial start is the reliable run timestamp.
	var timestamp time.Time
	for _, t := range trials {
		if s := t.result.StartedAt.Time; !s.IsZero() && (timestamp.IsZero() || s.Before(timestamp)) {
			timestamp = s
		}
	}
	if timestamp.IsZero() {
		now := time.Now
		if opts.Now != nil {
			now = opts.Now
		}
		timestamp = now()
	}
	if span := job.FinishedAt.Sub(job.StartedAt.Time).Milliseconds(); !job.StartedAt.IsZero() && !job.FinishedAt.IsZero() && span > 0 {
		totalDuration = span
	}
	evalName := "harbor-" + job.ID
	skill := ""
	if src != nil {
		skill = src.skill
		if src.evalName != "" {
			evalName = src.evalName
		}
	}
	if skill == "" && len(meta.Skills) == 1 {
		skill = meta.Skills[0].Name
	}
	meta.SkippedGraders = sortedUnsupported(meta.SkippedGraders)

	res.Outcome = &models.EvaluationOutcome{
		SchemaVersion: models.CurrentResultSchemaVersion,
		RunID:         "harbor-" + job.ID,
		SkillTested:   skill,
		BenchName:     evalName,
		Timestamp:     timestamp.UTC(),
		Setup: models.OutcomeSetup{
			RunsPerTest: runsPerTest,
			ModelID:     meta.Model,
			EngineType:  EngineType,
			JudgeModel:  gopts.judgeModel,
		},
		Digest:       orchestration.BuildDigest(outcomes, totalDuration, runsPerTest),
		Measures:     map[string]models.MeasureResult{},
		TestOutcomes: outcomes,
		Metadata:     map[string]any{"harbor": meta},
	}
	return res, nil
}

func resolveGraderSource(opts Options, warnings *[]string) (*graderSource, string, error) {
	switch {
	case opts.EvalPath != "":
		src, err := loadEvalSource(opts.EvalPath, opts.EvalSpec)
		return src, "eval", err
	case opts.DatasetDir != "":
		return datasetSource(opts.DatasetDir), "export_metadata", nil
	}
	// Lock task paths are job-supplied provenance and are never dereferenced;
	// grader metadata must come from an explicit --eval or --dataset.
	*warnings = append(*warnings, "no --eval or --dataset given; importing verifier rewards only (pass --dataset <exported-dataset-dir> to grade deferred graders)")
	return nil, "verifier_only", nil
}

// tagRun records job-level agent/model/sandbox tags, warning when trials
// disagree (a single results file describes one configuration).
func tagRun(meta *harborMetadata, t *trial, warnings *[]string) {
	set := func(field *string, value, label string) {
		if value == "" {
			return
		}
		if *field == "" {
			*field = value
			return
		}
		if *field != value {
			msg := fmt.Sprintf("trials use different %s values (%s, %s); results record the first", label, *field, value)
			for _, w := range *warnings {
				if w == msg {
					return
				}
			}
			*warnings = append(*warnings, msg)
		}
	}
	set(&meta.Agent, t.result.agentName(), "agent")
	set(&meta.AgentVersion, t.result.agentVersion(), "agent version")
	set(&meta.Model, t.result.model(), "model")
	set(&meta.Sandbox, t.sandbox(), "sandbox")
	if t.lock != nil {
		for _, s := range t.lock.Skills {
			if !containsSkill(meta.Skills, s) {
				meta.Skills = append(meta.Skills, s)
			}
		}
	}
}

func containsSkill(skills []skillLock, s skillLock) bool {
	for _, existing := range skills {
		if existing == s {
			return true
		}
	}
	return false
}

func importTrial(ctx context.Context, t *trial, tg *taskGraders, runNumber int, gopts gradeOptions, skipUnsupported bool, warnings *[]string) (models.RunResult, trialMetadata, []unsupportedGrader, error) {
	r := &t.result
	tm := trialMetadata{TrialName: r.TrialName, TaskName: r.TaskName, RunNumber: runNumber}
	if t.lock != nil {
		tm.TaskDigest = t.lock.Task.Digest
	}
	rewards := map[string]float64{}
	if r.VerifierResult != nil {
		for k, v := range r.VerifierResult.Rewards {
			rewards[k] = v
		}
		tm.Rewards = r.VerifierResult.Rewards
		if agg, ok := rewards[aggregateRewardKey]; ok {
			tm.Aggregate = &agg
		}
	}

	for _, s := range r.StepResults {
		if s.VerifierResult != nil && s.StepName != "" {
			if tm.StepRewards == nil {
				tm.StepRewards = map[string]map[string]float64{}
			}
			tm.StepRewards[s.StepName] = s.VerifierResult.Rewards
		}
	}

	ev := trialEvidence{multiStep: r.multiStep()}
	ev.durationMs, ev.hasDur = r.agentDurationMs()
	traj, err := loadTrajectory(t.root, t.dir)
	if errors.Is(err, errEmptyTrajectory) {
		*warnings = append(*warnings, fmt.Sprintf("trial %s: %v; treating the trial as having no trajectory", r.TrialName, err))
		traj, err = nil, nil
	}
	if err != nil {
		return models.RunResult{}, tm, nil, fmt.Errorf("trial %s: %w", r.TrialName, err)
	}
	if traj != nil {
		ev.traj = traj
		ev.prompt = traj.Prompt
		r.trajectoryModel = traj.Model
		for _, w := range traj.Warnings {
			*warnings = append(*warnings, fmt.Sprintf("trial %s: %s", r.TrialName, w))
		}
	}
	ev.usage, tm.UsageFrom = trialUsage(r, traj)
	tm.CostUSD = trialCost(r, traj)

	run := models.RunResult{
		RunNumber:           runNumber,
		Attempts:            1,
		DurationMs:          ev.durationMs,
		DurationUnavailable: !ev.hasDur,
		Validations:         map[string]models.GraderResults{},
		Usage:               ev.usage,
	}
	run.SessionDigest = *sessionDigest(traj, ev.usage)
	if traj != nil {
		run.Prompt = traj.RecordedPrompt
		run.Transcript = traj.Transcript
		run.FinalOutput = traj.FinalOutput
		run.SkillInvocations = traj.SkillInvocations
		run.ToolEvents, run.SessionDigest.ToolCalls = knownSuccessTools(traj)
		if omitted := len(traj.ToolEvents) - len(run.ToolEvents); omitted > 0 {
			tm.ToolEventsOmitted = omitted
			*warnings = append(*warnings, fmt.Sprintf("trial %s: %d tool call(s) have no reported success state; omitted from tool_events and session_digest.tool_calls (still graded)", r.TrialName, omitted))
		}
	}

	graded, gradeErr := gradeTrial(ctx, tg, r.TaskName, rewards, ev, gopts)
	results, unsupported := graded.results, sortedUnsupported(graded.unsupported)
	run.GraderSessions = graded.judgeSessions
	var skipped []unsupportedGrader
	var problems []string
	for _, ex := range r.exceptions() {
		kind := exceptionKind(ex.ExceptionType)
		if tm.Exception == "" {
			tm.Exception = kind
		}
		problems = append(problems, fmt.Sprintf("Harbor trial failed: %s (exception message withheld; inspect the Harbor job directory for details)", kind))
	}
	if gradeErr != nil {
		problems = append(problems, "grading failed: "+gradeErr.Error())
	}
	if len(unsupported) > 0 {
		if skipUnsupported {
			skipped = unsupported
			for _, u := range unsupported {
				*warnings = append(*warnings, fmt.Sprintf("trial %s: skipped grader %s (%s): %s", r.TrialName, u.Name, u.Type, u.Reason))
			}
		} else {
			problems = append(problems, describeUnsupported(unsupported))
		}
	}
	if len(results) == 0 && len(problems) == 0 {
		problems = append(problems, "no verifier rewards or gradable graders for this trial")
	}

	if len(problems) > 0 {
		run.Status = models.StatusError
		run.ErrorMsg = strings.Join(problems, "; ")
		if len(results) > 0 {
			run.PartialValidations = results
		}
		return run, tm, skipped, nil
	}
	run.Validations = results
	run.Status = models.StatusPassed
	for _, name := range sortedKeys(results) {
		if !results[name].Passed {
			run.Status = models.StatusFailed
			break
		}
	}
	return run, tm, skipped, nil
}

func loadTrajectory(root *os.Root, trialDir string) (*trajectoryEvidence, error) {
	data, err := readRegularFile(root, filepath.Join(trialDir, filepath.FromSlash(trajectoryRelPath)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	traj, err := parseTrajectory(data)
	if err != nil {
		return nil, fmt.Errorf("parsing ATIF trajectory: %w", err)
	}
	return convertTrajectory(traj)
}

// trialUsage picks one authoritative usage source and never sums sources:
// Harbor's trial totals (or complete per-step totals for multi-step trials),
// then ATIF final metrics, then complete per-step ATIF metrics. Input tokens
// include cached prompt tokens.
func trialUsage(r *trialResult, traj *trajectoryEvidence) (*models.UsageStats, string) {
	if ar := r.totalAgentResult(); ar != nil && ar.NInputTokens != nil && ar.NOutputTokens != nil {
		u := &models.UsageStats{InputTokens: *ar.NInputTokens, OutputTokens: *ar.NOutputTokens}
		if ar.NCacheTokens != nil {
			u.CacheReadTokens = *ar.NCacheTokens
		}
		if traj != nil {
			u.Turns = traj.AgentTurns
		}
		if r.AgentResult == nil {
			return u, "harbor_step_results"
		}
		return u, "harbor_agent_result"
	}
	if traj == nil {
		return nil, ""
	}
	if traj.FinalUsage != nil {
		return traj.FinalUsage, "atif_final_metrics"
	}
	if traj.StepUsage != nil {
		return traj.StepUsage, "atif_step_metrics"
	}
	return nil, ""
}

func trialCost(r *trialResult, traj *trajectoryEvidence) *float64 {
	if ar := r.totalAgentResult(); ar != nil && ar.CostUSD != nil {
		return ar.CostUSD
	}
	if traj != nil {
		return traj.CostUSD
	}
	return nil
}

// exceptionTypeName matches Python exception class names, optionally
// module-qualified. Anything else could carry free text from the trial.
var exceptionTypeName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)

// exceptionKind returns a safe exception label. Harbor exception messages can
// echo provider responses, headers or credentials, so they are never imported.
func exceptionKind(raw string) string {
	if len(raw) <= 128 && exceptionTypeName.MatchString(raw) {
		return raw
	}
	return "HarborException"
}

func sortedKeys(m map[string]models.GraderResults) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
