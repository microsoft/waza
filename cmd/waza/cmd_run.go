package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/message"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/discovery"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/projectconfig"
	"github.com/microsoft/waza/internal/recommend"
	"github.com/microsoft/waza/internal/registry"
	"github.com/microsoft/waza/internal/reporting"
	"github.com/microsoft/waza/internal/runnerunit"
	"github.com/microsoft/waza/internal/session"
	"github.com/microsoft/waza/internal/snapshot"
	"github.com/microsoft/waza/internal/storage"
	"github.com/microsoft/waza/internal/telemetry"
	"github.com/microsoft/waza/internal/trigger"
	"github.com/microsoft/waza/internal/utils"
	"github.com/microsoft/waza/internal/workspace"
	"github.com/spf13/cobra"
)

var (
	contextDir            string
	workspaceRoot         string
	resolvedWorkspaceRoot string
	outputPath            string
	// plannedOutputFiles are the result files --output will produce for the
	// selected skills and models, excluded from cache fingerprints.
	plannedOutputFiles []string
	outputDir          string
	verbose            bool
	transcriptDir      string
	taskFilters        []string
	tagFilters         []string
	parallel           bool
	workers            int
	trials             int
	interpret          bool
	format             string
	enableCache        bool
	disableCache       bool
	runCacheDir        string
	modelOverrides     []string
	recommendFlag      bool
	baselineFlag       bool
	suggestFlag        bool
	sessionLog         bool
	sessionDir         string
	noSummary          bool
	judgeModel         string
	reporters          []string
	discoverFlag       bool
	strictFlag         bool
	updateSnapshots    bool
	skipGradersFlag    bool
	noSkillsFlag       bool
	keepWorkspace      bool
	autoFileIssue      bool

	isolationRequestPath string
	isolationHostPath    string
	isolationReportPath  string

	otelExporter        string
	otelEndpoint        string
	otelHeaders         string
	otelFile            string
	otelIncludePayloads bool

	snapshotDir           string
	snapshotEnvAllow      []string
	snapshotRedactPath    string
	snapshotFiles         []string
	snapshotEvaluatorOnly []string
	snapshotMaxFileBytes  int64
	snapshotMaxTotalBytes int64

	// runTelemetry holds the configured OpenTelemetry provider for the
	// current `waza run` invocation. It is initialized in runCommandE and
	// passed to every constructed runner via WithTelemetry. nil when
	// telemetry is disabled.
	runTelemetry *telemetry.Provider

	// newCopilotClientFn allows you to override the client used by the copilot engine, for this command.
	newCopilotClientFn func(clientOptions *copilot.ClientOptions) execution.CopilotClient

	newBenchmarkRunner = func(cfg *config.EvalConfig, engine execution.AgentEngine, opts ...orchestration.RunnerOption) benchmarkRunner {
		return orchestration.NewEvalRunner(cfg, engine, opts...)
	}
	newSessionLogger = func(path string) (session.Logger, error) {
		return session.NewJSONLogger(path)
	}
	shutdownSharedClientForRun     = execution.ShutdownSharedClient
	runSharedClientShutdownTimeout = 30 * time.Second

	autoIssueLookPathFn   = exec.LookPath
	autoIssueRunCommandFn = func(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		return cmd.Run()
	}
	autoIssueNowFn    = time.Now
	autoIssueGetenvFn = os.Getenv
)

type benchmarkRunner interface {
	OnProgress(orchestration.ProgressListener)
	RunBenchmark(context.Context) (*models.EvaluationOutcome, error)
}

type sessionLogFailures struct {
	mu       sync.Mutex
	logError error
	closeErr error
}

func (f *sessionLogFailures) recordLogError(err error) {
	if err == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logError == nil {
		f.logError = err
	}
}

func (f *sessionLogFailures) recordCloseError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeErr = err
}

func (f *sessionLogFailures) summary() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	failures := make([]string, 0, 2)
	if f.logError != nil {
		failures = append(failures, fmt.Sprintf("write: %v", f.logError))
	}
	if f.closeErr != nil {
		failures = append(failures, fmt.Sprintf("close: %v", f.closeErr))
	}
	return strings.Join(failures, "; ")
}

// modelResult pairs a model identifier with its evaluation outcome.
type modelResult struct {
	modelID             string
	outcome             *models.EvaluationOutcome
	partialPath         string
	requestedModelCount int
}

type finalizedOutcomeError struct {
	err error
}

func (e *finalizedOutcomeError) Error() string { return e.err.Error() }
func (e *finalizedOutcomeError) Unwrap() error { return e.err }

type runAbortError struct {
	err                 error
	evalName            string
	modelID             string
	remainingSelections []string
	currentFinalized    bool
}

func (e *runAbortError) Error() string { return e.err.Error() }
func (e *runAbortError) Unwrap() error { return e.err }

var (
	invocationReportOutcomes []reporting.JUnitOutcome
	invocationReportAbort    *runAbortError
)

func resetInvocationReporter() {
	invocationReportOutcomes = nil
	invocationReportAbort = nil
}

func collectReportOutcome(result modelResult) {
	if result.outcome == nil {
		return
	}
	invocationReportOutcomes = append(invocationReportOutcomes, reporting.JUnitOutcome{
		Outcome:             result.outcome,
		RequestedModelCount: result.requestedModelCount,
	})
}

func recordRunAbort(abort *runAbortError) {
	if abort == nil || invocationReportAbort != nil {
		return
	}
	invocationReportAbort = abort
}

func recordPreModelRunAbort(err error, sp skillSpecPath, spec *models.EvalSpec) *runAbortError {
	evalName := cmp.Or(sp.skillName, sp.evalSpecPath)
	modelsForSpec := slices.Clone(modelOverrides)
	if spec != nil {
		evalName = runSelectionEvalName(spec.Name, sp.skillName)
		if len(modelsForSpec) == 0 && spec.Config.ModelID != "" {
			modelsForSpec = []string{spec.Config.ModelID}
		}
	}
	remaining := make([]string, 0, len(modelsForSpec))
	for _, modelID := range modelsForSpec {
		remaining = append(remaining, fmt.Sprintf("%s / model=%s", evalName, modelID))
	}
	abort := &runAbortError{
		err:                 err,
		evalName:            evalName,
		remainingSelections: remaining,
	}
	recordRunAbort(abort)
	return abort
}

func completedBenchmarkContinues(err error) bool {
	var abort *runAbortError
	return !errors.As(err, &abort) && completedBenchmarkError(err)
}

func newRunCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run [eval.yaml | skill-name]",
		Short: "Run an evaluation benchmark",
		Long: `Run an evaluation benchmark from a spec file.

The spec file defines the benchmark configuration, test cases, and validation rules.
Resources are loaded from the context directory (defaults to ./fixtures).

With no arguments, uses workspace detection to find eval.yaml automatically:
  - Single-skill workspace → runs that skill's eval
  - Multi-skill workspace → runs ALL evals sequentially with summary

You can also specify a skill name to run its eval:
  waza run code-explainer

Scenario suites use an explicit eval file, without requiring a skill:
  waza new eval inventory --scenario
  waza run evals/inventory/eval.yaml

Scenario evals require schemaVersion 2.0; tasks/results remain 1.x.
config.executor: mock checks only the harness, not agent quality.`,
		Args:          cobra.MaximumNArgs(1),
		RunE:          runCommandE,
		SilenceErrors: true,
	}

	cmd.Flags().StringVar(&contextDir, "context-dir", "", "Context directory for fixtures (default: ./fixtures relative to spec)")
	cmd.Flags().StringVar(&workspaceRoot, "workspace-root", "", "Parent directory for per-task workspaces (WAZA_WORKSPACE_ROOT; default: OS temp directory)")
	addHarborRunFlags(cmd)
	cmd.Flags().StringVarP(&outputPath, "output", "o", "", "Output JSON file for results")
	cmd.Flags().StringVar(&outputDir, "output-dir", "", "Directory for structured output; each run creates a UTC-timestamped subdirectory. Mutually exclusive with --output.")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Verbose output with detailed progress")
	cmd.Flags().StringVar(&transcriptDir, "transcript-dir", "", "Directory to save per-task transcript JSON files")
	cmd.Flags().StringArrayVar(&taskFilters, "task", nil, "Filter tasks by name/ID glob pattern (can be repeated).")
	cmd.Flags().StringArrayVar(&tagFilters, "tags", nil, "Filter tasks by tags, using glob patterns (can be repeated)")
	cmd.Flags().BoolVar(&parallel, "parallel", false, "Run tasks concurrently")
	cmd.Flags().IntVar(&workers, "workers", 0, "Number of concurrent workers (default: auto, requires --parallel)")
	cmd.Flags().IntVar(&trials, "trials", 0, "Number of trials per task (overrides config.trials_per_task only when explicitly provided)")
	cmd.Flags().BoolVar(&interpret, "interpret", false, "Print a plain-language interpretation of the results")
	cmd.Flags().StringVar(&format, "format", "default", "Output format: default, github-comment")
	cmd.Flags().BoolVar(&enableCache, "cache", false, "Enable result caching (default: false)")
	cmd.Flags().BoolVar(&disableCache, "no-cache", false, "Disable result caching (default)")
	cmd.Flags().StringVar(&runCacheDir, "cache-dir", ".waza-cache", "Cache directory for storing results")
	cmd.Flags().StringArrayVar(&modelOverrides, "model", nil, "Model to use (overrides spec config, can be repeated for comparison)")
	cmd.Flags().BoolVar(&recommendFlag, "recommend", false, "Generate heuristic recommendation after multi-model run")
	cmd.Flags().BoolVar(&baselineFlag, "baseline", false, "Run A/B comparison: with skills vs without skills")
	cmd.Flags().BoolVar(&suggestFlag, "suggest", false, "Generate a Copilot report suggesting skill improvements based on test outcomes")
	cmd.Flags().BoolVar(&sessionLog, "session-log", false, "Enable session event logging (NDJSON)")
	cmd.Flags().StringVar(&sessionDir, "session-dir", "", "Directory for session log files (default: current directory)")
	cmd.Flags().BoolVar(&noSummary, "no-summary", false, "Skip writing combined summary.json for multi-skill runs")
	cmd.Flags().StringVar(&judgeModel, "judge-model", "", "Model for prompt graders (overrides execution model for LLM-as-judge)")
	cmd.Flags().StringArrayVar(&reporters, "reporter", nil, "Output reporters: json (default), junit:path.xml (can be repeated)")
	cmd.Flags().BoolVar(&discoverFlag, "discover", false, "Walk directory tree to discover and run all skill evals")
	cmd.Flags().BoolVar(&strictFlag, "strict", false, "With --discover, fail if any SKILL.md lacks an eval.yaml")
	cmd.Flags().BoolVar(&updateSnapshots, "update-snapshots", false, "Update or create diff grader snapshot files to match current workspace output")
	cmd.Flags().BoolVar(&skipGradersFlag, "skip-graders", false, "Skip grading (execution only); use with waza grade to grade later")
	cmd.Flags().BoolVar(&noSkillsFlag, "no-skills", false, "Disable all skill loading for the evaluation")
	cmd.Flags().BoolVar(&keepWorkspace, "keep-workspace", false, "Preserve temp workspace directories after execution for debugging")
	cmd.Flags().BoolVar(&autoFileIssue, "auto-file-issue", false, "Auto-file or update a GitHub issue for failing runs (requires gh and GITHUB_REPOSITORY)")
	cmd.Flags().Bool("runner-compat", false, "Route one explicit inline mock/text suite through runner 1.0; reject unsupported mappings")
	cmd.Flags().StringVar(&isolationRequestPath, "isolation-request", "", "Isolation request JSON; requested boundaries that no provider can prove are rejected before execution")
	cmd.Flags().StringVar(&isolationHostPath, "isolation-host", "", "Host isolation declaration JSON whose claims are probed before execution")
	cmd.Flags().StringVar(&isolationReportPath, "isolation-report", "", "Write the isolation preflight report to this file")

	// OpenTelemetry trace export (off by default).
	cmd.Flags().StringVar(&otelExporter, "otel-exporter", "", "Export OpenTelemetry traces using exporter: otlp|stdout|file (default: disabled)")
	cmd.Flags().StringVar(&otelEndpoint, "otel-endpoint", "", "OTLP endpoint (host:port or URL); only used with --otel-exporter=otlp")
	cmd.Flags().StringVar(&otelHeaders, "otel-headers", "", "Comma-separated key=value OTLP headers (e.g. for auth)")
	cmd.Flags().StringVar(&otelFile, "otel-file", "", "File path for span JSON when --otel-exporter=file")
	cmd.Flags().BoolVar(&otelIncludePayloads, "otel-include-payloads", false, "Include prompt/tool-arg/tool-result/completion content in spans (default: redacted, only sha256+length emitted)")

	cmd.Flags().StringVar(&snapshotDir, "snapshot", "", "Write per-task snapshot.json files for offline consistency checks; preserves workspace contents only with explicit --snapshot-file selections (see waza replay)")
	cmd.Flags().StringArrayVar(&snapshotEnvAllow, "snapshot-env-allow", nil, "Environment variables to capture in snapshots (supports trailing-* wildcards). Default-deny.")
	cmd.Flags().StringVar(&snapshotRedactPath, "redact", "", "Optional path to a custom redaction policy YAML applied during snapshot capture")
	cmd.Flags().StringArrayVar(&snapshotFiles, "snapshot-file", nil, "Reviewed agent-visible UTF-8 workspace file to preserve (repeatable; requires --snapshot)")
	cmd.Flags().StringArrayVar(&snapshotEvaluatorOnly, "snapshot-evaluator-only", nil, "Evaluator-only file or directory to exclude from workspace capture (repeatable; requires --snapshot and --snapshot-file; metadata inventory capped at 256 inspections/depth 32)")
	cmd.Flags().Int64Var(&snapshotMaxFileBytes, "snapshot-max-file-bytes", 1<<20, "Maximum input and sanitized bytes per preserved file")
	cmd.Flags().Int64Var(&snapshotMaxTotalBytes, "snapshot-max-total-bytes", 10<<20, "Maximum aggregate input and sanitized bytes for preserved files")

	return cmd
}

func runCommandE(cmd *cobra.Command, args []string) (retErr error) {
	// Runner compatibility rejects any ambient .waza.yaml before reading it.
	handled, err := runCompatibilityIfRequested(cmd, args)
	if err != nil {
		return err
	}
	if handled {
		return nil
	}
	cfg, err := loadProjectConfig(".")
	if err != nil {
		return err
	}
	resetInvocationReporter()
	if err := validateReporters(); err != nil {
		return runOptionError(err)
	}
	defer func() {
		retErr = withIsolationEvidence(retErr)
	}()
	defer func() {
		retErr = errors.Join(retErr, finalizeInvocationReporters(cmd))
	}()
	if len(snapshotFiles) > 0 && snapshotDir == "" {
		return runOptionError(fmt.Errorf("--snapshot-file requires --snapshot"))
	}
	if len(snapshotEvaluatorOnly) > 0 && snapshotDir == "" {
		return runOptionError(fmt.Errorf("--snapshot-evaluator-only requires --snapshot"))
	}
	if len(snapshotEvaluatorOnly) > 0 && len(snapshotFiles) == 0 {
		return runOptionError(fmt.Errorf("--snapshot-evaluator-only requires --snapshot-file"))
	}
	if len(snapshotFiles) > 0 && (snapshotMaxFileBytes <= 0 || snapshotMaxTotalBytes <= 0) {
		return runOptionError(fmt.Errorf("workspace snapshot byte limits must be positive"))
	}
	parentCtx := cmd.Context()
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCtx, stopRunSignals := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	cmd.SetContext(runCtx)
	defer func() {
		cmd.SetContext(parentCtx)
		stopRunSignals()
	}()

	// Stop the process-wide Copilot SDK client at the end of the run, after
	// every per-model engine has been Shutdown. Engines built on the shared
	// client (production path) leave it running so subsequent models and
	// graders can reuse one SDK process. See
	// docs/design/135-improve-concurrency.md (R2).
	defer func() {
		if err := shutdownSharedClientAfterRun(cmd.Context()); err != nil {
			slog.Warn("shared copilot client shutdown failed", "error", err)
			retErr = errors.Join(retErr, err)
		}
	}()

	// Apply project defaults for unset flags.
	if !cmd.Flags().Changed("parallel") && cfg.Defaults.Parallel != nil {
		parallel = *cfg.Defaults.Parallel
	}
	if !cmd.Flags().Changed("workers") && cfg.Defaults.Workers != 0 {
		workers = cfg.Defaults.Workers
	}
	if !cmd.Flags().Changed("cache") && !cmd.Flags().Changed("no-cache") && cfg.Cache.Enabled != nil {
		enableCache = *cfg.Cache.Enabled
	}
	if !cmd.Flags().Changed("cache-dir") && cfg.Cache.Dir != "" {
		runCacheDir = cfg.Cache.Dir
	}
	if !cmd.Flags().Changed("judge-model") && cfg.Defaults.JudgeModel != "" {
		judgeModel = cfg.Defaults.JudgeModel
	}
	if !cmd.Flags().Changed("verbose") && cfg.Defaults.Verbose != nil {
		verbose = *cfg.Defaults.Verbose
	}
	if !cmd.Flags().Changed("session-log") && cfg.Defaults.SessionLog != nil {
		sessionLog = *cfg.Defaults.SessionLog
	}

	// Validate mutual exclusion
	if outputPath != "" && outputDir != "" {
		return runOptionError(fmt.Errorf("--output and --output-dir are mutually exclusive"))
	}
	if cmd.Flags().Changed("trials") && trials < 1 {
		return runOptionError(fmt.Errorf("--trials must be at least 1"))
	}

	// Apply config defaults for output-dir when not explicitly set
	if outputDir == "" && !cmd.Flags().Changed("output-dir") && outputPath == "" && cfg.Paths.Results != projectconfig.DefaultResultsDir {
		cleaned := filepath.Clean(cfg.Paths.Results)
		if !filepath.IsAbs(cleaned) && !strings.HasPrefix(cleaned, "..") {
			outputDir = cleaned
		}
	}

	// Handle --discover mode
	if discoverFlag {
		return runDiscoverMode(cmd, args, cfg)
	}

	// Resolve spec path: explicit arg or workspace detection
	specPaths, err := resolveSpecPaths(args)
	if err != nil {
		return err
	}
	plannedOutputFiles = plannedOutputPaths(outputPath, specPaths, modelOverrides)
	isolatedSpecs := make([]string, 0, len(specPaths))
	for _, sp := range specPaths {
		isolatedSpecs = append(isolatedSpecs, sp.evalSpecPath)
	}
	tp, err := admitRunAndInitializeTelemetry(cmd, args, isolatedSpecs)
	if err != nil {
		return err
	}
	defer shutdownRunTelemetry(tp)

	var skillFolders []string

	// load up the skills from the .waza.yaml's skills folder
	if cfg.Dir != "" {
		skillsPath := filepath.Join(cfg.Dir, cfg.Paths.Skills)

		stat, err := os.Stat(skillsPath)

		// it's possible for the user to run waza where all they care about is what's in the current folder
		// and it won't conform to our default .waza.yaml structure. We'll bypass this skill discovery
		// if the skill folder doesn't exist.
		switch {
		case errors.Is(err, os.ErrNotExist):
			slog.Warn("skills folder does not exist, skipping skills discovery",
				slog.String("path", skillsPath))
		case err != nil:
			slog.Warn("error accessing skills folder, will not do skills discovery",
				slog.String("error", err.Error()),
				slog.String("path", skillsPath))
		case !stat.IsDir():
			slog.Warn("skills folder is not a directory, will not do skills discovery",
				slog.String("path", skillsPath))
		default:
			skillFolders, err = discovery.SkillDirectories(skillsPath)
			if err != nil {
				return err
			}

			slog.Debug("Workspace skills added", "skills", skillFolders, "base", skillsPath)
		}
	}

	if len(specPaths) == 1 {
		results, err := runCommandForSpec(cmd, specPaths[0], skillFolders, cfg)

		// Only write outputs when the run produced meaningful results:
		// either success or completed benchmarks (including operational errors).
		// For other errors (spec load/parse failures), skip writing and return early.
		if err != nil {
			if !completedBenchmarkContinues(err) {
				return err
			}
		}

		// Write structured directory output when --output-dir is specified
		if outputDir != "" {
			if err := finishSingleSpecOutput(specPaths[0].skillName, results); err != nil {
				return err
			}
		}

		// Auto-upload after all local writes succeed
		autoUploadOutcomes(cmd, cfg, results)
		maybeAutoFileIssue(cmd, []skillRunResult{
			{skillName: specPaths[0].skillName, outcomes: results},
		})
		return err
	}

	// Multi-skill run — run each eval sequentially
	// Suppress per-skill output during the loop — we'll write it after
	savedOutputPath := outputPath
	outputPath = ""

	var allSkillResults []skillRunResult
	var lastErr error
	for specIndex, sp := range specPaths {
		fmt.Printf("\n=== %s ===\n\n", sp.skillName)
		result := skillRunResult{skillName: sp.skillName}
		outcomes, err := runCommandForSpec(cmd, sp, skillFolders, cfg)
		result.outcomes = outcomes
		if err != nil {
			if completedBenchmarkContinues(err) {
				result.err = err
				lastErr = errors.Join(lastErr, err)
			} else {
				addRemainingSpecSelections(specPaths[specIndex+1:])
				return errors.Join(lastErr, err)
			}
		}
		allSkillResults = append(allSkillResults, result)
	}

	// Restore outputPath for per-skill output writing
	outputPath = savedOutputPath

	if len(allSkillResults) > 1 {
		printSkillRunSummary(allSkillResults)

		// Write combined summary.json if --output is specified and --no-summary is not set
		if outputPath != "" && !noSummary {
			summary := buildMultiSkillSummary(allSkillResults)
			ext := filepath.Ext(outputPath)
			base := strings.TrimSuffix(outputPath, ext)
			summaryPath := fmt.Sprintf("%s_summary%s", base, ext)

			if err := saveSummary(summary, summaryPath); err != nil {
				return resultWriteError(fmt.Errorf("failed to save summary: %w", err))
			}
			fmt.Printf("Combined summary saved to: %s\n", summaryPath)
		}
	}

	// Write per-skill output files when --output is specified
	if outputPath != "" && len(allSkillResults) > 1 {
		ext := filepath.Ext(outputPath)
		base := strings.TrimSuffix(outputPath, ext)

		for _, skillResult := range allSkillResults {
			// For each skill, write per-model or single output
			multiModel := len(skillResult.outcomes) > 1

			for _, mr := range skillResult.outcomes {
				if mr.outcome == nil {
					continue
				}
				perSkillPath := buildOutputPath(base, ext, skillResult.skillName, mr.modelID, true, multiModel)
				if err := saveRunOutcome(mr.outcome, perSkillPath); err != nil {
					return resultWriteError(fmt.Errorf("failed to save output for skill %s, model %s: %w", skillResult.skillName, mr.modelID, err))
				}
				fmt.Printf("Results saved to: %s\n", perSkillPath)
			}
		}
	}

	// Write structured directory output when --output-dir is specified
	if outputDir != "" {
		if err := writeOutputDir(outputDir, allSkillResults); err != nil {
			return resultWriteError(fmt.Errorf("failed to write output directory: %w", err))
		}
		for _, result := range allSkillResults {
			if err := removePartialOutcomes(result.outcomes); err != nil {
				return err
			}
		}
	}

	// Auto-upload to configured storage
	for _, sr := range allSkillResults {
		autoUploadOutcomes(cmd, cfg, sr.outcomes)
	}
	maybeAutoFileIssue(cmd, allSkillResults)

	return lastErr
}

func finishSingleSpecOutput(skillName string, results []modelResult) error {
	if err := writeOutputDir(outputDir, []skillRunResult{
		{skillName: skillName, outcomes: results},
	}); err != nil {
		return resultWriteError(fmt.Errorf("failed to write output directory: %w", err))
	}
	return removePartialOutcomes(results)
}

type skillSpecPath struct {
	evalSpecPath string
	skillName    string
	skillDir     string
}

type skillRunResult struct {
	skillName string
	outcomes  []modelResult // per-model outcomes for this skill
	err       error
}

// resolveSpecPaths resolves eval.yaml paths from args or workspace detection.
func resolveSpecPaths(args []string) ([]skillSpecPath, error) {
	if len(args) > 0 {
		arg := args[0]
		// If it looks like a path, use directly
		if workspace.LooksLikePath(arg) {
			return []skillSpecPath{standaloneSkillSpecPath(arg)}, nil
		}
		// Treat as skill name
		wsCtx, err := resolveWorkspace(args)
		if err != nil {
			return nil, err
		}
		if len(wsCtx.Skills) == 0 {
			return nil, fmt.Errorf("skill %q not found", arg)
		}
		return collectWorkspaceSpecPaths(wsCtx.Skills[:1], resolveEvalPath)
	}

	// No args — workspace detection
	wsCtx, err := resolveWorkspace(nil)
	if err != nil {
		err = fmt.Errorf("no eval.yaml specified and workspace detection failed: %w", err)
		if errors.Is(err, errNoSkillsDetected) {
			err = workspaceNoEvalError(err)
		}
		return nil, err
	}

	return collectWorkspaceSpecPaths(wsCtx.Skills, resolveEvalPath)
}

// collectWorkspaceSpecPaths resolves each detected skill's eval. A missing eval
// is coded run_workspace_no_eval only when it is the sole cause: the single
// skill's error, or every skipped skill's error, is errNoWorkspaceEval.
func collectWorkspaceSpecPaths(skills []workspace.SkillInfo, resolve func(*workspace.SkillInfo) (string, error)) ([]skillSpecPath, error) {
	var paths []skillSpecPath
	allAbsent := true
	for _, si := range skills {
		evalPath, err := resolve(&si)
		if err != nil {
			absent := everyLeaf(err, func(leaf error) bool { return leaf == errNoWorkspaceEval }) //nolint:errorlint // Leaves are compared exactly.
			if len(skills) == 1 {
				if absent {
					err = workspaceNoEvalError(err)
				}
				return nil, err
			}
			allAbsent = allAbsent && absent
			fmt.Printf("⚠️  Skipping %s: %v\n", si.Name, err)
			continue
		}
		paths = append(paths, skillSpecPath{evalSpecPath: evalPath, skillName: si.Name, skillDir: si.Dir})
	}

	if len(paths) == 0 {
		err := errors.New("no eval.yaml found for any detected skills")
		if allAbsent {
			err = workspaceNoEvalError(err)
		}
		return nil, err
	}

	return paths, nil
}

// standaloneSkillSpecPath loads the owning skill for an explicit eval inside a
// single-skill workspace, which has no configured skills folder to discover it.
func standaloneSkillSpecPath(evalPath string) skillSpecPath {
	wsCtx, err := resolveWorkspace(nil)
	if err != nil {
		return skillSpecPath{evalSpecPath: evalPath}
	}
	return standaloneSkillSpecPathInWorkspace(evalPath, wsCtx)
}

func standaloneSkillSpecPathInWorkspace(evalPath string, wsCtx *workspace.WorkspaceContext) skillSpecPath {
	sp := skillSpecPath{evalSpecPath: evalPath}
	if wsCtx == nil || wsCtx.Type != workspace.ContextSingleSkill || len(wsCtx.Skills) != 1 {
		return sp
	}

	absEval, err := filepath.Abs(evalPath)
	if err != nil {
		return sp
	}
	skill := wsCtx.Skills[0]
	rel, err := filepath.Rel(skill.Dir, absEval)
	if err != nil || !filepath.IsLocal(rel) {
		return sp
	}
	sp.skillDir = skill.Dir
	return sp
}

func printSkillRunSummary(results []skillRunResult) {
	fmt.Println()
	fmt.Println("═══════════════════════════════════════════════")
	fmt.Println(" MULTI-SKILL RUN SUMMARY")
	fmt.Println("═══════════════════════════════════════════════")
	fmt.Println()
	fmt.Printf("%-25s %-10s %-15s %-15s\n", "Skill", "Status", "Pass Rate", "Avg Score")
	fmt.Println(strings.Repeat("─", 70))

	for _, r := range results {
		status := "✅ Passed"
		passRate := "-"
		avgScore := "-"

		if r.err != nil {
			status = "❌ Failed"
		}

		// Calculate aggregate pass rate and score across all models for this skill
		if len(r.outcomes) > 0 {
			var totalPassed, totalTests int
			var sumScore float64
			validOutcomes := 0

			for _, mr := range r.outcomes {
				if mr.outcome != nil {
					totalPassed += mr.outcome.Digest.Succeeded
					totalTests += mr.outcome.Digest.TotalTests
					sumScore += mr.outcome.Digest.EffectiveScore()
					validOutcomes++
				}
			}

			if totalTests > 0 {
				passRate = fmt.Sprintf("%.1f%%", float64(totalPassed)/float64(totalTests)*100)
			}
			if validOutcomes > 0 {
				avgScore = fmt.Sprintf("%.2f", sumScore/float64(validOutcomes))
			}
		}

		fmt.Printf("%-25s %-10s %-15s %-15s\n", r.skillName, status, passRate, avgScore)
	}
	fmt.Println()
}

// runCompatibilityIfRequested resolves workspace configuration for the
// ordinary run or delegates the invocation before isolation allocation begins.
func runCompatibilityIfRequested(cmd *cobra.Command, args []string) (bool, error) {
	resolved, err := resolveWorkspaceRoot(cmd)
	if err != nil {
		return false, err
	}
	resolvedWorkspaceRoot = resolved
	enabled, err := cmd.Flags().GetBool("runner-compat")
	if err != nil {
		return false, err
	}
	if !enabled {
		return false, validateIsolationReportDestinationBeforeSetup(args)
	}
	if resolvedWorkspaceRoot != "" && !cmd.Flags().Changed("workspace-root") {
		return true, runOptionError(fmt.Errorf("runner compatibility cannot preserve %s; remove --runner-compat or unset %s", workspaceRootEnv, workspaceRootEnv))
	}
	return true, runLocalCompatibility(cmd, args, runnerunit.NewService(nil))
}

func loadRunSpec(specPath string) (*models.EvalSpec, error) {
	return loadRunSpecWith(specPath, models.LoadEvalSpec)
}

func loadRunSpecWith(specPath string, load func(string) (*models.EvalSpec, error)) (*models.EvalSpec, error) {
	spec, err := load(specPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load spec: %w", err)
	}
	if err := checkSpecIsolation(spec); err != nil {
		return nil, err
	}
	return spec, nil
}

func applyRunModelDefault(spec *models.EvalSpec, projectCfg *projectconfig.ProjectConfig, overrides []string) error {
	if spec.Config.EngineType != "copilot-sdk" || len(overrides) != 0 {
		return nil
	}
	return spec.ApplyModelDefault(resolveDefaultActorModel(projectCfg))
}

func resolveDefaultActorModel(projectCfg *projectconfig.ProjectConfig) string {
	if projectCfg == nil {
		projectCfg = projectconfig.New()
	}
	if projectCfg.Defaults.ModelPresent() {
		return projectCfg.Defaults.Model
	}
	if os.Getenv("COPILOT_BASE_URL") != "" || os.Getenv("COPILOT_PROVIDER_BASE_URL") != "" {
		return ""
	}
	return projectCfg.Defaults.Model
}

// runCommandForSpec runs the evaluation for a single spec path.
// defaultSkills - skills found under the workspace folder, specified by .waza.yaml
func runCommandForSpec(cmd *cobra.Command, sp skillSpecPath, defaultSkills []string, projectCfg *projectconfig.ProjectConfig) ([]modelResult, error) {
	specPath := sp.evalSpecPath
	if sp.skillDir != "" && !slices.Contains(defaultSkills, sp.skillDir) {
		defaultSkills = append(defaultSkills, sp.skillDir)
	}

	// Load spec
	spec, err := loadRunSpecForCommand(cmd, specPath)
	if err != nil {
		return nil, recordPreModelRunAbort(err, sp, spec)
	}
	if err := applyRunModelDefault(spec, projectCfg, modelOverrides); err != nil {
		return nil, recordPreModelRunAbort(err, sp, spec)
	}
	resolver, err := registry.NewResolver()
	if err != nil {
		return nil, recordPreModelRunAbort(err, sp, spec)
	}
	resolveCtx := context.Background()
	if cmd != nil {
		resolveCtx = cmd.Context()
	}
	if err := resolver.ExpandLockedGraders(resolveCtx, spec, specPath); err != nil {
		return nil, recordPreModelRunAbort(err, sp, spec)
	}

	// CLI flags override spec config
	if parallel {
		spec.Config.Concurrent = true
	}
	if workers > 0 {
		spec.Config.Workers = workers
	}
	// Dual-path: when invoked via CLI, use Changed() so default 0 doesn't
	// override spec; when cmd is nil (tests), fall back to trials > 0.
	shouldOverrideTrials := trials > 0
	if cmd != nil {
		shouldOverrideTrials = cmd.Flags().Changed("trials")
	}
	if shouldOverrideTrials {
		spec.Config.TrialsPerTask = trials
	}
	if baselineFlag {
		spec.Baseline = true
	}
	if noSkillsFlag {
		spec.Config.DisabledSkills = []string{"*"}
	}
	if judgeModel != "" {
		spec.Config.JudgeModel = judgeModel
	}

	// Determine the list of models to evaluate
	modelsToRun := []string{spec.Config.ModelID}
	if len(modelOverrides) > 0 {
		modelsToRun = modelOverrides
	}

	// Reject duplicate model IDs early
	if len(modelsToRun) > 1 {
		seen := make(map[string]bool, len(modelsToRun))
		for _, m := range modelsToRun {
			if seen[m] {
				return nil, recordPreModelRunAbort(duplicateModelError(fmt.Errorf("duplicate --model value: %q (each model must be unique)", m)), sp, spec)
			}
			seen[m] = true
		}
	}

	multiModel := len(modelsToRun) > 1
	selectionEvalName := runSelectionEvalName(spec.Name, sp.skillName)

	// Run evaluation for each model, collecting results
	var allResults []modelResult
	var lastErr error

	for modelIndex, modelID := range modelsToRun {
		// Override spec model for this iteration
		spec.Config.ModelID = modelID
		partialPath, err := allocatePartialOutcomePath(spec)
		if err != nil {
			abort := newRunAbortError(err, selectionEvalName, modelID, modelsToRun[modelIndex+1:])
			recordRunAbort(abort)
			return allResults, errors.Join(lastErr, abort)
		}

		outcome, err := runSingleModelWithPartialPath(cmd, spec, specPath, defaultSkills, partialPath)
		if err != nil {
			var finalizedErr *finalizedOutcomeError
			if errors.As(err, &finalizedErr) && outcome != nil {
				result := modelResult{
					modelID:             modelID,
					outcome:             outcome,
					partialPath:         partialPath,
					requestedModelCount: len(modelsToRun),
				}
				allResults = append(allResults, result)
				collectReportOutcome(result)
				remaining := modelsToRun[modelIndex+1:]
				abort := newRunAbortError(err, selectionEvalName, modelID, remaining)
				abort.currentFinalized = true
				recordRunAbort(abort)
				return allResults, errors.Join(lastErr, abort)
			}
			if completedBenchmarkError(err) {
				// Completed failures retain artifacts and don't stop other models.
				result := modelResult{
					modelID:             modelID,
					outcome:             outcome,
					partialPath:         partialPath,
					requestedModelCount: len(modelsToRun),
				}
				allResults = append(allResults, result)
				collectReportOutcome(result)
				lastErr = errors.Join(lastErr, err)
				continue
			}
			abort := newRunAbortError(err, selectionEvalName, modelID, modelsToRun[modelIndex+1:])
			recordRunAbort(abort)
			return allResults, errors.Join(lastErr, abort)
		}
		if outcome == nil {
			abort := newRunAbortError(errors.New("benchmark returned no finalized outcome"),
				selectionEvalName, modelID, modelsToRun[modelIndex+1:])
			recordRunAbort(abort)
			return allResults, errors.Join(lastErr, abort)
		}
		result := modelResult{
			modelID:             modelID,
			outcome:             outcome,
			partialPath:         partialPath,
			requestedModelCount: len(modelsToRun),
		}
		allResults = append(allResults, result)
		collectReportOutcome(result)
	}

	// Print comparison table when multiple models were evaluated
	if multiModel && len(allResults) > 0 {
		printModelComparison(allResults)
	}

	// Compute and print heuristic recommendation for multi-model runs
	if multiModel && recommendFlag && len(allResults) > 0 {
		rec := computeAndPrintRecommendation(allResults)
		if rec != nil {
			for i := range allResults {
				if allResults[i].outcome != nil {
					if allResults[i].outcome.Metadata == nil {
						allResults[i].outcome.Metadata = make(map[string]any)
					}
					allResults[i].outcome.Metadata["recommendation"] = rec
				}
			}
		}
	}

	// Save per-model results when --output is specified with multiple models
	// Note: For multi-skill runs, this is skipped because outputPath is cleared
	// and per-skill output happens in the multi-skill loop instead
	if outputPath != "" && multiModel {
		ext := filepath.Ext(outputPath)
		base := strings.TrimSuffix(outputPath, ext)
		for _, mr := range allResults {
			// Use buildOutputPath for consistency (multiSkill=false for single-skill context)
			perModelPath := buildOutputPath(base, ext, "", mr.modelID, false, true)
			if err := saveRunOutcome(mr.outcome, perModelPath); err != nil {
				abort := newRunAbortError(resultWriteError(fmt.Errorf("failed to save output for model %s: %w", mr.modelID, err)),
					selectionEvalName, mr.modelID, nil)
				abort.currentFinalized = true
				recordRunAbort(abort)
				return allResults, errors.Join(lastErr, abort)
			}
			fmt.Printf("Results saved to: %s\n", perModelPath)
		}
	}

	return allResults, lastErr
}

func newRunAbortError(err error, evalName, modelID string, remainingModels []string) *runAbortError {
	remaining := make([]string, 0, len(remainingModels))
	for _, model := range remainingModels {
		remaining = append(remaining, fmt.Sprintf("%s / model=%s", evalName, model))
	}
	return &runAbortError{
		err:                 err,
		evalName:            evalName,
		modelID:             modelID,
		remainingSelections: remaining,
	}
}

func runSelectionEvalName(evalName, skillName string) string {
	if skillName == "" || skillName == evalName {
		return cmp.Or(evalName, skillName)
	}
	if evalName == "" {
		return skillName
	}
	return fmt.Sprintf("%s (%s)", skillName, evalName)
}

func addRemainingSpecSelections(specs []skillSpecPath) {
	if invocationReportAbort == nil {
		return
	}
	for _, sp := range specs {
		evalName := cmp.Or(sp.skillName, sp.evalSpecPath)
		if evalName == "" {
			evalName = sp.evalSpecPath
		}
		modelsForSpec := slices.Clone(modelOverrides)
		if len(modelsForSpec) == 0 {
			invocationReportAbort.remainingSelections = append(invocationReportAbort.remainingSelections, evalName)
			continue
		}
		for _, model := range modelsForSpec {
			invocationReportAbort.remainingSelections = append(invocationReportAbort.remainingSelections,
				fmt.Sprintf("%s / model=%s", evalName, model))
		}
	}
}

func shutdownSharedClientAfterRun(parent context.Context) error {
	if parent == nil {
		parent = context.Background()
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), runSharedClientShutdownTimeout)
	stopCancellation := context.AfterFunc(parent, cancel)
	defer func() {
		stopCancellation()
		cancel()
	}()
	if parent.Err() != nil {
		cancel()
	}
	err := shutdownSharedClientForRun(shutdownCtx)
	if err == nil {
		err = shutdownCtx.Err()
	}
	return errors.Join(parent.Err(), err)
}

// runSingleModel executes a benchmark for one model and returns the outcome.
// It prints the per-model summary and saves output for single-model runs.
func runSingleModel(cmd *cobra.Command, spec *models.EvalSpec, specPath string, defaultSkills []string) (*models.EvaluationOutcome, error) {
	partialPath, err := allocatePartialOutcomePath(spec)
	if err != nil {
		return nil, err
	}
	return runSingleModelWithPartialPath(cmd, spec, specPath, defaultSkills, partialPath)
}

func runSingleModelWithPartialPath(cmd *cobra.Command, spec *models.EvalSpec, specPath string, defaultSkills []string, partialPath string) (*models.EvaluationOutcome, error) {
	// Get spec directory for resolving relative paths
	specDir := filepath.Dir(specPath)
	if !filepath.IsAbs(specDir) {
		absSpecDir, err := filepath.Abs(specDir)
		if err == nil {
			specDir = absSpecDir
		}
	}

	// Resolve fixture/context dir relative to spec file if not absolute
	fixtureDir := resolveRunFixtureDir(specDir)
	if err := workspaceRootOverlapsFixture(resolvedWorkspaceRoot, fixtureDir); err != nil {
		return nil, err
	}

	if spec.Config.EngineType == "harbor" {
		return runHarborModel(cmd, spec, specPath, defaultSkills)
	}
	if len(spec.Config.SkillPaths) == 0 && (spec.Scenario == "" || strings.TrimSpace(spec.SkillName) != "") {
		// ie, the user hasn't configured skill paths explicitly
		spec.Config.SkillPaths = append(spec.Config.SkillPaths, defaultSkills...)
	}

	// Create config with both directories
	cfg := config.NewEvalConfig(spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(fixtureDir),
		config.WithVerbose(verbose),
		config.WithOutputPath(outputPath),
		config.WithTranscriptDir(transcriptDir),
		config.WithWorkspaceRoot(resolvedWorkspaceRoot),
	)

	// Setup cache if enabled
	var resultCache *cache.Cache
	useCaching := enableCache && !disableCache
	if useCaching && spec.Scenario != "" {
		fmt.Println("Note: Scenario caching disabled because external workflow dependencies are not fully fingerprinted; each task executes again.")
		useCaching = false
	}

	if useCaching && cache.HasNonDeterministicGraders(spec) {
		if verbose {
			fmt.Println("Note: Caching disabled due to non-deterministic graders (behavior, prompt)")
		}
		useCaching = false
	}

	if useCaching {
		absCacheDir, err := filepath.Abs(runCacheDir)
		if err != nil {
			return nil, fmt.Errorf("resolving cache directory: %w", err)
		}
		resultCache = cache.New(absCacheDir)
		if verbose {
			fmt.Printf("Cache enabled: %s\n", absCacheDir)
		}
	}

	// Use signal cancellation so Ctrl+C stops setup hooks and the long-running work.
	var ctx context.Context
	var stop context.CancelFunc
	if cmd != nil {
		ctx, stop = signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	} else {
		ctx, stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	}
	defer stop()
	// before_run may generate task inputs, so it runs before tasks are loaded
	// for MCP admission and before the engine starts. The runner consumes this
	// setup instead of running before_run again; after_run runs once on every exit.
	setup, err := orchestration.StartRunSetup(ctx, cfg, verbose)
	if err != nil {
		return nil, fmt.Errorf("benchmark failed: %w", err)
	}
	defer setup.Teardown(ctx)

	// Admit MCP mocks before the engine starts, against the tasks this run
	// selects; RunBenchmark repeats the same check. An interrupt during setup or
	// admission stops here, before any engine is created.
	triggerSpec, triggerErr := trigger.Discover(specDir)
	if triggerErr != nil {
		triggerErr = fmt.Errorf("loading trigger tests: %w", triggerErr)
	}
	triggerErr = errors.Join(triggerErr, validateTriggerSpecWorkspacePlacement(
		triggerSpec,
		resolvedWorkspaceRoot,
		fixtureDir,
		specDir,
		spec,
	))
	usesEvalMCP := triggerErr != nil || trigger.UsesEvalMCP(triggerSpec, spec.Config.EngineType)
	if spec.Config.WorkspaceCapture == "none" && len(snapshotFiles) > 0 {
		return nil, runOptionError(fmt.Errorf("workspace_capture none cannot be used with --snapshot-file"))
	}
	admissionErr := orchestration.AdmitEvalMCPMocksForPhases(cfg, taskFilters, tagFilters, usesEvalMCP, skipGradersFlag)
	if err := errors.Join(triggerErr, admissionErr); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("benchmark failed: %w", err)
	}

	// Create engine based on spec
	engine, err := newRunEngine(spec.Config)
	if err != nil {
		return nil, err
	}
	configureEngineWorkspaceRoot(engine, cfg.WorkspaceRoot())
	if keepWorkspace {
		if wk, ok := engine.(execution.WorkspaceKeeper); ok {
			wk.SetKeepWorkspace(true)
		}

	}
	// The signal handler is already installed, so initialization must observe it.
	if err := engine.Initialize(ctx); err != nil {
		return nil, fmt.Errorf("failed to initialize agent: %w", err)
	}
	engineShutdown := false
	var engineShutdownErr error
	shutdownEngine := func() error {
		if engineShutdown {
			return engineShutdownErr
		}
		engineShutdown = true
		engineShutdownErr = shutdownRunEngine(ctx, engine)
		if engineShutdownErr != nil {
			slog.Warn("engine shutdown failed", "error", engineShutdownErr)
		}
		return engineShutdownErr
	}
	defer func() {
		_ = shutdownEngine()
	}()

	// Create runner with optional task filters and cache
	runnerOpts := []orchestration.RunnerOption{
		orchestration.WithTaskFilters(taskFilters...),
		orchestration.WithTagFilters(tagFilters...),
		orchestration.WithSupplementalEvalMCP(usesEvalMCP),
	}
	if partialPath != "" {
		runnerOpts = append(runnerOpts, orchestration.WithPartialOutcomeWriter(func(outcome *models.EvaluationOutcome) error {
			return resultWriteError(saveRunOutcome(outcome, partialPath))
		}))
	}
	if resultCache != nil {
		resultCache.ExcludeRunOutputs(runOutputCacheExclusions()...)
		runnerOpts = append(runnerOpts, orchestration.WithCache(resultCache))
	}
	if updateSnapshots {
		runnerOpts = append(runnerOpts, orchestration.WithUpdateSnapshots(true))
	}
	if skipGradersFlag {
		runnerOpts = append(runnerOpts, orchestration.WithSkipGraders())
	}
	if runTelemetry != nil && runTelemetry.Enabled() {
		runnerOpts = append(runnerOpts, orchestration.WithTelemetry(runTelemetry))
	}
	if snapshotDir != "" {
		writer := snapshot.NewWriter(snapshotDir)
		runnerOpts = append(runnerOpts, orchestration.WithSnapshotWriter(writer))
		runnerOpts = append(runnerOpts, orchestration.WithWazaVersion(version))
		if len(snapshotFiles) > 0 {
			runnerOpts = append(runnerOpts, orchestration.WithWorkspaceEvidence(snapshotFiles, snapshotEvaluatorOnly,
				snapshot.WorkspaceLimits{MaxFileBytes: snapshotMaxFileBytes, MaxTotalBytes: snapshotMaxTotalBytes}))
		}
		if len(snapshotEnvAllow) > 0 {
			runnerOpts = append(runnerOpts, orchestration.WithSnapshotEnvAllow(snapshotEnvAllow))
		}
		if snapshotRedactPath != "" {
			policy, perr := snapshot.LoadPolicy(snapshotRedactPath)
			if perr != nil {
				return nil, fmt.Errorf("load redaction policy: %w", perr)
			}
			runnerOpts = append(runnerOpts, orchestration.WithRedactionPolicy(policy))
		}
	}
	runnerOpts = append(runnerOpts, orchestration.WithRunSetup(setup))
	runner := newBenchmarkRunner(cfg, engine, runnerOpts...)

	// Setup session logger if enabled
	var sessLogger session.Logger = session.NopLogger{}
	var logFailures sessionLogFailures
	if sessionLog {
		logDir := sessionDir
		if logDir == "" {
			logDir = "."
		}
		logPath := session.DefaultLogPath(logDir)
		jl, err := newSessionLogger(logPath)
		if err != nil {
			return nil, fmt.Errorf("creating session logger: %w", err)
		}
		var stderr io.Writer = os.Stderr
		if cmd != nil {
			stderr = cmd.ErrOrStderr()
		}
		// Session logging is a diagnostic sidecar, so failures warn without changing the benchmark result or exit status.
		defer func() {
			logFailures.recordCloseError(jl.Close())
			if summary := logFailures.summary(); summary != "" {
				_, _ = fmt.Fprintf(stderr, "Warning: session log %s is incomplete: %s\n", logPath, summary)
			}
		}()
		sessLogger = jl
		if verbose {
			fmt.Printf("Session log: %s\n", logPath)
		}
	}

	// Wire session logger as a progress listener
	runner.OnProgress(func(event orchestration.ProgressEvent) {
		var ev session.Event
		switch event.EventType {
		case orchestration.EventBenchmarkStart:
			ev = session.NewEvent(session.EventSessionStart,
				session.SessionStartData(specPath, spec.Config.ModelID, spec.Config.EngineType, event.TotalTests))
		case orchestration.EventTestStart:
			ev = session.NewEvent(session.EventTaskStart,
				session.TaskStartData(event.TestName, event.TestNum, event.TotalTests))
		case orchestration.EventRunComplete:
			ev = session.NewEvent(session.EventRunComplete, map[string]any{
				"task_name":      event.TestName,
				"run_number":     event.RunNum,
				"status":         string(event.Status),
				"session_digest": event.Details["session_digest"],
			})
		case orchestration.EventTestComplete:
			score, _ := event.Details["score"].(float64)
			durationMs, _ := event.Details["duration_ms"].(int64)
			ev = session.NewEvent(session.EventTaskComplete,
				session.TaskCompleteData(event.TestName, string(event.Status), score, durationMs))
		case orchestration.EventGraderResult:
			grader, _ := event.Details["grader"].(string)
			graderType, _ := event.Details["grader_type"].(string)
			passed, _ := event.Details["passed"].(bool)
			score, _ := event.Details["score"].(float64)
			feedback, _ := event.Details["feedback"].(string)
			ev = session.NewEvent(session.EventGraderResult,
				session.GraderResultData(grader, graderType, passed, score, feedback))
		default:
			return
		}
		logFailures.recordLogError(sessLogger.Log(ev))
	})

	// Add progress listener
	if verbose {
		runner.OnProgress(verboseProgressListener)
	} else {
		runner.OnProgress(simpleProgressListener)
	}

	fmt.Printf("Running benchmark: %s\n", spec.Name)
	if spec.Scenario != "" {
		fmt.Printf("Scenario: %s\n", spec.Scenario)
	}
	if strings.TrimSpace(spec.SkillName) != "" || spec.Scenario == "" {
		fmt.Printf("Skill: %s\n", spec.SkillName)
	}
	fmt.Printf("Engine: %s\n", spec.Config.EngineType)
	fmt.Printf("Model: %s\n", spec.Config.ModelID)
	if spec.Config.JudgeModel != "" {
		fmt.Printf("Judge Model: %s\n", spec.Config.JudgeModel)
	}
	if spec.Config.Concurrent {
		w := spec.Config.Workers
		if w <= 0 {
			fmt.Printf("Parallel: workers=auto\n")
		} else {
			fmt.Printf("Parallel: %d workers requested\n", w)
		}
	}

	if verbose && spec.Config.AllSkillsDisabled() {
		fmt.Printf("Skills: disabled (all skills disabled)\n")
	} else if verbose && len(spec.Config.SkillPaths) > 0 {
		fmt.Printf("Skill Directories:\n")
		resolvedPaths := utils.ResolvePaths(spec.Config.FilteredSkillPaths(), specDir)
		for _, path := range resolvedPaths {
			fmt.Printf("  - %s\n", path)
		}
	}
	printAgentDirectories(verbose, spec, specDir)

	fmt.Println()

	outcome, err := runner.RunBenchmark(ctx)
	if err != nil {
		if outcome != nil && spec.Baseline {
			shutdownErr := shutdownEngine()
			execution.UpdateOutcomeUsage(outcome, engine)
			orchestration.RefreshSkillImpactEfficiency(outcome)
			return outcome, composeBaselineRunError(ctx, outcome, err, shutdownErr, runnerOperationalCause(runner), spec.Config.ModelID)
		}
		return outcome, fmt.Errorf("benchmark failed: %w", err)
	}

	// Log task completion and session summary from outcome data
	if sessionLog {
		d := outcome.Digest
		ev := session.NewEvent(session.EventSessionEnd,
			session.SessionCompleteData(d.TotalTests, d.Succeeded, d.Failed, d.Errors, d.DurationMs))
		logFailures.recordLogError(sessLogger.Log(ev))
	}

	var triggerResults []models.TriggerResult
	ctx, supplementalUsage := execution.NewUsageScope(ctx)

	// Run the trigger spec admitted before engine startup, outside task caching.
	if triggerSpec != nil {
		var tm *models.TriggerMetrics
		if triggerResults, tm, err = runTriggerPhase(
			ctx, triggerSpec, spec.Config.EngineType, engine, cfg, fixtureDir, verbose,
		); err != nil {
			return outcome, fmt.Errorf("trigger tests failed: %w", err)
		}
		if tm != nil {
			outcome.TriggerMetrics = tm
			outcome.TriggerResults = triggerResults
			for _, m := range spec.Metrics {
				if m.Identifier == "trigger_accuracy" {
					outcome.Measures[m.Identifier] = models.MeasureResult{
						Identifier: m.Identifier,
						Value:      tm.Accuracy,
						Threshold:  m.Threshold,
						Passed:     m.Threshold <= 0 || tm.Accuracy >= m.Threshold,
						Weight:     m.Weight,
					}
					break
				}
			}
		}
	}

	if suggestFlag {
		report, err := generateEvalAnalysis(ctx, engine, spec, specPath, outcome, triggerResults)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "error generating suggestions: %v\n", err) //nolint:errcheck // best-effort warning on stderr; a failed write is not actionable
		} else if report != "" {
			if outcome.Metadata == nil {
				outcome.Metadata = make(map[string]any)
			}
			outcome.Metadata["suggestion_report"] = report
		}
	}

	// shut down the engine and update outcome with final usage data
	if err := shutdownEngine(); err != nil {
		return outcome, &finalizedOutcomeError{err: fmt.Errorf("shutting down engine: %w", err)}
	}
	if err := ctx.Err(); err != nil {
		return outcome, &finalizedOutcomeError{err: err}
	}
	if outcome.EvaluationUsage != nil {
		outcome.EvaluationUsage.Sessions = append(outcome.EvaluationUsage.Sessions, supplementalUsage.Snapshot().Sessions...)
	}
	execution.UpdateOutcomeUsage(outcome, engine)
	orchestration.RefreshSkillImpactEfficiency(outcome)

	return finishRunOutcome(cmd, spec, outcome, runnerOperationalCause(runner))
}

func printAgentDirectories(verbose bool, spec *models.EvalSpec, specDir string) {
	if !verbose || len(spec.Config.AgentPaths) == 0 {
		return
	}
	fmt.Printf("Agent Directories:\n")
	for _, path := range utils.ResolvePaths(spec.Config.AgentPaths, specDir) {
		fmt.Printf("  - %s\n", path)
	}
}

func validateTriggerSpecWorkspacePlacement(
	triggerSpec *trigger.TestSpec,
	workspaceRoot, fixtureDir, specDir string,
	spec *models.EvalSpec,
) error {
	if triggerSpec == nil {
		return nil
	}
	return orchestration.ValidateTriggerWorkspacePlacements(
		workspaceRoot,
		fixtureDir,
		specDir,
		spec,
	)
}

// runTriggerPhase executes supplemental trigger prompts after task completion.
// Real-engine execution first rechecks fixture placement because after_run hooks
// may have retargeted paths used to materialize retained task workspaces.
func runTriggerPhase(
	ctx context.Context,
	spec *trigger.TestSpec,
	engineType string,
	engine execution.AgentEngine,
	cfg *config.EvalConfig,
	fixtureDir string,
	verbose bool,
) ([]models.TriggerResult, *models.TriggerMetrics, error) {
	if err := orchestration.ValidateTriggerWorkspacePlacements(
		cfg.WorkspaceRoot(),
		fixtureDir,
		cfg.SpecDir(),
		cfg.Spec(),
	); err != nil {
		return nil, nil, err
	}
	if engineType == "mock" {
		results := make([]models.TriggerResult, 0, len(spec.ShouldTriggerPrompts)+len(spec.ShouldNotTriggerPrompts))
		for _, prompt := range spec.ShouldTriggerPrompts {
			results = append(results, models.TriggerResult{
				Prompt:        prompt.Prompt,
				Confidence:    prompt.Confidence,
				ShouldTrigger: true,
				DidTrigger:    true,
			})
		}
		for _, prompt := range spec.ShouldNotTriggerPrompts {
			results = append(results, models.TriggerResult{
				Prompt:        prompt.Prompt,
				Confidence:    prompt.Confidence,
				ShouldTrigger: false,
				DidTrigger:    false,
			})
		}
		return results, models.ComputeTriggerMetrics(results), nil
	}
	runner := trigger.NewRunner(spec, engine, cfg, os.Stdout)
	runner.SetPlacementValidator(func() error {
		return orchestration.ValidateTriggerWorkspacePlacements(
			cfg.WorkspaceRoot(),
			fixtureDir,
			cfg.SpecDir(),
			cfg.Spec(),
		)
	})
	if verbose {
		fmt.Println("Running trigger tests...")
	}
	return runner.RunDetailed(ctx)
}

func composeBaselineRunError(ctx context.Context, outcome *models.EvaluationOutcome, runErr, shutdownErr, operationalCause error, modelID string) error {
	_, completedBaseline := errors.AsType[*orchestration.BaselineExecutionError](runErr)
	baselineCompleted := completedBaseline && ctx.Err() == nil && shutdownErr == nil
	var benchmarkErr error
	if baselineCompleted {
		benchmarkErr = &BenchmarkError{
			Message: fmt.Sprintf("baseline benchmark completed: %d failed and %d error(s)",
				outcome.Digest.Failed, outcome.Digest.Errors),
			Cause: errors.Join(runErr, operationalCause),
		}
	} else {
		benchmarkErr = fmt.Errorf("benchmark failed: %w", runErr)
	}
	if shutdownErr != nil {
		benchmarkErr = errors.Join(benchmarkErr, fmt.Errorf("shutting down engine: %w", shutdownErr))
	}

	if outputPath == "" {
		return benchmarkErr
	}
	resultPath := outputPath
	if len(modelOverrides) > 1 {
		ext := filepath.Ext(outputPath)
		resultPath = buildOutputPath(strings.TrimSuffix(outputPath, ext), ext, "", modelID, false, true)
	}
	if saveErr := saveRunOutcome(outcome, resultPath); saveErr != nil {
		saveFailure := resultWriteError(fmt.Errorf("failed to save output: %w", saveErr))
		if baselineCompleted {
			return &finalizedOutcomeError{err: errors.Join(benchmarkErr, saveFailure)}
		}
		return errors.Join(benchmarkErr, saveFailure)
	}
	fmt.Printf("\nResults saved to: %s\n", resultPath)
	return benchmarkErr
}

func runnerOperationalCause(runner any) error {
	recorder, ok := runner.(interface{ OperationalCause() error })
	if !ok {
		return nil
	}
	return recorder.OperationalCause()
}

func finishRunOutcome(cmd *cobra.Command, spec *models.EvalSpec, outcome *models.EvaluationOutcome, causes ...error) (*models.EvaluationOutcome, error) {
	// Print results based on format
	switch format {
	case "github-comment":
		fmt.Print(FormatGitHubComment(outcome))
	case "default":
		var output io.Writer = os.Stdout
		if cmd != nil {
			output = cmd.OutOrStdout()
		}
		if err := printSummary(output, outcome); err != nil {
			return outcome, &finalizedOutcomeError{err: fmt.Errorf("printing benchmark summary: %w", err)}
		}
		printSnapshotUpdateSummary(outcome)
		if interpret {
			fmt.Println()
			fmt.Print(reporting.FormatSummaryReport(outcome))
		}
		if report, ok := outcome.Metadata["suggestion_report"].(string); ok && report != "" {
			fmt.Println()
			displaySuggestionReport(cmd.OutOrStdout(), spec.Config.ModelID, report)
		}
	default:
		return nil, validateOutputFormat()
	}

	// Save output for single-model runs (multi-model saves are handled by the caller)
	if outputPath != "" && len(modelOverrides) <= 1 {
		if err := saveRunOutcome(outcome, outputPath); err != nil {
			return outcome, &finalizedOutcomeError{err: resultWriteError(fmt.Errorf("failed to save output: %w", err))}
		}
		fmt.Printf("\nResults saved to: %s\n", outputPath)
	}

	// Operational errors take precedence over validation and baseline impact.
	if outcome.Digest.Errors > 0 {
		return outcome, benchmarkErrorWithDetails("benchmark completed", outcome, errors.Join(causes...))
	}
	if outcome.IsBaseline && outcome.BaselineOutcome.Digest.Errors > 0 {
		return outcome, benchmarkErrorWithDetails("baseline benchmark completed", outcome.BaselineOutcome, errors.Join(causes...))
	}

	// Return test failure as error so caller can decide how to handle it
	// In baseline mode, exit code is based on skill impact (0=improvement, 1=regression/neutral).
	// Pairwise judgments decide impact because the baseline pass cannot apply relative graders.
	if outcome.IsBaseline {
		impact := models.BaselineImpact(outcome, outcome.BaselineOutcome)
		if impact.Pairwise {
			if impact.Score <= 0 {
				return outcome, &TestFailureError{
					Message: fmt.Sprintf("baseline comparison: pairwise judgments show negative/neutral impact (%d skill wins, %d ties, %d baseline wins, %d position-inconsistent)",
						impact.SkillWins, impact.Ties, impact.BaselineWins, impact.Inconsistent),
				}
			}
			return outcome, nil
		}

		withPassRate := outcome.Digest.SuccessRate
		withoutPassRate := outcome.BaselineOutcome.Digest.SuccessRate

		if withPassRate <= withoutPassRate {
			// Skills hurt or neutral → exit 1
			return outcome, &TestFailureError{
				Message: fmt.Sprintf("baseline comparison: skills have negative/neutral impact (%.1f%% vs %.1f%%)",
					withPassRate*100, withoutPassRate*100),
			}
		}
		// Skills improved → exit 0
		return outcome, nil
	}

	// Normal mode: fail if tests failed or errors occurred
	var failures []string
	if outcome.Digest.Failed > 0 || outcome.Digest.Errors > 0 {
		failures = append(failures, fmt.Sprintf("%d failed and %d error(s)", outcome.Digest.Failed, outcome.Digest.Errors))
	}
	if m, ok := outcome.Measures["trigger_accuracy"]; ok && !m.Passed {
		failures = append(failures, fmt.Sprintf("trigger accuracy %.1f%% below threshold %.1f%%", m.Value*100, m.Threshold*100))
	}
	if len(failures) > 0 {
		return outcome, &TestFailureError{
			Message: fmt.Sprintf("benchmark completed: %s", strings.Join(failures, "; ")),
		}
	}

	return outcome, nil
}

func benchmarkErrorWithDetails(label string, outcome *models.EvaluationOutcome, causes ...error) *BenchmarkError {
	var message strings.Builder
	fmt.Fprintf(&message, "%s: %d failed and %d error(s)", label, outcome.Digest.Failed, outcome.Digest.Errors)
	for _, task := range outcome.TestOutcomes {
		for _, run := range task.Runs {
			if run.Status == models.StatusError && run.ErrorMsg != "" {
				fmt.Fprintf(&message, "\n  %s (run %d): %s", task.DisplayName, run.RunNumber, run.ErrorMsg)
			}
			appendCheckpointErrors(&message, task.DisplayName, run)
		}
	}
	return &BenchmarkError{Message: message.String(), Cause: errors.Join(causes...)}
}

func appendCheckpointErrors(message *strings.Builder, taskName string, run models.RunResult) {
	for _, checkpoint := range run.Checkpoints {
		if checkpoint.Status != models.StatusError {
			continue
		}
		for _, result := range checkpoint.Validations {
			if result.Feedback == "" || strings.Contains(run.ErrorMsg, result.Feedback) {
				continue
			}
			fmt.Fprintf(message, "\n  %s (run %d, checkpoint %d): %s",
				taskName, run.RunNumber, checkpoint.AfterTurn, result.Feedback)
		}
	}
}

// printModelComparison renders a comparison table for multi-model runs.
func printModelComparison(results []modelResult) {
	results = slices.Clone(results)
	slices.SortFunc(results, func(a, b modelResult) int {
		return cmp.Compare(a.modelID, b.modelID)
	})

	fmt.Println()
	fmt.Println("═" + strings.Repeat("═", 95))
	fmt.Println(" MODEL COMPARISON")
	fmt.Println("═" + strings.Repeat("═", 95))
	fmt.Println()
	fmt.Printf("%-20s %-8s %-10s %-12s %-8s %-14s %s\n", "Model", "Score", "Pass Rate", "Duration", "Turns", "Total Tokens", "Premium Reqs")
	fmt.Println("─" + strings.Repeat("─", 95))

	for _, mr := range results {
		score := 0.0
		passRate := 0.0
		durationMs := int64(0)
		premReqs := ""
		totalTokens := ""
		turns := ""
		if mr.outcome != nil {
			score = mr.outcome.Digest.EffectiveScore()
			passRate = mr.outcome.Digest.SuccessRate * 100
			durationMs = mr.outcome.Digest.DurationMs
			if mr.outcome.Digest.Usage != nil && !mr.outcome.Digest.Usage.IsZero() {
				printer := message.NewPrinter(language.English)
				totalTokens = printer.Sprint(mr.outcome.Digest.Usage.InputTokens + mr.outcome.Digest.Usage.OutputTokens)
				if mr.outcome.Digest.Usage.PremiumRequests > 0 {
					premReqs = formatRequestCount(mr.outcome.Digest.Usage.PremiumRequests)
				}
				if mr.outcome.Digest.Usage.Turns > 0 {
					turns = printer.Sprint(mr.outcome.Digest.Usage.Turns)
				}
			}
		}
		duration := time.Duration(durationMs) * time.Millisecond
		passStr := fmt.Sprintf("%.1f%%", passRate)
		fmt.Printf("%-20s %-8.2f %-10s %-12v %-8s %-14s %s\n", mr.modelID, score, passStr, duration, turns, totalTokens, premReqs)
	}
	fmt.Println()
}

// sanitizePathSegment replaces characters that are invalid in filenames.
func sanitizePathSegment(name string) string {
	r := strings.NewReplacer("/", "-", "\\", "-", ":", "-", " ", "-")
	return r.Replace(name)
}

// buildOutputPath constructs the output file path based on multi-skill and multi-model context.
func buildOutputPath(base, ext, skillName, modelID string, multiSkill, multiModel bool) string {
	switch {
	case multiSkill && multiModel:
		return fmt.Sprintf("%s_%s_%s%s", base, sanitizePathSegment(skillName), sanitizePathSegment(modelID), ext)
	case multiSkill:
		return fmt.Sprintf("%s_%s%s", base, sanitizePathSegment(skillName), ext)
	case multiModel:
		return fmt.Sprintf("%s_%s%s", base, sanitizePathSegment(modelID), ext)
	default:
		return base + ext
	}
}

func verboseProgressListener(event orchestration.ProgressEvent) {
	switch event.EventType {
	case orchestration.EventBenchmarkStart:
		fmt.Printf("Starting benchmark with %d test(s)...\n\n", event.TotalTests)
	case orchestration.EventTestStart:
		fmt.Printf("[%d/%d] Running test: %s\n", event.TestNum, event.TotalTests, event.TestName)
	case orchestration.EventTestCached:
		fmt.Printf("[%d/%d] Test: %s [cached]\n\n", event.TestNum, event.TotalTests, event.TestName)
	case orchestration.EventRunStart:
		fmt.Printf("  Run %d/%d...", event.RunNum, event.TotalRuns)
	case orchestration.EventRunComplete:
		duration := time.Duration(event.DurationMs) * time.Millisecond
		fmt.Printf(" %s (%v)\n", event.Status, duration)
		if keepWorkspace {
			if wsDir, ok := event.Details["workspace_dir"].(string); ok && wsDir != "" {
				fmt.Printf("  Workspace: %s\n", wsDir)
			}
		}
	case orchestration.EventTestComplete:
		fmt.Printf("  Test %s: %s\n\n", event.TestName, event.Status)
	case orchestration.EventBenchmarkComplete:
		duration := time.Duration(event.DurationMs) * time.Millisecond
		fmt.Printf("Benchmark completed in %v\n\n", duration)
	case orchestration.EventAgentPrompt:
		if msg, ok := event.Details["message"].(string); ok {
			fmt.Printf("  [PROMPT] %s\n", msg)
		}
	case orchestration.EventAgentResponse:
		if output, ok := event.Details["output"].(string); ok && output != "" {
			fmt.Printf("  [RESPONSE] %s\n", truncate(output, 200))
		}
		if tc, ok := event.Details["tool_calls"].(int); ok && tc > 0 {
			fmt.Printf("  [TOOLS] %d tool call(s)\n", tc)
		}
		if e, ok := event.Details["error"].(string); ok && e != "" {
			fmt.Printf("  [ERROR] %s\n", e)
		}
	case orchestration.EventGraderResult:
		name := fmt.Sprintf("%v", event.Details["grader"])
		passed, ok := event.Details["passed"].(bool)
		if !ok {
			passed = false
		}
		score, ok := event.Details["score"].(float64)
		if !ok {
			score = 0
		}
		feedback := fmt.Sprintf("%v", event.Details["feedback"])
		icon := "✗"
		if passed {
			icon = "✓"
		}
		duration := time.Duration(event.DurationMs) * time.Millisecond
		fmt.Printf("  [GRADER] %s %s score=%.2f (%v)", icon, name, score, duration)
		if feedback != "" {
			fmt.Printf(" — %s", feedback)
		}
		fmt.Println()
	}
}

// truncate shortens s to maxLen characters, appending "..." if truncated.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// progressStatusSymbol returns the progress marker for a task outcome: a check
// mark only when the task passed, and a cross for every other status.
func progressStatusSymbol(status models.Status) string {
	if status != models.StatusPassed {
		return "✗"
	}
	return "✓"
}

func simpleProgressListener(event orchestration.ProgressEvent) {
	switch event.EventType {
	case orchestration.EventTestCached:
		fmt.Printf("%s [%d/%d] %s [cached]\n", progressStatusSymbol(event.Status), event.TestNum, event.TotalTests, event.TestName)
	case orchestration.EventTestComplete:
		fmt.Printf("%s [%d/%d] %s\n", progressStatusSymbol(event.Status), event.TestNum, event.TotalTests, event.TestName)
	}
}

func printSnapshotUpdateSummary(outcome *models.EvaluationOutcome) {
	if !updateSnapshots || outcome == nil {
		return
	}

	var rows []graders.SnapshotUpdate
	for _, testOutcome := range outcome.TestOutcomes {
		for _, run := range testOutcome.Runs {
			for _, gr := range run.Validations {
				if gr.Type != models.GraderKindDiff {
					continue
				}

				rawUpdates, ok := gr.Details["snapshot_updates"]
				if !ok {
					continue
				}

				parsed, err := parseSnapshotUpdates(rawUpdates)
				if err != nil {
					if verbose {
						fmt.Fprintf(os.Stderr, "warning: failed to parse snapshot_updates for grader %q: %v\n", gr.Name, err)
					}
					continue
				}
				rows = append(rows, parsed...)
			}
		}
	}

	if len(rows) == 0 {
		fmt.Println("Snapshot updates: none")
		fmt.Println()
		return
	}

	fmt.Println("Snapshot updates:")
	for _, row := range rows {
		switch row.Status {
		case graders.SnapshotUpdated:
			fmt.Printf("  %s - updated (%d lines changed)\n", row.Snapshot, row.LinesChanged)
		case graders.SnapshotCreated:
			fmt.Printf("  %s - created\n", row.Snapshot)
		case graders.SnapshotUnchanged:
			fmt.Printf("  %s - no changes\n", row.Snapshot)
		default:
			fmt.Printf("  %s - %s\n", row.Snapshot, row.Status)
		}
	}
	fmt.Println()
}

func parseSnapshotUpdates(raw any) ([]graders.SnapshotUpdate, error) {
	switch updates := raw.(type) {
	case []graders.SnapshotUpdate:
		return updates, nil
	case []*graders.SnapshotUpdate:
		parsed := make([]graders.SnapshotUpdate, 0, len(updates))
		for _, update := range updates {
			if update == nil {
				continue
			}
			parsed = append(parsed, *update)
		}
		return parsed, nil
	default:
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		var parsed []graders.SnapshotUpdate
		if err := json.Unmarshal(data, &parsed); err != nil {
			return nil, err
		}
		return parsed, nil
	}
}

// formatPassCurve renders a pass curve, e.g. "pass^1=83%  pass^2=71%  pass^3=62%".
func formatPassCurve(prefix string, curve []float64) string {
	parts := make([]string, len(curve))
	for i, v := range curve {
		parts[i] = fmt.Sprintf("%s%d=%.0f%%", prefix, i+1, v*100)
	}
	return strings.Join(parts, "  ")
}

// printRecordedStatistics prints only the suite statistics the artifact recorded.
func printRecordedStatistics(w *bytes.Buffer, s *models.StatisticalSummary) {
	if s == nil {
		return
	}
	if ci := s.SuccessRateCI; ci != nil {
		fmt.Fprintf(w, "Success CI95:   [%.1f%%, %.1f%%]\n", ci.Lower*100, ci.Upper*100)
	}
	if len(s.PassHatK) > 0 {
		fmt.Fprintf(w, "Reliability:    %s\n", formatPassCurve("pass^", s.PassHatK))
	}
	if len(s.PassAtK) > 0 {
		fmt.Fprintf(w, "Any-pass:       %s\n", formatPassCurve("pass@", s.PassAtK))
	}
}

// spreadText formats a score spread for display; an unavailable spread
// (weighted scores that cannot be recomputed) prints n/a rather than a
// persisted unweighted value.
func spreadText(s models.ScoreSpread, ok bool, stdDevFormat string) (minScore, maxScore, stdDev string) {
	if !ok {
		return "n/a", "n/a", "n/a"
	}
	return fmt.Sprintf("%.2f", s.Min), fmt.Sprintf("%.2f", s.Max), fmt.Sprintf(stdDevFormat, s.StdDev)
}

func printGroupSummary(w *bytes.Buffer, outcome *models.EvaluationOutcome) {
	groups := outcome.Digest.Groups
	if len(groups) == 0 {
		return
	}
	scores := outcome.EffectiveGroupScores()
	fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
	fmt.Fprintln(w, " RESULTS BY GROUP")
	fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
	for _, g := range groups {
		pct := 0.0
		if g.Total > 0 {
			pct = float64(g.Passed) / float64(g.Total) * 100
		}
		avg := "n/a"
		if score, ok := scores[g.Name]; ok {
			avg = fmt.Sprintf("%.2f", score)
		}
		fmt.Fprintf(w, "  %-20s %d/%d passed (%.0f%%)  avg: %s\n", g.Name+":", g.Passed, g.Total, pct, avg)
	}
	fmt.Fprintln(w)
}

func printSummary(output io.Writer, outcome *models.EvaluationOutcome) error {
	var summary bytes.Buffer
	w := &summary
	fmt.Fprintln(w, "="+strings.Repeat("=", 50))
	fmt.Fprintln(w, " BENCHMARK RESULTS")
	fmt.Fprintln(w, "="+strings.Repeat("=", 50))
	fmt.Fprintln(w)

	digest := outcome.Digest

	fmt.Fprintf(w, "Total Tests:    %d\n", digest.TotalTests)
	fmt.Fprintf(w, "Succeeded:      %d\n", digest.Succeeded)
	fmt.Fprintf(w, "Failed:         %d\n", digest.Failed)
	fmt.Fprintf(w, "Errors:         %d\n", digest.Errors)
	fmt.Fprintf(w, "Success Rate:   %.1f%%\n", digest.SuccessRate*100)
	fmt.Fprintf(w, "Aggregate Score: %.2f\n", digest.EffectiveScore())
	spread, spreadOK := outcome.EffectiveScoreSpread()
	minScore, maxScore, stdDev := spreadText(spread, spreadOK, "%.4f")
	fmt.Fprintf(w, "Min Score:      %s\n", minScore)
	fmt.Fprintf(w, "Max Score:      %s\n", maxScore)
	fmt.Fprintf(w, "Std Dev:        %s\n", stdDev)
	printRecordedStatistics(w, digest.Statistics)

	duration := time.Duration(digest.DurationMs) * time.Millisecond
	fmt.Fprintf(w, "Duration:       %v\n", duration)
	fmt.Fprintln(w)

	printGroupSummary(w, outcome)

	// Per-task breakdown
	fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
	fmt.Fprintln(w, " PER-TASK BREAKDOWN")
	fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
	for _, to := range outcome.TestOutcomes {
		icon := "✓"
		if to.Status != models.StatusPassed {
			icon = "✗"
		}
		fmt.Fprintf(w, "  %s %s [%s]\n", icon, to.DisplayName, to.Status)
		if to.Stats != nil {
			passRate := fmt.Sprintf("%.1f%%", to.Stats.PassRate*100)
			if ci := to.Stats.PassRateCI; ci != nil {
				passRate += fmt.Sprintf(" [CI95 %.0f-%.0f%%]", ci.Lower*100, ci.Upper*100)
			}
			taskSpread, taskSpreadOK := to.EffectiveScoreSpread()
			taskMin, taskMax, taskStdDev := spreadText(taskSpread, taskSpreadOK, "%.4f")
			fmt.Fprintf(w, "      pass_rate=%s  avg=%.2f  min=%s  max=%s  stddev=%s  avg_dur=%dms\n",
				passRate, to.Stats.EffectiveScore(),
				taskMin, taskMax, taskStdDev, to.Stats.AvgDurationMs)
		}
	}
	fmt.Fprintln(w)

	// Show failed tests
	if digest.Failed > 0 || digest.Errors > 0 {
		fmt.Fprintln(w, "Failed Tests:")
		for _, to := range outcome.TestOutcomes {
			if to.Status != models.StatusPassed {
				fmt.Fprintf(w, "  - %s (%s)\n", to.DisplayName, to.Status)

				// Show validation failures
				if len(to.Runs) > 0 {
					for _, run := range to.Runs {
						for _, val := range run.Validations {
							if !val.Passed {
								fmt.Fprintf(w, "    • %s: %s\n", val.Name, val.Feedback)
							}
						}
					}
				}
			}
		}
		fmt.Fprintln(w)
	}
	printTriageHighlights(w, outcome)

	// Show flaky tasks
	var flakyTasks []models.TestOutcome
	for _, to := range outcome.TestOutcomes {
		if to.Stats != nil && to.Stats.Flaky {
			flakyTasks = append(flakyTasks, to)
		}
	}
	if len(flakyTasks) > 0 {
		fmt.Fprintln(w, "\u26a0 Flaky Tasks (inconsistent pass/fail across trials):")
		for _, to := range flakyTasks {
			taskSpread, taskSpreadOK := to.EffectiveScoreSpread()
			_, _, sigma := spreadText(taskSpread, taskSpreadOK, "%.2f")
			fmt.Fprintf(w, "  - %s  pass_rate=%.0f%%  flakiness=%.1f%%  score=%.2f\u00b1%s  CI95=[%.2f, %.2f]\n",
				to.DisplayName,
				to.Stats.PassRate*100,
				to.Stats.FlakinessPercent,
				to.Stats.EffectiveScore(),
				sigma,
				to.Stats.CI95Lo,
				to.Stats.CI95Hi,
			)
		}
		fmt.Fprintln(w)
	}

	// Show trigger accuracy if trigger tests were run
	if outcome.TriggerMetrics != nil {
		m := outcome.TriggerMetrics
		fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
		fmt.Fprintln(w, " TRIGGER ACCURACY")
		fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
		fmt.Fprintf(w, "  Accuracy:  %.1f%%\n", m.Accuracy*100)
		if m.Errors > 0 {
			fmt.Fprintf(w, "  Errors:    %d prompt(s) returned errors\n", m.Errors)
		}
		fmt.Fprintf(w, "  Precision: %.1f%%  Recall: %.1f%%  F1: %.1f%%\n", m.Precision*100, m.Recall*100, m.F1*100)
		fmt.Fprintf(w, "  TP: %d  FP: %d  FN: %d  TN: %d\n", m.TP, m.FP, m.FN, m.TN)
		fmt.Fprintln(w)
	}

	// Show usage summary if available
	printUsageSummary(w, digest.Usage)
	_, err := summary.WriteTo(output)
	return err
}

func printTriageHighlights(w io.Writer, outcome *models.EvaluationOutcome) {
	highlights := triageHighlights(outcome)
	if len(highlights) == 0 {
		return
	}

	_, _ = fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
	_, _ = fmt.Fprintln(w, " TRIAGE HIGHLIGHTS")
	_, _ = fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
	for _, line := range highlights {
		_, _ = fmt.Fprintf(w, "  - %s\n", line)
	}
	_, _ = fmt.Fprintln(w)
}

func triageHighlights(outcome *models.EvaluationOutcome) []string {
	if outcome == nil {
		return nil
	}

	var lines []string
	for _, to := range outcome.TestOutcomes {
		for _, run := range to.Runs {
			if run.FailureArtifacts == nil {
				continue
			}
			summary := strings.TrimSpace(run.FailureArtifacts.TriageSummary)
			if summary == "" {
				continue
			}
			lines = append(lines, fmt.Sprintf("%s (run %d): %s", to.DisplayName, run.RunNumber, triageSummaryHeadline(summary)))
		}
	}
	return lines
}

func triageSummaryHeadline(summary string) string {
	lines := strings.Split(summary, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- ") {
			return strings.TrimPrefix(trimmed, "- ")
		}
	}

	trimmed := strings.TrimSpace(summary)
	if len(trimmed) > 160 {
		return trimmed[:157] + "..."
	}
	return trimmed
}

type autoIssueReport struct {
	Marker  string
	Title   string
	Body    string
	Comment string
}

type autoIssueListItem struct {
	Number int `json:"number"`
}

func maybeAutoFileIssue(cmd *cobra.Command, skillResults []skillRunResult) {
	if !autoFileIssue {
		return
	}

	report, ok := buildAutoIssueReport(skillResults, autoIssueNowFn().UTC())
	if !ok {
		return
	}

	repo := strings.TrimSpace(autoIssueGetenvFn("GITHUB_REPOSITORY"))
	if repo == "" {
		warnAutoIssue(cmd, "GITHUB_REPOSITORY is not set; skipping")
		return
	}
	if _, err := autoIssueLookPathFn("gh"); err != nil {
		warnAutoIssue(cmd, "gh CLI not found in PATH; skipping")
		return
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	existingIssue, err := findOpenAutoIssue(ctx, repo, report.Marker)
	if err != nil {
		warnAutoIssue(cmd, "failed searching for existing issue: %v", err)
		return
	}

	if existingIssue > 0 {
		if err := postAutoIssueComment(ctx, repo, existingIssue, report.Comment); err != nil {
			warnAutoIssue(cmd, "failed updating issue #%d: %v", existingIssue, err)
			return
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Auto-file issue: updated #%d\n", existingIssue)
		return
	}

	if err := createAutoIssue(ctx, repo, report.Title, report.Body); err != nil {
		warnAutoIssue(cmd, "failed creating issue: %v", err)
		return
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Auto-file issue: created follow-up issue")
}

func buildAutoIssueReport(skillResults []skillRunResult, now time.Time) (autoIssueReport, bool) {
	failedTaskNames := map[string]bool{}
	recommendations := map[string]bool{}
	modelNames := map[string]bool{}
	evalNames := map[string]bool{}
	skillNames := map[string]bool{}

	totalFailed := 0
	totalErrors := 0
	totalRuns := 0

	for _, sr := range skillResults {
		skillName := strings.TrimSpace(sr.skillName)
		if skillName != "" {
			skillNames[skillName] = true
		}

		for _, mr := range sr.outcomes {
			if mr.outcome == nil {
				continue
			}
			outcome := mr.outcome
			totalFailed += outcome.Digest.Failed
			totalErrors += outcome.Digest.Errors

			modelID := strings.TrimSpace(outcome.Setup.ModelID)
			if modelID != "" {
				modelNames[modelID] = true
			}
			evalName := strings.TrimSpace(outcome.BenchName)
			if evalName != "" {
				evalNames[evalName] = true
			}
			if outcome.SkillTested != "" {
				skillNames[outcome.SkillTested] = true
			}

			for _, to := range outcome.TestOutcomes {
				if to.Status == models.StatusPassed {
					continue
				}
				failedTaskNames[to.DisplayName] = true
				for _, run := range to.Runs {
					if run.FailureArtifacts == nil {
						continue
					}
					totalRuns++
					for _, rec := range triageRecommendations(run.FailureArtifacts.TriageSummary) {
						recommendations[rec] = true
					}
				}
			}
		}
	}

	if totalFailed == 0 && totalErrors == 0 {
		return autoIssueReport{}, false
	}

	evals := autoIssueSortedKeys(evalNames)
	models := autoIssueSortedKeys(modelNames)
	skills := autoIssueSortedKeys(skillNames)
	tasks := autoIssueSortedKeys(failedTaskNames)
	recs := autoIssueSortedKeys(recommendations)

	key := strings.Join([]string{
		strings.Join(evals, ","),
		strings.Join(models, ","),
		strings.Join(skills, ","),
	}, "|")
	sum := sha256.Sum256([]byte(key))
	marker := "waza-auto-triage:" + hex.EncodeToString(sum[:6])

	evalLabel := "eval"
	if len(evals) > 0 {
		evalLabel = strings.Join(evals, ", ")
	}
	title := fmt.Sprintf("Waza auto-triage: failures in %s", evalLabel)

	taskLimit := 15
	if len(tasks) > taskLimit {
		tasks = tasks[:taskLimit]
	}
	recLimit := 6
	if len(recs) > recLimit {
		recs = recs[:recLimit]
	}

	var body strings.Builder
	fmt.Fprintf(&body, "<!-- %s -->\n", marker)
	body.WriteString("## Waza auto-triage report\n\n")
	fmt.Fprintf(&body, "- **Generated at (UTC):** %s\n", now.Format(time.RFC3339))
	fmt.Fprintf(&body, "- **Failed tests:** %d\n", totalFailed)
	fmt.Fprintf(&body, "- **Error runs:** %d\n", totalErrors)
	if len(skills) > 0 {
		fmt.Fprintf(&body, "- **Skills:** %s\n", strings.Join(skills, ", "))
	}
	if len(evals) > 0 {
		fmt.Fprintf(&body, "- **Evaluations:** %s\n", strings.Join(evals, ", "))
	}
	if len(models) > 0 {
		fmt.Fprintf(&body, "- **Models:** %s\n", strings.Join(models, ", "))
	}
	fmt.Fprintf(&body, "- **Failing runs with artifacts:** %d\n", totalRuns)
	if len(tasks) > 0 {
		body.WriteString("\n### Failed tasks\n")
		for _, task := range tasks {
			fmt.Fprintf(&body, "- %s\n", task)
		}
	}
	if len(recs) > 0 {
		body.WriteString("\n### Suggested remediation\n")
		for _, rec := range recs {
			fmt.Fprintf(&body, "- %s\n", rec)
		}
	}
	body.WriteString("\n_Generated by `waza run --auto-file-issue`._\n")

	comment := "### New Waza regression signal\n\n" + body.String()
	return autoIssueReport{
		Marker:  marker,
		Title:   title,
		Body:    body.String(),
		Comment: comment,
	}, true
}

func triageRecommendations(summary string) []string {
	if summary == "" {
		return nil
	}
	lines := strings.Split(summary, "\n")
	inRecommendations := false
	var recs []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.EqualFold(trimmed, "**Recommendations:**") {
			inRecommendations = true
			continue
		}
		if !inRecommendations {
			continue
		}
		if strings.HasPrefix(trimmed, "**") {
			break
		}
		if strings.HasPrefix(trimmed, "- ") {
			recs = append(recs, strings.TrimPrefix(trimmed, "- "))
		}
	}
	return recs
}

func autoIssueSortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		if strings.TrimSpace(k) == "" {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func findOpenAutoIssue(ctx context.Context, repo, marker string) (int, error) {
	query := marker + " in:body"
	var out bytes.Buffer
	if err := autoIssueRunCommandFn(ctx, "gh", []string{
		"issue", "list",
		"--repo", repo,
		"--state", "open",
		"--search", query,
		"--json", "number",
		"--limit", "1",
	}, &out, &out); err != nil {
		return 0, fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String()))
	}

	var items []autoIssueListItem
	if err := json.Unmarshal(out.Bytes(), &items); err != nil {
		return 0, fmt.Errorf("parsing gh issue list output: %w", err)
	}
	if len(items) == 0 {
		return 0, nil
	}
	return items[0].Number, nil
}

func postAutoIssueComment(ctx context.Context, repo string, issueNumber int, body string) error {
	var out bytes.Buffer
	err := autoIssueRunCommandFn(ctx, "gh", []string{
		"issue", "comment", fmt.Sprintf("%d", issueNumber),
		"--repo", repo,
		"--body", body,
	}, &out, &out)
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String()))
	}
	return nil
}

func createAutoIssue(ctx context.Context, repo, title, body string) error {
	var out bytes.Buffer
	err := autoIssueRunCommandFn(ctx, "gh", []string{
		"issue", "create",
		"--repo", repo,
		"--title", title,
		"--body", body,
	}, &out, &out)
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String()))
	}
	return nil
}

func warnAutoIssue(cmd *cobra.Command, format string, args ...any) {
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Warning: auto-file-issue: %s\n", fmt.Sprintf(format, args...))
}

// formatRequestCount renders a request count with up to two decimals, since
// premium request multipliers can be fractional (for example 0.33).
// Nonzero values that would round to 0 at two decimals keep additional precision.
func formatRequestCount(n float64) string {
	rounded := math.Round(n*100) / 100
	if rounded == 0 && n != 0 {
		return strconv.FormatFloat(n, 'g', 2, 64)
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func printUsageSummary(w *bytes.Buffer, usage *models.UsageStats) {
	if usage == nil || usage.IsZero() {
		return
	}

	printer := message.NewPrinter(language.English)

	fmt.Fprintln(w, "-"+strings.Repeat("-", 50))
	fmt.Fprintln(w, " USAGE SUMMARY")
	fmt.Fprintln(w, "-"+strings.Repeat("-", 50))

	switch usage.Provider {
	case models.UsageProviderCustom:
		if usage.ProviderHost != "" {
			fmt.Fprintf(w, "  Provider:                 custom (%s)\n", usage.ProviderHost)
		} else {
			fmt.Fprintln(w, "  Provider:                 custom")
		}
	case models.UsageProviderMixed:
		fmt.Fprintln(w, "  Provider:                 mixed")
	}

	if usage.PremiumRequests > 0 {
		label := "Premium Requests"
		switch usage.Provider {
		case models.UsageProviderCustom:
			label = "Provider Requests"
		case models.UsageProviderMixed:
			label = "Requests"
		}
		fmt.Fprintf(w, "  %-25s %s\n", label+":", formatRequestCount(usage.PremiumRequests))
	}
	if usage.AICredits != nil {
		fmt.Fprintf(w, "  %-25s %.9f\n", "AI Credits:", *usage.AICredits)
	}
	if usage.Turns > 0 {
		fmt.Fprintf(w, "  Turns:                    %s\n", printer.Sprint(usage.Turns))
	}
	fmt.Fprintf(w, "  Input Tokens:             %s\n", printer.Sprint(usage.InputTokens))
	fmt.Fprintf(w, "  Output Tokens:            %s\n", printer.Sprint(usage.OutputTokens))
	if usage.CacheReadTokens > 0 {
		fmt.Fprintf(w, "  Cached Tokens Read:       %s\n", printer.Sprint(usage.CacheReadTokens))
	}
	if usage.CacheWriteTokens > 0 {
		fmt.Fprintf(w, "  Cached Tokens Written:    %s\n", printer.Sprint(usage.CacheWriteTokens))
	}
	fmt.Fprintf(w, "  Total Tokens (in + out):  %s\n", printer.Sprint(usage.InputTokens+usage.OutputTokens))

	if len(usage.ModelMetrics) > 1 {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "  %-25s %-12s %-12s %-10s %s\n", "Model", "In", "Out", "Requests", "AI Credits")
		fmt.Fprintln(w, "  "+strings.Repeat("─", 73))
		for _, model := range slices.Sorted(maps.Keys(usage.ModelMetrics)) {
			mu := usage.ModelMetrics[model]
			credits := "n/a"
			if mu.AICredits != nil {
				credits = fmt.Sprintf("%.9f", *mu.AICredits)
			}
			fmt.Fprintf(w, "  %-25s %-12s %-12s %-10.0f %s\n",
				truncate(model, 25),
				printer.Sprint(mu.InputTokens),
				printer.Sprint(mu.OutputTokens),
				mu.RequestCount,
				credits,
			)
		}
	}
	fmt.Fprintln(w)
}

func saveOutcome(outcome *models.EvaluationOutcome, path string) error {
	data, err := json.MarshalIndent(outcome, "", "  ")
	if err != nil {
		return err
	}

	file, publishMode, err := createOutcomeTempFileForSave(path)
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Chmod(publishMode); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return replaceOutcomeFileForSave(tempPath, path)
}

var (
	createOutcomeTempFileForSave = createOutcomeTempFile
	replaceOutcomeFileForSave    = replaceOutcomeFile
)

func createOutcomeTempFile(path string) (*os.File, os.FileMode, error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	publishMode := os.FileMode(0)
	hasPublishMode := false
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return nil, 0, fmt.Errorf("output destination %s is not a regular file", path)
		}
		publishMode = info.Mode().Perm()
		hasPublishMode = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, 0, err
	}

	if !hasPublishMode {
		probe, err := createExclusiveOutcomeFile(dir, base+".mode", 0o644)
		if err != nil {
			return nil, 0, err
		}
		probePath := probe.Name()
		info, statErr := probe.Stat()
		closeErr := probe.Close()
		removeErr := os.Remove(probePath)
		if statErr != nil {
			return nil, 0, statErr
		}
		if closeErr != nil {
			return nil, 0, closeErr
		}
		if removeErr != nil {
			return nil, 0, removeErr
		}
		publishMode = info.Mode().Perm()
	}

	file, err := createExclusiveOutcomeFile(dir, base, 0o600)
	return file, publishMode, err
}

func createExclusiveOutcomeFile(dir, base string, mode os.FileMode) (*os.File, error) {
	for range 100 {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, err
		}
		tempPath := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%x", base, suffix))
		file, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return file, nil
	}
	return nil, fmt.Errorf("allocate temporary outcome file for %s", filepath.Join(dir, base))
}

// saveRunOutcome saves a waza run result, creating missing parent directories
// so a finished benchmark is not lost to a not-yet-existing output folder.
func saveRunOutcome(outcome *models.EvaluationOutcome, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return saveOutcome(outcome, path)
}

func allocatePartialOutcomePath(spec *models.EvalSpec) (string, error) {
	if outputDir == "" {
		return "", nil
	}
	name := spec.SkillName
	if strings.TrimSpace(name) == "" {
		name = spec.Name
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("allocate partial results path: %w", err)
	}
	return filepath.Join(outputDir, ".partial",
		fmt.Sprintf("%s_%s_%x.json", sanitizePathSegment(name), sanitizePathSegment(spec.Config.ModelID), suffix)), nil
}

func removePartialOutcomes(results []modelResult) error {
	for _, result := range results {
		if result.partialPath == "" {
			continue
		}
		if err := os.Remove(result.partialPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove partial results %s: %w", result.partialPath, err)
		}
	}
	return nil
}

// autoUploadOutcomes uploads outcomes to configured remote storage.
// Errors are reported as warnings — local results are always preserved.
func autoUploadOutcomes(cmd *cobra.Command, cfg *projectconfig.ProjectConfig, results []modelResult) {
	if cfg == nil || cfg.Storage.Provider == "" || !cfg.Storage.Enabled {
		return
	}

	store, err := storage.NewStore(&cfg.Storage, outputDir)
	if err != nil {
		provider := cfg.Storage.Provider
		if provider == "" {
			provider = "cloud storage"
		}
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "⚠️  %s setup failed: %v. Results saved locally.\n", provider, err)
		return
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	for _, mr := range results {
		if mr.outcome == nil {
			continue
		}
		provider := cfg.Storage.Provider
		if provider == "" {
			provider = "cloud storage"
		}
		if err := store.Upload(ctx, mr.outcome); err != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "⚠️  Failed to upload results to %s: %v. Results saved locally.\n", provider, err)
		} else {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "☁️  Results uploaded to %s\n", provider)
		}
	}
}

func finalizeInvocationReporters(cmd *cobra.Command) error {
	junitPaths := junitReporterPaths()
	if len(junitPaths) == 0 {
		return nil
	}

	stdout, stderr := reporterWriters(cmd)
	if len(invocationReportOutcomes) == 0 {
		warnIncompleteInvocationReport(stderr)
		return warnEmptyInvocationReport(stderr, junitPaths)
	}

	warnIncompleteInvocationReport(stderr)

	report, usedFallback := reporting.ConvertToJUnitOutcomes(invocationReportOutcomes)
	if usedFallback {
		_, _ = fmt.Fprintln(stderr, "Warning: JUnit identity fallbacks added deterministic occurrence/suite suffixes for repeated or missing IDs; keep authored eval namespaces and task IDs unique because filtered or reordered selections can change fallback history.")
	}

	return writeInvocationReports(stdout, stderr, junitPaths, report)
}

func junitReporterPaths() []string {
	var paths []string
	for _, reporter := range reporters {
		if strings.HasPrefix(reporter, "junit:") {
			paths = append(paths, strings.TrimPrefix(reporter, "junit:"))
		}
	}
	return paths
}

func reporterWriters(cmd *cobra.Command) (io.Writer, io.Writer) {
	if cmd != nil {
		return cmd.OutOrStdout(), cmd.ErrOrStderr()
	}
	return os.Stdout, os.Stderr
}

func warnEmptyInvocationReport(stderr io.Writer, paths []string) error {
	for _, path := range uniqueStrings(paths) {
		_, _ = fmt.Fprintf(stderr, "Warning: no finalized outcomes were produced; JUnit XML was not written to %s. Any existing file is stale or not from this invocation.\n", path)
	}
	return nil
}

func warnIncompleteInvocationReport(stderr io.Writer) {
	if invocationReportAbort == nil ||
		(invocationReportAbort.currentFinalized && len(invocationReportAbort.remainingSelections) == 0) {
		return
	}
	remaining := strings.Join(invocationReportAbort.remainingSelections, ", ")
	abortedSelection := invocationReportAbort.evalName
	if invocationReportAbort.modelID != "" {
		abortedSelection += " / model=" + invocationReportAbort.modelID
	}
	_, _ = fmt.Fprintf(stderr, "Warning: JUnit XML is incomplete because %s aborted", abortedSelection)
	if remaining != "" {
		_, _ = fmt.Fprintf(stderr, "; unstarted selections: %s", remaining)
	}
	_, _ = fmt.Fprintln(stderr, ".")
}

func writeInvocationReports(stdout, stderr io.Writer, paths []string, report *reporting.JUnitTestSuites) error {
	var writeErr error
	for _, path := range uniqueStrings(paths) {
		if err := reporting.WriteJUnitXMLReport(report, path); err != nil {
			_, _ = fmt.Fprintf(stderr, "Warning: JUnit XML destination %s is unusable and may be stale or truncated after the failed write: %v\n", path, err)
			writeErr = errors.Join(writeErr, resultWriteError(fmt.Errorf("failed to write JUnit XML %s: %w", path, err)))
			continue
		}
		_, _ = fmt.Fprintf(stdout, "JUnit XML saved to: %s\n", path)
	}
	return writeErr
}

func validateOutputFormat() error {
	switch format {
	case "default", "github-comment":
		return nil
	default:
		return fmt.Errorf("unknown output format: %s (supported: default, github-comment)", format)
	}
}

func validateReporters() error {
	for _, reporter := range reporters {
		switch {
		case reporter == "json":
		case strings.HasPrefix(reporter, "junit:"):
			if strings.TrimPrefix(reporter, "junit:") == "" {
				return fmt.Errorf("--reporter junit requires a file path (e.g. junit:results.xml)")
			}
		default:
			return fmt.Errorf("unknown reporter: %s (supported: json, junit:<path>)", reporter)
		}
	}
	return validateOutputFormat()
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		unique = append(unique, value)
	}
	return unique
}

// computeAndPrintRecommendation runs the heuristic engine and prints results.
func computeAndPrintRecommendation(results []modelResult) *models.Recommendation {
	inputs := make([]recommend.ModelInput, len(results))
	for i, mr := range results {
		inputs[i] = recommend.ModelInput{
			ModelID: mr.modelID,
			Outcome: mr.outcome,
		}
	}

	engine := recommend.NewEngine()
	rec := engine.Recommend(inputs)
	if rec == nil {
		return nil
	}

	printRecommendationSummary(rec, results)
	return rec
}

func printRecommendationSummary(rec *models.Recommendation, results []modelResult) {
	fmt.Println()
	fmt.Println("═" + strings.Repeat("═", 54))
	fmt.Println(" RECOMMENDATION (HEURISTIC)")
	fmt.Println("═" + strings.Repeat("═", 54))
	fmt.Println()

	fmt.Printf("Recommended Model: %s (weighted score: %.1f/10)\n",
		rec.RecommendedModel, rec.HeuristicScore)
	fmt.Println()

	fmt.Println("Reasoning:")
	fmt.Printf("  • %s\n", rec.Reason)
	if rec.WinnerMarginPct != 0 {
		fmt.Printf("  • Margin of victory: %.1f%% ahead of runner-up\n", rec.WinnerMarginPct)
	}
	fmt.Println()

	fmt.Println("Component Scores (normalized 0–10):")
	fmt.Printf("%-20s %-12s %-12s %-12s %-12s\n", "Model", "Aggregate", "PassRate", "Consistency", "Speed")
	fmt.Println("─" + strings.Repeat("─", 54))
	for _, ms := range rec.ModelScores {
		fmt.Printf("%-20s %-12.1f %-12.1f %-12.1f %-12.1f\n",
			ms.ModelID,
			ms.Scores["aggregate_score_normalized"],
			ms.Scores["pass_rate_normalized"],
			ms.Scores["consistency_normalized"],
			ms.Scores["speed_normalized"],
		)
	}
	fmt.Println()

	fmt.Println("Methodology: Weighted average of normalized scores (0–10):")
	fmt.Printf("  • Aggregate score: %.0f%% weight\n", rec.Weights.AggregateScore*100)
	fmt.Printf("  • Pass rate: %.0f%% weight\n", rec.Weights.PassRate*100)
	fmt.Printf("  • Consistency (inverse stddev): %.0f%% weight\n", rec.Weights.Consistency*100)
	fmt.Printf("  • Speed (inverse duration): %.0f%% weight\n", rec.Weights.Speed*100)
	fmt.Println()
}

// buildMultiSkillSummary aggregates results from multiple skill runs into a summary.
func buildMultiSkillSummary(results []skillRunResult) *models.MultiSkillSummary {
	summary := &models.MultiSkillSummary{
		Timestamp: time.Now(),
		Skills:    make([]models.SkillSummary, 0, len(results)),
	}

	var totalPassRate, totalAggregateScore float64
	var validSkills int
	modelsMap := make(map[string]bool)

	for _, r := range results {
		skill := models.SkillSummary{
			SkillName:   r.skillName,
			Models:      make([]string, 0, len(r.outcomes)),
			OutputFiles: make([]string, 0, len(r.outcomes)),
		}

		var totalPassed, totalTests int
		var sumScore float64
		var validOutcomes int

		// Aggregate across all models for this skill
		for _, mr := range r.outcomes {
			skill.Models = append(skill.Models, mr.modelID)
			modelsMap[mr.modelID] = true

			if mr.outcome != nil {
				totalPassed += mr.outcome.Digest.Succeeded
				totalTests += mr.outcome.Digest.TotalTests
				sumScore += mr.outcome.Digest.AggregateScore
				validOutcomes++
			}

			// Build output file path (matches multi-model output naming)
			if outputPath != "" {
				ext := filepath.Ext(outputPath)
				base := strings.TrimSuffix(outputPath, ext)
				perModelPath := fmt.Sprintf("%s_%s%s", base, sanitizePathSegment(mr.modelID), ext)
				skill.OutputFiles = append(skill.OutputFiles, perModelPath)
			}
		}

		// Calculate skill-level metrics
		if totalTests > 0 {
			skill.PassRate = float64(totalPassed) / float64(totalTests)
		}
		if validOutcomes > 0 {
			skill.AggregateScore = sumScore / float64(validOutcomes)
		}

		// Only count skills with valid outcomes for overall averages
		if validOutcomes > 0 {
			totalPassRate += skill.PassRate
			totalAggregateScore += skill.AggregateScore
			validSkills++
		}

		summary.Skills = append(summary.Skills, skill)
	}

	// Calculate overall metrics
	summary.Overall.TotalSkills = len(results)
	summary.Overall.TotalModels = len(modelsMap)
	if validSkills > 0 {
		summary.Overall.AvgPassRate = totalPassRate / float64(validSkills)
		summary.Overall.AvgAggregateScore = totalAggregateScore / float64(validSkills)
	}

	return summary
}

// saveSummary writes a MultiSkillSummary to a JSON file.
func saveSummary(summary *models.MultiSkillSummary, path string) error {
	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// outputRunDirLayout names each --output-dir run directory; outputRunDirGlob
// matches every name it produces.
const (
	outputRunDirLayout = "2006-01-02T150405.000"
	outputRunDirGlob   = "????-??-??T??????.???"
)

// runOutputCacheExclusions lists the per-run outputs of --output,
// --reporter junit, --output-dir and --session-log so they never feed back
// into the cache key when written beneath a skill directory. Only generated
// names are excluded.
func runOutputCacheExclusions() []cache.ExcludeEntry {
	var entries []cache.ExcludeEntry
	files := slices.Clone(plannedOutputFiles)
	for _, r := range reporters {
		if path, ok := strings.CutPrefix(r, "junit:"); ok && path != "" {
			files = append(files, path)
		}
	}
	for _, path := range files {
		dir, name := filepath.Split(path)
		entries = append(entries, cache.ExcludeEntry{Dir: cmp.Or(dir, "."), NamePattern: globLiteral(name)})
	}
	if outputDir != "" {
		entries = append(entries,
			cache.ExcludeEntry{Dir: outputDir, NamePattern: outputRunDirGlob},
			cache.ExcludeEntry{Dir: outputDir, NamePattern: ".partial"})
	}
	if sessionLog {
		logDir := sessionDir
		if logDir == "" {
			logDir = "."
		}
		entries = append(entries, cache.ExcludeEntry{Dir: logDir, NamePattern: session.LogFileGlob})
	}
	return entries
}

// plannedOutputPaths mirrors the --output files written for the selected
// skills and models: the exact path, per-model files, or per-skill files and
// the combined summary.
func plannedOutputPaths(path string, specs []skillSpecPath, models []string) []string {
	if path == "" {
		return nil
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	multiModel := len(models) > 1
	if len(specs) <= 1 {
		if !multiModel {
			return []string{path}
		}
		paths := make([]string, 0, len(models))
		for _, model := range models {
			paths = append(paths, buildOutputPath(base, ext, "", model, false, true))
		}
		return paths
	}
	var paths []string
	if !noSummary {
		paths = append(paths, fmt.Sprintf("%s_summary%s", base, ext))
	}
	for _, sp := range specs {
		if !multiModel {
			paths = append(paths, buildOutputPath(base, ext, sp.skillName, "", true, false))
			continue
		}
		for _, model := range models {
			paths = append(paths, buildOutputPath(base, ext, sp.skillName, model, true, true))
		}
	}
	return paths
}

// globLiteral escapes filepath.Match metacharacters with character classes,
// which behave the same on every platform.
func globLiteral(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*', '?', '[':
			b.WriteByte('[')
			b.WriteRune(r)
			b.WriteByte(']')
		case '\\':
			if runtime.GOOS == "windows" {
				b.WriteRune(r)
			} else {
				b.WriteString(`[\\]`)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// writeOutputDir writes results to a structured directory hierarchy.
// Each run creates a timestamped subdirectory to avoid overwriting previous results.
// For multi-skill runs: {outputDir}/{timestamp}/{skillName}/{modelName}.json
// For single-skill runs: {outputDir}/{timestamp}/{modelName}.json
func writeOutputDir(dir string, results []skillRunResult) error {
	return writeOutputDirAt(dir, results, time.Now())
}

// writeOutputDirAt is the testable core of writeOutputDir, accepting a timestamp.
func writeOutputDirAt(dir string, results []skillRunResult, now time.Time) error {
	runDir := filepath.Join(dir, now.UTC().Format(outputRunDirLayout))
	if err := os.MkdirAll(runDir, 0755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}

	multiSkill := len(results) > 1

	for _, skillResult := range results {
		for _, mr := range skillResult.outcomes {
			if mr.outcome == nil {
				continue
			}

			var outPath string
			if multiSkill {
				// Multi-skill: create skill subdirectory
				skillDir := filepath.Join(runDir, sanitizePathSegment(skillResult.skillName))
				if err := os.MkdirAll(skillDir, 0755); err != nil {
					return fmt.Errorf("create skill directory %s: %w", skillDir, err)
				}
				modelFile := sanitizePathSegment(mr.modelID) + ".json"
				outPath = filepath.Join(skillDir, modelFile)
			} else {
				// Single-skill: write directly to run dir
				modelFile := sanitizePathSegment(mr.modelID) + ".json"
				outPath = filepath.Join(runDir, modelFile)
			}

			if err := saveOutcome(mr.outcome, outPath); err != nil {
				return fmt.Errorf("save outcome to %s: %w", outPath, err)
			}
			fmt.Printf("Results saved to: %s\n", outPath)
		}
	}

	return nil
}

// initializeRunTelemetry starts file or network exporters only after all
// isolation inputs and placement declarations have passed admission.
func initializeRunTelemetry(cmd *cobra.Command) (*telemetry.Provider, error) {
	if err := validateTelemetryFileDestination(); err != nil {
		return nil, &ExitCodeError{Code: ExitError, Err: err}
	}
	headers, err := telemetry.ParseHeaders(otelHeaders)
	if err != nil {
		return nil, runOptionError(fmt.Errorf("--otel-headers: %w", err))
	}
	provider, err := telemetry.New(cmd.Context(), telemetry.Config{
		Exporter:        telemetry.ExporterKind(otelExporter),
		Endpoint:        otelEndpoint,
		Headers:         headers,
		FilePath:        otelFile,
		IncludePayloads: otelIncludePayloads,
		ServiceName:     "waza",
		ServiceVersion:  version,
	})
	if err != nil {
		return nil, fmt.Errorf("init opentelemetry: %w", err)
	}
	runTelemetry = provider
	if provider.Enabled() {
		provider.SetGlobal()
	}
	return provider, nil
}

// admitRunAndInitializeTelemetry keeps telemetry exporters behind the
// complete isolation admission barrier for explicit and discovered runs.
func admitRunAndInitializeTelemetry(cmd *cobra.Command, args, specPaths []string) (*telemetry.Provider, error) {
	if err := admitRunSelection(cmd, args, specPaths); err != nil {
		return nil, err
	}
	return initializeRunTelemetry(cmd)
}

func shutdownRunTelemetry(provider *telemetry.Provider) {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := provider.Shutdown(shutdownCtx); err != nil {
		slog.Warn("opentelemetry shutdown failed", "error", err)
	}
	runTelemetry = nil
}

// runDiscoverMode walks a directory tree, discovers skills with eval configs, and runs them.
// strictMissingEvalsError reports skills that --strict rejects for lacking an
// eval: run_discovery_empty when no skill has one, run_discovery_incomplete
// when some do.
func strictMissingEvalsError(withEval, withoutEval []discovery.DiscoveredSkill) error {
	names := make([]string, len(withoutEval))
	for i, s := range withoutEval {
		names[i] = s.Name
	}
	err := fmt.Errorf("--strict: %d skills lack eval files: %s", len(withoutEval), strings.Join(names, ", "))
	if len(withEval) == 0 {
		return discoveryEmptyError(err)
	}
	return discoveryIncompleteError(err)
}

func runDiscoverMode(cmd *cobra.Command, args []string, projectCfg *projectconfig.ProjectConfig) error {
	root := "."
	if len(args) > 0 {
		root = args[0]
	}
	// Each discovered skill runs as a single spec writing the same --output.
	plannedOutputFiles = plannedOutputPaths(outputPath, nil, modelOverrides)

	skills, err := discovery.Discover(root)
	if err != nil {
		return fmt.Errorf("discovery failed: %w", err)
	}

	if len(skills) == 0 {
		return discoveryEmptyError(fmt.Errorf("no skills found in %s", root))
	}

	// Print discovery summary
	fmt.Printf("\n📂 Discovered %d skills in %s\n", len(skills), root)
	withEval := discovery.FilterWithEval(skills)
	withoutEval := discovery.FilterWithoutEval(skills)

	for _, s := range withEval {
		relEval, _ := filepath.Rel(s.Dir, s.EvalPath)
		fmt.Printf("  ✓ %s (%s)\n", s.Name, relEval)
	}
	for _, s := range withoutEval {
		fmt.Printf("  ✗ %s (no eval file found)\n", s.Name)
	}
	fmt.Println()

	// Strict mode: fail if any skill lacks an eval
	if strictFlag && len(withoutEval) > 0 {
		return strictMissingEvalsError(withEval, withoutEval)
	}

	if len(withEval) == 0 {
		return discoveryEmptyError(fmt.Errorf("no skills with eval files found in %s", root))
	}

	var skillDirs []string
	var evalPaths []string

	for _, ds := range withEval {
		skillDirs = append(skillDirs, ds.Dir)
		evalPaths = append(evalPaths, ds.EvalPath)
	}
	tp, err := admitRunAndInitializeTelemetry(cmd, args, evalPaths)
	if err != nil {
		return err
	}
	defer shutdownRunTelemetry(tp)

	// Run evaluations
	fmt.Println("Running evaluations...")

	var allSkillResults []skillRunResult
	var lastErr error

	for i, s := range withEval {
		fmt.Printf("\n[%d/%d] %s\n", i+1, len(withEval), s.Name)

		sp := skillSpecPath{evalSpecPath: s.EvalPath, skillName: s.Name}
		result := skillRunResult{skillName: s.Name}

		outcomes, runErr := runCommandForSpec(cmd, sp, skillDirs, projectCfg)
		result.outcomes = outcomes
		if runErr != nil {
			if completedBenchmarkContinues(runErr) {
				result.err = runErr
				lastErr = errors.Join(lastErr, runErr)
			} else {
				addRemainingDiscoverSelections(withEval, i+1)
				return errors.Join(lastErr, runErr)
			}
		}
		allSkillResults = append(allSkillResults, result)
	}

	// Print summary
	passed := 0
	failed := 0
	for _, r := range allSkillResults {
		if r.err != nil {
			failed++
		} else {
			passed++
		}
	}

	fmt.Println()
	if len(allSkillResults) > 1 {
		printSkillRunSummary(allSkillResults)
	}
	fmt.Printf("Results: %d skills evaluated, %d passed, %d failed\n", len(allSkillResults), passed, failed)

	if outputDir != "" {
		if err := writeOutputDir(outputDir, allSkillResults); err != nil {
			return resultWriteError(fmt.Errorf("failed to write output directory: %w", err))
		}
		for _, result := range allSkillResults {
			if err := removePartialOutcomes(result.outcomes); err != nil {
				return err
			}
		}
	}

	return lastErr
}

func addRemainingDiscoverSelections(entries []discovery.DiscoveredSkill, next int) {
	remaining := make([]skillSpecPath, 0, len(entries)-next)
	for _, entry := range entries[next:] {
		remaining = append(remaining, skillSpecPath{
			evalSpecPath: entry.EvalPath,
			skillName:    entry.Name,
		})
	}
	addRemainingSpecSelections(remaining)
}
