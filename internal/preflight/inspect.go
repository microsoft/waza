package preflight

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/copilotconfig"
	"github.com/microsoft/waza/internal/dataset"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/judgeevidence"
	"github.com/microsoft/waza/internal/mcpmock"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/microsoft/waza/internal/registry"
	"github.com/microsoft/waza/internal/schemaloader"
	"github.com/microsoft/waza/internal/trigger"
	"github.com/microsoft/waza/internal/utils"
	"github.com/microsoft/waza/internal/validation"
	"gopkg.in/yaml.v3"
)

type Options struct {
	// ContextDir follows run's CLI resolution: relative to the process cwd.
	ContextDir string
	// DefaultSkillPaths mirrors run's caller-supplied workspace skill defaults,
	// such as the owning skill of an evaluation in a standalone skill workspace.
	DefaultSkillPaths []string
	// WorkspaceSkillsDir overrides configured workspace discovery when nonempty.
	// Callers resolve it to an absolute path before inspection.
	WorkspaceSkillsDir string
}

// Inspect performs local reads only. It does not construct an engine or grader,
// run hooks, start mocks, invoke subprocesses, or resolve remote dependencies.
// A report survives invalid configuration; Complete tracks examination, not validity.
func Inspect(evalPath string, opts Options) *Report {
	r := &Report{
		Kind: ReportKind, SchemaVersion: "1.0", Source: evalPath, Complete: true,
		Tasks: []TaskPlan{}, Capabilities: []Capability{}, Dependencies: []Dependency{}, Diagnostics: []Diagnostic{},
	}
	data, err := os.ReadFile(r.inputPath(evalPath))
	if err != nil {
		r.untrackedPaths = true
		r.add("eval.read", Invalid, evalPath, "", "", "Eval file is not readable.", "Supply an existing readable eval YAML file.")
		r.Complete = false
		return r
	}
	base, err := filepath.Abs(filepath.Dir(evalPath))
	if err != nil {
		r.untrackedPaths = true
		r.add("eval.path", Invalid, evalPath, "", "", "Eval directory cannot be resolved.", "Use a valid local eval path.")
		r.Complete = false
		return r
	}
	r.inputPath(base)
	triggerSpec, triggerErr := trigger.Discover(base)
	if triggerErr != nil {
		r.add("trigger.configuration", Invalid, filepath.Join(base, "trigger_tests.yaml"), "", "",
			"Trigger tests could not be read or parsed.", "Supply a readable trigger_tests.yaml with a skill and valid prompts.")
		r.Complete = false
	}
	for range validation.ValidateEvalBytes(data) {
		r.add("eval.schema", Invalid, evalPath, "", "", "Eval configuration does not match the embedded schema.", "Check required fields, types, and configuration against schemas/eval.schema.json.")
	}
	spec, err := models.ParseEvalSpecOffline(data, evalPath, graders.ValidateConfig)
	if err != nil {
		r.add("eval.configuration", schemaState(err), evalPath, "", "", "Eval could not be decoded or validated offline.", "Check schemaVersion, YAML types, self-contained grader schemas, trials, timeout, and executor-specific settings.")
		addMixedExternalDiagnostic(r, err, evalPath)
		r.Complete = false
		return r
	}
	r.Executor = spec.Config.EngineType
	contextDir := filepath.Join(base, "fixtures")
	if opts.ContextDir != "" {
		contextDir, err = filepath.Abs(opts.ContextDir)
		if err != nil {
			r.untrackedPaths = true
			r.add("context.path", Invalid, evalPath, "", "", "Context directory cannot be resolved.", "Supply an existing local context directory.")
			r.Complete = false
			return r
		}
	}
	r.inputPath(contextDir)
	inspectLockedGraders(r, spec, evalPath)
	applyWorkspaceSkillDefaults(r, spec, opts)
	for _, path := range utils.ResolvePaths(spec.Config.FilteredSkillPaths(), base) {
		r.inputPath(path)
	}
	inspectEvalAgentDirectories(r, spec, triggerSpec, triggerErr, base, evalPath)
	if err := requiredSkillValidator(spec.Config.EngineType)(spec, base); err != nil {
		r.untrackedPaths = true
		r.add("skill.required", Invalid, evalPath, "", "", fmt.Sprintf("Required skills are missing or cannot be parsed in configured eval-level directories: %v", err), "Configure readable skill_directories containing every required_skills declaration; runtime discovery precedence is preserved.")
	}
	inspectCapabilities(r, spec)
	inspectGraders(r, spec.Graders, evalPath, "", contextDir)
	tasks, sources, blockedMocks := discoverTasks(r, spec, base)
	var activeTasks []*models.TestCase
	for _, task := range tasks {
		if task.Active == nil || *task.Active {
			activeTasks = append(activeTasks, task)
		}
	}
	if err := models.ValidateWorkspaceCapture(spec, activeTasks); err != nil {
		r.add("workspace.capture", Invalid, evalPath, "", "", err.Error(), "Use full capture or only supported output/tool graders.")
	}
	inspectWorkspaceCapturePrecheck(r, spec, evalPath)
	taskMocks := blockedMocks
	for _, task := range tasks {
		taskMocks = append(taskMocks, task.MCPMocks)
	}
	if triggerErr != nil || trigger.UsesEvalMCP(triggerSpec, spec.Config.EngineType) {
		// An unresolved phase cannot establish that eval dependencies are unused.
		taskMocks = nil
	}
	inspectMCP(r, spec, base, taskMocks)
	ids := map[string]bool{}
	for i, task := range tasks {
		source := sources[i]
		if strings.TrimSpace(task.TestID) == "" || ids[task.TestID] {
			r.add("task.id", Invalid, source, task.TestID, "", "Task ID is empty or duplicated.", "Assign a unique nonempty ID across all discovered tasks, including disabled tasks.")
		}
		ids[task.TestID] = true
		if models.UsesJudgeEvidence(spec.Graders, task) {
			if _, err := judgeevidence.Selection(spec.Graders, task); err != nil {
				r.add("grader.evidence_selection", Invalid, source, task.TestID, "",
					"Required judge evidence selections conflict, exceed limits, or are unsupported on this platform.",
					"Use at most 64 exact selected files/exclusions, remove evaluator-only conflicts, and use Linux/macOS for selected-file capture.")
			}
		}
		fixtures := contextDir
		if task.ContextRoot != "" {
			// The existing runner uses task context_dir as supplied, relative to cwd.
			fixtures, err = filepath.Abs(task.ContextRoot)
			if err != nil {
				r.untrackedPaths = true
				r.add("context.path", Invalid, source, task.TestID, "", "Task context directory cannot be resolved.", "Use a valid context_dir path.")
				r.Complete = false
			}
		}
		plan := TaskPlan{
			ID: task.TestID, Name: task.DisplayName, Source: source,
			Enabled: task.Active == nil || *task.Active, ContextDir: fixtures,
			Requirements: resolveRequirements(r, task, spec, source),
		}
		r.inputPath(fixtures)
		r.Tasks = append(r.Tasks, plan)
		inspectTask(r, task, spec, source, base, fixtures)
	}
	if len(tasks) == 0 && r.Complete {
		r.add("tasks.empty", Invalid, evalPath, "", "", "No tasks were discovered.", "Supply matching task files or a nonempty selected CSV range.")
	}
	sort.SliceStable(r.Diagnostics, func(i, j int) bool {
		a, b := r.Diagnostics[i], r.Diagnostics[j]
		return strings.Join([]string{a.Source, a.TaskID, a.RequirementID, a.Code, a.Message}, "\x00") <
			strings.Join([]string{b.Source, b.TaskID, b.RequirementID, b.Code, b.Message}, "\x00")
	})
	return r
}

func inspectWorkspaceCapturePrecheck(r *Report, spec *models.EvalSpec, evalPath string) {
	if spec.Config.WorkspaceCapturePrecheck {
		r.add("workspace.capture_precheck", Unresolved, evalPath, "", "",
			"The staged capture check runs only during execution; the materialized workspace and selected Git revision were not checked.",
			"Run the evaluation to check the staged workspace before the initial actor session.")
	}
}

// discoverTasks also returns the declared MCP mocks of each task file that
// could not be decoded, so live-server inspection still accounts for them.
func discoverTasks(r *Report, spec *models.EvalSpec, base string) ([]*models.TestCase, []string, [][]models.MCPMockConfig) {
	if spec.TasksFrom != "" {
		path := spec.TasksFrom
		if !filepath.IsAbs(path) {
			path = filepath.Join(base, path)
		}
		r.inputPath(path)
		tasks, err := dataset.LoadTasks(spec, base, time.Unix(0, 0).UTC())
		if err != nil {
			r.untrackedPaths = true
			r.add("tasks.csv", Invalid, r.Source, "", "", "CSV dataset could not be selected or rendered.", "Check tasks_from containment, CSV headers/rows, range bounds, and template variables.")
			r.Complete = false
			return nil, nil, nil
		}
		sources := make([]string, len(tasks))
		source := spec.TasksFrom
		if !filepath.IsAbs(source) {
			source = filepath.Join(base, source)
		}
		for i := range sources {
			sources[i] = source
		}
		return tasks, sources, nil
	}
	var tasks []*models.TestCase
	var sources []string
	var blockedMocks [][]models.MCPMockConfig
	for _, pattern := range spec.Tasks {
		matches, err := filepath.Glob(r.inputPath(filepath.Join(base, pattern)))
		if err != nil {
			r.untrackedPaths = true
			r.add("tasks.pattern", Invalid, r.Source, "", "", "A task pattern is malformed.", "Use valid glob syntax; at least one task must be discovered across all patterns.")
			r.Complete = false
			continue
		}
		for _, path := range matches {
			data, err := os.ReadFile(r.inputPath(path))
			if err != nil {
				r.untrackedPaths = true
				r.add("task.read", Invalid, path, "", "", "Task file is not readable.", "Use readable YAML task files, not directories.")
				r.Complete = false
				continue
			}
			for range validation.ValidateTaskBytes(data) {
				r.add("task.schema", Invalid, path, "", "", "Task does not match the embedded schema.", "Check id, name, inputs, grader configuration, and requirement metadata against schemas/task.schema.json.")
			}
			var declared struct {
				Inputs struct {
					PromptFile string `yaml:"prompt_file"`
				} `yaml:"inputs"`
			}
			if err := yaml.Unmarshal(data, &declared); err != nil {
				r.untrackedPaths = true
			} else if declared.Inputs.PromptFile != "" {
				r.inputPath(filepath.Join(filepath.Dir(path), declared.Inputs.PromptFile))
			}
			faultErr := models.ValidateTaskFaultSources(data, spec.SchemaVersion)
			task, err := models.ParseTestCaseOffline(data, path, graders.ValidateConfig)
			if err != nil {
				err = errors.Join(err, faultErr)
				r.add("task.configuration", schemaState(err), path, "", "", "Task could not be decoded or validated offline.", "Check prompt/prompt_file, paths, self-contained grader schemas, checkpoints, responder settings, and mocks.")
				addMixedExternalDiagnostic(r, err, path)
				r.Complete = false
				blockedMocks = append(blockedMocks, inspectBlockedTaskMCPMocks(r, spec, data, path, base))
				inspectBlockedTaskUserInput(r, spec, data, path)
				continue
			}
			if faultErr != nil {
				r.add("task.version", Invalid, path, task.TestID, "", "Task mock sequences require explicit enclosing scenario schemaVersion 2.0.", "Select schemaVersion 2.0 with a scenario, or use legacy single responses.")
			}
			if err := task.ValidateForExecutor(spec.Config.EngineType); err != nil {
				r.add("task.executor", Invalid, path, task.TestID, "", "Task settings are incompatible with the configured executor.", "Use copilot-sdk for command or MCP mocks, user_input_responses, and explicit judge reasoning effort.")
			}
			if task.CommandMocks != nil {
				if err := models.ValidateCommandMocksSchemaVersion(spec.SchemaVersion); err != nil {
					r.add("task.version", Invalid, path, task.TestID, "", "Task command mocks require a supported enclosing schemaVersion.", "Select schemaVersion 1.3 or newer for legacy command mocks.")
				}
			}
			inspectTaskUserInput(r, spec, task, path)
			if len(task.MCPMocks) > 0 {
				if err := models.ValidateMCPMocksSchemaVersion(spec); err != nil {
					r.add("task.version", Invalid, path, task.TestID, "", "Task MCP mocks require a supported enclosing schemaVersion.", "Select schemaVersion 1.1 or newer for MCP mocks.")
				}
			}
			tasks = append(tasks, task)
			sources = append(sources, path)
		}
	}
	return tasks, sources, blockedMocks
}

// inspectBlockedTaskMCPMocks checks the MCP mocks of a task whose full decode
// failed, for example on an external matcher schema. Executor, version, name and
// fixture problems stay reported as invalid instead of hiding behind an
// unresolved task. It returns the declared mocks, or nil when even they cannot
// be read.
func inspectBlockedTaskMCPMocks(r *Report, spec *models.EvalSpec, data []byte, path, base string) []models.MCPMockConfig {
	var declared struct {
		ID       string                 `yaml:"id"`
		MCPMocks []models.MCPMockConfig `yaml:"mcp_mocks"`
	}
	if err := yaml.Unmarshal(data, &declared); err != nil || len(declared.MCPMocks) == 0 {
		return nil
	}
	if spec.Config.EngineType != "copilot-sdk" {
		r.add("task.executor", Invalid, path, declared.ID, "", "Task settings are incompatible with the configured executor.", "Use copilot-sdk for command or MCP mocks, user_input_responses, and explicit judge reasoning effort.")
	}
	if err := models.ValidateMCPMocksSchemaVersion(spec); err != nil {
		r.add("task.version", Invalid, path, declared.ID, "", "Task MCP mocks require a supported enclosing schemaVersion.", "Select schemaVersion 1.1 or newer for MCP mocks.")
	}
	for _, mock := range declared.MCPMocks {
		inspectMCPMock(r, spec, mock, base, path, declared.ID)
	}
	return declared.MCPMocks
}

func inspectTaskUserInput(r *Report, spec *models.EvalSpec, task *models.TestCase, path string) {
	if err := models.ValidateTaskUserInput(spec.Config, task); err != nil {
		if !spec.Config.NativeUserInput {
			r.add("task.user_input", Invalid, path, task.TestID, "", "Task user_input_responses require config.native_user_input: true in the eval.", "Enable native_user_input in a scenario eval (schemaVersion 2.0) with executor copilot-sdk.")
			return
		}
		r.add("task.user_input", Invalid, path, task.TestID, "", "Task user_input_responses are invalid.", "Give each entry a string answer and, optionally, a valid question regular expression.")
	}
}

// inspectBlockedTaskUserInput checks the scripted answers of a task whose full
// decode failed, so an unresolved prerequisite cannot hide them.
func inspectBlockedTaskUserInput(r *Report, spec *models.EvalSpec, data []byte, path string) {
	if err := models.ValidateUserInputResponsesDocument(data); err != nil {
		r.add("task.user_input", Invalid, path, "", "", "Task user_input_responses must be an array.", "Omit the field or supply an array of scripted answers.")
		return
	}
	var declared struct {
		ID                 string                            `yaml:"id"`
		UserInputResponses *[]models.UserInputResponseConfig `yaml:"user_input_responses"`
	}
	if err := yaml.Unmarshal(data, &declared); err != nil {
		return
	}
	inspectTaskUserInput(r, spec, &models.TestCase{TestID: declared.ID, UserInputResponses: declared.UserInputResponses}, path)
}

// requiredSkillValidator selects the admission profile used by the executor:
// Harbor exports only SKILL.md directories, so it uses the skill-file profile.
func requiredSkillValidator(engine string) func(*models.EvalSpec, string) error {
	if engine == "harbor" {
		return orchestration.ValidateRequiredSkillConfigurationForSkillFiles
	}
	return orchestration.ValidateRequiredSkillConfiguration
}

func inspectCapabilities(r *Report, spec *models.EvalSpec) {
	state := Verified
	meaning := "Static implementation supports task execution; runtime availability is not assessed."
	switch spec.Config.EngineType {
	case "copilot-sdk":
		r.add("runtime.availability", Unresolved, r.Source, "", "",
			"Model, CLI/SDK installation, authentication, permissions, and live resulting state are not checked offline.",
			"Verify runtime readiness explicitly outside preflight; do not treat a success message as external-state evidence.")
	case "mock":
		meaning = "Deterministic harness only; not evidence of agent quality or live side effects."
	case "process":
		meaning = "External out-of-process executor over JSON-RPC stdio; runtime availability is not verified offline."
		r.add("runtime.availability", Unresolved, r.Source, "", "",
			"External process command, authentication, permissions, and live resulting state are not checked offline.",
			"Verify the configured process command and its credentials explicitly before running.")
	case "harbor":
		meaning = "Static implementation supports Harbor batch execution; provider isolation and runtime availability are not verified."
		r.add("runtime.availability", Unresolved, r.Source, "", "",
			"Harbor installation, static Linux verifier, agent/model credentials and sandbox provider readiness are not checked offline.",
			"Install the optional Harbor CLI, build a same-revision static verifier and verify provider/agent readiness explicitly before running.")
	default:
		state = Unsupported
		meaning = "Executor is not implemented by this reader."
		r.add("runtime.executor", Unsupported, r.Source, "", "", meaning, "Select an implemented executor or a reader that explicitly supports this backend.")
	}
	r.Capabilities = append(r.Capabilities, Capability{Name: "task_execution", State: state, Meaning: meaning})
	caps := models.CapabilitiesForExecutor(spec.Config.EngineType)
	for _, entry := range []struct {
		name      string
		supported bool
	}{
		{"mcp_servers", caps.MCPServers},
		{"command_mocks", caps.CommandMocks},
		{"runtime_tool_boundary", caps.RuntimeToolBoundary},
	} {
		support := Unsupported
		if entry.supported {
			support = Verified
		}
		r.Capabilities = append(r.Capabilities, Capability{Name: entry.name, State: support,
			Meaning: "Static capability only; not proof of configuration enforcement or task success."})
	}
	if !caps.MCPServers && (len(spec.MCPMocks) > 0 || len(spec.Config.ServerConfigs) > 0) {
		r.add("runtime.mcp", Unsupported, r.Source, "", "", "Configured MCP dependencies require an executor with MCP support.", "Use copilot-sdk for MCP execution.")
	}
	if len(spec.Hooks.BeforeRun)+len(spec.Hooks.AfterRun)+len(spec.Hooks.BeforeTask)+len(spec.Hooks.AfterTask) > 0 {
		r.untrackedPaths = true
		r.Dependencies = append(r.Dependencies, Dependency{Kind: "hooks", Name: "lifecycle", Mode: "subprocess", State: Unresolved})
		r.add("hooks.execution", Unresolved, r.Source, "", "", "Lifecycle hooks were not executed.", "Review hook executables and their effects before running the eval.")
	}
}

// inspectMCP inspects eval MCP mocks and live servers. taskMocks holds each
// discovered task's mcp_mocks; a live server that every task replaces with its
// own mock is never started, so its configuration is not inspected.
func inspectMCP(r *Report, spec *models.EvalSpec, base string, taskMocks [][]models.MCPMockConfig) {
	mocked := map[string]bool{}
	for _, mock := range spec.MCPMocks {
		mocked[strings.TrimSpace(mock.Name)] = true
		if models.MCPMockReplacedByEveryTask(mock.Name, taskMocks) {
			inspectReplacedEvalMCPMock(r, spec, mock, base)
			continue
		}
		inspectMCPMock(r, spec, mock, base, r.Source, "")
	}
	names := make([]string, 0, len(spec.Config.ServerConfigs))
	for name := range spec.Config.ServerConfigs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if mocked[name] || models.MCPMockReplacedByEveryTask(name, taskMocks) {
			continue
		}
		r.untrackedPaths = true
		state := Unresolved
		config, ok := spec.Config.ServerConfigs[name].(map[string]any)
		if !ok {
			state = Invalid
		} else {
			serverType, _ := config["type"].(string)
			switch strings.ToLower(serverType) {
			case "", "stdio":
				_, decodeErr := copilotconfig.DecodeMCPStdioServer(config)
				command, ok := config["command"].(string)
				if decodeErr != nil || !ok || strings.TrimSpace(command) == "" {
					state = Invalid
				}
			case "http", "sse":
				_, decodeErr := copilotconfig.DecodeMCPHTTPServer(config)
				url, ok := config["url"].(string)
				if decodeErr != nil || !ok || strings.TrimSpace(url) == "" {
					state = Invalid
				}
			default:
				state = Unsupported
			}
		}
		if state != Unresolved {
			r.add("dependency.mcp_configuration", state, r.Source, "", "", "Live MCP configuration is malformed or its transport is unsupported.", "Use a stdio command or http/sse URL with schema-valid configuration.")
		}
		r.Dependencies = append(r.Dependencies, Dependency{Kind: "mcp", Name: name, Mode: "live", State: state})
		r.add("dependency.live", Unresolved, r.Source, "", "", "A live MCP dependency is declared; its availability, credentials, and effects are not verified.", "Validate live dependencies explicitly outside preflight.")
	}
}

// inspectReplacedEvalMCPMock handles an eval mock that every task replaces by
// name. It is never started, so its fixtures are not read and it is not listed
// as a dependency, but its inline declarations are still validated, as run does.
func inspectReplacedEvalMCPMock(r *Report, spec *models.EvalSpec, mock models.MCPMockConfig, base string) {
	r.add("mock.mcp_replaced", Verified, r.Source, "", "", "Every task replaces this eval MCP mock with its own, so it is never started and its fixtures are not read.", "Remove the eval mock, or keep it for tasks added later; its fixtures are checked once a task uses it.")
	declared, ok := mcpmock.InlineMockDeclarations(mock)
	if !ok {
		return
	}
	cfg, err := mcpmock.FromEvalConfigOfflineWithVersion(declared, base, spec.SchemaVersion)
	if err != nil {
		r.add("mock.mcp", r.schemaFailureState(err), r.Source, "", "", "MCP mock fixtures or matching configuration could not be verified.", "Check fixture files, tool responses, regexes, and self-contained match_schema references.")
		addMixedExternalDiagnostic(r, err, r.Source)
	}
	inspectMCPInputSchemas(r, cfg, base, r.Source, "")
}

// inspectMCPInputSchemas validates the input schemas of resolved mock tools
// offline and returns the worst state found (Verified when all are valid).
func inspectMCPInputSchemas(r *Report, cfg *mcpmock.Config, base, source, taskID string) State {
	state := Verified
	if cfg == nil {
		return state
	}
	for _, tool := range cfg.Tools {
		if tool.InputSchema == nil {
			continue
		}
		_, ok := tool.InputSchema.(map[string]any)
		if !ok {
			state = Invalid
			r.add("mock.input_schema", Invalid, source, taskID, "", "Mock tool input schema is not a JSON object.", "Use an object-valued JSON schema or omit input_schema for the default tool schema.")
			continue
		}
		if err := models.ValidateMCPInputSchemaOffline(tool.InputSchema, filepath.Join(base, "mock-input-schema.json")); err != nil {
			failure := r.schemaFailureState(err)
			if state != Invalid {
				state = failure
			}
			r.add("mock.input_schema", failure, source, taskID, "", "Mock tool input schema could not be verified offline.", "Use valid self-contained JSON schemas.")
		}
	}
	return state
}

// inspectMCPMock verifies one eval or task MCP mock offline. Eval mocks pass an
// empty taskID; task mocks are reported against their task file and identity.
func inspectMCPMock(r *Report, spec *models.EvalSpec, mock models.MCPMockConfig, base, source, taskID string) {
	if mock.Fixtures != "" {
		path := mock.Fixtures
		if !filepath.IsAbs(path) {
			path = filepath.Join(base, path)
		}
		r.inputPath(path)
	}
	state := Verified
	cfg, err := mcpmock.FromEvalConfigOfflineWithVersion(mock, base, spec.SchemaVersion)
	if err != nil {
		r.untrackedPaths = true
		state = r.schemaFailureState(err)
		r.add("mock.mcp", state, source, taskID, "", "MCP mock fixtures or matching configuration could not be verified.", "Check fixture files, tool responses, regexes, and self-contained match_schema references.")
		addMixedExternalDiagnostic(r, err, source)
	}
	if schemaState := inspectMCPInputSchemas(r, cfg, base, source, taskID); schemaState == Invalid || (schemaState != Verified && state != Invalid) {
		state = schemaState
	}
	r.Dependencies = append(r.Dependencies, Dependency{Kind: "mcp", Name: mock.Name, Mode: "mocked", State: state, TaskID: taskID})
	if _, exists := spec.Config.ServerConfigs[strings.TrimSpace(mock.Name)]; exists {
		r.add("mock.mcp_override", Verified, source, taskID, "", "MCP mock replaces the same-named live server configuration.", "Mock output checks the harness, not live service resulting state.")
	}
}

func inspectLockedGraders(r *Report, spec *models.EvalSpec, path string) {
	refs := registry.CollectGraderRefs(spec)
	if len(refs) == 0 {
		return
	}
	r.untrackedPaths = true
	lock, err := models.LoadLockfile(filepath.Join(filepath.Dir(path), models.LockfileName))
	if err != nil {
		r.add("grader.lock", Invalid, path, "", "", "Remote graders require a readable valid waza.lock.", "Run waza get explicitly while online to create immutable pins; preflight never fetches.")
		r.Complete = false
		return
	}
	resolver, err := registry.NewResolver()
	if err != nil {
		r.add("grader.cache", Unresolved, path, "", "", "Local module cache cannot be located.", "Configure WAZA_MODULE_CACHE with a readable local cache.")
		r.Complete = false
		return
	}
	for i, grader := range spec.Graders {
		if grader.Ref == "" {
			continue
		}
		name := grader.Identifier
		state := Verified
		entry, ok := lock.Grader(grader.Ref)
		if !ok {
			state = Invalid
			r.add("grader.lock_entry", Invalid, path, "", "", "A remote grader has no matching lock entry.", "Run waza get explicitly to lock every remote grader reference.")
		} else {
			ref, parseErr := registry.ParseRef(grader.Ref)
			if parseErr != nil {
				state = Invalid
				r.add("grader.ref", Invalid, path, "", "", "Remote grader reference is malformed.", "Use a supported immutable module/export reference.")
			} else {
				preset, loadErr := resolver.LoadLockedGraderOffline(context.Background(), ref, entry)
				if loadErr != nil {
					state = schemaState(loadErr)
					code := "grader.cache_integrity"
					var unavailable *registry.OfflineCacheUnavailableError
					if errors.As(loadErr, &unavailable) {
						state, code = Unresolved, "grader.cache_missing"
					}
					r.add(code, state, path, "", "", "Locked grader is unavailable, untrusted, or inconsistent with its local cache.", "Populate the pinned cache explicitly while online; verify the lock digest and trust remote program graders explicitly.")
					addMixedExternalDiagnostic(r, loadErr, path)
					r.Complete = false
				} else {
					if name == "" {
						name = preset.Identifier
					}
					merged, mergeErr := registry.MergeGraderConfigOffline(preset, grader)
					if mergeErr != nil {
						r.Complete = false
						state = schemaState(mergeErr)
						r.add("grader.merge", state, path, "", "", "Remote preset and local grader configuration conflict or need unavailable schemas.", "Use compatible type/configuration overrides and self-contained schemas for the locked preset.")
						addMixedExternalDiagnostic(r, mergeErr, path)
					} else {
						spec.Graders[i] = merged
						name = merged.Identifier
						validateExpandedGraderForExecutor(r, spec, merged, path)
					}
				}
			}
		}
		r.Dependencies = append(r.Dependencies, Dependency{Kind: "grader", Name: name, Mode: "locked-cache", State: state})
	}
}

func validateExpandedGraderForExecutor(r *Report, spec *models.EvalSpec, grader models.GraderConfig, path string) {
	if err := models.ValidateGraderForExecutor(grader.Identifier, grader.Parameters, spec.Config.EngineType); err != nil {
		r.add("grader.executor", Invalid, path, "", "", err.Error(), "Adjust the locked grader configuration or select an executor that supports it.")
	}
}

// inspectEvalAgentDirectories registers eval-level inputs, verifies trigger
// dependencies, and reports executor capability gaps without starting runtime processes.
func inspectEvalAgentDirectories(r *Report, spec *models.EvalSpec, triggerSpec *trigger.TestSpec, triggerErr error, base, evalPath string) {
	if err := models.ValidateAgentPaths(spec.Config.AgentPaths); err != nil {
		addAgentDirectoryValidationDiagnostic(r, err, evalPath, "")
		return
	}
	if spec.Config.EngineType == "harbor" && len(spec.Config.AgentPaths) > 0 {
		r.add("runtime.agent_directories", Unsupported, evalPath, "", "",
			"Harbor execution does not support custom agent directories.",
			"Use copilot-sdk or remove config.agent_directories.")
	}
	if triggerErr == nil && !trigger.UsesEvalMCP(triggerSpec, spec.Config.EngineType) {
		return
	}
	paths := resolveAndValidateAgentDirectories(r, spec.Config.AgentPaths, base, evalPath, "")
	for _, path := range paths {
		r.inputPath(path)
		checkDirectory(r, path, evalPath, "", "agent.directory")
	}
}

func inspectTask(r *Report, task *models.TestCase, spec *models.EvalSpec, source, base, fixtures string) {
	inspectTaskAgentDirectories(r, task, spec, source, base)
	if len(task.Stimulus.Environment) > 0 {
		r.add("task.environment", Unsupported, source, task.TestID, "",
			"inputs.environment is unsupported and is not applied during task execution.",
			"Remove inputs.environment; configure any required environment outside Waza before starting the process.")
	}
	for _, ref := range task.Stimulus.Resources {
		if !safeResourcePath(ref.Location) {
			r.add("resource.path", Invalid, source, task.TestID, "", "Resource destination is not a bounded relative path.", "Use a workspace-relative path without traversal segments.")
		} else if ref.Body == "" && strings.Contains(filepath.Clean(ref.Location), "..") {
			r.add("resource.path", Invalid, source, task.TestID, "", "File-backed resource path contains '..' and is rejected by the runtime loader.", "Rename the file or path segment to remove '..'; inline resource content does not use the file loader.")
		} else if ref.Body == "" {
			checkFile(r, filepath.Join(fixtures, ref.Location), source, task.TestID, "resource.file")
		}
	}
	for _, path := range append(append([]string{}, spec.Config.InstructionFiles...), task.InstructionFiles...) {
		if !safeWorkspacePath(path) {
			r.add("instruction.path", Invalid, source, task.TestID, "", "Instruction path is not a bounded relative path.", "Use an instruction file within the context directory.")
		} else {
			checkFile(r, filepath.Join(fixtures, path), source, task.TestID, "instruction.file")
		}
	}
	if path, ok := task.Stimulus.Metadata["fixture"].(string); ok && path != "" {
		r.inputPath(filepath.Join(base, path))
	}
	if _, err := orchestration.LoadContextFixtureResources(task, base); err != nil {
		r.untrackedPaths = true
		r.add("context.fixture", Invalid, source, task.TestID, "", "inputs.context.fixture cannot be loaded within the eval directory.", "Use a readable relative fixture file or directory; resolved symlinks must remain within the eval directory.")
	}
	if task.ContextRoot != "" {
		checkDirectory(r, fixtures, source, task.TestID, "context.directory")
	}
	paths := spec.Config.FilteredSkillPaths()
	if len(task.SkillPaths) > 0 {
		paths = task.SkillPaths
	}
	if spec.SkillsDisabledForTask(task.SkillPaths) {
		paths = nil
		message := "Resolved configuration requests disabled skill discovery; execution uses native SDK EnableSkills=false."
		if spec.Config.EngineType == "harbor" {
			message = "Resolved configuration selects no skill files for export; Harbor agent skill discovery is not verified."
		}
		r.add("skills.discovery_disabled", Verified, source, task.TestID, "",
			message,
			"Static intent only; preflight does not initialize a session or verify runtime discovery.")
	}
	paths = utils.ResolvePaths(paths, base)
	for _, path := range paths {
		checkDirectory(r, path, source, task.TestID, "skill.directory")
	}
	inspectBoundaryPolicy(r, task, spec, source, paths)
	for _, repo := range task.Stimulus.Repos {
		path := repo.Source
		checkDirectory(r, path, source, task.TestID, "repository.source")
		r.add("repository.revision", Unresolved, source, task.TestID, "", "The selected Git revision and materialized worktree were not checked; no git process was started.", "Verify the source repository and selected commit before execution.")
	}
	mocks := spec.CommandMocks
	if task.CommandMocks != nil {
		mocks = *task.CommandMocks
	}
	for _, mock := range mocks {
		start := len(r.Diagnostics)
		for _, response := range mock.Responses {
			if response.Fixture != "" {
				checkFile(r, filepath.Join(base, response.Fixture), source, task.TestID, "mock.command_fixture")
			}
			for _, step := range response.Sequence {
				if step.Fixture != "" {
					checkFile(r, filepath.Join(base, step.Fixture), source, task.TestID, "mock.command_fixture")
				}
			}
		}
		state := Verified
		if len(r.Diagnostics) > start {
			state = Invalid
		}
		r.Dependencies = append(r.Dependencies, Dependency{Kind: "command", Name: mock.Name, Mode: "mocked", State: state, TaskID: task.TestID})
	}
	if len(task.MCPMocks) > 0 {
		evalMocks := map[string]bool{}
		for _, mock := range spec.MCPMocks {
			evalMocks[strings.TrimSpace(mock.Name)] = true
		}
		for _, mock := range task.MCPMocks {
			inspectMCPMock(r, spec, mock, base, source, task.TestID)
			if evalMocks[strings.TrimSpace(mock.Name)] {
				r.add("mock.mcp_task_override", Verified, source, task.TestID, "", "Task MCP mock replaces the same-named eval MCP mock for this task.", "Other eval MCP mocks still apply to this task.")
			}
		}
	}
	if task.Stimulus.Responder != nil {
		r.Dependencies = append(r.Dependencies, Dependency{Kind: "responder", Name: "model", Mode: "model", State: Unresolved, TaskID: task.TestID})
		r.add("responder.model", Unresolved, source, task.TestID, "", "Responder model availability is not checked offline.", "Verify the responder model outside preflight.")
	}
	if len(task.Checkpoints) > 0 {
		r.add("checkpoint.scheduling", Unresolved, source, task.TestID, "", "Checkpoint execution is conditional on reaching its turn; responder termination or an earlier stop may skip it.", "Inspect reached-turn/checkpoint evidence after execution.")
	}
	graders := make([]models.GraderConfig, 0, len(task.Validators))
	finalNames := map[string]bool{}
	for _, g := range spec.Graders {
		finalNames[g.Identifier] = true
	}
	for _, g := range task.Validators {
		if finalNames[g.Identifier] {
			r.add("grader.result_collision", Unresolved, source, task.TestID, "", "Final grader names collide; existing results are keyed by name and may overwrite earlier results.", "Use distinct names before joining runtime evidence to scoped declarations.")
		}
		finalNames[g.Identifier] = true
		graders = append(graders, models.GraderConfig{Identifier: g.Identifier, Kind: g.Kind, Parameters: g.Parameters})
	}
	inspectGraders(r, graders, source, task.TestID, fixtures)
	for _, expectation := range []struct {
		name   string
		values []string
	}{
		{"_output_contains", task.Expectation.MustInclude},
		{"_output_not_contains", task.Expectation.MustExclude},
		{"_output_contains_any", task.Expectation.MayInclude},
	} {
		if len(expectation.values) > 0 && finalNames[expectation.name] {
			r.add("grader.result_collision", Unresolved, source, task.TestID, "", "A final grader name collides with a synthesized expectation result and may be overwritten.", "Use distinct names before joining runtime evidence to scoped declarations.")
		}
	}
	for _, checkpoint := range task.Checkpoints {
		var checks []models.GraderConfig
		for _, g := range checkpoint.Graders {
			checks = append(checks, models.GraderConfig{Identifier: g.Identifier, Kind: g.Kind, Parameters: g.Parameters})
		}
		inspectGraders(r, checks, source, task.TestID, fixtures)
	}
}

// inspectTaskAgentDirectories validates effective task roots and reports the
// Harbor executor's unsupported custom-agent discovery capability.
func inspectTaskAgentDirectories(r *Report, task *models.TestCase, spec *models.EvalSpec, source, base string) {
	if task.AgentPaths != nil && len(*task.AgentPaths) > 0 && spec.Config.EngineType == "harbor" {
		r.add("runtime.agent_directories", Unsupported, source, task.TestID, "",
			"Harbor execution does not support custom agent directories.",
			"Use copilot-sdk or remove the task agent_directories override.")
	}
	for _, path := range resolveAndValidateAgentDirectories(r, spec.EffectiveAgentPaths(task.AgentPaths), base, source, task.TestID) {
		checkDirectory(r, path, source, task.TestID, "agent.directory")
	}
}

// resolveAndValidateAgentDirectories prevents resolved paths from changing at
// SDK handoff, where the SDK trims surrounding whitespace.
func resolveAndValidateAgentDirectories(r *Report, raw []string, base, source, task string) []string {
	paths, err := models.ResolveAgentPaths(raw, base)
	if err != nil {
		addAgentDirectoryValidationDiagnostic(r, err, source, task)
		return nil
	}
	return paths
}

func addAgentDirectoryValidationDiagnostic(r *Report, err error, source, task string) {
	r.add("agent.directory", Invalid, source, task, "", err.Error(),
		"Remove leading or trailing whitespace from every raw and resolved agent_directories entry.")
}

// safeResourcePath also applies staging's relative-path rule to resources.
func safeResourcePath(path string) bool {
	return safeWorkspacePath(path) && execution.IsRelativeResourcePath(path)
}

func safeWorkspacePath(path string) bool {
	if path == "" || filepath.Clean(path) == "." || filepath.IsAbs(path) || strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) || filepath.VolumeName(path) != "" {
		return false
	}
	for _, segment := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == ".." {
			return false
		}
	}
	return true
}

func checkFile(r *Report, path, source, task, code string) {
	r.inputPath(path)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		r.untrackedPaths = true
		r.add(code, Invalid, source, task, "", "A required local file is missing or is not a regular file.", "Check the referenced path and its resolution base; preflight does not create fixtures.")
		return
	}
	file, err := os.Open(path)
	if err != nil {
		r.untrackedPaths = true
		r.add(code, Invalid, source, task, "", "A required local file is not readable.", "Grant read access to the referenced local file.")
		return
	}
	if err := file.Close(); err != nil {
		r.untrackedPaths = true
		r.add(code, Invalid, source, task, "", "A required local file could not be closed after inspection.", "Check filesystem access and retry.")
	}
}

func checkDirectory(r *Report, path, source, task, code string) {
	r.inputPath(path)
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		r.untrackedPaths = true
		r.add(code, Invalid, source, task, "", "A required local directory is missing or is not a directory.", "Check the configured path and its resolution base.")
	}
}

// Keep errors classifiable without exposing arbitrary configuration values.
func schemaState(err error) State {
	invalid, external := schemaloader.ClassifyError(err)
	if external && !invalid {
		return Unresolved
	}
	return Invalid
}

func addMixedExternalDiagnostic(r *Report, err error, source string) {
	invalid, external := schemaloader.ClassifyError(err)
	if invalid && external {
		r.add("schema.external_reference", Unresolved, source, "", "", "External schema prerequisites remain unavailable alongside invalid configuration.", "Make grader schemas self-contained before treating the inventory as complete; preflight never loads external schema resources.")
		r.Complete = false
	}
}
