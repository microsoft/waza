package orchestration

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/copilotconfig"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/evidence"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/failures"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/hooks"
	"github.com/microsoft/waza/internal/judgeevidence"
	"github.com/microsoft/waza/internal/mcpmock"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/responder"
	"github.com/microsoft/waza/internal/skill"
	"github.com/microsoft/waza/internal/snapshot"
	"github.com/microsoft/waza/internal/telemetry"
	"github.com/microsoft/waza/internal/transcript"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/microsoft/waza/internal/utils"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// responderClassifier classifies an agent message into a responder decision
// and tears down its session when the run finishes. Implemented by
// *responder.Classifier; faked in tests.
type responderClassifier interface {
	Classify(ctx context.Context, agentMessage string) (responder.Decision, error)
	Close(ctx context.Context) error
}

type snapshotPublisher interface {
	Write(*snapshot.Snapshot) (string, error)
	Root() string
}

// EvalRunner orchestrates the execution of tests.
//
// Deprecated alias: TestRunner is provided for backward compatibility.
type EvalRunner struct {
	cfg              *config.EvalConfig
	requestFiles     RequestFiles
	requestInputs    RequestInputs
	engine           execution.AgentEngine
	evidenceExecutor graders.Executor
	verbose          bool
	controlledOutput func(string)
	usesEvalMCP      bool

	// workspacePlacementValidator permits focused admission tests to count
	// validation without replacing the underlying overlap checks.
	workspacePlacementValidator func([]*models.TestCase) error
	placementsAdmitted          bool

	// newClassifier builds a responder classifier for a task. Overridable in
	// tests; defaults to a responder backed by the runner's engine.
	newClassifier func(cfg models.ResponderConfig, defaultModel string) responderClassifier

	// Task filtering
	taskFilters []string

	// Tag filtering for tasks
	tagFilters []string

	// exactTestIDs, when non-nil, keeps only tasks whose TestID is in the set.
	exactTestIDs map[string]struct{}

	// Result caching
	cache *cache.Cache

	// Snapshot updates for diff graders.
	updateSnapshots bool

	// Skip grading (execution only)
	skipGraders bool

	// Lifecycle hooks
	hookRunner *hooks.Runner
	// setup is a before_run execution not yet consumed by a benchmark pass.
	setup *RunSetup

	// Progress tracking
	progressMu sync.Mutex
	listeners  []ProgressListener

	failureHandler *failures.Handler

	// telemetry is the OpenTelemetry provider used to emit eval/task/turn
	// spans. Nil means tracing is off; the helpers in internal/telemetry
	// degrade to no-op tracers in that case.
	telemetry *telemetry.Provider

	// Snapshot capture (issue #367). When snapshotWriter is non-nil, every
	// completed run is serialized to disk as recorded snapshot observations
	// after grading completes; the resulting path is recorded on
	// RunResult.SnapshotPath. Capture is best-effort: write failures log a
	// warning but do not fail the run.
	snapshotWriter          snapshotPublisher
	snapshotEnvAllow        []string
	redactionPolicy         *snapshot.Policy
	snapshotWorkspacePaths  []string
	snapshotEvaluatorOnly   []string
	snapshotWorkspaceLimits snapshot.WorkspaceLimits
	wazaVersion             string
	now                     func() time.Time
	// evalRunID echoes EvaluationOutcome.RunID so per-run snapshots can be
	// correlated back to their parent results.json. Set at the start of a
	// benchmark run; empty for code paths that bypass the orchestrator.
	evalRunID string

	partialMu            sync.Mutex
	partialWriteMu       sync.Mutex
	partialWriter        func(*models.EvaluationOutcome) error
	partialOutcomes      []models.TestOutcome
	partialStart         time.Time
	partialUsage         *execution.UsageScope
	partialErr           error
	partialCancel        context.CancelCauseFunc
	partialPrimary       *models.EvaluationOutcome
	partialBaseline      *models.EvaluationOutcome
	partialBaselinePhase bool
	operationalCause     error
	uncausedErrors       bool

	pairwiseTaskIDs         map[string]struct{}
	pairwiseBaselineMu      sync.RWMutex
	pairwiseBaselineOutputs map[pairwiseBaselineKey]pairwiseBaselineOutput
	capturePairwiseBaseline bool
}

type pairwiseBaselineKey struct {
	testID string
	runNum int
}

type pairwiseBaselineOutput struct {
	output  string
	present bool
	attempt int
}

// ProgressListener receives progress updates
type ProgressListener func(event ProgressEvent)

// EventType represents the type of progress event
type EventType string

// EventType constants
const (
	EventBenchmarkStart    EventType = "benchmark_start"
	EventBenchmarkComplete EventType = "benchmark_complete"
	EventBenchmarkStopped  EventType = "benchmark_stopped"
	EventTestStart         EventType = "test_start"
	EventTestComplete      EventType = "test_complete"
	EventTestCached        EventType = "test_cached"
	EventRunStart          EventType = "run_start"
	EventRunComplete       EventType = "run_complete"
	EventAgentPrompt       EventType = "agent_prompt"
	EventAgentResponse     EventType = "agent_response"
	EventGraderResult      EventType = "grader_result"
)

// ProgressEvent represents a progress update
type ProgressEvent struct {
	EventType  EventType
	TestName   string
	TestNum    int
	TotalTests int
	RunNum     int
	TotalRuns  int
	Status     models.Status
	DurationMs int64
	Details    map[string]any
}

// RunnerOption configures a EvalRunner.
type RunnerOption func(*EvalRunner)

// WithSupplementalEvalMCP admits eval mocks needed by phases outside the benchmark.
// Standalone runners default to admitting only selected-task dependencies.
func WithSupplementalEvalMCP(enabled bool) RunnerOption {
	return func(r *EvalRunner) {
		r.usesEvalMCP = enabled
	}
}

// WithTaskFilters sets glob patterns used to filter test cases by DisplayName or TestID.
func WithTaskFilters(patterns ...string) RunnerOption {
	return func(r *EvalRunner) {
		r.taskFilters = patterns
	}
}

func WithTagFilters(patterns ...string) RunnerOption {
	return func(r *EvalRunner) {
		r.tagFilters = patterns
	}
}

// WithExactTestIDs keeps only tasks whose TestID equals one of ids. Unlike
// [WithTaskFilters], IDs are compared literally and display names never match.
// It composes with task and tag filters as an intersection.
func WithExactTestIDs(ids ...string) RunnerOption {
	return func(r *EvalRunner) {
		r.exactTestIDs = make(map[string]struct{}, len(ids))
		for _, id := range ids {
			r.exactTestIDs[id] = struct{}{}
		}
	}
}

func (r *EvalRunner) filterExactTestIDs(testCases []*models.TestCase) []*models.TestCase {
	if r.exactTestIDs == nil {
		return testCases
	}
	kept := make([]*models.TestCase, 0, len(testCases))
	for _, tc := range testCases {
		if _, ok := r.exactTestIDs[tc.TestID]; ok {
			kept = append(kept, tc)
		}
	}
	return kept
}

// WithClock sets the clock used for run identity allocation.
func WithClock(now func() time.Time) RunnerOption {
	return func(r *EvalRunner) {
		r.now = now
	}
}

// WithCache enables result caching
func WithCache(c *cache.Cache) RunnerOption {
	return func(r *EvalRunner) {
		r.cache = c
	}
}

// WithUpdateSnapshots enables snapshot file updates in diff graders.
func WithUpdateSnapshots(enabled bool) RunnerOption {
	return func(r *EvalRunner) {
		r.updateSnapshots = enabled
	}
}

// WithSkipGraders disables grading so only execution occurs.
func WithSkipGraders() RunnerOption {
	return func(r *EvalRunner) {
		r.skipGraders = true
	}
}

// WithTelemetry attaches an OpenTelemetry provider so the runner emits
// eval/task/turn/tool_call/model_call spans. Pass nil (or omit) to disable
// tracing; in that case the runner's internal calls fall through the
// no-op tracer and the runner behaves exactly as it did before.
func WithTelemetry(p *telemetry.Provider) RunnerOption {
	return func(r *EvalRunner) {
		r.telemetry = p
	}
}

// WithSnapshotWriter enables snapshot capture for every completed run. The
// resulting snapshot.json file path is recorded on RunResult.SnapshotPath
// so consumers of results.json can correlate runs to their snapshots.
//
// Snapshot capture is best-effort: write failures are logged but never
// fail the run.
func WithSnapshotWriter(w *snapshot.Writer) RunnerOption {
	return func(r *EvalRunner) {
		if w == nil {
			r.snapshotWriter = nil
			return
		}
		r.snapshotWriter = w
	}
}

func WithWorkspaceEvidence(paths, evaluatorOnly []string, limits snapshot.WorkspaceLimits) RunnerOption {
	return func(r *EvalRunner) {
		r.snapshotWorkspacePaths = append([]string(nil), paths...)
		r.snapshotEvaluatorOnly = append([]string(nil), evaluatorOnly...)
		r.snapshotWorkspaceLimits = limits
	}
}

// WithSnapshotEnvAllow sets the env-var allow-list captured in each
// snapshot's env block. Default is empty (default-deny).
func WithSnapshotEnvAllow(keys []string) RunnerOption {
	return func(r *EvalRunner) {
		r.snapshotEnvAllow = append([]string(nil), keys...)
	}
}

// WithRedactionPolicy overrides the default snapshot redaction policy.
// Pass nil to use snapshot.DefaultPolicy().
func WithRedactionPolicy(p *snapshot.Policy) RunnerOption {
	return func(r *EvalRunner) {
		r.redactionPolicy = p
	}
}

// WithWazaVersion records the waza binary version on each snapshot for
// diagnostics. Defaults to empty (no version stamping).
func WithWazaVersion(v string) RunnerOption {
	return func(r *EvalRunner) {
		r.wazaVersion = v
	}
}

// WithPartialOutcomeWriter persists a current incomplete outcome after each trial.
func WithPartialOutcomeWriter(write func(*models.EvaluationOutcome) error) RunnerOption {
	return func(r *EvalRunner) {
		r.partialWriter = write
	}
}

// NewEvalRunner creates a new test runner. The caller owns the engine and is responsible for initializing and shutting it down as needed.
func NewEvalRunner(cfg *config.EvalConfig, engine execution.AgentEngine, opts ...RunnerOption) *EvalRunner {
	r := &EvalRunner{
		cfg:            cfg,
		engine:         engine,
		verbose:        cfg.Verbose(),
		listeners:      []ProgressListener{},
		failureHandler: failures.NewHandler(),
		now:            time.Now,
	}
	r.newClassifier = func(cfg models.ResponderConfig, defaultModel string) responderClassifier {
		return responder.NewWithReasoningEffort(r.engine, cfg, defaultModel, r.cfg.Spec().Config.ReasoningEffort)
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

func (r *EvalRunner) currentTime() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// OnProgress registers a progress listener
func (r *EvalRunner) OnProgress(listener ProgressListener) {
	r.progressMu.Lock()
	defer r.progressMu.Unlock()
	r.listeners = append(r.listeners, listener)
}

// testOutcomeDetails extracts score and duration from a TestOutcome for inclusion
// in EventTestComplete Details.
func testOutcomeDetails(o *models.TestOutcome) map[string]any {
	score := 0.0
	durationMs := int64(0)
	if o.Stats != nil {
		score = o.Stats.EffectiveScore()
		durationMs = o.Stats.AvgDurationMs
	}
	return map[string]any{
		"score":       score,
		"duration_ms": durationMs,
	}
}

func (r *EvalRunner) notifyProgress(event ProgressEvent) {
	r.progressMu.Lock()
	listeners := make([]ProgressListener, len(r.listeners))
	copy(listeners, r.listeners)
	r.progressMu.Unlock()

	for _, listener := range listeners {
		listener(event)
	}
}

// WithRunSetup hands a setup that already ran to the runner. Its first
// benchmark pass uses it instead of running before_run again and owns its
// teardown; the caller may still call Teardown, which is then a no-op.
func WithRunSetup(setup *RunSetup) RunnerOption {
	return func(r *EvalRunner) {
		r.setup = setup
	}
}

// takeSetup returns the pending setup for a benchmark pass, starting a new one
// when none is pending (for example, the second baseline pass).
func (r *EvalRunner) takeSetup(ctx context.Context) (*RunSetup, error) {
	setup := r.setup
	r.setup = nil
	if setup != nil {
		return setup, nil
	}
	return StartRunSetup(ctx, r.cfg, r.verbose)
}

// RunBenchmark executes the entire benchmark.
// If Baseline is enabled, it runs twice: skills-enabled and skills-disabled.
func (r *EvalRunner) RunBenchmark(ctx context.Context) (*models.EvaluationOutcome, error) {
	if !usagetelemetry.Active() {
		return r.runBenchmark(ctx)
	}
	started := time.Now()
	var executed taskExecutionCounter
	ctx = context.WithValue(ctx, taskExecutionCounterKey{}, &executed)
	outcome, err := r.runBenchmark(ctx)
	failed, errored := 0, 0
	if outcome != nil {
		failed, errored = outcome.Digest.Failed, outcome.Digest.Errors
	}
	lower, upper := executed.bounds()
	if usagetelemetry.CountBucket(lower) == usagetelemetry.CountBucket(upper) {
		usagetelemetry.RecordExecution(usagetelemetry.SurfaceBenchmark,
			usagetelemetry.ExecutionMode(r.cfg.Spec().Config.EngineType),
			usagetelemetry.ExecutionOutcome(ctx, err, failed, errored), lower, time.Since(started))
	}
	return outcome, err
}

func (r *EvalRunner) runBenchmark(ctx context.Context) (*models.EvaluationOutcome, error) {
	r.partialMu.Lock()
	r.operationalCause, r.uncausedErrors = nil, false
	r.partialMu.Unlock()

	// before_run may generate task inputs, so it runs before tasks are loaded
	// for MCP admission and before the engine starts. The first benchmark pass
	// consumes this setup; an earlier failure still runs after_run once.
	if r.setup == nil {
		setup, err := StartRunSetup(ctx, r.cfg, r.verbose)
		if err != nil {
			return nil, err
		}
		r.setup = setup
	}
	// A pass that never starts (admission or engine failure) must not leave
	// this setup pending: it is torn down here, and a retry on the same runner
	// must run before_run again.
	setup := r.setup
	defer func() {
		r.setup = nil
		setup.Teardown(ctx)
	}()
	if err := r.admitEvalMCPMocks(); err != nil {
		return nil, err
	}
	if err := r.preparePairwiseTasks(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.engine.Initialize(ctx); err != nil {
		return nil, err
	}
	// Initialization can change task inputs; re-admit without repeating setup.
	if err := r.admitEvalMCPMocks(); err != nil {
		return nil, err
	}
	if err := r.preparePairwiseTasks(); err != nil {
		return nil, err
	}

	spec := r.cfg.Spec()

	// Compute the run ID once so the same value flows into both the
	// telemetry root span and per-run snapshots (via r.evalRunID), and so
	// runNormalBenchmark reuses it when building the EvaluationOutcome.
	runID := newRunID(r.currentTime())
	r.evalRunID = runID

	// Open the root telemetry span for the whole eval. The span is a no-op
	// when telemetry is disabled, so this call is always safe.
	evalCtx, evalSpan := telemetry.StartEvalSpan(ctx, r.telemetry, telemetry.EvalInfo{
		Name:   spec.Name,
		Skill:  spec.SkillName,
		Engine: spec.Config.EngineType,
		Model:  spec.Config.ModelID,
		RunID:  runID,
	})
	defer evalSpan.End()

	if spec.Baseline {
		return r.runBaselineComparison(evalCtx)
	}

	r.partialMu.Lock()
	r.partialPrimary = nil
	r.partialMu.Unlock()
	return r.runNormalBenchmark(evalCtx)
}

// ErrNoTestCases reports that no task is left to run after loading and
// filtering.
var ErrNoTestCases = errors.New("no test cases found")

// runNormalBenchmark executes a normal single-pass evaluation
func (r *EvalRunner) runNormalBenchmark(ctx context.Context) (*models.EvaluationOutcome, error) {
	ctx, usageScope := execution.NewUsageScope(ctx)
	startTime := time.Now()
	ctx, cancelPartial := context.WithCancelCause(ctx)
	defer cancelPartial(nil)

	// Set up hooks runner
	spec := r.cfg.Spec()
	r.hookRunner = &hooks.Runner{Verbose: r.verbose, Vars: spec.Inputs}

	// The first pass uses the setup that ran before admission; a later pass
	// (the second baseline pass) runs before_run again. after_run runs on exit,
	// even on error.
	alreadyAdmitted := r.setup != nil
	setup, err := r.takeSetup(ctx)
	if err != nil {
		return nil, err
	}
	defer setup.Teardown(ctx)
	if !alreadyAdmitted {
		if err := r.admitEvalMCPMocks(); err != nil {
			return nil, err
		}
	}

	// Preflight check: validate required skills
	if err := r.validateRequiredSkills(); err != nil {
		return nil, err
	}

	// Load test cases
	testCases, err := r.loadTestCases()
	if err != nil {
		return nil, fmt.Errorf("failed to load test cases: %w", err)
	}

	testCases, err = r.selectTestCases(testCases)
	if err != nil {
		return nil, err
	}

	if len(testCases) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, ErrNoTestCases
	}
	if err := models.ValidateWorkspaceCapture(spec, testCases); err != nil {
		return nil, err
	}
	r.partialMu.Lock()
	r.partialOutcomes = make([]models.TestOutcome, len(testCases))
	r.partialStart = startTime
	r.partialUsage = usageScope
	r.partialErr = nil
	r.partialCancel = cancelPartial
	r.partialMu.Unlock()
	r.notifyProgress(ProgressEvent{
		EventType:  EventBenchmarkStart,
		TotalTests: len(testCases),
	})

	// Execute tests
	var testOutcomes []models.TestOutcome

	// Now that CopilotEngine is concurrency-safe (protected by mutex),
	// we can safely use concurrent execution when configured
	if spec.Config.Concurrent {
		testOutcomes = r.runConcurrent(ctx, testCases)
	} else {
		testOutcomes = r.runSequential(ctx, testCases)
	}

	outcome := r.buildOutcome(testOutcomes, startTime, usageScope.Snapshot())
	execution.UpdateOutcomeUsage(outcome, r.engine)
	r.partialMu.Lock()
	partialErr := r.partialErr
	r.partialMu.Unlock()
	if partialErr != nil {
		return outcome, partialErr
	}
	if err := context.Cause(ctx); err != nil {
		return outcome, err
	}

	r.notifyProgress(ProgressEvent{
		EventType:  EventBenchmarkComplete,
		DurationMs: time.Since(startTime).Milliseconds(),
	})

	return outcome, nil
}

func (r *EvalRunner) buildOutcome(testOutcomes []models.TestOutcome, startTime time.Time, usage *models.EvaluationUsage) *models.EvaluationOutcome {
	spec := r.cfg.Spec()
	digest := BuildDigest(testOutcomes, time.Since(startTime).Milliseconds(), spec.Config.TrialsPerTask)
	// Reuse RunBenchmark's evalRunID when set so snapshots written during
	// per-run execution correlate with this outcome's RunID; fall back to
	// a fresh timestamp otherwise (e.g., when runNormalBenchmark is called
	// from test code or alternative code paths that bypass RunBenchmark).
	outcomeRunID := r.evalRunID
	if outcomeRunID == "" {
		outcomeRunID = newRunID(r.currentTime())
	}
	outcome := &models.EvaluationOutcome{
		SchemaVersion: models.CurrentResultSchemaVersion,
		RunID:         outcomeRunID,
		SkillTested:   spec.SkillName,
		BenchName:     spec.Name,
		Timestamp:     startTime,
		Setup: models.OutcomeSetup{
			RunsPerTest:          spec.Config.TrialsPerTask,
			ModelID:              spec.Config.ModelID,
			EngineType:           spec.Config.EngineType,
			TimeoutSec:           spec.Config.TimeoutSec,
			JudgeModel:           spec.Config.JudgeModel,
			ReasoningEffort:      spec.Config.ReasoningEffort,
			JudgeReasoningEffort: spec.Config.JudgeReasoningEffort,
		},
		Digest:          digest,
		Measures:        make(map[string]models.MeasureResult),
		TestOutcomes:    testOutcomes,
		Metadata:        make(map[string]any),
		EvaluationUsage: usage,
	}
	return outcome
}

// selectTestCases applies the command's filters and admits task-level source
// placement before any execution workspace can be allocated.
func (r *EvalRunner) selectTestCases(testCases []*models.TestCase) ([]*models.TestCase, error) {
	if len(r.taskFilters) > 0 || len(r.tagFilters) > 0 {
		var err error
		testCases, err = FilterTestCases(testCases, r.taskFilters, r.tagFilters)
		if err != nil {
			return nil, fmt.Errorf("task/tag filter error: %w", err)
		}
		fmt.Printf("Task and tag filters matched %d test(s):\n", len(testCases))
		for _, tc := range testCases {
			fmt.Printf("  • %s (%s)\n", tc.DisplayName, tc.TestID)
		}
		fmt.Println()
	}
	testCases = r.filterExactTestIDs(testCases)
	if !r.placementsAdmitted {
		if err := r.validateWorkspacePlacements(testCases); err != nil {
			return nil, err
		}
		r.placementsAdmitted = true
	}
	return testCases, nil
}

// runBaselineComparison orchestrates A/B testing: skills-enabled vs skills-disabled
func (r *EvalRunner) runBaselineComparison(ctx context.Context) (*models.EvaluationOutcome, error) {
	spec := r.cfg.Spec()
	if len(r.pairwiseTaskIDs) > 0 {
		return r.runPairwiseBaselineComparison(ctx, spec)
	}

	// Validation: eval or at least one task must have skills configured
	if !r.hasConfiguredSkills() {
		fmt.Println("[WARN] --baseline specified but eval has no skills configured (skill_directories, required_skills and task skill paths empty). Skipping baseline comparison.")
		return r.runNormalBenchmark(ctx)
	}

	// PASS 1: Skills-Enabled
	fmt.Println("\n════════════════════════════════════════════════════════════════")
	fmt.Println("PASS 1: Skills-Enabled Run")
	fmt.Println("════════════════════════════════════════════════════════════════")
	outcomesWithSkills, err := r.runNormalBenchmark(ctx)
	if err != nil {
		return nil, fmt.Errorf("skills-enabled run failed: %w", err)
	}
	r.partialMu.Lock()
	r.partialPrimary = outcomesWithSkills
	r.partialMu.Unlock()
	defer func() {
		r.partialMu.Lock()
		r.partialPrimary = nil
		r.partialMu.Unlock()
	}()

	// PASS 2: Skills Disabled (baseline). The "none" sentinel is the existing
	// disable-all override, so task-level skill paths and ambient discovery are
	// suppressed too, and the baseline keeps a distinct cache identity.
	savedSkillPaths := spec.Config.SkillPaths
	savedRequiredSkills := spec.Config.RequiredSkills
	spec.Config.SkillPaths = []string{"none"}
	spec.Config.RequiredSkills = []string{}
	defer func() {
		spec.Config.SkillPaths = savedSkillPaths
		spec.Config.RequiredSkills = savedRequiredSkills
	}()

	fmt.Println("\n════════════════════════════════════════════════════════════════")
	fmt.Println("PASS 2: Skills Baseline (skills stripped)")
	fmt.Println("════════════════════════════════════════════════════════════════")
	outcomesWithoutSkills, err := r.runNormalBenchmark(ctx)
	if err != nil {
		return nil, fmt.Errorf("baseline run (skills disabled) failed: %w", err)
	}

	// Restore skills before merging
	spec.Config.SkillPaths = savedSkillPaths
	spec.Config.RequiredSkills = savedRequiredSkills

	// PASS 3: Compare and merge results
	return r.mergeBaselineOutcomes(outcomesWithSkills, outcomesWithoutSkills)
}

func (r *EvalRunner) runPairwiseBaselineComparison(ctx context.Context, spec *models.EvalSpec) (*models.EvaluationOutcome, error) {
	savedSkillPaths := spec.Config.SkillPaths
	savedRequiredSkills := spec.Config.RequiredSkills
	restoreSkills := func() {
		spec.Config.SkillPaths = savedSkillPaths
		spec.Config.RequiredSkills = savedRequiredSkills
	}
	defer restoreSkills()

	r.pairwiseBaselineMu.Lock()
	r.pairwiseBaselineOutputs = make(map[pairwiseBaselineKey]pairwiseBaselineOutput)
	r.pairwiseBaselineMu.Unlock()
	r.capturePairwiseBaseline = true
	r.partialMu.Lock()
	r.partialPrimary = nil
	r.partialBaseline = nil
	r.partialBaselinePhase = true
	r.partialMu.Unlock()
	defer func() {
		r.capturePairwiseBaseline = false
		r.partialMu.Lock()
		r.partialBaseline = nil
		r.partialBaselinePhase = false
		r.partialMu.Unlock()
	}()

	// Pairwise graders need a successful baseline output before the treatment
	// task can be graded. Capture the final attempt for each task/trial first.
	spec.Config.SkillPaths = []string{"none"}
	spec.Config.RequiredSkills = []string{}
	fmt.Println("\n════════════════════════════════════════════════════════════════")
	fmt.Println("PASS 1: Skills Baseline (captured for pairwise grading)")
	fmt.Println("════════════════════════════════════════════════════════════════")
	withoutSkills, err := r.runNormalBenchmark(ctx)
	if err != nil {
		markIncompleteBaselineOutcome(withoutSkills)
		return withoutSkills, fmt.Errorf("baseline run (skills disabled) failed: %w", err)
	}
	if err := r.validatePairwiseBaselineOutputs(); err != nil {
		markIncompleteBaselineOutcome(withoutSkills)
		if withoutSkills != nil && withoutSkills.Digest.Errors > 0 && ctx.Err() == nil {
			return withoutSkills, &BaselineExecutionError{Err: err}
		}
		return withoutSkills, err
	}

	restoreSkills()
	r.capturePairwiseBaseline = false
	r.partialMu.Lock()
	r.partialBaseline = withoutSkills
	r.partialBaselinePhase = false
	r.partialMu.Unlock()

	fmt.Println("\n════════════════════════════════════════════════════════════════")
	fmt.Println("PASS 2: Skills-Enabled Run (pairwise grading)")
	fmt.Println("════════════════════════════════════════════════════════════════")
	withSkills, err := r.runNormalBenchmark(ctx)
	if err != nil {
		return nil, fmt.Errorf("skills-enabled run failed: %w", err)
	}

	return r.mergeBaselineOutcomes(withSkills, withoutSkills)
}

func (r *EvalRunner) preparePairwiseTasks() error {
	r.pairwiseTaskIDs = nil
	if r.skipGraders {
		return nil
	}
	testCases, err := r.admissionTestCases()
	if err != nil {
		return err
	}
	return r.preparePairwiseTasksFor(testCases)
}

func (r *EvalRunner) preparePairwiseTasksFor(testCases []*models.TestCase) error {
	r.pairwiseTaskIDs = nil
	if r.skipGraders {
		return nil
	}
	spec := r.cfg.Spec()
	var hasSkills bool
	if len(spec.Config.SkillPaths) > 0 || len(spec.Config.RequiredSkills) > 0 {
		hasSkills = true
	}
	pairwiseTasks := make(map[string]struct{})
	for _, tc := range testCases {
		if len(tc.SkillPaths) > 0 {
			hasSkills = true
		}
		for _, checkpoint := range tc.Checkpoints {
			if graders.HasPairwisePromptGraders(nil, &models.TestCase{Validators: checkpoint.Graders}) {
				return fmt.Errorf("pairwise prompt graders are not supported in checkpoints for task %q", tc.TestID)
			}
		}
		if !graders.HasPairwisePromptGraders(spec.Graders, tc) {
			continue
		}
		effectiveGraders, err := r.effectiveGraders(tc)
		if err != nil {
			return fmt.Errorf("task %q: %w", tc.TestID, err)
		}
		if err := graders.ValidatePairwiseGraderNames(effectiveGraders, tc); err != nil {
			return fmt.Errorf("task %q: %w", tc.TestID, err)
		}
		if !spec.Baseline {
			return fmt.Errorf("pairwise prompt grading requires --baseline for task %q", tc.TestID)
		}
		pairwiseTasks[tc.TestID] = struct{}{}
	}
	if len(pairwiseTasks) > 0 && !hasSkills {
		return errors.New("pairwise prompt grading requires a baseline comparison with configured skills")
	}
	if len(pairwiseTasks) > 0 {
		if spec.Config.StopOnError {
			return errors.New("pairwise prompt grading is not supported with fail_fast because all selected tasks must run for comparison")
		}
		selectedIDs := make(map[string]struct{}, len(testCases))
		for _, tc := range testCases {
			if _, duplicate := selectedIDs[tc.TestID]; duplicate {
				return fmt.Errorf("pairwise prompt grading requires unique task IDs: duplicate selected task ID %q", tc.TestID)
			}
			selectedIDs[tc.TestID] = struct{}{}
		}
		r.pairwiseTaskIDs = pairwiseTasks
	}
	return nil
}

func markIncompleteBaselineOutcome(outcome *models.EvaluationOutcome) {
	if outcome == nil {
		return
	}
	outcome.IsBaseline = true
	if outcome.Metadata == nil {
		outcome.Metadata = make(map[string]any)
	}
	outcome.Metadata["incomplete"] = true
}

type BaselineExecutionError struct {
	Err error
}

func (e *BaselineExecutionError) Error() string {
	return fmt.Sprintf("baseline execution completed with errors: %v", e.Err)
}

func (e *BaselineExecutionError) Unwrap() error {
	return e.Err
}

func (r *EvalRunner) recordPairwiseBaselineOutput(testID string, runNum, attempt int, output string, present bool) {
	key := pairwiseBaselineKey{testID: testID, runNum: runNum}
	r.pairwiseBaselineMu.Lock()
	defer r.pairwiseBaselineMu.Unlock()
	if previous, ok := r.pairwiseBaselineOutputs[key]; ok && attempt < previous.attempt {
		return
	}
	r.pairwiseBaselineOutputs[key] = pairwiseBaselineOutput{
		output: output, present: present, attempt: attempt,
	}
}

func (r *EvalRunner) validatePairwiseBaselineOutputs() error {
	r.pairwiseBaselineMu.RLock()
	defer r.pairwiseBaselineMu.RUnlock()
	for testID := range r.pairwiseTaskIDs {
		for runNum := 1; runNum <= r.cfg.Spec().Config.TrialsPerTask; runNum++ {
			output, ok := r.pairwiseBaselineOutputs[pairwiseBaselineKey{testID: testID, runNum: runNum}]
			if !ok {
				return fmt.Errorf("pairwise baseline output missing for task %q run %d", testID, runNum)
			}
			if !output.present {
				return fmt.Errorf("final baseline attempt %d produced no successful output for pairwise task %q run %d", output.attempt, testID, runNum)
			}
		}
	}
	return nil
}

// hasConfiguredSkills reports whether the eval or any selected task configures skills.
func (r *EvalRunner) hasConfiguredSkills() bool {
	spec := r.cfg.Spec()
	if len(spec.Config.SkillPaths) > 0 || len(spec.Config.RequiredSkills) > 0 {
		return true
	}
	testCases, err := r.admissionTestCases()
	if err != nil {
		return false
	}
	for _, tc := range testCases {
		if len(tc.SkillPaths) > 0 {
			return true
		}
	}
	return false
}

// mergeBaselineOutcomes pairs task results and computes skill impact
func (r *EvalRunner) mergeBaselineOutcomes(
	withSkills, withoutSkills *models.EvaluationOutcome,
) (*models.EvaluationOutcome, error) {

	// Build maps: TestID → TestOutcome for quick lookup
	withMap := make(map[string]*models.TestOutcome)
	withoutMap := make(map[string]*models.TestOutcome)

	for i := range withSkills.TestOutcomes {
		withMap[withSkills.TestOutcomes[i].TestID] = &withSkills.TestOutcomes[i]
	}
	for i := range withoutSkills.TestOutcomes {
		withoutMap[withoutSkills.TestOutcomes[i].TestID] = &withoutSkills.TestOutcomes[i]
	}

	// Merge: for each task, compute skill_impact
	for testID, withTo := range withMap {
		withoutTo, ok := withoutMap[testID]
		if !ok {
			return nil, fmt.Errorf("baseline mismatch: task %q present in skills-enabled but not baseline", testID)
		}

		_, pairwise := r.pairwiseTaskIDs[testID]
		withTo.SkillImpact = computeSkillImpact(withTo, withoutTo)
		withTo.SkillImpact.Trials = pairSkillImpactTrials(withTo, withoutTo, r.cfg.Spec().Config.TrialsPerTask, pairwise)
		if pairwise {
			summary := summarizePairwiseJudgments(withTo)
			if summary == nil {
				if withTo.HasOperationalError() {
					continue
				}
				return nil, fmt.Errorf("expected pairwise grader result missing for task %q", testID)
			}
			withTo.SkillImpact.PairwiseSummary = summary
		}
	}

	// Check for extra tasks in baseline
	for testID := range withoutMap {
		if _, ok := withMap[testID]; !ok {
			return nil, fmt.Errorf("baseline mismatch: task %q present in baseline but not skills-enabled", testID)
		}
	}

	withSkills.SkillImpactSummary = summarizeSkillImpactTrials(withSkills.TestOutcomes)
	r.printSkillImpactReport(withSkills, withoutSkills)

	// Return merged outcome (use withSkills as the primary result)
	withSkills.IsBaseline = true
	withSkills.BaselineOutcome = withoutSkills
	return withSkills, nil
}

// computeSkillImpact calculates per-task impact metric
func computeSkillImpact(withSkills, without *models.TestOutcome) *models.SkillImpactMetric {
	passRateWith := computePassRate(withSkills)
	passRateWithout := computePassRate(without)

	delta := passRateWith - passRateWithout

	// Compute % improvement (with div-by-zero guard)
	denom := math.Max(passRateWithout, 0.01)
	percentImprovement := (delta / denom) * 100.0

	return &models.SkillImpactMetric{
		PassRateWithSkills: passRateWith,
		PassRateBaseline:   passRateWithout,
		Delta:              delta,
		PercentChange:      percentImprovement,
	}
}

// summarizePairwiseJudgments counts the pairwise prompt grader verdicts
// recorded on the skills-enabled runs. It returns nil when no run carries a
// judgment, so missing evidence is never reported as a tie.
func summarizePairwiseJudgments(outcome *models.TestOutcome) *models.PairwiseSummary {
	summary := &models.PairwiseSummary{}
	for i := range outcome.Runs {
		for _, result := range outcome.Runs[i].Validations {
			switch pairwiseWinner(result.Details["pairwise"]) {
			case "skill":
				summary.SkillWins++
			case "tie":
				summary.Ties++
			case "baseline":
				summary.BaselineWins++
			case "inconsistent":
				summary.Inconsistent++
				continue
			default:
				continue
			}
			summary.Judgments++
		}
	}
	if summary.Judgments == 0 && summary.Inconsistent == 0 {
		return nil
	}
	if summary.Judgments > 0 {
		summary.Preference = float64(summary.SkillWins-summary.BaselineWins) / float64(summary.Judgments)
	}
	return summary
}

func pairwiseWinner(detail any) string {
	switch v := detail.(type) {
	case *models.PairwiseResult:
		if v != nil {
			if !v.PositionConsistent {
				return "inconsistent"
			}
			return v.Winner
		}
	case models.PairwiseResult:
		if !v.PositionConsistent {
			return "inconsistent"
		}
		return v.Winner
	case map[string]any:
		if consistent, ok := v["position_consistent"].(bool); !ok || !consistent {
			return "inconsistent"
		}
		if winner, ok := v["winner"].(string); ok {
			return winner
		}
	}
	return ""
}

func computePassRate(outcome *models.TestOutcome) float64 {
	if outcome.Stats != nil {
		return outcome.Stats.PassRate
	}
	// Fallback: compute from runs when stats haven't been populated yet
	if len(outcome.Runs) == 0 {
		return 0.0
	}
	passed := 0
	for _, r := range outcome.Runs {
		if r.Status == models.StatusPassed {
			passed++
		}
	}
	return float64(passed) / float64(len(outcome.Runs))
}

// printSkillImpactReport prints the A/B comparison summary
func (r *EvalRunner) printSkillImpactReport(withSkills, withoutSkills *models.EvaluationOutcome) {
	fmt.Println("\n════════════════════════════════════════════════════════════════")
	fmt.Println("SKILL IMPACT ANALYSIS")
	fmt.Println("════════════════════════════════════════════════════════════════")

	withPassRate := withSkills.Digest.SuccessRate
	withoutPassRate := withoutSkills.Digest.SuccessRate
	delta := withPassRate - withoutPassRate
	verdict := models.BaselineImpact(withSkills, withoutSkills)

	fmt.Printf("Overall Performance Delta:\n")
	fmt.Printf("  With Skills:    %.1f%% (%d/%d tasks passed)\n",
		withPassRate*100, withSkills.Digest.Succeeded, withSkills.Digest.TotalTests)
	fmt.Printf("  Without Skills: %.1f%% (%d/%d tasks passed)\n",
		withoutPassRate*100, withoutSkills.Digest.Succeeded, withoutSkills.Digest.TotalTests)

	if delta > 0 {
		fmt.Printf("  Impact:         +%.1f percentage points\n\n", delta*100)
	} else if delta < 0 {
		fmt.Printf("  Impact:         %.1f percentage points\n\n", delta*100)
	} else {
		fmt.Printf("  Impact:         no change\n\n")
	}
	if verdict.Pairwise {
		fmt.Printf("Pairwise Judgments (decide impact; baseline pass omits relative graders):\n")
		fmt.Printf("  Skill wins: %d  Ties: %d  Baseline wins: %d  Position-inconsistent: %d\n\n",
			verdict.SkillWins, verdict.Ties, verdict.BaselineWins, verdict.Inconsistent)
	}

	fmt.Println("Per-Task Breakdown:")
	improved := 0
	regressed := 0
	neutral := 0

	for i := range withSkills.TestOutcomes {
		to := &withSkills.TestOutcomes[i]
		if to.SkillImpact == nil {
			continue
		}

		impact := to.SkillImpact
		signal := impact.Delta
		if p := impact.PairwiseSummary; p != nil {
			signal = p.Preference
		}
		status := "[NEUTRAL]"
		if signal > 0 {
			status = "[IMPROVED]"
			improved++
		} else if signal < 0 {
			status = "[REGRESSED]"
			regressed++
		} else {
			neutral++
		}

		if p := impact.PairwiseSummary; p != nil {
			fmt.Printf("  • %-30s %s  pairwise: %d win / %d tie / %d loss / %d inconsistent\n",
				to.DisplayName, status, p.SkillWins, p.Ties, p.BaselineWins, p.Inconsistent)
			printTrialSummary(os.Stdout, "    trials", impact.Trials)
			continue
		}
		fmt.Printf("  • %-30s %s  %.0f%% → %.0f%% (%+.0fpp)\n",
			to.DisplayName,
			status,
			impact.PassRateBaseline*100,
			impact.PassRateWithSkills*100,
			impact.Delta*100,
		)
		printTrialSummary(os.Stdout, "    trials", impact.Trials)
	}

	fmt.Println()
	if s := withSkills.SkillImpactSummary; s != nil {
		printTrialSummary(os.Stdout, "Paired trials (equal task weight)", &models.SkillImpactTrials{Summary: *s})
	}
	if verdict.Score > 0 {
		fmt.Printf("Verdict: Skills have POSITIVE IMPACT (improved %d/%d tasks)\n", improved, len(withSkills.TestOutcomes))
	} else if verdict.Score < 0 {
		fmt.Printf("Verdict: Skills have NEGATIVE IMPACT (regressed %d/%d tasks)\n", regressed, len(withSkills.TestOutcomes))
	} else {
		fmt.Printf("Verdict: Skills have NEUTRAL IMPACT (no net change)\n")
	}
	fmt.Println("════════════════════════════════════════════════════════════════")
}

// AdmitEvalMCPMocks admits the MCP mocks that a run with these filters would
// start, without starting an engine: each selected active task's own mocks and
// every eval mock that at least one selected task still uses. An eval mock that
// every selected task replaces is never started, so only its inline
// declarations are validated.
func AdmitEvalMCPMocks(cfg *config.EvalConfig, taskFilters, tagFilters []string) error {
	return AdmitEvalMCPMocksForPhases(cfg, taskFilters, tagFilters, false)
}

// AdmitEvalMCPMocksForPhases includes eval dependencies consumed by a caller's
// supplemental phase. Standalone EvalRunner executes only task phases.
func AdmitEvalMCPMocksForPhases(cfg *config.EvalConfig, taskFilters, tagFilters []string, usesEvalMCP bool, skipGraders ...bool) error {
	r := &EvalRunner{cfg: cfg, taskFilters: taskFilters, tagFilters: tagFilters}
	if len(skipGraders) > 0 {
		r.skipGraders = skipGraders[0]
	}
	return r.admitMCPMocksForPhases(usesEvalMCP)
}

func (r *EvalRunner) admitEvalMCPMocks() error {
	return r.admitMCPMocksForPhases(r.usesEvalMCP)
}

func (r *EvalRunner) admitMCPMocksForPhases(usesEvalMCP bool) error {
	r.placementsAdmitted = false
	testCases, selectionErr := r.admissionTestCases()
	var placementErr error
	if selectionErr == nil {
		placementErr = r.validateWorkspacePlacements(testCases)
	}
	pairwiseErr := r.preparePairwiseTasksFor(testCases)
	// Failed selection cannot establish task overrides, but must not hide
	// independent eval mock errors or allow engine initialization.
	if err := mcpmock.ValidateMCPMocksForPhases(r.cfg.Spec(), testCases, r.cfg.SpecDir(), usesEvalMCP); err != nil {
		return errors.Join(selectionErr, pairwiseErr, fmt.Errorf("MCP mock admission: %w", err))
	}
	if r.cfg.Spec().Config.WorkspaceCapture == "none" && len(r.snapshotWorkspacePaths) > 0 {
		return errors.Join(selectionErr, pairwiseErr, fmt.Errorf("workspace_capture none cannot be used with workspace snapshot files"))
	}
	err := errors.Join(selectionErr, placementErr, pairwiseErr, models.ValidateWorkspaceCapture(r.cfg.Spec(), testCases))
	r.placementsAdmitted = err == nil
	return err
}

// ValidateTriggerWorkspacePlacements applies the trigger request's source,
// skill, and agent discovery inputs before any trigger prompt can execute.
func ValidateTriggerWorkspacePlacements(
	workspaceRoot, fixtureDir, specDir string,
	spec *models.EvalSpec,
) error {
	if workspaceRoot == "" {
		return nil
	}
	sourceErr := ValidateWorkspaceRootOverlap(workspaceRoot, specDir)
	if sourceErr != nil {
		sourceErr = fmt.Errorf("workspace root overlaps trigger source directory %q: %w", specDir, sourceErr)
	}
	return errors.Join(
		sourceErr,
		ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot),
		validateTaskWorkspacePlacements(workspaceRoot, fixtureDir, specDir, nil, false),
		validateWorkspaceRootTriggerDiscoveryOverlap(workspaceRoot, spec, specDir, false),
	)
}

// admissionTestCases selects the active tasks a run would execute, after task
// and tag filters, without starting an engine.
func (r *EvalRunner) admissionTestCases() ([]*models.TestCase, error) {
	testCases, err := LoadSelectedTestCases(r.cfg.Spec(), r.cfg.SpecDir(), r.currentTime())
	if err != nil {
		return nil, fmt.Errorf("failed to load test cases: %w", err)
	}
	if len(r.taskFilters) > 0 || len(r.tagFilters) > 0 {
		testCases, err = FilterTestCases(testCases, r.taskFilters, r.tagFilters)
		if err != nil {
			return nil, fmt.Errorf("task/tag filter error: %w", err)
		}
	}
	return r.filterExactTestIDs(testCases), nil
}
func (r *EvalRunner) loadTestCases() ([]*models.TestCase, error) {
	return LoadSelectedTestCasesWithJobID(r.cfg.Spec(), r.cfg.SpecDir(), r.currentTime(), r.evalRunID)
}

func (r *EvalRunner) loadTestCasesFromCSV() ([]*models.TestCase, error) {
	return loadSelectedTestCasesFromCSV(r.cfg.Spec(), r.cfg.SpecDir(), r.currentTime(), r.evalRunID)
}

// validateRequiredSkills performs preflight validation that all required skills are present.
func (r *EvalRunner) validateRequiredSkills() error {
	spec := r.cfg.Spec()

	// Legacy suites skip validation when all skills are disabled.
	if spec.Config.AllSkillsDisabled() && spec.Scenario == "" {
		return nil
	}

	// If no required skills specified, skip validation
	if len(spec.Config.RequiredSkills) == 0 {
		return nil
	}

	if err := validateRequiredSkillConfiguration(spec, r.cfg.SpecDir(), discoverSkills); err != nil {
		return err
	}

	if r.verbose {
		fmt.Printf("✓ Required skills validation passed (%d/%d skills found)\n\n",
			len(spec.Config.RequiredSkills), len(spec.Config.RequiredSkills))
	}

	return nil
}

func (r *EvalRunner) runSequential(ctx context.Context, testCases []*models.TestCase) []models.TestOutcome {
	outcomes := make([]models.TestOutcome, 0, len(testCases))
	spec := r.cfg.Spec()

	for i, tc := range testCases {
		// Check if we should stop on error
		if spec.Config.StopOnError && i > 0 {
			// Check if any previous test failed or had an error
			for _, prevResult := range outcomes {
				if prevResult.Status != models.StatusPassed {
					r.notifyProgress(ProgressEvent{
						EventType: EventBenchmarkStopped,
						Details:   map[string]any{"reason": "fail_fast enabled and previous test failed"},
					})
					// Skip remaining tests
					return outcomes
				}
			}
		}

		// Run before_task hooks
		if r.hookRunner != nil && len(spec.Hooks.BeforeTask) > 0 {
			if err := r.hookRunner.Execute(ctx, "before_task", spec.Hooks.BeforeTask); err != nil {
				// before_task failure with error_on_fail: mark task as failed and skip
				outcome := models.TestOutcome{
					TestID:      tc.TestID,
					DisplayName: tc.DisplayName,
					Golden:      tc.Golden,
					Status:      models.StatusFailed,
					Runs:        []models.RunResult{},
				}
				outcomes = append(outcomes, outcome)
				r.publishPartialTestOutcome(i+1, outcome)
				r.notifyProgress(ProgressEvent{
					EventType:  EventTestComplete,
					TestName:   tc.DisplayName,
					TestNum:    i + 1,
					TotalTests: len(testCases),
					Status:     models.StatusFailed,
					Details:    map[string]any{"score": 0.0, "duration_ms": int64(0)},
				})
				continue
			}
		}

		r.notifyProgress(ProgressEvent{
			EventType:  EventTestStart,
			TestName:   tc.DisplayName,
			TestNum:    i + 1,
			TotalTests: len(testCases),
		})

		taskStart := time.Now()
		outcome, wasCached := r.runTest(ctx, tc, i+1, len(testCases))
		r.writeTaskTranscript(tc, outcome, taskStart)
		outcomes = append(outcomes, outcome)
		if ctx.Err() != nil {
			return outcomes
		}

		// Run after_task hooks
		if r.hookRunner != nil && len(spec.Hooks.AfterTask) > 0 {
			if err := r.hookRunner.Execute(ctx, "after_task", spec.Hooks.AfterTask); err != nil {
				fmt.Printf("[WARN] after_task hook error for %s: %v\n", tc.DisplayName, err)
			}
		}

		if wasCached {
			// Emit cached event instead of complete
			r.notifyProgress(ProgressEvent{
				EventType:  EventTestCached,
				TestName:   tc.DisplayName,
				TestNum:    i + 1,
				TotalTests: len(testCases),
				Status:     outcome.Status,
			})
		} else {
			r.notifyProgress(ProgressEvent{
				EventType:  EventTestComplete,
				TestName:   tc.DisplayName,
				TestNum:    i + 1,
				TotalTests: len(testCases),
				Status:     outcome.Status,
				Details:    testOutcomeDetails(&outcome),
			})
		}
	}

	return outcomes
}

func (r *EvalRunner) runConcurrent(ctx context.Context, testCases []*models.TestCase) []models.TestOutcome {
	// Simple concurrent implementation
	spec := r.cfg.Spec()
	workers := ResolveWorkersStderr(spec.Config.Workers, len(testCases), "tasks")

	type result struct {
		index   int
		outcome models.TestOutcome
	}

	resultChan := make(chan result, len(testCases))
	semaphore := make(chan struct{}, workers)

	var wg sync.WaitGroup

	for i, tc := range testCases {
		wg.Add(1)
		go func(idx int, test *models.TestCase) {
			defer wg.Done()

			semaphore <- struct{}{}
			defer func() { <-semaphore }()

			// Run before_task hooks
			if r.hookRunner != nil && len(spec.Hooks.BeforeTask) > 0 {
				if err := r.hookRunner.Execute(ctx, "before_task", spec.Hooks.BeforeTask); err != nil {
					outcome := models.TestOutcome{
						TestID:      test.TestID,
						DisplayName: test.DisplayName,
						Golden:      test.Golden,
						Status:      models.StatusFailed,
						Runs:        []models.RunResult{},
					}
					resultChan <- result{index: idx, outcome: outcome}
					r.publishPartialTestOutcome(idx+1, outcome)
					r.notifyProgress(ProgressEvent{
						EventType:  EventTestComplete,
						TestName:   test.DisplayName,
						TestNum:    idx + 1,
						TotalTests: len(testCases),
						Status:     models.StatusFailed,
						Details:    map[string]any{"score": 0.0, "duration_ms": int64(0)},
					})
					return
				}
			}

			r.notifyProgress(ProgressEvent{
				EventType:  EventTestStart,
				TestName:   test.DisplayName,
				TestNum:    idx + 1,
				TotalTests: len(testCases),
			})

			taskStart := time.Now()
			outcome, wasCached := r.runTest(ctx, test, idx+1, len(testCases))
			r.writeTaskTranscript(test, outcome, taskStart)
			resultChan <- result{index: idx, outcome: outcome}

			// Run after_task hooks
			if r.hookRunner != nil && len(spec.Hooks.AfterTask) > 0 {
				if err := r.hookRunner.Execute(ctx, "after_task", spec.Hooks.AfterTask); err != nil {
					fmt.Printf("[WARN] after_task hook error for %s: %v\n", test.DisplayName, err)
				}
			}

			if wasCached {
				r.notifyProgress(ProgressEvent{
					EventType:  EventTestCached,
					TestName:   test.DisplayName,
					TestNum:    idx + 1,
					TotalTests: len(testCases),
					Status:     outcome.Status,
				})
			} else {
				r.notifyProgress(ProgressEvent{
					EventType:  EventTestComplete,
					TestName:   test.DisplayName,
					TestNum:    idx + 1,
					TotalTests: len(testCases),
					Status:     outcome.Status,
					Details:    testOutcomeDetails(&outcome),
				})
			}
		}(i, tc)
	}

	go func() {
		wg.Wait()
		close(resultChan)
	}()

	// Collect results
	results := make([]models.TestOutcome, len(testCases))
	for res := range resultChan {
		results[res.index] = res.outcome
	}

	return results
}

func (r *EvalRunner) runTest(ctx context.Context, tc *models.TestCase, testNum, totalTests int) (models.TestOutcome, bool) {
	// Open a per-task span. The span ends with the function via defer so
	// both the cached and uncached paths report timing to the tracer.
	taskCtx, taskSpan := telemetry.StartTaskSpan(ctx, r.telemetry, telemetry.TaskInfo{
		TestID:      tc.TestID,
		DisplayName: tc.DisplayName,
	})
	defer taskSpan.End()

	// Admission already checked an unchanged tree. Lifecycle hooks are the
	// boundary that can retarget a placement before this task starts.
	if err := r.validateAdmittedTaskPlacement(tc); err != nil {
		r.recordOperationalCause(err)
		outcome := r.buildTestOutcome(tc, []models.RunResult{{
			RunNumber: 1,
			Prompt:    utils.Ptr(tc.Stimulus.Message),
			Status:    models.StatusError,
			ErrorMsg:  err.Error(),
		}})
		r.publishPartialTestOutcome(testNum, outcome)
		return outcome, false
	}

	spec := r.cfg.Spec()

	r.warnScenarioCaching(spec, tc)
	if r.taskCacheEligible(spec, tc) {
		cacheKey, err := r.taskCacheKey(spec, tc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[WARN] Caching disabled for test %q: %v\n", tc.DisplayName, err)
		}
		if err == nil {
			if cachedOutcome, found := r.cache.Get(cacheKey); found && cache.RecordedMCPMocksMatch(cachedOutcome, models.EffectiveMCPMocks(spec, tc)) {
				if cachedOutcome.Status == models.StatusError || OverallStatus(cachedOutcome.Runs) == models.StatusError {
					fmt.Fprintf(os.Stderr, "[WARN] Ignoring operationally errored cache entry for test %q; executing again\n", tc.DisplayName)
				} else if len(cachedOutcome.Runs) != spec.Config.TrialsPerTask {
					fmt.Fprintf(os.Stderr, "[WARN] Ignoring incomplete cache entry for test %q: got %d/%d trials\n",
						tc.DisplayName, len(cachedOutcome.Runs), spec.Config.TrialsPerTask)
				} else {
					// Return cached outcome with cached flag. Stats derive from the
					// cached runs and group from current configuration, so recompute
					// both in case an older waza wrote them.
					cachedOutcome.Cached = true
					cachedOutcome.Stats = ComputeTestStats(cachedOutcome.Runs)
					cachedOutcome.Group = r.resolveGroup(tc)
					r.publishPartialTestOutcome(testNum, *cachedOutcome)
					return *cachedOutcome, true
				}
			}
			// Run the test and cache the result
			outcome := r.runTestUncached(taskCtx, tc, testNum, totalTests)
			// Store in cache and log any failures
			if outcome.Status != models.StatusError && len(outcome.Runs) == spec.Config.TrialsPerTask && taskCtx.Err() == nil {
				if err := r.cache.Put(cacheKey, &outcome); err != nil {
					fmt.Fprintf(os.Stderr, "[WARN] Failed to write cache for test %q: %v\n", tc.DisplayName, err)
				}
			}
			return outcome, false
		}
	}

	// No cache or cache key generation failed
	return r.runTestUncached(taskCtx, tc, testNum, totalTests), false
}

// warnScenarioCaching explains why scenario outcomes do not use task caching.
func (r *EvalRunner) warnScenarioCaching(spec *models.EvalSpec, tc *models.TestCase) {
	if r.cache != nil && spec.Scenario != "" {
		fmt.Fprintf(os.Stderr, "[WARN] Scenario caching disabled for test %q: external workflow dependencies are not fully fingerprinted\n", tc.DisplayName)
	}
}

func (r *EvalRunner) taskCacheEligible(spec *models.EvalSpec, tc *models.TestCase) bool {
	return r.cache != nil && !spec.Config.WorkspaceCapturePrecheck && spec.Scenario == "" &&
		!cache.HasNonDeterministicGraders(spec) && !cache.HasNonDeterministicTaskGraders(tc) &&
		!taskRequiresFreshEvidenceOrModel(spec, tc) &&
		r.taskAgentModelsCacheSafe(spec, tc)
}

func (r *EvalRunner) writeTaskTranscript(tc *models.TestCase, outcome models.TestOutcome, startTime time.Time) {
	transcriptDir := r.cfg.TranscriptDir()
	if transcriptDir == "" {
		return
	}

	taskTranscript := transcript.BuildTaskTranscript(tc, outcome, startTime)
	if _, err := transcript.Write(transcriptDir, taskTranscript); err != nil {
		fmt.Fprintf(os.Stderr, "[WARN] Failed to write transcript for %q: %v\n", tc.DisplayName, err)
	}
}

func (r *EvalRunner) runTestUncached(ctx context.Context, tc *models.TestCase, testNum, totalTests int) models.TestOutcome {
	if counter, ok := ctx.Value(taskExecutionCounterKey{}).(*taskExecutionCounter); ok {
		marker := &taskExecutionMarker{counter: counter}
		defer marker.finish()
		ctx = context.WithValue(ctx, taskExecutionMarkerKey{}, marker)
	}
	spec := r.cfg.Spec()
	runsPerTest := spec.Config.TrialsPerTask
	maxAttempts := spec.Config.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	runs := make([]models.RunResult, 0, runsPerTest)

	for runNum := 1; runNum <= runsPerTest; runNum++ {
		r.notifyProgress(ProgressEvent{
			EventType:  EventRunStart,
			TestName:   tc.DisplayName,
			TestNum:    testNum,
			TotalTests: totalTests,
			RunNum:     runNum,
			TotalRuns:  runsPerTest,
		})

		var run models.RunResult
		var runCause error
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			result := r.executeAttemptWithRequest(ctx, tc, runNum, attempt, nil, false)
			run = result.run
			runCause = result.cause
			run.Attempts = attempt

			// If all graders passed or this is an infrastructure error, stop retrying
			if run.Status == models.StatusPassed || run.Status == models.StatusError || run.Status == models.StatusSkipped {
				break
			}

			// If more attempts remain, log the retry
			if attempt < maxAttempts && r.verbose {
				fmt.Printf("[RETRY] %s run %d: attempt %d/%d failed, retrying\n",
					tc.DisplayName, runNum, attempt, maxAttempts)
			}
		}
		if run.Status == models.StatusError {
			r.recordOperationalCause(runCause)
		}

		// Surface errors even in non-verbose mode because they're critical for understanding test failures
		if run.ErrorMsg != "" && !r.verbose {
			fmt.Printf("[ERROR] %s\n\n", run.ErrorMsg)
		}

		runs = append(runs, run)
		r.publishPartialOutcome(testNum, tc, runs)

		r.notifyProgress(ProgressEvent{
			EventType:  EventRunComplete,
			TestName:   tc.DisplayName,
			TestNum:    testNum,
			TotalTests: totalTests,
			RunNum:     runNum,
			TotalRuns:  runsPerTest,
			Status:     run.Status,
			DurationMs: run.DurationMs,
			Details:    map[string]any{"workspace_dir": run.WorkspaceDir, "session_digest": run.SessionDigest},
		})
		if ctx.Err() != nil {
			break
		}
	}

	return r.buildTestOutcome(tc, runs)
}

func (r *EvalRunner) recordOperationalCause(cause error) {
	r.partialMu.Lock()
	defer r.partialMu.Unlock()
	if cause == nil {
		r.uncausedErrors = true
		return
	}
	r.operationalCause = errors.Join(r.operationalCause, cause)
}

// TrialTimeoutError marks a trial that exceeded its own time budget while the
// run itself was still live. Its text is the wrapped text.
type TrialTimeoutError struct{ Err error }

func (e *TrialTimeoutError) Error() string { return e.Err.Error() }
func (e *TrialTimeoutError) Unwrap() error { return e.Err }

// trialLedger returns a turn's cause ledger that owns turnCtx's deadline when
// it is the trial's own time budget: earlier than any run deadline it
// inherits. turnCtx keeps DeadlineExceeded once that deadline wins, so a later
// run cancellation cannot change the attribution.
func trialLedger(runCtx, turnCtx context.Context) *execution.TurnLedger {
	ledger := &execution.TurnLedger{}
	timeout := fmt.Errorf("trial timed out: %w", context.DeadlineExceeded)
	turnDeadline, _ := turnCtx.Deadline()
	runDeadline, runBounded := runCtx.Deadline()
	owned := !runBounded || turnDeadline.Before(runDeadline)
	ledger.Own(func() bool { return owned && errors.Is(turnCtx.Err(), context.DeadlineExceeded) },
		timeout, &TrialTimeoutError{Err: timeout})
	return ledger
}

// attemptLedger returns the initial turn's ledger. Controlled executions keep
// their existing causes, so they own no trial deadline.
func attemptLedger(runCtx, turnCtx context.Context, controlled bool) *execution.TurnLedger {
	if controlled {
		return nil
	}
	return trialLedger(runCtx, turnCtx)
}

// IncompleteOperationalCause wraps the retained causes when another errored
// run retained none, so they do not explain the whole run. Its text is the
// wrapped text.
type IncompleteOperationalCause struct{ Err error }

func (e *IncompleteOperationalCause) Error() string { return e.Err.Error() }
func (e *IncompleteOperationalCause) Unwrap() error { return e.Err }

// OperationalCause returns the in-process causes associated with completed
// operationally errored runs. Causes are never serialized into results JSON.
func (r *EvalRunner) OperationalCause() error {
	r.partialMu.Lock()
	defer r.partialMu.Unlock()
	if r.uncausedErrors && r.operationalCause != nil {
		return &IncompleteOperationalCause{Err: r.operationalCause}
	}
	return r.operationalCause
}

func (r *EvalRunner) buildTestOutcome(tc *models.TestCase, runs []models.RunResult) models.TestOutcome {
	return models.TestOutcome{
		TestID:      tc.TestID,
		DisplayName: tc.DisplayName,
		Group:       r.resolveGroup(tc),
		Golden:      tc.Golden,
		Status:      OverallStatus(runs),
		Runs:        runs,
		Stats:       ComputeTestStats(runs),
	}
}

// OverallStatus aggregates final trials, preserving operational errors ahead of
// completed failures. Skipped trials do not override a recorded verdict.
func OverallStatus(runs []models.RunResult) models.Status {
	if len(runs) == 0 {
		return models.StatusSkipped
	}
	status := models.StatusPassed
	allSkipped := true
	for _, run := range runs {
		switch run.Status {
		case models.StatusError:
			return models.StatusError
		case models.StatusSkipped:
			continue
		case models.StatusPassed:
			allSkipped = false
		default:
			allSkipped = false
			status = models.StatusFailed
		}
	}
	if allSkipped {
		status = models.StatusSkipped
	}
	return status
}

func (r *EvalRunner) executeRun(ctx context.Context, tc *models.TestCase, runNum int) models.RunResult {
	return r.executeAttempt(ctx, tc, runNum, 1)
}

func (r *EvalRunner) executeAttempt(ctx context.Context, tc *models.TestCase, runNum, attempt int) models.RunResult {
	return r.executeAttemptWithRequest(ctx, tc, runNum, attempt, nil, false).run
}

func (r *EvalRunner) executeRunWithAttempt(ctx context.Context, tc *models.TestCase, runNum, attempt int, prepared *execution.ExecutionRequest) models.RunResult {
	return r.executeAttemptWithRequest(ctx, tc, runNum, attempt, prepared, attempt > 0).run
}

// Keep the in-process cause separate from the historical serialized run result.
// Legacy callers consume the observation; inline callers also classify the cause.
type attemptResult struct {
	run   models.RunResult
	cause error
}

func preparedWorkspaceCaptureMismatch(req *execution.ExecutionRequest, config models.Config) bool {
	return req.SkipWorkspaceCapture != (config.WorkspaceCapture == "none") ||
		req.WorkspaceCapturePrecheck != config.WorkspaceCapturePrecheck ||
		(req.SkipWorkspaceCapture && (len(req.WorkspaceCapturePaths) != 0 || req.CaptureJudgeFiles != nil))
}

func finalizeAttemptUserInput(userInput *execution.UserInputScript, resp *execution.ExecutionResponse) error {
	var finishErr error
	if resp.WorkspaceCapturePrecheckFailed {
		userInput.Drain()
	} else {
		finishErr = userInput.Finish()
	}
	resp.UserInputRequests = userInput.Records()
	if finishErr != nil && resp.ErrorMsg == "" {
		resp.Success = false
		resp.ErrorMsg = finishErr.Error()
	}
	return finishErr
}

func (r *EvalRunner) executeAttemptWithRequest(ctx context.Context, tc *models.TestCase, runNum, attempt int, prepared *execution.ExecutionRequest, controlled bool) attemptResult {
	if r.capturePairwiseBaseline {
		if _, ok := r.pairwiseTaskIDs[tc.TestID]; ok {
			r.recordPairwiseBaselineOutput(tc.TestID, runNum, attempt, "", false)
		}
	}
	startTime := time.Now()
	var req *execution.ExecutionRequest
	var resp *execution.ExecutionResponse
	var err error
	var frozenJudgeEvidence *models.JudgeEvidence
	var promptJudging []models.PromptJudgeObservation
	var mockAttempt *copilotconfig.MCPMockAttempt
	additionalInfrastructureFailure := false
	diagnosticCategory := "setup"
	returnWithArtifacts := func(run models.RunResult, cause error) attemptResult {
		if closeErr := mockAttempt.Close(); closeErr != nil {
			additionalInfrastructureFailure = true
			run.Status = models.StatusError
			cleanupErr := fmt.Errorf("clean up MCP mock attempt state: %w", closeErr)
			cause = errors.Join(cause, cleanupErr)
			if run.ErrorMsg != "" {
				cleanupErr = fmt.Errorf("%s; %w", run.ErrorMsg, cleanupErr)
			}
			run.ErrorMsg = cleanupErr.Error()
			diagnosticCategory = "execution"
			if resp != nil {
				resp.Success = false
				resp.ErrorMsg = run.ErrorMsg
			}
		}
		run.JudgeEvidence = frozenJudgeEvidence
		run.PromptJudging = promptJudging
		if attempt > 0 {
			run.Attempts = attempt
		}
		if resp != nil {
			if resp.WorkspaceCaptureError != "" {
				run.InfrastructureDiagnostic = execution.CaptureDiagnostic(resp.CaptureFailure())
				run.InfrastructureDiagnostic.AdditionalFailure = additionalInfrastructureFailure || resp.AdditionalInfrastructureFailure
			}
			if run.ToolEvents == nil {
				run.ToolEvents = buildToolEvents(copilotevents.ToSDK(resp.Events))
			}
			if run.HostLifecycle == nil {
				run.HostLifecycle = buildHostLifecycle(copilotevents.ToSDK(resp.Events))
			}
			if run.CommandInvocations == nil {
				run.CommandInvocations = resp.CommandInvocations
			}
			if run.Transcript == nil {
				run.Transcript = transcript.BuildFromSessionEvents(copilotevents.ToSDK(resp.Events))
			}
			if run.WorkspaceDir == "" {
				run.WorkspaceDir = resp.WorkspaceDir
			}
			if run.FinalOutput == "" {
				run.FinalOutput = resp.FinalOutput
			}
			// Keep execution facts on grader errors so the run can be regraded.
			if run.SkillInvocations == nil {
				run.SkillInvocations = buildSkillInvocations(resp.SkillInvocations)
			}
		}
		run.DependencyModes = configuredDependencyModes(req, models.EffectiveMCPMocks(r.cfg.Spec(), tc))
		if req != nil && req.UserInput != nil {
			// The attempt's script is authoritative; drain any question still
			// waiting on the responder so it ends as an error, not pending.
			req.UserInput.Drain()
			records := req.UserInput.Records()
			run.UserInputRequests = &records
		}
		r.captureSnapshot(tc, req, resp, &run, diagnosticCategory)
		run.RequirementExplanations = evidence.ExplainRequirements(r.cfg.Spec(), tc, &run)
		r.captureFailureArtifacts(&run)
		return attemptResult{run: run, cause: cause}
	}

	// Prepare execution request
	if err := models.ValidateWorkspaceCapture(r.cfg.Spec(), []*models.TestCase{tc}); err != nil {
		return returnWithArtifacts(models.RunResult{RunNumber: runNum, Status: models.StatusError, ErrorMsg: err.Error()}, err)
	}
	if r.cfg.Spec().Config.WorkspaceCapture == "none" && len(r.snapshotWorkspacePaths) > 0 {
		err := fmt.Errorf("workspace_capture none cannot be used with workspace snapshot files")
		return returnWithArtifacts(models.RunResult{RunNumber: runNum, Status: models.StatusError, ErrorMsg: err.Error()}, err)
	}
	if controlled && models.UsesJudgeEvidence(r.cfg.Spec().Graders, tc) {
		err := fmt.Errorf("evidence_context is not supported by controlled execution")
		return returnWithArtifacts(models.RunResult{RunNumber: runNum, Status: models.StatusError,
			ErrorMsg: err.Error()}, err)
	}
	req = prepared
	if req != nil && preparedWorkspaceCaptureMismatch(req, r.cfg.Spec().Config) {
		err := fmt.Errorf("prepared request workspace capture does not match validated configuration")
		return returnWithArtifacts(models.RunResult{RunNumber: runNum, Status: models.StatusError, ErrorMsg: err.Error()}, err)
	}
	if req == nil {
		req, mockAttempt, err = r.buildAttemptExecutionRequest(tc)
	}
	var userInput *execution.UserInputScript
	var classifier responderClassifier
	if err == nil {
		userInput, classifier, err = r.newAttemptUserInput(tc)
	}
	if classifier != nil {
		defer func() {
			// Tear down the persistent responder session with a detached context so
			// cleanup still runs even if ctx was canceled during the run.
			cleanupCtx, cancel := context.WithTimeout(context.Background(), responderCleanupTimeout)
			defer cancel()
			if err := classifier.Close(cleanupCtx); err != nil {
				slog.WarnContext(ctx, "failed to clean up responder session",
					"test", tc.DisplayName, "error", err)
			}
		}()
	}
	if err == nil && userInput != nil {
		attemptReq := *req
		attemptReq.UserInput = userInput
		req = &attemptReq
	}
	if err != nil {
		return returnWithArtifacts(models.RunResult{
			RunNumber:  runNum,
			Prompt:     utils.Ptr(tc.Stimulus.Message),
			Status:     models.StatusError,
			DurationMs: time.Since(startTime).Milliseconds(),
			ErrorMsg:   err.Error(),
		}, err)
	}

	// Scope trace baselines to this attempt, shared by its sequential actor turns.
	if r.telemetry.Enabled() {
		ctx = context.WithValue(ctx, traceUsageKey{}, make(traceUsageState))
		ctx = context.WithValue(ctx, traceTrialKey{}, runNum)
	}

	// Emit agent prompt event before execution
	if r.verbose {
		r.notifyProgress(ProgressEvent{
			EventType: EventAgentPrompt,
			TestName:  tc.DisplayName,
			Details:   map[string]any{"message": req.Message},
		})
	}

	// Execute with the eval/task timeout represented as a context deadline.
	timeout, err := r.executionTimeout(tc)
	if err != nil {
		return returnWithArtifacts(models.RunResult{
			RunNumber:  runNum,
			Prompt:     utils.Ptr(req.Message),
			Status:     models.StatusError,
			DurationMs: time.Since(startTime).Milliseconds(),
			ErrorMsg:   err.Error(),
		}, err)
	}
	execCtx, cancelExec := context.WithTimeout(ctx, timeout)
	req.Causes = attemptLedger(ctx, execCtx, controlled)
	diagnosticCategory = "execution"
	resp, err = r.executeTracedActor(execCtx, req, telemetry.TurnInfo{
		Number: 1, Trial: runNum, Kind: "initial",
		Model: r.cfg.Spec().Config.ModelID, Prompt: req.Message,
	})
	if resp != nil && captureHasExecutionFailure(resp, err) {
		additionalInfrastructureFailure = true
	}
	execErr := execCtx.Err()
	if controlled && err == nil && execErr != nil {
		err = fmt.Errorf("controlled execution completed after its deadline or cancellation: %w", execErr)
	}
	if controlled && err == nil && resp == nil {
		err = fmt.Errorf("controlled execution returned no actual response")
	}
	if controlled && err == nil && resp != nil && r.controlledOutput != nil {
		r.controlledOutput(resp.FinalOutput)
	}
	cancelExec()
	if err != nil {
		additionalInfrastructureFailure = true
		r.notifyExecutionFailure(tc.DisplayName, err.Error())
		cause := err
		if controlled && execErr != nil && !errors.Is(err, execErr) {
			// Preserve the observed engine error text and both typed causes;
			// cancellation above must not manufacture a new execution cause.
			cause = errors.Join(err, execErr)
		}
		return returnWithArtifacts(models.RunResult{
			RunNumber:  runNum,
			Prompt:     utils.Ptr(req.Message),
			Status:     models.StatusError,
			DurationMs: time.Since(startTime).Milliseconds(),
			ErrorMsg:   err.Error(),
		}, cause)
	}

	markToolPolicyViolation(resp)

	// Emit agent response event after execution
	if r.verbose {
		r.notifyProgress(ProgressEvent{
			EventType: EventAgentResponse,
			TestName:  tc.DisplayName,
			Details: map[string]any{
				"error":      resp.ErrorMsg,
				"output":     resp.FinalOutput,
				"transcript": r.buildTranscript(resp),
				"tool_calls": len(resp.ToolCalls),
			},
		})
	}
	// Build the per-turn checkpoint runner. Nil when the task has no
	// checkpoints; safe to invoke methods on a nil receiver below.
	var cps *checkpointRunner

	// Run any checkpoint scheduled after turn 1 before the multi-turn loop.
	// If it requests stop, skip follow-ups/responder entirely.
	stop := false
	if resp.WorkspaceCaptureError == "" {
		cps = newCheckpointRunner(r, tc)
		stop = cps.runForTurn(ctx, 1, resp)
	}

	// Drive multi-turn: responder loop takes precedence; otherwise static
	// follow-ups. Validation guarantees these are mutually exclusive.
	var responderInfo *models.ResponderInfo
	if !stop && resp.ErrorMsg == "" && resp.WorkspaceCaptureError == "" {
		if tc.Stimulus.Responder != nil {
			responderInfo = r.executeResponderLoop(ctx, tc, req, resp, cps, classifier)
		} else if len(tc.Stimulus.FollowUps) > 0 {
			r.executeFollowUps(ctx, tc, req, resp, cps)
		}
		if resp.ErrorMsg != "" {
			r.notifyExecutionFailure(tc.DisplayName, resp.ErrorMsg)
		}
	}
	if resp.WorkspaceCaptureError != "" && resp.ErrorMsg == "" {
		resp.ErrorMsg = resp.WorkspaceCaptureError
	}
	if userInput != nil {
		if finalizeErr := finalizeAttemptUserInput(userInput, resp); finalizeErr != nil {
			additionalInfrastructureFailure = true
		}
	}
	commandInvocations := resp.CommandInvocations
	if finalizer, ok := r.engine.(execution.CommandMockFinalizer); ok {
		commandInvocations, err = finalizer.FinalizeCommandMocks(resp.WorkspaceDir)
		if err != nil {
			additionalInfrastructureFailure = true
			resp.Success = false
			if resp.ErrorMsg != "" {
				resp.ErrorMsg = fmt.Sprintf("%s; command mock finalization: %v", resp.ErrorMsg, err)
			} else {
				resp.ErrorMsg = err.Error()
			}
		}
		resp.CommandInvocations = commandInvocations
	}
	if resp.WorkspaceCaptureError != "" {
		resp.Success = false
		err = errors.Join(err, resp.CaptureFailure())
	}
	if r.verbose {
		for _, invocation := range commandInvocations {
			exit := "unavailable"
			if invocation.ExitCode != nil {
				exit = strconv.Itoa(*invocation.ExitCode)
			}
			fmt.Fprintf(os.Stderr, "Command mock: %s %q (exit %s)\n",
				invocation.Command, strings.Join(invocation.Args, " "), exit)
		}
	}

	// Convert engine-neutral events to SDK form once for the remaining
	// transcript/tool-event/grader-context work. resp.Events is no longer
	// mutated after the responder/follow-up loop above, so a single
	// conversion is safe and avoids re-walking the (potentially large)
	// event slice in buildGraderContext, buildTranscript, and
	// buildToolEvents.
	sdkEvents := copilotevents.ToSDK(resp.Events)

	checkpointDiagnostics := applyCheckpointDiagnostics(resp, cps, err)

	// Build validation context
	vCtx := r.buildGraderContext(tc, resp, sdkEvents)
	vCtx.OutputPresent = checkpointDiagnostics.actorOutputPresent
	if !r.capturePairwiseBaseline {
		if _, ok := r.pairwiseTaskIDs[tc.TestID]; ok {
			if baseline, found := r.pairwiseBaselineOutput(tc.TestID, runNum); found {
				vCtx.BaselineOutput = baseline.output
				vCtx.BaselineOutputPresent = baseline.present
			}
		}
	}
	// Record the frozen bundle even when grading is skipped, so a later
	// `waza grade` can judge this run.
	if resp.WorkspaceCaptureError == "" && models.UsesJudgeEvidence(r.cfg.Spec().Graders, tc) {
		selection, selectionErr := judgeevidence.Selection(r.cfg.Spec().Graders, tc)
		if selectionErr != nil {
			return returnWithArtifacts(models.RunResult{RunNumber: runNum, Prompt: utils.Ptr(req.Message),
				Status: models.StatusError, ErrorMsg: selectionErr.Error()}, selectionErr)
		}
		origin, originErr := snapshot.CaptureOrigin(snapshot.CaptureInput{EvalID: r.evalRunID, Task: tc,
			Run: &models.RunResult{RunNumber: runNum, Attempts: attempt}})
		mode := "unknown"
		switch r.engine.(type) {
		case *execution.CopilotEngine:
			mode = "live"
		case *execution.MockEngine:
			mode = "mock"
		}
		frozenJudgeEvidence = judgeevidence.Capture(judgeevidence.CaptureInput{
			Origin: origin, Task: req.Message, Output: resp.FinalOutput,
			OutputPresent: checkpointDiagnostics.actorOutputPresent && originErr == nil,
			Events:        sdkEvents, Files: resp.JudgeFiles, Selection: selection, ExecutionMode: mode,
		})
		vCtx.OutputPresent = checkpointDiagnostics.actorOutputPresent && originErr == nil
		vCtx.JudgeEvidence, vCtx.JudgeOrigin = frozenJudgeEvidence, origin
		vCtx.EvidenceExecutor = r.evidenceExecutor
		if vCtx.EvidenceExecutor == nil {
			vCtx.EvidenceExecutor = execution.NewEvidenceJudgeExecutor()
		}
		vCtx.RecordPromptJudging = func(observation models.PromptJudgeObservation) {
			promptJudging = append(promptJudging, observation)
		}
	}

	if r.capturePairwiseBaseline {
		if _, ok := r.pairwiseTaskIDs[tc.TestID]; ok {
			r.recordPairwiseBaselineOutput(tc.TestID, runNum, attempt, vCtx.Output, vCtx.OutputPresent)
		}
	}

	var gradersResults map[string]models.GraderResults
	if r.skipGraders || resp.WorkspaceCaptureError != "" {
		gradersResults = make(map[string]models.GraderResults)
	} else {
		var err error
		diagnosticCategory = "grader"
		gradingCtx, endGrading := r.startTracedGrading(ctx, vCtx, "waza.grading")
		gradersResults, err = r.runGraders(gradingCtx, tc, vCtx)
		endGrading(err)

		if err != nil {
			message, cause := gradingFailureWithExecution(resp, err)
			return returnWithArtifacts(models.RunResult{
				RunNumber:  runNum,
				Prompt:     utils.Ptr(req.Message),
				Status:     models.StatusError,
				DurationMs: time.Since(startTime).Milliseconds(),
				ErrorMsg:   message,
				// Completed results are retained as unscored partial evidence;
				// Validations stays empty so incomplete grading never scores.
				PartialValidations: gradersResults,
				Checkpoints:        cps.results(),
				SessionDigest:      r.buildSessionDigest(resp),
				GraderSessions:     resp.GraderSessions,
			}, cause)
		}
	}

	// Emit grader result events (sorted for stable output)
	graderNames := make([]string, 0, len(gradersResults))
	for name := range gradersResults {
		graderNames = append(graderNames, name)
	}
	sort.Strings(graderNames)
	for _, name := range graderNames {
		gr := gradersResults[name]
		r.notifyProgress(ProgressEvent{
			EventType:  EventGraderResult,
			TestName:   tc.DisplayName,
			DurationMs: gr.DurationMs,
			Details: map[string]any{
				"grader":      name,
				"grader_type": gr.Type,
				"passed":      gr.Passed,
				"score":       gr.Score,
				"feedback":    gr.Feedback,
			},
		})
	}

	// Determine status
	diagnosticCategory = "execution"
	status := models.StatusPassed
	if err != nil || resp.ErrorMsg != "" {
		status = models.StatusError
	} else if r.skipGraders {
		status = models.StatusSkipped
	} else {
		for _, v := range gradersResults {
			if !v.Passed {
				status = models.StatusFailed
				break
			}
		}
	}

	// Surface checkpoint failures in the run status even when graders are
	// skipped or when the final-pass graders all passed. A failed checkpoint
	// without on_failure: stop should still mark the run as failed; a
	// checkpoint that recorded StatusError (grader-execution error) should
	// promote the run to StatusError so consumers can distinguish
	// infrastructure problems from assertion failures.
	checkpointOutcomes := cps.results()
	status, diagnosticCategory = applyCheckpointStatus(status, diagnosticCategory, checkpointDiagnostics, checkpointOutcomes)

	// Build transcript (reuses the SDK conversion computed above)
	transcript := transcript.BuildFromSessionEvents(sdkEvents)

	run := models.RunResult{
		RunNumber:          runNum,
		Prompt:             utils.Ptr(req.Message),
		Status:             status,
		DurationMs:         resp.DurationMs,
		Validations:        gradersResults,
		SessionDigest:      r.buildSessionDigest(resp),
		GraderSessions:     resp.GraderSessions,
		Transcript:         transcript,
		FinalOutput:        resp.FinalOutput,
		ErrorMsg:           resp.ErrorMsg,
		SkillInvocations:   buildSkillInvocations(resp.SkillInvocations),
		WorkspaceDir:       resp.WorkspaceDir,
		Responder:          responderInfo,
		Checkpoints:        checkpointOutcomes,
		ToolEvents:         buildToolEvents(sdkEvents),
		HostLifecycle:      buildHostLifecycle(sdkEvents),
		CommandInvocations: commandInvocations,
	}
	err = retainExecutionCause(resp, status, err)
	return returnWithArtifacts(run, err)
}

type checkpointRunDiagnostics struct {
	operationalErrors  []string
	stopMessage        string
	hasExecutionError  bool
	actorOutputPresent bool
}

func applyCheckpointDiagnostics(resp *execution.ExecutionResponse, cps *checkpointRunner, executionErr error) checkpointRunDiagnostics {
	diagnostics := checkpointRunDiagnostics{
		operationalErrors:  cps.operationalErrorDetails(),
		stopMessage:        cps.stopErrorMessage(),
		hasExecutionError:  executionErr != nil || resp.ErrorMsg != "",
		actorOutputPresent: candidateOutputPresent(resp, executionErr) && cps.stopErrorMessage() == "",
	}
	for _, detail := range diagnostics.operationalErrors {
		appendResponseError(resp, detail)
	}
	if diagnostics.stopMessage != "" {
		appendResponseError(resp, diagnostics.stopMessage)
	}
	return diagnostics
}

func applyCheckpointStatus(status models.Status, category string, diagnostics checkpointRunDiagnostics, outcomes []models.CheckpointOutcome) (models.Status, string) {
	if !diagnostics.hasExecutionError &&
		(len(diagnostics.operationalErrors) > 0 || diagnostics.stopMessage != "") {
		category = "grader"
	}
	if status == models.StatusError {
		return status, category
	}
	for _, outcome := range outcomes {
		switch outcome.Status {
		case models.StatusError:
			status = models.StatusError
			category = "grader"
		case models.StatusFailed:
			if status != models.StatusError {
				status = models.StatusFailed
			}
		}
	}
	return status, category
}

func (r *EvalRunner) notifyExecutionFailure(testName, message string) {
	if r.verbose {
		r.notifyProgress(ProgressEvent{
			EventType: EventAgentResponse,
			TestName:  testName,
			Details:   map[string]any{"error": message},
		})
	}
}

func gradingFailureWithExecution(resp *execution.ExecutionResponse, err error) (string, error) {
	gradingErr := fmt.Errorf("running graders: %w", err)
	if resp.ErrorMsg != "" {
		return resp.ErrorMsg + "; " + gradingErr.Error(), errors.Join(resp.Failure(), gradingErr)
	}
	return gradingErr.Error(), gradingErr
}

func retainExecutionCause(resp *execution.ExecutionResponse, status models.Status, err error) error {
	if resp.ExecutionCause != nil && status == models.StatusError {
		return errors.Join(err, resp.Failure())
	}
	return err
}

func (r *EvalRunner) publishPartialOutcome(testNum int, tc *models.TestCase, runs []models.RunResult) {
	if r.partialWriter == nil {
		return
	}
	r.publishPartialTestOutcome(testNum, r.buildTestOutcome(tc, cloneRunResultsForPartial(runs)))
}

func (r *EvalRunner) publishPartialTestOutcome(testNum int, testOutcome models.TestOutcome) {
	if r.partialWriter == nil {
		return
	}
	r.partialWriteMu.Lock()
	defer r.partialWriteMu.Unlock()

	r.partialMu.Lock()
	if r.partialErr != nil {
		r.partialMu.Unlock()
		return
	}

	r.partialOutcomes[testNum-1] = cloneTestOutcomeForPartial(testOutcome)
	testOutcomes := make([]models.TestOutcome, 0, len(r.partialOutcomes))
	for _, outcome := range r.partialOutcomes {
		if outcome.TestID != "" || outcome.DisplayName != "" {
			testOutcomes = append(testOutcomes, cloneTestOutcomeForPartial(outcome))
		}
	}
	start := r.partialStart
	usage := r.partialUsage
	writer := r.partialWriter
	cancel := r.partialCancel
	var primary *models.EvaluationOutcome
	if r.partialPrimary != nil {
		copy := *r.partialPrimary
		copy.Metadata = maps.Clone(r.partialPrimary.Metadata)
		primary = &copy
	}
	var baseline *models.EvaluationOutcome
	if r.partialBaseline != nil {
		copy := *r.partialBaseline
		copy.Metadata = maps.Clone(r.partialBaseline.Metadata)
		baseline = &copy
	}
	baselinePhase := r.partialBaselinePhase
	r.partialMu.Unlock()

	outcome := r.buildOutcome(testOutcomes, start, usage.Snapshot())
	execution.UpdateOutcomeUsage(outcome, r.engine)
	if primary != nil {
		primary.IsBaseline = true
		primary.BaselineOutcome = outcome
		outcome = primary
	} else if baseline != nil {
		outcome.IsBaseline = true
		outcome.BaselineOutcome = baseline
	} else if baselinePhase {
		outcome.IsBaseline = true
	}
	if outcome.Metadata == nil {
		outcome.Metadata = make(map[string]any)
	}
	outcome.Metadata["incomplete"] = true
	if err := writer(outcome); err != nil {
		partialErr := fmt.Errorf("write partial results: %w", err)
		r.partialMu.Lock()
		if r.partialErr == nil {
			r.partialErr = partialErr
		}
		r.partialMu.Unlock()
		cancel(partialErr)
	}
}

func cloneTestOutcomeForPartial(outcome models.TestOutcome) models.TestOutcome {
	outcome.Runs = cloneRunResultsForPartial(outcome.Runs)
	return outcome
}

func cloneRunResultsForPartial(runs []models.RunResult) []models.RunResult {
	cloned := append([]models.RunResult(nil), runs...)
	for i := range cloned {
		cloned[i].GraderSessions = append([]models.SessionDigest(nil), runs[i].GraderSessions...)
	}
	return cloned
}

// captureSnapshot writes recorded snapshot observations for the given run
// when a writer has been configured. Failures are logged but do not fail
// the run; missing fields default to their zero values so partial captures
// (e.g. after an early-exit error) remain valid.
func (r *EvalRunner) captureSnapshot(tc *models.TestCase, req *execution.ExecutionRequest, _ *execution.ExecutionResponse, run *models.RunResult, diagnosticCategory string) {
	if r == nil || r.snapshotWriter == nil || run == nil {
		return
	}
	spec := r.cfg.Spec()
	evalID := r.evalRunID
	evalName := ""
	skillName := ""
	if spec != nil {
		evalName = spec.Name
		skillName = spec.SkillName
	}
	in := snapshot.CaptureInput{
		EvalID:             evalID,
		EvalName:           evalName,
		Skill:              skillName,
		WazaVersion:        r.wazaVersion,
		Task:               tc,
		Request:            req,
		Run:                run,
		EnvAllowList:       r.snapshotEnvAllow,
		Policy:             r.redactionPolicy,
		FixturesRoot:       r.fixturesRoot(tc),
		SkipDirs:           r.snapshotSkipDirs(tc),
		Spec:               spec,
		DiagnosticCategory: diagnosticCategory,
		WorkspacePaths:     r.snapshotWorkspacePaths,
		EvaluatorOnly:      r.snapshotEvaluatorOnly,
		WorkspaceLimits:    r.snapshotWorkspaceLimits,
	}
	if spec != nil {
		in.Engine = snapshot.SnapshotEngine{Type: spec.Config.EngineType, ModelID: spec.Config.ModelID,
			JudgeModel: spec.Config.JudgeModel, TimeoutSec: spec.Config.TimeoutSec}
	}
	switch r.engine.(type) {
	case *execution.MockEngine:
		in.ExecutionMode = "mock"
	case *execution.CopilotEngine:
		in.ExecutionMode = "live"
	default:
		in.ExecutionMode = "unknown"
	}
	snap, err := snapshot.Capture(in)
	if err != nil {
		origin, originErr := snapshot.CaptureOrigin(in)
		run.Evidence = failedSnapshotEvidence(origin)
		slog.Warn("snapshot capture failed", "test", origin.TaskID, "run", run.RunNumber, "err", err, "origin_err", originErr)
		return
	}
	path, err := r.snapshotWriter.Write(snap)
	recordSnapshotPublication(run, snap, path, err)
	if err != nil {
		slog.Warn("snapshot write failed", "test", run.Evidence.Origin.TaskID, "run", run.RunNumber, "err", err)
		return
	}
}

func recordSnapshotPublication(run *models.RunResult, snap *snapshot.Snapshot, path string, err error) {
	run.SnapshotPath = path
	if err != nil {
		var origin models.EvidenceOrigin
		if snap != nil && snap.Evidence != nil && snap.Evidence.Origin.EvalID != "" && snap.Evidence.Origin.TaskID != "" {
			origin = snap.Evidence.Origin
		} else {
			in := snapshot.CaptureInput{Run: run}
			if snap != nil {
				in.EvalID = snap.EvalID
				in.Task = &models.TestCase{TestID: snap.Task.TestID}
			}
			var originErr error
			origin, originErr = snapshot.CaptureOrigin(in)
			if originErr != nil {
				slog.Warn("snapshot publication origin unavailable", "run", run.RunNumber, "err", originErr)
			}
		}
		run.Evidence = failedSnapshotEvidence(origin)
		return
	}
	run.Evidence = snap.Evidence
}

func failedSnapshotEvidence(origin models.EvidenceOrigin) *models.EvidenceManifest {
	manifest := &models.EvidenceManifest{
		Origin:      origin,
		Runtime:     models.EvidenceRuntime{ExecutionMode: "unknown", DependencyMode: "unknown", RequestedPolicy: "unknown", VerifiedEnforcement: "unknown", NativeSkillControl: "unknown"},
		Redaction:   models.EvidenceRedaction{Policy: "unavailable", Limitations: []string{"Requested capture failed; content safety is not certified."}},
		Artifacts:   []models.EvidenceArtifact{{ID: "snapshot", Kind: "snapshot", Availability: "unavailable", Completeness: "unknown", Reason: "Requested snapshot capture or publication failed."}},
		Diagnostics: []models.EvidenceDiagnostic{{Category: "capture", Code: "capture_failed", Message: "Requested capture failed; inspect the capture diagnostic and correct the inputs or destination."}},
	}
	if origin.EvalID == "" || origin.TaskID == "" {
		manifest.Diagnostics = append(manifest.Diagnostics, models.EvidenceDiagnostic{
			Category: "capture", Code: "origin_unavailable",
			Message: "Source eval/task identity could not be safely preserved; numeric lineage alone does not establish attribution.",
		})
	}
	// Identity was policy-validated; all other strings are fixed.
	if err := evidence.Seal(manifest); err != nil {
		panic("invalid fixed snapshot failure envelope")
	}
	return manifest
}

// fixturesRoot returns the absolute directory that fixture digests should be
// hashed from. Falls back to the spec directory when the task does not pin
// an explicit context directory.
func (r *EvalRunner) fixturesRoot(tc *models.TestCase) string {
	if r == nil || r.cfg == nil {
		return ""
	}
	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		base := r.cfg.SpecDir()
		if base == "" {
			return p
		}
		return filepath.Join(base, p)
	}
	if tc != nil && tc.Stimulus.WorkDir != "" {
		return resolve(tc.Stimulus.WorkDir)
	}
	if tc != nil && tc.ContextRoot != "" {
		return resolve(tc.ContextRoot)
	}
	return r.cfg.SpecDir()
}

// snapshotSkipDirs returns the absolute paths under fixturesRoot whose
// contents should be excluded from fixture digesting. The snapshot output
// directory must be skipped: otherwise re-running an eval to compare
// snapshots would change the fixture hash whenever the user writes
// snapshots inside the fixtures tree.
func (r *EvalRunner) snapshotSkipDirs(tc *models.TestCase) []string {
	if r == nil || r.snapshotWriter == nil {
		return nil
	}
	root := r.snapshotWriter.Root()
	if root == "" {
		return nil
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	fixRoot := r.fixturesRoot(tc)
	if fixRoot != "" {
		if absFix, err := filepath.Abs(fixRoot); err == nil {
			fixRoot = absFix
		}
	}
	// Only need to skip when the snapshot directory is inside the
	// fixtures root; otherwise WalkDir never visits it.
	if fixRoot != "" && !strings.HasPrefix(abs+string(os.PathSeparator), fixRoot+string(os.PathSeparator)) && abs != fixRoot {
		return nil
	}
	return []string{abs}
}

func (r *EvalRunner) captureFailureArtifacts(run *models.RunResult) {
	if run == nil || r.failureHandler == nil {
		return
	}
	if run.Status != models.StatusFailed && run.Status != models.StatusError {
		return
	}

	exitCode := 1
	if run.Status == models.StatusError {
		exitCode = 2
	}
	r.failureHandler.CaptureFailure(run, exitCode, run.ErrorMsg, run.FinalOutput)
}

func (r *EvalRunner) buildExecutionRequest(tc *models.TestCase) (*execution.ExecutionRequest, error) {
	return r.buildExecutionRequestWithMCP(tc, true, func(spec *models.EvalSpec) (map[string]copilot.MCPServerConfig, error) {
		return copilotconfig.ResolveMCPServersWithVersion(spec.Config.ServerConfigs, models.EffectiveMCPMocks(spec, tc), r.cfg.SpecDir(), spec.SchemaVersion, warnStderr)
	})
}

// buildAttemptExecutionRequest owns MCP mock state for every turn of one task attempt.
func (r *EvalRunner) buildAttemptExecutionRequest(tc *models.TestCase) (*execution.ExecutionRequest, *copilotconfig.MCPMockAttempt, error) {
	var attempt *copilotconfig.MCPMockAttempt
	// Revalidate placement per attempt when task hooks can retarget aliases
	// concurrently or between trials; hookless runs reuse admission validation.
	specHooks := r.cfg.Spec().Hooks
	revalidatePlacement := len(specHooks.BeforeTask) > 0 || len(specHooks.AfterTask) > 0
	req, err := r.buildExecutionRequestWithMCP(tc, revalidatePlacement, func(spec *models.EvalSpec) (map[string]copilot.MCPServerConfig, error) {
		servers, owned, err := copilotconfig.ResolveMCPServersForAttempt(spec.Config.ServerConfigs, models.EffectiveMCPMocks(spec, tc), r.cfg.SpecDir(), spec.SchemaVersion, warnStderr)
		attempt = owned
		return servers, err
	})
	if err != nil {
		return nil, nil, errors.Join(err, attempt.Close())
	}
	return req, attempt, nil
}

// buildTurnExecutionRequest reuses the initial MCP configuration so later turns
// share the same attempt-owned mock state.
func (r *EvalRunner) buildTurnExecutionRequest(tc *models.TestCase, initial *execution.ExecutionRequest) (*execution.ExecutionRequest, error) {
	return r.buildExecutionRequestWithMCP(tc, true, func(*models.EvalSpec) (map[string]copilot.MCPServerConfig, error) {
		if initial == nil {
			return nil, fmt.Errorf("follow-up request requires its initial attempt request")
		}
		return maps.Clone(initial.MCPServers), nil
	})
}

func warnStderr(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
}

func (r *EvalRunner) buildExecutionRequestWithMCP(
	tc *models.TestCase,
	validatePlacement bool,
	resolveMCP func(*models.EvalSpec) (map[string]copilot.MCPServerConfig, error),
) (*execution.ExecutionRequest, error) {
	if err := models.ValidateWorkspaceCapture(r.cfg.Spec(), []*models.TestCase{tc}); err != nil {
		return nil, err
	}
	if validatePlacement {
		if err := r.validateWorkspacePlacements([]*models.TestCase{tc}); err != nil {
			return nil, err
		}
	}
	// Load resource files
	r.setRequestInputRole("context_fixture")
	resources, err := r.loadContextFixtureResources(tc)
	if err != nil {
		return nil, err
	}

	r.setRequestInputRole("resource")
	resources = append(resources, r.loadResources(tc)...)
	r.setRequestInputRole("instruction")
	instructions, instructionResources, err := r.loadInstructionFiles(tc)
	if err != nil {
		return nil, err
	}
	resources = append(resources, instructionResources...)
	if err := rejectRelativePathPromptWithEmptySandbox(tc, resources); err != nil {
		return nil, err
	}

	spec := r.cfg.Spec()
	resolvedSkillPaths := r.taskSkillPaths(tc)
	noSkills := spec.SkillsDisabledForTask(tc.SkillPaths)
	_, fm, err := r.resolveTaskAgent(tc)
	if err != nil {
		return nil, err
	}
	mcpServers, err := resolveMCP(spec)
	if err != nil {
		return nil, err
	}
	var capturePaths []string
	if !r.skipGraders {
		capturePaths = workspaceCapturePaths(spec.Graders, tc)
	}
	var captureJudgeFiles func(string) *models.JudgeFileCapture
	if models.UsesJudgeEvidence(spec.Graders, tc) {
		selection, err := judgeevidence.Selection(spec.Graders, tc)
		if err != nil {
			return nil, err
		}
		captureJudgeFiles = func(root string) *models.JudgeFileCapture {
			return judgeevidence.CaptureFiles(root, selection)
		}
	}
	agentPaths, err := r.taskAgentPaths(tc)
	if err != nil {
		return nil, err
	}

	evalDir := "" // definition fallback only; definitions are not loaded without skills
	if !noSkills {
		evalDir = r.cfg.SpecDir()
	}
	triggerSkillRouting, err := r.triggerSkillRouting(tc, noSkills)
	if err != nil {
		return nil, err
	}
	return &execution.ExecutionRequest{
		Message:           tc.Stimulus.Message,
		Context:           tc.Stimulus.Metadata,
		Resources:         resources,
		GitResources:      tc.Stimulus.Repos,
		WorkDir:           tc.Stimulus.WorkDir,
		Instructions:      instructions,
		SkillName:         spec.SkillName,
		TaskName:          tc.DisplayName,
		TaskDescription:   tc.Summary,
		SkillPaths:        resolvedSkillPaths,
		EvalDir:           evalDir,
		AgentPaths:        agentPaths,
		NoSkills:          noSkills,
		SuppressSkillBody: !spec.Config.ShouldInjectSkillBody(),

		TriggerSkillRouting:      triggerSkillRouting,
		MCPServers:               mcpServers,
		CommandMocks:             effectiveCommandMocks(tc, spec),
		CommandMocksBaseDir:      r.cfg.SpecDir(),
		FirstEventTimeout:        r.firstEventTimeout(tc),
		ToolPolicy:               resolveToolPolicy(fm),
		ModelID:                  spec.Config.ModelID,
		ReasoningEffort:          spec.Config.ReasoningEffort,
		CaptureJudgeFiles:        captureJudgeFiles,
		WorkspaceCapturePaths:    capturePaths,
		SkipWorkspaceCapture:     spec.Config.WorkspaceCapture == "none",
		WorkspaceCapturePrecheck: spec.Config.WorkspaceCapturePrecheck,
	}, nil
}

// validateAdmittedTaskPlacement avoids unchanged-tree walks but retains a check
// when lifecycle hooks can mutate discovery aliases between tasks.
func (r *EvalRunner) validateAdmittedTaskPlacement(tc *models.TestCase) error {
	hooks := r.cfg.Spec().Hooks
	if r.placementsAdmitted && len(hooks.BeforeTask) == 0 && len(hooks.AfterTask) == 0 {
		return nil
	}
	return r.validateWorkspacePlacements([]*models.TestCase{tc})
}

// validateWorkspacePlacements applies all placement checks as one admission
// unit so callers can avoid repeating an unchanged validation.
func (r *EvalRunner) validateWorkspacePlacements(testCases []*models.TestCase) error {
	if r.workspacePlacementValidator != nil {
		return r.workspacePlacementValidator(testCases)
	}
	return errors.Join(
		ValidateWorkspaceRootRepositoryDiscoveryOverlap(r.cfg.WorkspaceRoot()),
		validateTaskWorkspacePlacements(
			r.cfg.WorkspaceRoot(),
			r.cfg.FixtureDir(),
			r.cfg.SpecDir(),
			testCases,
			false,
		),
		validateWorkspaceRootDiscoveryOverlap(
			r.cfg.WorkspaceRoot(),
			r.cfg.Spec(),
			r.cfg.SpecDir(),
			testCases,
			false,
		),
	)
}

func workspaceCapturePaths(configs []models.GraderConfig, tc *models.TestCase) []string {
	seen := make(map[string]bool)
	var paths []string
	add := func(kind models.GraderKind, parameters models.GraderParameters) {
		if kind != models.GraderKindDiff {
			return
		}
		diff, ok := parameters.(models.DiffGraderParameters)
		if !ok {
			return
		}
		for _, expected := range diff.ExpectedFiles {
			path := filepath.ToSlash(expected.Path)
			if path != "" && !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
		}
	}
	for _, config := range configs {
		add(config.Kind, config.Parameters)
	}
	if tc != nil {
		for _, config := range tc.Validators {
			add(config.Kind, config.Parameters)
		}
		for _, checkpoint := range tc.Checkpoints {
			for _, config := range checkpoint.Graders {
				add(config.Kind, config.Parameters)
			}
		}
	}
	sort.Strings(paths)
	return paths
}

func effectiveCommandMocks(tc *models.TestCase, spec *models.EvalSpec) []models.CommandMockConfig {
	if tc.CommandMocks != nil {
		return *tc.CommandMocks
	}
	return spec.CommandMocks
}

// newAttemptUserInput returns a fresh per-attempt native user-input script and
// the attempt's adaptive responder classifier. The script exists only when the
// eval sets config.native_user_input; the task's scripted answers are used
// first and its adaptive responder, if any, answers the rest. Without the flag
// the SDK callback stays unregistered.
func (r *EvalRunner) newAttemptUserInput(tc *models.TestCase) (*execution.UserInputScript, responderClassifier, error) {
	var classifier responderClassifier
	if cfg := tc.Stimulus.Responder; cfg != nil {
		classifier = &serializedClassifier{sem: make(chan struct{}, 1), inner: r.newClassifier(*cfg, r.cfg.Spec().Config.ModelID)}
	}
	if !r.cfg.Spec().Config.NativeUserInput {
		return nil, classifier, nil
	}
	var responses []models.UserInputResponseConfig
	if tc.UserInputResponses != nil {
		responses = *tc.UserInputResponses
	}
	script, err := execution.NewUserInputScript(responses)
	if err != nil {
		return nil, classifier, err
	}
	if classifier != nil {
		timeout, err := r.executionTimeout(tc)
		if err != nil {
			return nil, classifier, err
		}
		script.SetFallback(responderUserInputFallback(classifier, timeout))
	}
	return script, classifier, nil
}

// responderUserInputFallback answers a native question with the adaptive
// responder. Only an explicit reply is an answer; stop and abstain fail closed.
// ctx is the asking agent turn, so the call ends with that turn. Each call is
// also bounded by the task timeout; without a deadline the SDK would apply
// its own 60 second default to the responder turn.
func responderUserInputFallback(classifier responderClassifier, timeout time.Duration) execution.UserInputFallback {
	return func(ctx context.Context, request copilot.UserInputRequest) (string, error) {
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// The responder runs inside the actor turn but is not an actor turn.
		callCtx = execution.WithActorStartObserver(callCtx, nil)
		callCtx = execution.WithActorDispatchObserver(callCtx, nil)
		decision, err := classifier.Classify(callCtx, nativeQuestionMessage(request))
		if err != nil {
			return "", err
		}
		switch decision.Kind {
		case responder.DecisionReply:
			return decision.Answer, nil
		case responder.DecisionAbstain:
			return "", fmt.Errorf("responder abstained: %s", decision.Reason)
		default:
			return "", fmt.Errorf("responder chose to stop instead of answering")
		}
	}
}

func nativeQuestionMessage(request copilot.UserInputRequest) string {
	var b strings.Builder
	b.WriteString("[The agent is asking you this question directly through a question prompt, mid-task.]\n\n")
	b.WriteString("Question: " + request.Question + "\n")
	if len(request.Choices) > 0 {
		b.WriteString("Offered choices (to select one, reply with its exact text):\n")
		for _, choice := range request.Choices {
			b.WriteString("- " + choice + "\n")
		}
	}
	if request.AllowFreeform != nil && !*request.AllowFreeform {
		b.WriteString("You must reply with exactly one of the offered choices.\n")
	}
	b.WriteString("\nTo answer, call responder_reply with its required `answer` argument set to your non-empty answer text. " +
		"Call responder_abstain with a `reason` only if the answer cannot be inferred from your configuration.\n")
	return b.String()
}

// responderCleanupTimeout bounds closing the responder session after a run.
var responderCleanupTimeout = 30 * time.Second

// serializedClassifier keeps native questions and between-turn classification
// on one responder session without concurrent use. sem is a one-slot lock that
// waiting callers can abandon when their context ends.
type serializedClassifier struct {
	sem   chan struct{}
	inner responderClassifier
}

func (c *serializedClassifier) lock(ctx context.Context) error {
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *serializedClassifier) Classify(ctx context.Context, agentMessage string) (responder.Decision, error) {
	if err := c.lock(ctx); err != nil {
		return responder.Decision{}, err
	}
	defer func() { <-c.sem }()
	return c.inner.Classify(ctx, agentMessage)
}

// Close does not wait past ctx for a call still using the session. In that
// case the session is closed in the background once that call returns.
func (c *serializedClassifier) Close(ctx context.Context) error {
	if err := c.lock(ctx); err != nil {
		go func() {
			c.sem <- struct{}{}
			defer func() { <-c.sem }()
			closeCtx, cancel := context.WithTimeout(context.Background(), responderCleanupTimeout)
			defer cancel()
			_ = c.inner.Close(closeCtx)
		}()
		return fmt.Errorf("responder session still in use; closing it when the call returns: %w", err)
	}
	defer func() { <-c.sem }()
	return c.inner.Close(ctx)
}

func configuredDependencyModes(req *execution.ExecutionRequest, mcpMocks []models.MCPMockConfig) []models.DependencyMode {
	if req == nil {
		return nil
	}
	mockNames := make(map[string]bool, len(mcpMocks))
	for _, mock := range mcpMocks {
		mockNames[strings.TrimSpace(mock.Name)] = true
	}
	modes := make([]models.DependencyMode, 0, len(req.MCPServers)+len(req.CommandMocks))
	for name := range req.MCPServers {
		mode := "live"
		if mockNames[name] {
			mode = "mocked"
		}
		modes = append(modes, models.DependencyMode{Kind: "mcp", Name: name, Mode: mode})
	}
	for _, mock := range req.CommandMocks {
		modes = append(modes, models.DependencyMode{Kind: "cli", Name: mock.Name, Mode: "mocked"})
	}
	sort.Slice(modes, func(i, j int) bool {
		if modes[i].Kind != modes[j].Kind {
			return modes[i].Kind < modes[j].Kind
		}
		return modes[i].Name < modes[j].Name
	})
	return modes
}

func (r *EvalRunner) taskSkillPaths(tc *models.TestCase) []string {
	skillPaths, _ := r.cfg.Spec().EffectiveSkillPathsForTask(tc.SkillPaths)
	return utils.ResolvePaths(skillPaths, r.cfg.SpecDir())
}

func (r *EvalRunner) resolveTaskAgent(tc *models.TestCase) (string, *skill.AgentFrontmatter, error) {
	if r.cfg.Spec().SkillsDisabledForTask(tc.SkillPaths) {
		return "", nil, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", nil, fmt.Errorf("resolving agent working directory: %w", err)
	}
	return execution.ResolveAgentDefinition(r.targetDefinitionDirs(tc, cwd), r.cfg.Spec().SkillName)
}

func (r *EvalRunner) executionTimeout(tc *models.TestCase) (time.Duration, error) {
	timeout := r.cfg.Spec().Config.TimeoutSec
	if tc.TimeoutSec != nil {
		if err := tc.Validate(); err != nil {
			return 0, err
		}
		timeout = *tc.TimeoutSec
	}
	return time.Duration(timeout) * time.Second, nil
}

// firstEventTimeout resolves the per-run "time to first session event" budget:
// the task-level override when set, otherwise the eval-level default. A value of
// 0 (the default) disables the first-event watchdog so existing specs that never
// configure it keep their prior behavior.
func (r *EvalRunner) firstEventTimeout(tc *models.TestCase) time.Duration {
	sec := r.cfg.Spec().Config.FirstEventTimeoutSec
	if tc.FirstEventTimeoutSec != nil {
		sec = *tc.FirstEventTimeoutSec
	}
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

func rejectRelativePathPromptWithEmptySandbox(tc *models.TestCase, resources []execution.ResourceFile) error {
	if len(resources) > 0 {
		return nil
	}

	message := tc.Stimulus.Message
	if strings.Contains(message, "./") || strings.Contains(message, "../") {
		return fmt.Errorf("prompt references relative paths but no workspace files were loaded; use inputs.files to copy fixtures into the sandbox")
	}

	return nil
}

// executeFollowUps sends follow-up prompts using the same workspace and session,
// aggregating results into the original response. When cps is non-nil, after
// each follow-up turn it runs the matching checkpoint (if any) and stops the
// loop early when a checkpoint with on_failure: stop fails.
func (r *EvalRunner) executeFollowUps(ctx context.Context, tc *models.TestCase, initial *execution.ExecutionRequest, resp *execution.ExecutionResponse, cps *checkpointRunner) {
	for i, prompt := range tc.Stimulus.FollowUps {
		followReq, err := r.buildTurnExecutionRequest(tc, initial)
		if err != nil {
			resp.ErrorMsg = fmt.Sprintf("follow-up %d/%d setup failed: %v", i+1, len(tc.Stimulus.FollowUps), err)
			resp.ExecutionCause = errors.Join(resp.ExecutionCause, err)
			break
		}
		followReq.Message = prompt
		followReq.SessionID = resp.SessionID
		followReq.UserInput = initial.UserInput
		followReq.WorkspaceDir = resp.WorkspaceDir

		if r.verbose {
			r.notifyProgress(ProgressEvent{
				EventType: EventAgentPrompt,
				TestName:  tc.DisplayName,
				Details:   map[string]any{"message": prompt, "follow_up": i + 1, "total": len(tc.Stimulus.FollowUps)},
			})
		}

		timeout, err := r.executionTimeout(tc)
		if err != nil {
			resp.ErrorMsg = fmt.Sprintf("follow-up %d/%d setup failed: %v", i+1, len(tc.Stimulus.FollowUps), err)
			resp.ExecutionCause = errors.Join(resp.ExecutionCause, err)
			break
		}
		// Follow-ups are sibling turns under the task, starting at turn 2.
		followCtx, cancelFollow := context.WithTimeout(ctx, timeout)
		followReq.Causes = trialLedger(ctx, followCtx)
		followResp, err := r.executeTracedActor(followCtx, followReq, telemetry.TurnInfo{
			Number:       i + 2,
			Kind:         "follow_up",
			Model:        r.cfg.Spec().Config.ModelID,
			SessionID:    resp.SessionID,
			WorkspaceDir: resp.WorkspaceDir,
			Prompt:       prompt,
		})
		cancelFollow()
		mergeLaterTurnResponse(resp, followResp, err)
		if err != nil {
			resp.ErrorMsg = fmt.Sprintf("follow-up %d/%d failed: %v", i+1, len(tc.Stimulus.FollowUps), err)
			break
		}
		message := followResp.ErrorMsg
		if message == "" {
			message = followResp.WorkspaceCaptureError
		}
		if message != "" {
			resp.ErrorMsg = fmt.Sprintf("follow-up %d/%d: %s", i+1, len(tc.Stimulus.FollowUps), message)
			break
		}

		// Run any checkpoint scheduled after this turn. Turn number is
		// i+2 because the initial Execute was turn 1 and follow-ups are
		// 0-indexed in tc.Stimulus.FollowUps. Stop the loop early when
		// the checkpoint requested on_failure: stop.
		if stop := cps.runForTurn(ctx, i+2, resp); stop {
			break
		}
	}
}

// executeResponderLoop drives a multi-turn run using an LLM-backed surrogate
// user. After each agent turn it classifies the agent's latest message and
// either replies (sending a new agent prompt), stops, or aborts on abstain.
// It mutates resp in place (mirroring executeFollowUps) and returns a summary.
// When cps is non-nil, checkpoints scheduled at each turn boundary run after
// every successful reply, and the loop stops early when a checkpoint with
// on_failure: stop fails.
func (r *EvalRunner) executeResponderLoop(ctx context.Context, tc *models.TestCase, initial *execution.ExecutionRequest, resp *execution.ExecutionResponse, cps *checkpointRunner, classifier responderClassifier) *models.ResponderInfo {
	cfg := *tc.Stimulus.Responder
	if classifier == nil {
		classifier = r.newClassifier(cfg, r.cfg.Spec().Config.ModelID)
		defer func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), responderCleanupTimeout)
			defer cancel()
			if err := classifier.Close(cleanupCtx); err != nil {
				slog.WarnContext(ctx, "failed to clean up responder session",
					"test", tc.DisplayName, "error", err)
			}
		}()
	}

	info := &models.ResponderInfo{}
	left := cfg.MaxFollowups

	for left > 0 {
		decision, err := classifier.Classify(ctx, resp.FinalOutput)
		if err != nil {
			resp.ErrorMsg = fmt.Sprintf("responder error: %v", err)
			resp.ExecutionCause = errors.Join(resp.ExecutionCause, err)
			info.Outcome = models.ResponderOutcomeError
			info.Reason = err.Error()
			return info
		}

		switch decision.Kind {
		case responder.DecisionStop:
			info.Outcome = models.ResponderOutcomeStopped
			return info

		case responder.DecisionAbstain:
			resp.ErrorMsg = fmt.Sprintf("responder abstained: %s", decision.Reason)
			info.Outcome = models.ResponderOutcomeAbstained
			info.Reason = decision.Reason
			return info

		case responder.DecisionReply:
			replyOK, completed := r.sendResponderReply(ctx, tc, initial, resp, decision.Answer, info.FollowupsSent+1)
			if completed {
				info.FollowupsSent++
			}
			if !replyOK {
				info.Outcome = models.ResponderOutcomeError
				info.Reason = resp.ErrorMsg
				return info
			}
			left--

			// Run any checkpoint scheduled after this turn. The reply we
			// just sent produced agent turn `info.FollowupsSent + 1`
			// (initial Execute was turn 1, replies are turns 2..N).
			if stop := cps.runForTurn(ctx, info.FollowupsSent+1, resp); stop {
				info.Outcome = models.ResponderOutcomeStopped
				return info
			}
		}
	}

	// Reaching this point means the loop only exited via successful replies
	// (Stop, Abstain, and error paths all return early), and validation
	// guarantees MaxFollowups >= 1, so a reply must have run on the final
	// iteration. We exhausted the reply budget before the responder signaled
	// stop or abstain; we can't tell whether the agent would have asked again.
	info.Outcome = models.ResponderOutcomeCapExhausted
	slog.WarnContext(ctx, "responder budget exhausted before stop/abstain signal",
		"test", tc.DisplayName, "max_followups", cfg.MaxFollowups)
	return info
}

// sendResponderReply sends one responder answer to the agent session, reusing
// the session and workspace, and merges the agent's response into resp. It
// returns whether the reply succeeded overall and whether its execution
// succeeded independently of workspace capture.
func (r *EvalRunner) sendResponderReply(ctx context.Context, tc *models.TestCase, initial *execution.ExecutionRequest, resp *execution.ExecutionResponse, answer string, turn int) (ok, completed bool) {
	followReq, err := r.buildTurnExecutionRequest(tc, initial)
	if err != nil {
		resp.ErrorMsg = fmt.Sprintf("responder reply %d setup failed: %v", turn, err)
		resp.ExecutionCause = errors.Join(resp.ExecutionCause, err)
		return false, false
	}
	followReq.Message = answer
	followReq.SessionID = resp.SessionID
	followReq.UserInput = initial.UserInput
	followReq.WorkspaceDir = resp.WorkspaceDir

	if r.verbose {
		r.notifyProgress(ProgressEvent{
			EventType: EventAgentPrompt,
			TestName:  tc.DisplayName,
			Details:   map[string]any{"message": answer, "responder_reply": turn},
		})
	}

	timeout, err := r.executionTimeout(tc)
	if err != nil {
		resp.ErrorMsg = fmt.Sprintf("responder reply %d setup failed: %v", turn, err)
		resp.ExecutionCause = errors.Join(resp.ExecutionCause, err)
		return false, false
	}
	// Responder replies are sibling actor turns, excluding classification.
	followCtx, cancelFollow := context.WithTimeout(ctx, timeout)
	followReq.Causes = trialLedger(ctx, followCtx)
	followResp, err := r.executeTracedActor(followCtx, followReq, telemetry.TurnInfo{
		Number:       turn + 1,
		Kind:         "responder_reply",
		Model:        r.cfg.Spec().Config.ModelID,
		SessionID:    resp.SessionID,
		WorkspaceDir: resp.WorkspaceDir,
		Prompt:       answer,
	})
	cancelFollow()
	mergeLaterTurnResponse(resp, followResp, err)
	if err != nil {
		resp.ErrorMsg = fmt.Sprintf("responder reply %d failed: %v", turn, err)
		return false, false
	}
	message := followResp.ErrorMsg
	if message == "" {
		message = followResp.WorkspaceCaptureError
	}
	if message != "" {
		resp.ErrorMsg = fmt.Sprintf("responder reply %d: %s", turn, message)
		return false, followResp.WorkspaceCaptureError != "" && followResp.ExecutionSucceeded
	}
	return true, true
}

// Capture-failed partial responses still carry observations and must invalidate
// prior workspace evidence even when execution also returned a Go error.
func mergeLaterTurnResponse(resp, turn *execution.ExecutionResponse, executionErr error) bool {
	if executionErr != nil {
		resp.ExecutionCause = errors.Join(resp.ExecutionCause, executionErr)
	}
	if turn != nil && turn.ExecutionCause != nil {
		resp.ExecutionCause = errors.Join(resp.ExecutionCause, turn.ExecutionCause)
	}
	if executionErr != nil && (turn == nil || turn.WorkspaceCaptureError == "") {
		return false
	}
	if turn.WorkspaceCaptureError != "" {
		resp.AdditionalInfrastructureFailure = resp.AdditionalInfrastructureFailure || captureHasExecutionFailure(turn, executionErr)
	}
	resp.CommandInvocations = turn.CommandInvocations
	resp.UserInputRequests = turn.UserInputRequests
	markToolPolicyViolation(turn)
	mergeToolPolicyResult(resp, turn)
	if turn.ErrorMsg == "" || turn.WorkspaceCaptureError != "" {
		mergeCompletedTurnResponse(resp, turn)
	} else {
		mergeTurnObservations(resp, turn)
	}
	return true
}

func captureHasExecutionFailure(resp *execution.ExecutionResponse, executionErr error) bool {
	if resp.WorkspaceCaptureError == "" {
		return false
	}
	if executionErr != nil || resp.AdditionalInfrastructureFailure {
		return true
	}
	if resp.WorkspaceCapturePrecheckFailed {
		return false
	}
	// Typed native capture responses record execution success independently.
	if resp.WorkspaceCaptureCause != nil {
		return !resp.ExecutionSucceeded
	}
	// Custom engines may not set ExecutionSucceeded; only a distinct error
	// string is evidence of another failure, never a source of public text.
	return resp.ErrorMsg != "" && resp.ErrorMsg != resp.WorkspaceCaptureError
}

// mergeTurnObservations aggregates what a later turn observed without
// replacing the last completed turn's output or captured files.
func mergeTurnObservations(resp, turn *execution.ExecutionResponse) {
	resp.Events = append(resp.Events, turn.Events...)
	resp.ToolCalls = append(resp.ToolCalls, turn.ToolCalls...)
	resp.SkillInvocations = append(resp.SkillInvocations, turn.SkillInvocations...)
	resp.DurationMs += turn.DurationMs
	execution.MergeResponseUsage(resp, turn)
}

func mergeCompletedTurnResponse(resp, turn *execution.ExecutionResponse) {
	mergeTurnObservations(resp, turn)
	resp.FinalOutput = turn.FinalOutput
	if turn.WorkspaceCaptureError != "" {
		resp.Success = false
		resp.WorkspaceCaptureError = turn.WorkspaceCaptureError
		resp.WorkspaceCaptureCause = turn.WorkspaceCaptureCause
		resp.WorkspaceFiles = nil
		resp.JudgeFiles = nil
		return
	}
	resp.WorkspaceFiles = turn.WorkspaceFiles
	resp.JudgeFiles = turn.JudgeFiles
}

func buildSkillInvocations(invocations []execution.SkillInvocation) []models.SkillInvocation {
	result := make([]models.SkillInvocation, len(invocations))
	for i, invocation := range invocations {
		result[i] = models.SkillInvocation{Name: invocation.Name, Path: invocation.Path}
	}
	return result
}

func (r *EvalRunner) loadResources(tc *models.TestCase) []execution.ResourceFile {
	var resources []execution.ResourceFile

	// Determine fixture directory (for loading resource files)
	fixtureDir := r.cfg.FixtureDir()
	if tc.ContextRoot != "" {
		fixtureDir = tc.ContextRoot
	}

	for _, ref := range tc.Stimulus.Resources {
		if ref.Body != "" {
			// Inline content
			resources = append(resources, execution.ResourceFile{
				Path:    ref.Location,
				Content: []byte(ref.Body),
			})
		} else if ref.Location != "" && fixtureDir != "" {
			// Load from file - validate path to prevent directory traversal
			if filepath.IsAbs(ref.Location) {
				fmt.Fprintf(os.Stderr, "Warning: absolute resource path %q rejected\n", ref.Location)
				continue
			}

			cleanPath := filepath.Clean(ref.Location)
			if strings.Contains(cleanPath, "..") {
				fmt.Fprintf(os.Stderr, "Warning: resource path %q contains '..' and is rejected\n", ref.Location)
				continue
			}

			fullPath := filepath.Join(fixtureDir, cleanPath)

			// Ensure the resolved path is still within fixtureDir
			absFixtureDir, err := filepath.Abs(fixtureDir)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to get absolute path for fixture dir: %v\n", err)
				continue
			}

			absFullPath, err := filepath.Abs(fullPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to get absolute path for resource: %v\n", err)
				continue
			}

			if !strings.HasPrefix(absFullPath, absFixtureDir+string(filepath.Separator)) {
				fmt.Fprintf(os.Stderr, "Warning: resource path %q escapes fixture directory\n", ref.Location)
				continue
			}

			content, err := r.inputFiles().ReadFile(fullPath)
			if err != nil {
				// Log error but continue - let the test fail if resource is critical
				fmt.Fprintf(os.Stderr, "Warning: failed to load resource file %s: %v\n", fullPath, err)
				continue
			}
			resources = append(resources, execution.ResourceFile{
				Path:    ref.Location,
				Content: content,
			})
		}
	}

	return resources
}

func (r *EvalRunner) loadContextFixtureResources(tc *models.TestCase) ([]execution.ResourceFile, error) {
	return loadContextFixtureResources(tc, r.cfg.SpecDir(), r.inputFiles())
}

// LoadContextFixtureResources reads local fixtures with runtime containment and
// symlink rules. It does not create a workspace or initialize an engine.
func LoadContextFixtureResources(tc *models.TestCase, baseDir string) ([]execution.ResourceFile, error) {
	return loadContextFixtureResources(tc, baseDir, requestFilesInputs{nativeRequestFiles{}})
}

func loadContextFixtureResources(tc *models.TestCase, baseDir string, files RequestInputs) ([]execution.ResourceFile, error) {
	fixtureValue, ok := tc.Stimulus.Metadata["fixture"]
	if !ok {
		return nil, nil
	}
	fixturePath, ok := fixtureValue.(string)
	if !ok {
		return nil, fmt.Errorf("inputs.context.fixture must be a string")
	}
	if fixturePath == "" {
		return nil, fmt.Errorf("inputs.context.fixture must not be empty")
	}
	cleanFixturePath, fullPath, err := resolveContextFixturePath(baseDir, fixturePath)
	if err != nil {
		return nil, err
	}
	absBaseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolving spec directory: %w", err)
	}

	kind, err := files.Kind(fullPath)
	if err != nil {
		return nil, fmt.Errorf("reading inputs.context.fixture %q: %w", fixturePath, err)
	}

	// Re-check containment using symlink-resolved paths.
	realFullPath, err := files.Resolve(fullPath)
	if err != nil {
		return nil, fmt.Errorf("resolving symlinks for inputs.context.fixture %q: %w", fixturePath, err)
	}
	realBaseDir, err := files.Resolve(absBaseDir)
	if err != nil {
		return nil, fmt.Errorf("resolving symlinks for spec directory: %w", err)
	}
	withinSpecDir, err := pathIsWithinDirectory(realBaseDir, realFullPath)
	if err != nil || !withinSpecDir {
		return nil, fmt.Errorf("inputs.context.fixture path %q escapes spec directory", fixturePath)
	}

	if kind != RequestInputDirectory {
		content, err := files.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("reading inputs.context.fixture file %q: %w", fixturePath, err)
		}
		return []execution.ResourceFile{{
			Path:    filepath.ToSlash(filepath.Base(cleanFixturePath)),
			Content: content,
		}}, nil
	}

	var resources []execution.ResourceFile
	err = files.Walk(fullPath, func(path string, kind RequestInputKind) error {
		if kind == RequestInputSymlink {
			return nil
		}
		if kind == RequestInputDirectory {
			return nil
		}

		rel, err := filepath.Rel(fullPath, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		content, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		resources = append(resources, execution.ResourceFile{
			Path:    filepath.ToSlash(rel),
			Content: content,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("loading inputs.context.fixture %q: %w", fixturePath, err)
	}

	sort.Slice(resources, func(i, j int) bool {
		return resources[i].Path < resources[j].Path
	})
	return resources, nil
}

func (r *EvalRunner) loadInstructionFiles(tc *models.TestCase) ([]execution.InstructionFile, []execution.ResourceFile, error) {
	spec := r.cfg.Spec()
	paths := append([]string{}, spec.Config.InstructionFiles...)
	paths = append(paths, tc.InstructionFiles...)
	if len(paths) == 0 {
		return nil, nil, nil
	}

	fixtureDir := r.cfg.FixtureDir()
	if tc.ContextRoot != "" {
		fixtureDir = tc.ContextRoot
	}
	if fixtureDir == "" {
		return nil, nil, fmt.Errorf("instruction_files require a context/fixtures directory")
	}

	instructions := make([]execution.InstructionFile, 0, len(paths))
	resources := make([]execution.ResourceFile, 0, len(paths))
	for _, path := range paths {
		cleanPath, fullPath, err := resolveContextFile(fixtureDir, path, "instruction_files")
		if err != nil {
			return nil, nil, err
		}

		content, err := r.inputFiles().ReadFile(fullPath)
		if err != nil {
			return nil, nil, fmt.Errorf("reading instruction file %q: %w", path, err)
		}

		instructions = append(instructions, execution.InstructionFile{
			Path:    filepath.ToSlash(cleanPath),
			Content: content,
		})
		resources = append(resources, execution.ResourceFile{
			Path:    filepath.ToSlash(cleanPath),
			Content: content,
		})
	}

	return instructions, resources, nil
}

func resolveContextFile(baseDir, relPath, field string) (string, string, error) {
	if relPath == "" {
		return "", "", fmt.Errorf("%s path must not be empty", field)
	}
	if filepath.IsAbs(relPath) {
		return "", "", fmt.Errorf("%s path %q must be relative", field, relPath)
	}
	if containsPathTraversal(relPath) {
		return "", "", fmt.Errorf("%s path %q must not contain path traversal", field, relPath)
	}

	cleanPath := filepath.Clean(relPath)
	if cleanPath == "." {
		return "", "", fmt.Errorf("%s path must not be empty", field)
	}

	fullPath := filepath.Join(baseDir, cleanPath)
	absBaseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return "", "", fmt.Errorf("resolving context directory: %w", err)
	}
	absFullPath, err := filepath.Abs(fullPath)
	if err != nil {
		return "", "", fmt.Errorf("resolving %s path %q: %w", field, relPath, err)
	}

	if absFullPath != absBaseDir && !strings.HasPrefix(absFullPath, absBaseDir+string(filepath.Separator)) {
		return "", "", fmt.Errorf("%s path %q escapes context directory", field, relPath)
	}

	return cleanPath, fullPath, nil
}

func containsPathTraversal(path string) bool {
	for _, part := range strings.FieldsFunc(path, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if part == ".." {
			return true
		}
	}
	return false
}

// pathIsWithinDirectory applies native-relative path semantics so filesystem
// roots do not require special separator handling.
func pathIsWithinDirectory(directory, candidate string) (bool, error) {
	rel, err := filepath.Rel(directory, candidate)
	if err != nil {
		return false, err
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), nil
}

// convertMCPServers converts the eval YAML mcp_servers config (map[string]any)
// into the copilot SDK's MCPServerConfig type. Returns nil if no servers configured.
func convertMCPServers(serverConfigs map[string]any, mocks []models.MCPMockConfig, baseDir, schemaVersion string) map[string]copilot.MCPServerConfig {
	return copilotconfig.ConvertMCPServersWithVersion(serverConfigs, mocks, baseDir, schemaVersion, func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format, args...)
	})
}

func (r *EvalRunner) buildGraderContext(tc *models.TestCase, resp *execution.ExecutionResponse, sdkEvents []copilot.SessionEvent) *graders.Context {
	// Reuse the shared transcript builder so the conversion is preallocated
	// (entries := make([]TranscriptEvent, 0, len(events))) and produced in a
	// single place.
	transcriptEntries := transcript.BuildFromSessionEvents(sdkEvents)

	sessionDigest := r.buildSessionDigest(resp)

	return &graders.Context{
		TestCase:           tc,
		Transcript:         transcriptEntries,
		Output:             resp.FinalOutput,
		OutputPresent:      candidateOutputPresent(resp, nil),
		Outcome:            make(map[string]any),
		DurationMS:         resp.DurationMs,
		DurationPresent:    true,
		Metadata:           make(map[string]any),
		WorkspaceDir:       resp.WorkspaceDir,
		WorkspaceFiles:     resp.WorkspaceFiles,
		SkillInvocations:   resp.SkillInvocations,
		SessionID:          resp.SessionID,
		Session:            &sessionDigest,
		ToolEvents:         buildToolEvents(sdkEvents),
		HostLifecycle:      buildHostLifecycle(sdkEvents),
		CommandInvocations: resp.CommandInvocations,
		UserInputRequests:  resp.UserInputRequests,
		Executor:           r.engine,
		JudgeModelFallback: r.cfg.Spec().Config.ModelID,
		RecordUsage: func(digest models.SessionDigest) {
			resp.GraderSessions = append(resp.GraderSessions, digest)
			if digest.SessionID != "" && digest.SessionID == resp.SessionID {
				resp.Usage = digest.Usage
			}
		},
		RecordResponseUsage: func(graderResp *execution.ExecutionResponse) {
			resp.GraderSessions = append(resp.GraderSessions, models.SessionDigest{SessionID: graderResp.SessionID, Usage: graderResp.Usage})
			if graderResp.SessionID != "" && graderResp.SessionID == resp.SessionID {
				execution.MergeResponseUsage(resp, graderResp)
			}
		},
	}
}

func (r *EvalRunner) pairwiseBaselineOutput(testID string, runNum int) (pairwiseBaselineOutput, bool) {
	r.pairwiseBaselineMu.RLock()
	defer r.pairwiseBaselineMu.RUnlock()
	output, ok := r.pairwiseBaselineOutputs[pairwiseBaselineKey{testID: testID, runNum: runNum}]
	return output, ok
}

func candidateOutputPresent(resp *execution.ExecutionResponse, originErr error) bool {
	return resp.Success && resp.ErrorMsg == "" && originErr == nil
}

func (r *EvalRunner) runGraders(ctx context.Context, tc *models.TestCase, gradersContext *graders.Context) (map[string]models.GraderResults, error) {
	spec := r.cfg.Spec()
	effective, err := r.effectiveGraders(tc)
	if err != nil {
		return nil, err
	}
	if r.capturePairwiseBaseline {
		effective = graders.WithoutPairwisePromptGraders(effective)
		taskCopy := *tc
		taskCopy.Validators = graders.WithoutPairwisePromptValidators(tc.Validators)
		tc = &taskCopy
	}
	return graders.RunAll(ctx, effective, tc, gradersContext, spec.Config.JudgeModel, spec.Config.JudgeReasoningEffort, r.updateSnapshots)
}

func (r *EvalRunner) effectiveGraders(tc *models.TestCase) ([]models.GraderConfig, error) {
	spec := r.cfg.Spec()
	agentPath, fm, err := r.resolveTaskAgent(tc)
	if err != nil {
		return nil, err
	}
	hasTaskConstraint := false
	for _, v := range tc.Validators {
		if v.Kind == models.GraderKindToolConstraint {
			hasTaskConstraint = true
		}
	}
	if !hasTaskConstraint {
		return augmentGradersFromAgent(append([]models.GraderConfig(nil), spec.Graders...), agentPath, fm), nil
	}
	return spec.Graders, nil
}

// mergeToolPolicyResult folds a follow-up/responder turn's tool-policy
// outcome into the aggregated response so denials on any turn survive
// through to SessionDigest/results.json, even when that turn's ErrorMsg
// short-circuits full result aggregation.
func mergeToolPolicyResult(resp, turnResp *execution.ExecutionResponse) {
	if resp.ToolPolicyMode == "" {
		resp.ToolPolicyMode = turnResp.ToolPolicyMode
	}
	if len(turnResp.ToolPolicyDenials) > 0 {
		resp.ToolPolicyDenials = append(resp.ToolPolicyDenials, turnResp.ToolPolicyDenials...)
		markToolPolicyViolation(resp)
	}
}

func markToolPolicyViolation(resp *execution.ExecutionResponse) {
	if len(resp.ToolPolicyDenials) == 0 {
		return
	}
	resp.Success = false
	if resp.ErrorMsg == "" {
		resp.ErrorMsg = execution.ToolPolicyViolationMessage(len(resp.ToolPolicyDenials))
	}
}

func (r *EvalRunner) buildSessionDigest(resp *execution.ExecutionResponse) models.SessionDigest {
	toolsUsed := make([]string, 0)
	for _, call := range resp.ToolCalls {
		toolsUsed = append(toolsUsed, call.Name)
	}

	digest := models.SessionDigest{
		ToolCallCount:  len(resp.ToolCalls),
		ToolsUsed:      toolsUsed,
		ToolCalls:      resp.ToolCalls,
		Errors:         []string{},
		Usage:          resp.Usage,
		SessionID:      resp.SessionID,
		ToolPolicyMode: resp.ToolPolicyMode,
	}
	for _, d := range resp.ToolPolicyDenials {
		digest.ToolPolicyDenials = append(digest.ToolPolicyDenials, models.ToolPolicyDenial{
			Tool:   d.Tool,
			Kind:   d.Kind,
			Reason: d.Reason,
		})
	}

	return digest
}

func (r *EvalRunner) buildTranscript(resp *execution.ExecutionResponse) []models.TranscriptEvent {
	return transcript.BuildFromSessionEvents(copilotevents.ToSDK(resp.Events))
}

// resolveGroup returns the group value for the current benchmark configuration.
func (r *EvalRunner) resolveGroup(tc *models.TestCase) string {
	spec := r.cfg.Spec()
	switch spec.Config.GroupBy {
	case "model":
		return spec.Config.ModelID
	case "tags":
		encoded := make([]string, len(tc.Tags))
		for i, tag := range tc.Tags {
			if tag == "" {
				encoded[i] = `\0`
				continue
			}
			encoded[i] = strings.NewReplacer(`\`, `\\`, ",", `\,`).Replace(tag)
		}
		return strings.Join(encoded, ", ")
	case "":
		return ""
	default:
		fmt.Printf("[WARN] unknown group_by value %q, grouping disabled\n", spec.Config.GroupBy)
		return ""
	}
}

// Deprecated: Use EvalRunner instead.
type TestRunner = EvalRunner

// Deprecated: Use NewEvalRunner instead.
func NewTestRunner(cfg *config.EvalConfig, engine execution.AgentEngine, opts ...RunnerOption) *EvalRunner {
	return NewEvalRunner(cfg, engine, opts...)
}
