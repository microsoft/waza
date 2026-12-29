package trigger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/copilotconfig"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/transcript"
	"github.com/microsoft/waza/internal/utils"
)

// Runner executes trigger tests and returns classification metrics.
type Runner struct {
	spec      *TestSpec
	engine    execution.AgentEngine
	cfg       *config.EvalConfig
	out       io.Writer
	fixtures  []execution.ResourceFile // cached fixture files, loaded once
	mcpConfig map[string]copilot.MCPServerConfig
	mcpError  error
	// placementValidator rechecks mutable placement state immediately before
	// each prompt without coupling the trigger package to one orchestration API.
	placementValidator func() error
}

type task struct {
	prompt        string
	confidence    string
	shouldTrigger bool
}

const errFailedResponseWithoutDiagnostic = "engine reported an unsuccessful response without a diagnostic"

type taskResult struct {
	triggered  bool
	response   string
	transcript []models.TranscriptEvent
	toolCalls  []models.ToolCall
	sessionID  string
	err        error
}

func NewRunner(spec *TestSpec, engine execution.AgentEngine, cfg *config.EvalConfig, out io.Writer) *Runner {
	r := &Runner{spec: spec, engine: engine, cfg: cfg, out: out}
	r.fixtures = loadFixtureDir(cfg.FixtureDir())
	r.mcpConfig, r.mcpError = copilotconfig.ResolveMCPServersWithVersion(cfg.Spec().Config.ServerConfigs, cfg.Spec().MCPMocks, cfg.SpecDir(), cfg.Spec().SchemaVersion, func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format, args...)
	})
	return r
}

func (r *Runner) Run(ctx context.Context) (*models.TriggerMetrics, error) {
	_, m, err := r.RunDetailed(ctx)
	return m, err
}

// SetPlacementValidator installs the admission check repeated before each
// trigger request.
func (r *Runner) SetPlacementValidator(fn func() error) {
	r.placementValidator = fn
}

func (r *Runner) RunDetailed(ctx context.Context) ([]models.TriggerResult, *models.TriggerMetrics, error) {
	if err := models.ValidateWorkspaceCapture(r.cfg.Spec(), nil); err != nil {
		return nil, nil, err
	}
	if err := r.validateDependencies(); err != nil {
		return nil, nil, err
	}
	var tasks []task
	for _, p := range r.spec.ShouldTriggerPrompts {
		tasks = append(tasks, task{prompt: p.Prompt, confidence: p.Confidence, shouldTrigger: true})
	}
	for _, p := range r.spec.ShouldNotTriggerPrompts {
		tasks = append(tasks, task{prompt: p.Prompt, confidence: p.Confidence, shouldTrigger: false})
	}

	workers := r.cfg.Spec().Config.Workers
	// Auto-size workers (#135 R3): default to min(NumCPU, jobs, cap=8) when
	// unset, clamp to job count when over-requested, and log if capped.
	workers = orchestration.ResolveWorkers(workers, len(tasks), "trigger tests", r.out)
	outcomes := make([]taskResult, len(tasks))
	runTask := func(i int, t task) {
		resp, err := r.testTrigger(ctx, t.prompt)
		if err != nil {
			outcomes[i] = taskResult{err: err}
			if resp != nil {
				// Retain observed evidence so failed probes remain diagnosable.
				outcomes[i].response = resp.FinalOutput
				outcomes[i].transcript = transcript.BuildFromSessionEvents(copilotevents.ToSDK(resp.Events))
				outcomes[i].toolCalls = resp.ToolCalls
				outcomes[i].sessionID = resp.SessionID
			}
			return
		}
		sdkEvents := copilotevents.ToSDK(resp.Events)
		// Preserve completed probe evidence even when its classification
		// is indeterminate.
		evidence := taskResult{
			response:   resp.FinalOutput,
			transcript: transcript.BuildFromSessionEvents(sdkEvents),
			toolCalls:  resp.ToolCalls,
			sessionID:  resp.SessionID,
		}
		triggered := slices.ContainsFunc(resp.SkillInvocations, func(si execution.SkillInvocation) bool {
			return si.MatchesName(r.spec.Skill)
		})
		if !triggered {
			// The collector drops SkillInvoked events with neither Name
			// nor Path; any such event may have been the target.
			if slices.ContainsFunc(sdkEvents, isIdentitylessSkillInvocation) {
				evidence.err = fmt.Errorf(
					"trigger evidence incomplete: skill invocation without name or path; cannot determine whether target %q was invoked",
					r.spec.Skill)
				outcomes[i] = evidence
				return
			}
			// A Path-only invocation may have been the target; absence
			// of the target cannot be concluded from it.
			if j := slices.IndexFunc(resp.SkillInvocations, func(si execution.SkillInvocation) bool {
				return si.Name == ""
			}); j >= 0 {
				evidence.err = fmt.Errorf(
					"trigger evidence incomplete: unresolved skill identity for invocation at path %q; cannot determine whether target %q was invoked",
					resp.SkillInvocations[j].Path, r.spec.Skill)
				outcomes[i] = evidence
				return
			}
		}
		evidence.triggered = triggered
		outcomes[i] = evidence
	}
	runTriggerTasks(workers, tasks, runTask)

	var results []models.TriggerResult
	var errorCount int
	for i, t := range tasks {
		o := outcomes[i]
		if o.err != nil {
			errorCount++
			if r.cfg.Verbose() && r.out != nil {
				if _, err := fmt.Fprintf(r.out, "    ✗ [error] %q: %v\n", t.prompt, o.err); err != nil {
					fmt.Fprintf(os.Stderr, "error writing trigger test output: %v\n", err)
				}
			}
			results = append(results, models.TriggerResult{
				Prompt:        t.prompt,
				Confidence:    t.confidence,
				ShouldTrigger: t.shouldTrigger,
				DidTrigger:    !t.shouldTrigger,
				ErrorMsg:      o.err.Error(),
				FinalOutput:   o.response,
				Transcript:    o.transcript,
				ToolCalls:     o.toolCalls,
				SessionID:     o.sessionID,
			})
			continue
		}

		correct := t.shouldTrigger == o.triggered
		icon := "✓"
		if !correct {
			icon = "✗"
		}

		if r.cfg.Verbose() && r.out != nil {
			label := "should trigger"
			if !t.shouldTrigger {
				label = "should NOT trigger"
			}
			conf := t.confidence
			if conf == "" {
				conf = "high"
			}
			if _, err := fmt.Fprintf(r.out, "    %s [%s, %s] %q\n", icon, label, conf, t.prompt); err != nil {
				fmt.Fprintf(os.Stderr, "error writing trigger test output: %v\n", err)
			}
			if !correct {
				if _, err := fmt.Fprintf(r.out, "      Response: %s\n", o.response); err != nil {
					fmt.Fprintf(os.Stderr, "error writing trigger test output: %v\n", err)
				}
			}
		}

		results = append(results, models.TriggerResult{
			Prompt:        t.prompt,
			Confidence:    t.confidence,
			DidTrigger:    o.triggered,
			ShouldTrigger: t.shouldTrigger,
			FinalOutput:   o.response,
			Transcript:    o.transcript,
			ToolCalls:     o.toolCalls,
			SessionID:     o.sessionID,
		})
	}

	m := models.ComputeTriggerMetrics(results)
	if m == nil {
		return nil, nil, fmt.Errorf("no trigger test results collected")
	}
	m.Errors = errorCount
	return results, m, nil
}

// runTriggerTasks preserves prompt order with one worker while retaining
// bounded concurrency for the default multi-worker mode.
func runTriggerTasks(workers int, tasks []task, run func(int, task)) {
	if workers == 1 {
		for i, t := range tasks {
			run(i, t)
		}
		return
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(i int, t task) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			run(i, t)
		}(i, t)
	}
	wg.Wait()
}

func (r *Runner) validateDependencies() error {
	if _, err := models.ResolveAgentPaths(r.cfg.Spec().Config.AgentPaths, r.cfg.SpecDir()); err != nil {
		return fmt.Errorf("trigger agent directories: %w", err)
	}
	if r.mcpError != nil {
		return fmt.Errorf("trigger MCP mock admission: %w", r.mcpError)
	}
	return nil
}

func isIdentitylessSkillInvocation(event copilot.SessionEvent) bool {
	if event.Type() != copilot.SessionEventTypeSkillInvoked {
		return false
	}
	data, ok := copilotevents.SkillInvoked(event)
	return !ok || (data.Name == "" && data.Path == "")
}

func (r *Runner) testTrigger(ctx context.Context, prompt string) (*execution.ExecutionResponse, error) {
	spec := r.cfg.Spec()
	if err := models.ValidateWorkspaceCapture(spec, nil); err != nil {
		return nil, err
	}
	request, err := r.triggerExecutionRequest(spec, prompt)
	if err != nil {
		return nil, err
	}
	timeout := spec.Config.TimeoutSec
	if timeout <= 0 {
		timeout = 60
	}
	execCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	resp, err := execution.ExecuteRecorded(execCtx, r.engine, request)
	// Engines may report failure in the response with a nil Go error; such a
	// probe observed nothing and must not be classified as (non-)invocation.
	// Expected early cancellation on skill invocation reports Success.
	if err == nil && resp != nil && !resp.Success {
		msg := resp.ErrorMsg
		if resp.WorkspaceCaptureError != "" {
			// The Copilot engine appends capture errors to its response message.
			if msg == resp.WorkspaceCaptureError {
				msg = ""
			} else {
				msg = strings.TrimSuffix(msg, "; "+resp.WorkspaceCaptureError)
			}
		}
		if msg == "" && resp.WorkspaceCaptureError == "" {
			msg = errFailedResponseWithoutDiagnostic
		}
		if msg != "" {
			err = fmt.Errorf("trigger execution failed: %s", msg)
		}
	}
	if resp != nil && resp.WorkspaceCaptureError != "" {
		cause := resp.CaptureFailure()
		if !errors.Is(err, cause) {
			err = errors.Join(err, fmt.Errorf("trigger workspace capture failed: %w", cause))
		}
	}
	return resp, err
}

// triggerExecutionRequest keeps trigger-specific discovery and execution
// policy in one place so testTrigger can focus on timeout and result handling.
func (r *Runner) triggerExecutionRequest(spec *models.EvalSpec, prompt string) (*execution.ExecutionRequest, error) {
	specDir, err := filepath.Abs(r.cfg.SpecDir())
	if err != nil {
		return nil, fmt.Errorf("resolving trigger spec directory: %w", err)
	}
	// Recheck placement per trigger prompt so an alias retargeted during an
	// earlier prompt cannot expose retained workspaces to subsequent prompts.
	if r.placementValidator != nil {
		if err := r.placementValidator(); err != nil {
			return nil, err
		}
	}
	agentPaths, err := models.ResolveAgentPaths(spec.Config.AgentPaths, specDir)
	if err != nil {
		return nil, fmt.Errorf("trigger agent directories: %w", err)
	}
	skillPaths := utils.ResolvePaths(spec.Config.FilteredSkillPaths(), specDir)
	// SourceDir is the spec dir, so these are the roots the engine gives the SDK.
	effectiveSkillDirs := execution.TargetDefinitionDirs(specDir, skillPaths, "")

	return &execution.ExecutionRequest{
		Message:           prompt,
		SkillName:         r.spec.Skill,
		SkillPaths:        skillPaths,
		AgentPaths:        agentPaths,
		NoSkills:          spec.Config.AllSkillsDisabled(),
		SuppressSkillBody: !spec.Config.ShouldInjectSkillBody(),
		TriggerSkillRouting: !spec.Config.AllSkillsDisabled() &&
			execution.TriggerSkillRoutingAvailable(spec.Config.ShouldTriggerSkillRouting(), effectiveSkillDirs, r.spec.Skill),
		SourceDir:                r.cfg.SpecDir(),
		Resources:                r.fixtures,
		MCPServers:               r.mcpConfig,
		CancelOnSkillInvocation:  true,
		CancelOnSkillName:        r.spec.Skill,
		SkipWorkspaceCapture:     spec.Config.WorkspaceCapture == "none",
		WorkspaceCapturePrecheck: spec.Config.WorkspaceCapturePrecheck,
	}, nil
}

// loadFixtureDir recursively walks a fixture directory and returns all files
// as ResourceFiles. Skips hidden dirs, node_modules, vendor, and binary files.
// Returns nil if dir is empty or doesn't exist.
func loadFixtureDir(dir string) []execution.ResourceFile {
	if dir == "" {
		return nil
	}

	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil
	}

	var resources []execution.ResourceFile
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}

	_ = filepath.WalkDir(absDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best-effort walk skips unreadable entries
		}

		name := d.Name()

		// Skip hidden directories, node_modules, vendor
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}

		// Skip large files (>1MB) to prevent bloating workspace
		info, err := d.Info()
		if err != nil || info.Size() > 1<<20 {
			return nil //nolint:nilerr // entries with unreadable metadata are skipped
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return nil //nolint:nilerr // unreadable files are skipped
		}

		relPath, err := filepath.Rel(absDir, path)
		if err != nil {
			return nil //nolint:nilerr // entries that cannot be made root-relative are skipped
		}

		resources = append(resources, execution.ResourceFile{
			Path:    relPath,
			Content: content,
		})
		return nil
	})

	return resources
}

// convertMCPServers converts the eval YAML mcp_servers config (map[string]any)
// into the copilot SDK's MCPServerConfig type.
func convertMCPServers(serverConfigs map[string]any, mocks []models.MCPMockConfig, baseDir, schemaVersion string) map[string]copilot.MCPServerConfig {
	return copilotconfig.ConvertMCPServersWithVersion(serverConfigs, mocks, baseDir, schemaVersion, func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format, args...)
	})
}
