// Package harborengine runs one exported evaluation as a Harbor batch.
package harborengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/harbor"
	"github.com/microsoft/waza/internal/harborimport"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
)

type Options struct {
	EvalPath      string
	Model         string
	Agent         string
	Sandbox       string
	Concurrent    int
	Trials        int
	Timeout       time.Duration
	AgentEnv      []string
	Export        harbor.Options
	KeepWorkspace bool
}

// Engine implements AgentEngine, but requires RunBenchmark for execution:
// Harbor owns task scheduling, isolation and verification for the whole batch.
// Execute deliberately fails instead of silently running a second grader pass.
type Engine struct {
	opts      Options
	binary    string
	workspace string
	lookPath  func(string) (string, error)
	command   func(context.Context, string, ...string) *exec.Cmd
}

var _ execution.AgentEngine = (*Engine)(nil)

func New(opts Options) *Engine {
	return &Engine{opts: opts, lookPath: exec.LookPath, command: exec.CommandContext}
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// errProcessTreeSetup means Harbor could not be contained so that
// cancellation reaches every descendant. Harbor is not run in that case.
var errProcessTreeSetup = errors.New("could not contain the Harbor process tree")

func (e *Engine) Initialize(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	binary, err := e.lookPath("harbor")
	if err != nil {
		return errors.New("harbor is not on PATH; install the optional CLI with `uv tool install harbor` and add uv's tool bin directory to PATH")
	}
	if e.opts.Agent == "" || e.opts.Sandbox == "" || e.opts.Concurrent < 1 || e.opts.Trials < 1 || e.opts.Timeout <= 0 {
		return errors.New("harbor requires an agent, sandbox, positive concurrency, trials and job timeout")
	}
	for _, name := range e.opts.AgentEnv {
		if !envName.MatchString(name) {
			return errors.New("--agent-env accepts environment variable names only, never NAME=secret assignments")
		}
		if _, ok := os.LookupEnv(name); !ok {
			return fmt.Errorf("harbor agent environment variable %s is not set", name)
		}
	}
	if e.opts.Export.VerifierBinary == "" {
		if runtime.GOOS != "linux" {
			return errors.New("harbor requires --verifier-binary on Windows/macOS: cross-compile this revision with CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags copilot_no_inprocess -buildmode=exe -o waza-linux ./cmd/waza")
		}
		e.opts.Export.VerifierBinary, err = os.Executable()
		if err != nil {
			return err
		}
	}
	e.binary = binary
	return nil
}

func (e *Engine) Execute(context.Context, *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	return nil, errors.New("harbor is batch-oriented; use RunBenchmark rather than per-prompt Execute")
}

func (e *Engine) SessionUsage(string) *models.UsageStats { return nil }

func (e *Engine) Workspace() string { return e.workspace }

func (e *Engine) Shutdown(context.Context) error {
	if e.workspace == "" || e.opts.KeepWorkspace {
		return nil
	}
	if err := os.RemoveAll(e.workspace); err != nil {
		return fmt.Errorf("cleaning Harbor workspace: %w", err)
	}
	e.workspace = ""
	return nil
}

// RunBenchmark exports once, starts one Harbor job and grades its imported
// evidence. A failed process can still return a partial outcome for publication.
func (e *Engine) RunBenchmark(ctx context.Context) (*harborimport.Result, error) {
	if e.binary == "" {
		return nil, errors.New("harbor engine is not initialized")
	}
	if e.workspace != "" {
		return nil, errors.New("harbor engine already ran; create a new engine for another benchmark")
	}
	var err error
	e.workspace, err = os.MkdirTemp("", "waza-harbor-run-")
	if err != nil {
		return nil, err
	}
	opts := e.opts.Export
	opts.OutDir = filepath.Join(e.workspace, "dataset")
	meta, err := harbor.Export(e.opts.EvalPath, opts)
	if err != nil {
		return nil, fmt.Errorf("exporting Harbor dataset: %w", err)
	}
	args := []string{
		"run", "--path", opts.OutDir,
		"--agent", e.opts.Agent, "--env", e.opts.Sandbox,
		"--n-concurrent", strconv.Itoa(e.opts.Concurrent),
		"--n-attempts", strconv.Itoa(e.opts.Trials),
		"--jobs-dir", filepath.Join(e.workspace, "jobs"), "--job-name", "waza",
	}
	if e.opts.Model != "" {
		args = append(args, "--model", e.opts.Model)
	}
	for _, name := range e.opts.AgentEnv {
		// Harbor resolves templates from its inherited environment; neither
		// argv nor the exported dataset contains credential values.
		args = append(args, "--agent-env", name+"=${"+name+"}")
	}
	runCtx, cancel := context.WithTimeout(ctx, e.opts.Timeout)
	defer cancel()
	cmd := e.command(runCtx, e.binary, args...)
	cmd.WaitDelay = 5 * time.Second
	// Harbor/agent output may contain credentials. Do not copy child output
	// into waza logs or errors, including with --verbose.
	runErr, treeErr := runProcessTree(runCtx, cmd)
	if errors.Is(treeErr, errProcessTreeSetup) {
		return nil, treeErr
	}
	if runCtx.Err() != nil {
		runErr = fmt.Errorf("harbor job canceled or timed out: %w", runCtx.Err())
		if ctx.Err() != nil {
			return nil, runErr
		}
	} else if runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			runErr = fmt.Errorf("harbor exited with status %d (use --keep-workspace to inspect job artifacts)", exit.ExitCode())
		} else {
			runErr = errors.New("could not start Harbor (check the executable and use --keep-workspace to inspect artifacts)")
		}
	}
	if treeErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("stopping Harbor process tree: %w", treeErr))
	}
	result, importErr := harborimport.Import(ctx, harborimport.Options{
		JobDir:   filepath.Join(e.workspace, "jobs", "waza"),
		EvalPath: e.opts.EvalPath,
		EvalSpec: e.opts.Export.EvalSpec,
	})
	if importErr != nil {
		return nil, errors.Join(runErr, fmt.Errorf("importing Harbor job: %w", importErr))
	}
	outcome := result.Outcome
	// The importer flags Harbor's own incomplete plan; also compare against
	// our exported plan so a truncated/missing Harbor plan cannot look green.
	expected := make(map[string]bool, len(meta.Tasks))
	for _, id := range meta.Tasks {
		expected[id] = true
	}
	for _, task := range outcome.TestOutcomes {
		if !expected[task.TestID] || len(task.Runs) != e.opts.Trials {
			runErr = errors.Join(runErr, errors.New("harbor returned unexpected tasks or trial counts"))
		}
		delete(expected, task.TestID)
	}
	if len(expected) != 0 {
		runErr = errors.Join(runErr, errors.New("harbor job is incomplete: exported tasks have no trial results"))
	}
	if runErr != nil {
		// An operationally failed job must not become a green saved artifact.
		// Keep completed grader evidence as partial, never fabricate failures.
		for i := range outcome.TestOutcomes {
			task := &outcome.TestOutcomes[i]
			for j := range task.Runs {
				run := &task.Runs[j]
				run.Status = models.StatusError
				if run.ErrorMsg == "" {
					run.ErrorMsg = "Harbor job failed or is incomplete"
				}
				if len(run.Validations) > 0 {
					run.PartialValidations = run.Validations
					run.Validations = map[string]models.GraderResults{}
				}
			}
			task.Status = models.StatusError
			task.Stats = orchestration.ComputeTestStats(task.Runs)
		}
		outcome.Digest = orchestration.BuildDigest(outcome.TestOutcomes, outcome.Digest.DurationMs, e.opts.Trials)
	}
	outcome.Metadata["harbor_request"] = map[string]any{
		"agent": e.opts.Agent, "sandbox": e.opts.Sandbox, "model": e.opts.Model,
		"n_concurrent": e.opts.Concurrent, "trials_per_task": e.opts.Trials,
		"incomplete_or_failed": runErr != nil,
	}
	return result, runErr
}
