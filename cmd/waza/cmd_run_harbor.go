package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/microsoft/waza/internal/harbor"
	"github.com/microsoft/waza/internal/harborengine"
	"github.com/microsoft/waza/internal/harborimport"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/trigger"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type harborBatchEngine interface {
	Initialize(context.Context) error
	RunBenchmark(context.Context) (*harborimport.Result, error)
	Shutdown(context.Context) error
	Workspace() string
}

var newHarborEngine = func(opts harborengine.Options) harborBatchEngine {
	return harborengine.New(opts)
}

func addHarborRunFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String("engine", "", "Execution engine override: copilot-sdk, mock, harbor")
	f.String("agent", "copilot-cli", "Harbor agent name")
	f.String("sandbox", "docker", "Harbor environment provider (for example docker or daytona)")
	f.Int("n-concurrent", 1, "Number of concurrent Harbor trials")
	f.StringArray("agent-env", nil, "Host environment variable NAME to pass to the Harbor agent (repeatable; no values)")
	f.String("verifier-binary", "", "Static Linux waza binary from this revision for Harbor verification (required on Windows/macOS)")
	f.Duration("harbor-timeout", time.Hour, "Overall Harbor job deadline, including builds, agent setup and verification")
	f.String("harbor-output-file", "", "Workspace-relative file to use for Harbor in-container output graders")
	f.String("harbor-solutions-dir", "", "Directory containing <task-id>/solve.sh for the Harbor oracle agent")
}

var harborOnlyFlags = []string{
	"agent", "sandbox", "n-concurrent", "agent-env", "verifier-binary",
	"harbor-timeout", "harbor-output-file", "harbor-solutions-dir",
}

func validateHarborRunFlags(cmd *cobra.Command, engine string) error {
	if engine != "harbor" {
		for _, name := range harborOnlyFlags {
			if cmd.Flags().Changed(name) {
				return runOptionError(fmt.Errorf("--%s requires --engine harbor or config.executor: harbor", name))
			}
		}
		return nil
	}
	if root, err := resolveWorkspaceRoot(cmd); err != nil {
		return err
	} else if root != "" {
		return runOptionError(errors.New("--workspace-root and WAZA_WORKSPACE_ROOT are not supported by the Harbor engine"))
	}
	allowed := map[string]bool{
		"engine": true, "model": true, "trials": true, "context-dir": true,
		"output": true, "output-dir": true, "reporter": true, "format": true,
		"verbose": true, "interpret": true, "keep-workspace": true, "no-summary": true,
	}
	for _, name := range harborOnlyFlags {
		allowed[name] = true
	}
	var invalid error
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if cmd.InheritedFlags().Lookup(f.Name) == f {
			return
		}
		if !allowed[f.Name] {
			invalid = errors.Join(invalid, fmt.Errorf("--%s is not supported by the Harbor engine", f.Name))
		}
	})
	if invalid != nil {
		return runOptionError(invalid)
	}
	return nil
}

// prepareHarborSkills applies workspace skill defaults with the same rule as
// harbor export, then validates the resulting skill configuration. The eval's
// own workspace skills are added to the run's defaults so an eval run from
// another workspace still packages the skills export would.
func prepareHarborSkills(spec *models.EvalSpec, specDir string, defaultSkills []string) error {
	defaults := func() ([]string, error) {
		workspace, err := harbor.WorkspaceSkillDirectories(specDir)
		if err != nil {
			return nil, err
		}
		return mergeSkillDirectories(defaultSkills, workspace), nil
	}
	if err := harbor.ApplyWorkspaceSkillDefaults(spec, specDir, defaults); err != nil {
		return err
	}
	return orchestration.ValidateRequiredSkillConfigurationForSkillFiles(spec, specDir)
}

func mergeSkillDirectories(first, second []string) []string {
	merged := slices.Clone(first)
	seen := make(map[string]bool, len(first)+len(second))
	for _, dir := range first {
		seen[skillDirectoryKey(dir)] = true
	}
	for _, dir := range second {
		if key := skillDirectoryKey(dir); !seen[key] {
			seen[key] = true
			merged = append(merged, dir)
		}
	}
	return merged
}

func skillDirectoryKey(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

func runHarborModel(cmd *cobra.Command, spec *models.EvalSpec, specPath string, defaultSkills []string) (_ *models.EvaluationOutcome, resultErr error) {
	if cmd == nil {
		return nil, errors.New("harbor requires run command options")
	}
	if err := validateHarborRunFlags(cmd, "harbor"); err != nil {
		return nil, err
	}
	if spec.Config.StopOnError || spec.Config.MaxAttempts > 1 || spec.Config.FirstEventTimeoutSec != 0 ||
		spec.Config.WorkspaceCapture != "" && spec.Config.WorkspaceCapture != "full" ||
		spec.Config.GroupBy != "" || spec.Config.JudgeModel != "" {
		return nil, errors.New("harbor does not support fail_fast, max_attempts > 1, first_event_timeout_seconds, workspace_capture overrides, group_by or judge_model")
	}
	if err := prepareHarborSkills(spec, filepath.Dir(specPath), defaultSkills); err != nil {
		return nil, err
	}
	// Native trigger suites would otherwise be silently omitted by the batch
	// runner. The exporter separately rejects unsupported eval/task semantics.
	triggers, err := trigger.Discover(filepath.Dir(specPath))
	if err != nil {
		return nil, err
	}
	if triggers != nil {
		return nil, errors.New("harbor does not support native trigger suites; run trigger tests separately")
	}
	f := cmd.Flags()
	agent, _ := f.GetString("agent")
	sandbox, _ := f.GetString("sandbox")
	concurrent, _ := f.GetInt("n-concurrent")
	if !f.Changed("n-concurrent") && spec.Config.Concurrent {
		concurrent = max(1, spec.Config.Workers)
	}
	env, _ := f.GetStringArray("agent-env")
	binary, _ := f.GetString("verifier-binary")
	timeout, _ := f.GetDuration("harbor-timeout")
	output, _ := f.GetString("harbor-output-file")
	solutions, _ := f.GetString("harbor-solutions-dir")
	trialCount := spec.Config.TrialsPerTask
	if trialCount == 0 {
		trialCount = 1
	}
	engine := newHarborEngine(harborengine.Options{
		EvalPath: specPath, Model: spec.Config.ModelID,
		Agent: agent, Sandbox: sandbox, Concurrent: concurrent, Trials: trialCount,
		Timeout: timeout, AgentEnv: env, KeepWorkspace: keepWorkspace,
		Export: harbor.Options{
			EvalSpec:       spec,
			VerifierBinary: binary, ContextDir: contextDir, OutputFile: output,
			SolutionsDir: solutions,
		},
	})
	if err := engine.Initialize(cmd.Context()); err != nil {
		return nil, err
	}
	defer func() {
		if keepWorkspace && engine.Workspace() != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Harbor workspace preserved: %s\n", engine.Workspace()) //nolint:errcheck // best-effort warning on stderr; a failed write is not actionable
		}
		resultErr = errors.Join(resultErr, engine.Shutdown(cmd.Context()))
	}()
	started := time.Now()
	result, runErr := engine.RunBenchmark(cmd.Context())
	if result == nil {
		return nil, runErr
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "Harbor: %s\n", warning) //nolint:errcheck // best-effort warning on stderr; a failed write is not actionable
	}
	result.Outcome.Setup.TimeoutSec = spec.Config.TimeoutSec
	outcome, finishErr := finishRunOutcome(cmd, spec, result.Outcome)
	usagetelemetry.RecordExecution(usagetelemetry.SurfaceBenchmark, usagetelemetry.ExecutionMode("harbor"),
		usagetelemetry.ExecutionOutcome(cmd.Context(), errors.Join(runErr, finishErr), result.Outcome.Digest.Failed, result.Outcome.Digest.Errors),
		len(result.Outcome.TestOutcomes), time.Since(started))
	if outcome == nil {
		return nil, errors.Join(runErr, finishErr)
	}
	if runErr != nil {
		return outcome, &BenchmarkError{Message: "Harbor job failed or is incomplete", Cause: errors.Join(runErr, finishErr)}
	}
	return outcome, finishErr
}
