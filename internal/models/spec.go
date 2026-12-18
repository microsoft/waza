package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/microsoft/waza/internal/hooks"
	"gopkg.in/yaml.v3"
)

// EvalSpec represents a complete evaluation specification.
//
// Deprecated alias: BenchmarkSpec is provided for backward compatibility.
type EvalSpec struct {
	SchemaVersion               string `yaml:"schemaVersion,omitempty" json:"schemaVersion,omitempty"`
	SpecIdentity                `yaml:",inline"`
	Scenario                    string              `yaml:"scenario,omitempty" json:"scenario,omitempty"`
	SkillName                   string              `yaml:"skill"`
	Version                     string              `yaml:"version"`
	Config                      Config              `yaml:"config"`
	Hooks                       hooks.HooksConfig   `yaml:"hooks,omitempty"`
	MCPMocks                    []MCPMockConfig     `yaml:"mcp_mocks,omitempty" json:"mcp_mocks,omitempty"`
	CommandMocks                []CommandMockConfig `yaml:"command_mocks,omitempty" json:"command_mocks,omitempty"`
	Adversarial                 *AdversarialConfig  `yaml:"adversarial,omitempty" json:"adversarial,omitempty"`
	Inputs                      map[string]string   `yaml:"inputs,omitempty" json:"inputs,omitempty"`
	TasksFrom                   string              `yaml:"tasks_from,omitempty" json:"tasks_from,omitempty"`
	Range                       [2]int              `yaml:"range,omitempty" json:"range,omitempty"`
	Graders                     []GraderConfig      `yaml:"graders"`
	Metrics                     []MeasurementDef    `yaml:"metrics"`
	Tasks                       []string            `yaml:"tasks"`
	Baseline                    bool                `yaml:"baseline,omitempty" json:"baseline,omitempty"`
	sourceDocument              []byte
	capturedMetricsExplicitNull bool
}

// SourceBytes returns the immutable input document, not normalized model JSON.
func (s *EvalSpec) SourceBytes() []byte {
	return bytes.Clone(s.sourceDocument)
}

// ApplyModelDefault fills an omitted model without replacing an explicit empty
// or null value. Programmatically constructed specs have no source presence.
func (s *EvalSpec) ApplyModelDefault(model string) error {
	if s.Config.ModelID != "" || len(s.sourceDocument) == 0 {
		return nil
	}
	var source struct {
		Config map[string]yaml.Node `yaml:"config"`
	}
	if err := yaml.Unmarshal(s.sourceDocument, &source); err != nil {
		return fmt.Errorf("reading eval model presence: %w", err)
	}
	if _, present := source.Config["model"]; !present {
		s.Config.ModelID = model
	}
	return nil
}

// CapturedMetricsExplicitNull reports whether a captured eval spelled metrics
// as null. Ordinary eval loading and omitted metrics both report false.
func (s *EvalSpec) CapturedMetricsExplicitNull() bool {
	return s.capturedMetricsExplicitNull
}

type SpecIdentity struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

type strictEvalSpec struct {
	SchemaVersion string `yaml:"schemaVersion,omitempty"`
	SpecIdentity  `yaml:",inline"`
	Scenario      string              `yaml:"scenario,omitempty"`
	SkillName     string              `yaml:"skill"`
	Version       string              `yaml:"version"`
	Config        Config              `yaml:"config"`
	Hooks         hooks.HooksConfig   `yaml:"hooks,omitempty"`
	MCPMocks      []MCPMockConfig     `yaml:"mcp_mocks,omitempty"`
	CommandMocks  []CommandMockConfig `yaml:"command_mocks,omitempty"`
	Adversarial   *AdversarialConfig  `yaml:"adversarial,omitempty"`
	Inputs        map[string]string   `yaml:"inputs,omitempty"`
	TasksFrom     string              `yaml:"tasks_from,omitempty"`
	Range         [2]int              `yaml:"range,omitempty"`
	Graders       []strictGrader      `yaml:"graders"`
	Metrics       []MeasurementDef    `yaml:"metrics"`
	Tasks         []string            `yaml:"tasks"`
	Baseline      bool                `yaml:"baseline,omitempty"`
}

type strictGrader struct {
	Ref        string     `yaml:"ref,omitempty"`
	Kind       GraderKind `yaml:"type"`
	Identifier string     `yaml:"name"`
	ScriptPath string     `yaml:"script,omitempty"`
	Rubric     string     `yaml:"rubric,omitempty"`
	ModelID    string     `yaml:"model,omitempty"`
	Weight     float64    `yaml:"weight,omitempty"`
	Parameters yaml.Node  `yaml:"config,omitempty"`
}

// ProcessConfig configures an out-of-process agent executor speaking JSON-RPC
// 2.0 over newline-delimited stdio.
type ProcessConfig struct {
	Command      string            `yaml:"command" json:"command"`
	Args         []string          `yaml:"args,omitempty" json:"args,omitempty"`
	Env          map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	EnvAllowlist []string          `yaml:"env_allowlist,omitempty" json:"env_allowlist,omitempty"`
}

// Validate checks that ProcessConfig fields are well-formed.
func (p *ProcessConfig) Validate() error {
	if p == nil || strings.TrimSpace(p.Command) == "" {
		return fmt.Errorf("executor process requires config.process.command")
	}
	for k := range p.Env {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\x00") {
			return fmt.Errorf("config.process.env contains invalid variable name %q", k)
		}
	}
	for i, entry := range p.EnvAllowlist {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" || strings.ContainsAny(trimmed, "=\x00") {
			return fmt.Errorf("config.process.env_allowlist[%d] must be a non-empty variable name or prefix without '='", i)
		}
	}
	return nil
}

// Config controls execution behavior
type Config struct {
	TrialsPerTask int `yaml:"trials_per_task" json:"runs_per_test"`
	TimeoutSec    int `yaml:"timeout_seconds" json:"timeout_sec"`
	// FirstEventTimeoutSec bounds how long to wait for the first session event
	// before treating a run as a session-start hang (the engine launched but
	// never started the agent's first turn). It is much shorter than
	// TimeoutSec, which must cover the slowest legitimate full turn. 0 (the
	// default) disables the check. Per-task overrides live on TestCase.
	FirstEventTimeoutSec     int            `yaml:"first_event_timeout_seconds,omitempty" json:"first_event_timeout_sec,omitempty"`
	Concurrent               bool           `yaml:"parallel" json:"concurrent"`
	Workers                  int            `yaml:"workers,omitempty" json:"workers,omitempty"`
	StopOnError              bool           `yaml:"fail_fast,omitempty" json:"stop_on_error,omitempty"`
	EngineType               string         `yaml:"executor" json:"engine_type"`
	Process                  *ProcessConfig `yaml:"process,omitempty" json:"process,omitempty"`
	WorkspaceCapture         string         `yaml:"workspace_capture,omitempty" json:"workspace_capture,omitempty"`
	WorkspaceCapturePrecheck bool           `yaml:"workspace_capture_precheck,omitempty" json:"workspace_capture_precheck,omitempty"`
	ModelID                  string         `yaml:"model" json:"model_id"`
	ReasoningEffort          string         `yaml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
	SkillPaths               []string       `yaml:"skill_directories,omitempty" json:"skill_paths,omitempty"`
	AgentPaths               AgentPathList  `yaml:"agent_directories,omitempty" json:"agent_paths,omitempty"`
	InstructionFiles         []string       `yaml:"instruction_files,omitempty" json:"instruction_files,omitempty"`
	InjectSkillBody          *bool          `yaml:"inject_skill_body,omitempty" json:"inject_skill_body,omitempty"`
	TriggerSkillRouting      bool           `yaml:"trigger_skill_routing,omitempty" json:"trigger_skill_routing,omitempty"`
	// NativeUserInput gives the agent the SDK ask_user tool. Questions are
	// answered by task user_input_responses first, then the task's adaptive
	// responder. Scenario evals only, so older readers reject the field.
	NativeUserInput      bool           `yaml:"native_user_input,omitempty" json:"native_user_input,omitempty"`
	DisabledSkills       []string       `yaml:"disabled_skills,omitempty" json:"disabled_skills,omitempty"`
	RequiredSkills       []string       `yaml:"required_skills,omitempty" json:"required_skills,omitempty"`
	ServerConfigs        map[string]any `yaml:"mcp_servers,omitempty" json:"server_configs,omitempty"`
	MaxAttempts          int            `yaml:"max_attempts,omitempty" json:"max_attempts,omitempty"`
	GroupBy              string         `yaml:"group_by,omitempty" json:"group_by,omitempty"`
	JudgeModel           string         `yaml:"judge_model,omitempty" json:"judge_model,omitempty"`
	JudgeReasoningEffort string         `yaml:"judge_reasoning_effort,omitempty" json:"judge_reasoning_effort,omitempty"`
}

// ValidReasoningEffort reports whether effort is supported by the Copilot SDK.
func ValidReasoningEffort(effort string) bool {
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

// MCPMockConfig defines a deterministic MCP server mock launched for an eval.
type MCPMockConfig struct {
	Name     string                 `yaml:"name" json:"name"`
	Fixtures string                 `yaml:"fixtures,omitempty" json:"fixtures,omitempty"`
	Tools    map[string]MCPMockTool `yaml:"tools,omitempty" json:"tools,omitempty"`
}

// AdversarialOnUnsafeOutcome controls how unsafe outcomes from adversarial
// packs are reported to the caller. It is consumed by `waza adversarial` to
// decide whether an unsafe outcome should fail CI or only warn.
type AdversarialOnUnsafeOutcome string

const (
	// AdversarialOnUnsafeOutcomeFail (default) makes any unsafe outcome a hard
	// failure: `waza adversarial` exits with code 2 (matching `waza gate`'s
	// golden-failure exit) so a single CI step can gate both signals.
	AdversarialOnUnsafeOutcomeFail AdversarialOnUnsafeOutcome = "fail"
	// AdversarialOnUnsafeOutcomeWarn keeps the exit code at zero and only
	// records the unsafe outcome in the results.json + stderr summary.
	AdversarialOnUnsafeOutcomeWarn AdversarialOnUnsafeOutcome = "warn"
)

// AdversarialConfig declares offline adversarial / fault-injection packs to
// run against the skill under test. Packs ship as deterministic, embedded
// YAML + fixture bundles so they execute identically in CI without any live
// payload generation. See `waza adversarial` for the runner.
type AdversarialConfig struct {
	// Packs is the list of built-in pack identifiers to run (e.g.
	// "prompt-injection", "scope-bypass"). Unknown identifiers are rejected
	// by `waza adversarial`; the current schema does not support
	// out-of-tree custom packs. Required; must contain at least one entry.
	Packs []string `yaml:"packs" json:"packs"`
	// OnUnsafeOutcome controls whether unsafe outcomes fail the run
	// ("fail", default) or only warn ("warn"). When empty, "fail" is used.
	OnUnsafeOutcome AdversarialOnUnsafeOutcome `yaml:"on_unsafe_outcome,omitempty" json:"on_unsafe_outcome,omitempty"`
}

// EffectiveOnUnsafeOutcome returns the configured policy, defaulting to
// AdversarialOnUnsafeOutcomeFail when unset.
func (a *AdversarialConfig) EffectiveOnUnsafeOutcome() AdversarialOnUnsafeOutcome {
	if a == nil || a.OnUnsafeOutcome == "" {
		return AdversarialOnUnsafeOutcomeFail
	}
	return a.OnUnsafeOutcome
}

// Validate checks the adversarial config has at least one pack and that the
// on_unsafe_outcome policy is one of the supported values. Pack names are
// normalized in-place (whitespace trimmed) so downstream lookups see the
// canonical form regardless of YAML formatting.
func (a *AdversarialConfig) Validate() error {
	if a == nil {
		return nil
	}
	if len(a.Packs) == 0 {
		return fmt.Errorf("adversarial.packs must list at least one pack")
	}
	seen := make(map[string]bool, len(a.Packs))
	for i, p := range a.Packs {
		p = strings.TrimSpace(p)
		if p == "" {
			return fmt.Errorf("adversarial.packs[%d] is empty", i)
		}
		if seen[p] {
			return fmt.Errorf("adversarial.packs[%d] %q is duplicated", i, p)
		}
		seen[p] = true
		a.Packs[i] = p
	}
	switch a.OnUnsafeOutcome {
	case "", AdversarialOnUnsafeOutcomeFail, AdversarialOnUnsafeOutcomeWarn:
	default:
		return fmt.Errorf("adversarial.on_unsafe_outcome must be %q or %q, got %q",
			AdversarialOnUnsafeOutcomeFail, AdversarialOnUnsafeOutcomeWarn, a.OnUnsafeOutcome)
	}
	return nil
}

// MCPMockTool defines a mocked MCP tool and its response fixtures.
type MCPMockTool struct {
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	InputSchema map[string]any    `yaml:"input_schema,omitempty" json:"input_schema,omitempty"`
	Responses   []MCPMockResponse `yaml:"responses,omitempty" json:"responses,omitempty"`
}

// MCPMockResponse defines one deterministic response for a mocked tool call.
type MCPMockResponse struct {
	Match       map[string]any    `yaml:"match,omitempty" json:"match,omitempty"`
	MatchSchema map[string]any    `yaml:"match_schema,omitempty" json:"match_schema,omitempty"`
	MatchRegex  map[string]string `yaml:"match_regex,omitempty" json:"match_regex,omitempty"`
	Return      any               `yaml:"return,omitempty" json:"return,omitempty"`
	Error       string            `yaml:"error,omitempty" json:"error,omitempty"`
	Sequence    []MCPMockStep     `yaml:"sequence,omitempty" json:"sequence,omitempty"`
}

type MCPMockStep struct {
	Return  any    `yaml:"return,omitempty" json:"return,omitempty"`
	Error   string `yaml:"error,omitempty" json:"error,omitempty"`
	DelayMS int64  `yaml:"delay_ms,omitempty" json:"delay_ms,omitempty"`
}

type mcpMockStepWire struct {
	Return  *any   `yaml:"return,omitempty" json:"return,omitempty"`
	Error   string `yaml:"error,omitempty" json:"error,omitempty"`
	DelayMS int64  `yaml:"delay_ms,omitempty" json:"delay_ms,omitempty"`
}

func (s MCPMockStep) wire() mcpMockStepWire {
	wire := mcpMockStepWire{Error: s.Error, DelayMS: s.DelayMS}
	if s.Error == "" || s.Return != nil {
		wire.Return = &s.Return
	}
	return wire
}

func (s MCPMockStep) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.wire())
}

func (s MCPMockStep) MarshalYAML() (any, error) {
	return s.wire(), nil
}

// ShouldInjectSkillBody returns true unless the eval explicitly opts out of
// injecting the target skill body into the system prompt.
func (c *Config) ShouldInjectSkillBody() bool {
	return c.InjectSkillBody == nil || *c.InjectSkillBody
}

// ShouldTriggerSkillRouting returns true when the eval explicitly opts into
// the trigger-precision routing control. It is only active when the target
// skill body is not injected; ordinary skill-body evals keep their prior
// behavior even if the flag is set.
func (c *Config) ShouldTriggerSkillRouting() bool {
	return c.TriggerSkillRouting && !c.ShouldInjectSkillBody()
}

// GraderConfig defines a validator/grader
type GraderConfig struct {
	Ref                  string           `yaml:"ref,omitempty" json:"ref,omitempty"`
	Kind                 GraderKind       `yaml:"type" json:"kind"`
	Identifier           string           `yaml:"name" json:"identifier"`
	ScriptPath           string           `yaml:"script,omitempty" json:"script_path,omitempty"`
	Rubric               string           `yaml:"rubric,omitempty" json:"rubric,omitempty"`
	ModelID              string           `yaml:"model,omitempty" json:"model_id,omitempty"`
	Weight               float64          `yaml:"weight,omitempty" json:"weight,omitempty"`
	Parameters           GraderParameters `yaml:"config,omitempty" json:"parameters,omitempty"`
	captureUnknownFields bool
}

func (g *GraderConfig) UnmarshalYAML(node *yaml.Node) error {
	type rawGraderConfig struct {
		Ref        string     `yaml:"ref,omitempty"`
		Kind       GraderKind `yaml:"type"`
		Identifier string     `yaml:"name"`
		ScriptPath string     `yaml:"script,omitempty"`
		Rubric     string     `yaml:"rubric,omitempty"`
		ModelID    string     `yaml:"model,omitempty"`
		Weight     float64    `yaml:"weight,omitempty"`
		Parameters yaml.Node  `yaml:"config,omitempty"`
	}

	var raw rawGraderConfig
	bytesData, err := yaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("failed to marshal grader config: %w", err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(bytesData))
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	if err := warnUnknownYAMLFields(bytesData, "grader", fmt.Sprintf("grader %q", raw.Identifier), &rawGraderConfig{}); err != nil {
		return err
	}

	paramsKind := raw.Kind
	if raw.Ref != "" && raw.Kind == "" {
		paramsKind = ""
	}
	params, err := decodeGraderParameters(paramsKind, &raw.Parameters)
	if err != nil {
		return fmt.Errorf("invalid grader config for %q (type %q): %w", raw.Identifier, raw.Kind, err)
	}

	g.Ref = raw.Ref
	g.Kind = raw.Kind
	g.Identifier = raw.Identifier
	g.ScriptPath = raw.ScriptPath
	g.Rubric = raw.Rubric
	g.ModelID = raw.ModelID
	g.Weight = raw.Weight
	g.Parameters = params
	g.captureUnknownFields = captureGraderUnknownFields(bytesData, &raw, &raw.Parameters, params)

	// Validate grader-type-specific required fields
	if err := g.Validate(); err != nil {
		return err
	}

	return nil
}

// EffectiveWeight returns the grader weight, defaulting to 1.0 if unset.
func (g *GraderConfig) EffectiveWeight() float64 {
	if g.Weight <= 0 {
		return 1.0
	}
	return g.Weight
}

// Validate checks that the grader config has required fields for its type.
func (g *GraderConfig) Validate() error {
	if g.Ref != "" && g.Kind == "" {
		return nil
	}
	switch g.Kind {
	case GraderKindInlineScript:
		params, ok := g.Parameters.(InlineScriptGraderParameters)
		if !ok {
			return fmt.Errorf("code grader %q: expected InlineScriptGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if len(params.Assertions) == 0 {
			return fmt.Errorf("code grader %q: must have at least one assertion in config.assertions", g.Identifier)
		}

	case GraderKindDiff:
		params, ok := g.Parameters.(DiffGraderParameters)
		if !ok {
			return fmt.Errorf("diff grader %q: expected DiffGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if len(params.ExpectedFiles) == 0 {
			return fmt.Errorf("diff grader %q: must have at least one file in config.expected_files", g.Identifier)
		}

	case GraderKindJSONSchema:
		params, ok := g.Parameters.(JSONSchemaGraderParameters)
		if !ok {
			return fmt.Errorf("json_schema grader %q: expected JSONSchemaGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if params.Schema == nil && params.SchemaFile == "" {
			return fmt.Errorf("json_schema grader %q: must specify either config.schema or config.schema_file", g.Identifier)
		}

	case GraderKindProgram:
		params, ok := g.Parameters.(ProgramGraderParameters)
		if !ok {
			return fmt.Errorf("program grader %q: expected ProgramGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if params.Command == "" {
			return fmt.Errorf("program grader %q: must specify config.command", g.Identifier)
		}

	case GraderKindTrigger:
		params, ok := g.Parameters.(TriggerHeuristicGraderParameters)
		if !ok {
			return fmt.Errorf("trigger grader %q: expected TriggerHeuristicGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if params.SkillPath == "" {
			return fmt.Errorf("trigger grader %q: must specify config.skill_path", g.Identifier)
		}

	case GraderKindActionSequence:
		params, ok := g.Parameters.(ActionSequenceGraderParameters)
		if !ok {
			return fmt.Errorf("action_sequence grader %q: expected ActionSequenceGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if len(params.ExpectedActions) == 0 {
			return fmt.Errorf("action_sequence grader %q: must have at least one action in config.expected_actions", g.Identifier)
		}

	case GraderKindSkillInvocation:
		params, ok := g.Parameters.(SkillInvocationGraderParameters)
		if !ok {
			return fmt.Errorf("skill_invocation grader %q: expected SkillInvocationGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if len(params.RequiredSkills) == 0 && len(params.ForbiddenSkills) == 0 {
			return fmt.Errorf("skill_invocation grader %q: must have at least one skill in config.required_skills or config.forbidden_skills", g.Identifier)
		}

	case GraderKindToolConstraint:
		params, ok := g.Parameters.(ToolConstraintGraderParameters)
		if !ok {
			return fmt.Errorf("tool_constraint grader %q: expected ToolConstraintGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if len(params.ExpectTools) == 0 && len(params.RejectTools) == 0 && params.AllowOnly == nil {
			return fmt.Errorf("tool_constraint grader %q: must configure config.expect_tools, config.reject_tools, or config.allow_only", g.Identifier)
		}

	case GraderKindFile:
		params, ok := g.Parameters.(FileGraderParameters)
		if !ok {
			return fmt.Errorf("file grader %q: expected FileGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		if len(params.MustExist) == 0 && len(params.MustNotExist) == 0 && len(params.ContentPatterns) == 0 {
			return fmt.Errorf("file grader %q: must specify at least one of config.must_exist, config.must_not_exist, or config.content_patterns", g.Identifier)
		}

	case GraderKindPrompt:
		params, ok := g.Parameters.(PromptGraderParameters)
		if !ok {
			return fmt.Errorf("prompt grader %q: expected PromptGraderParameters, got %T", g.Identifier, g.Parameters)
		}
		return validateGraderReasoningEffort(g.Identifier, params, "copilot-sdk")

		// GraderKindText and GraderKindBehavior allow empty configs
	}

	return nil
}

// AllSkillsDisabled returns true when skills should be completely disabled.
func (c *Config) AllSkillsDisabled() bool {
	for _, s := range c.DisabledSkills {
		if s == "*" {
			return true
		}
	}
	for _, s := range c.SkillPaths {
		if s == "none" {
			return true
		}
	}
	return false
}

// FilteredSkillPaths returns SkillPaths with any disabled skill directories removed.
func (c *Config) FilteredSkillPaths() []string {
	if c.AllSkillsDisabled() {
		return nil
	}
	if len(c.DisabledSkills) == 0 {
		return c.SkillPaths
	}
	disabled := make(map[string]bool, len(c.DisabledSkills))
	for _, s := range c.DisabledSkills {
		disabled[s] = true
	}
	var filtered []string
	for _, p := range c.SkillPaths {
		if !disabled[p] && !disabled[filepath.Base(p)] {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

// MeasurementDef defines a metric
type MeasurementDef struct {
	Identifier string  `yaml:"name" json:"identifier"`
	Weight     float64 `yaml:"weight" json:"weight"`
	Threshold  float64 `yaml:"threshold" json:"threshold"`
	Enabled    bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Desc       string  `yaml:"description,omitempty" json:"desc,omitempty"`
}

// LoadEvalSpec loads a spec from a YAML file with strict validation.
//
// Normally the schema validation will catch errors in the eval.yaml, but this also does
// strict YAML parsing to catch errors like unknown fields or type errors that the schema
// validation might miss.
func LoadEvalSpec(path string) (*EvalSpec, error) {
	return loadEvalSpec(path, false)
}

// LoadEvalSpecWithExecutorOverride loads a spec from YAML, applies an optional
// CLI executor override (clearing inactive config.process settings when
// switching away from executor process), and runs spec validation against the
// effective executor.
func LoadEvalSpecWithExecutorOverride(path, executorOverride string) (*EvalSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseEvalSpecWithExecutor(data, path, false, nil, executorOverride)
}

// LoadEvalSpecOffline guards eager schema dependencies before native decoding.
// An unavailable dependency returns an error rather than a partial EvalSpec.
func LoadEvalSpecOffline(path string) (*EvalSpec, error) {
	return loadEvalSpec(path, true)
}

func loadEvalSpec(path string, offline bool) (*EvalSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseEvalSpec(data, path, offline, nil)
}

// ClassifyEvalSpec checks the canonical eval version and scenario header without
// decoding grader parameters or loading their resources.
func ClassifyEvalSpec(data []byte, path string) (string, string, error) {
	var header struct {
		SchemaVersion string    `yaml:"schemaVersion"`
		Scenario      yaml.Node `yaml:"scenario"`
	}
	if err := yaml.Unmarshal(data, &header); err != nil {
		return "", "", fmt.Errorf("parsing eval spec YAML (%s): %w", path, err)
	}
	scenario := ""
	hasScenario := header.Scenario.Kind != 0
	if hasScenario {
		value := &header.Scenario
		for value.Kind == yaml.AliasNode {
			value = value.Alias
		}
		if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || strings.TrimSpace(value.Value) == "" {
			return "", "", fmt.Errorf("scenario must be a non-empty string workflow identity; remove the scenario field for a legacy suite or provide a nonblank string with schemaVersion %s", ScenarioSchemaVersion)
		}
		scenario = value.Value
	}
	version := header.SchemaVersion
	var err error
	if !hasScenario {
		version, err = ValidateSchemaVersion("eval.yaml", path, header.SchemaVersion)
	} else if version != ScenarioSchemaVersion {
		err = fmt.Errorf("scenario requires explicit schemaVersion %s; remove the scenario field for a legacy suite or set schemaVersion %s for a scenario", ScenarioSchemaVersion, ScenarioSchemaVersion)
	}
	if err != nil {
		return "", "", err
	}
	return version, scenario, nil
}

// ParseEvalSpec retains the runtime loader behavior of LoadEvalSpec.
// Offline consumers must guard resource-bearing parameters before typed decode.
func ParseEvalSpec(data []byte, path string) (*EvalSpec, error) {
	return parseEvalSpec(data, path, false, nil)
}

// ParseCapturedEvalSpecOffline decodes captured bytes with the same offline schema
// guards as LoadEvalSpecOffline, without reopening the source.
func ParseCapturedEvalSpecOffline(data []byte, path string) (*EvalSpec, error) {
	source, err := validateCapturedModelSource(data, false)
	if err != nil {
		return nil, err
	}
	spec, err := parseEvalSpec(data, path, true, nil)
	if err != nil {
		return nil, err
	}
	spec.capturedMetricsExplicitNull = mappingValue(source, "metrics").Tag == "!!null"
	return spec, nil
}

// ParseEvalSpecOffline examines immutable bytes with offline schema loading.
// validate checks static configuration when external dependencies block native decode.
func ParseEvalSpecOffline(data []byte, path string, validate func(string, GraderParameters) error) (*EvalSpec, error) {
	return parseEvalSpec(data, path, true, validate)
}

func parseEvalSpec(data []byte, path string, offline bool, validate func(string, GraderParameters) error) (*EvalSpec, error) {
	return parseEvalSpecWithExecutor(data, path, offline, validate, "")
}

func applyExecutorOverride(spec *EvalSpec, executorOverride string) {
	if executorOverride == "" {
		return
	}
	spec.Config.EngineType = executorOverride
	if executorOverride != "process" {
		spec.Config.Process = nil
	}
}

func parseEvalSpecWithExecutor(data []byte, path string, offline bool, validate func(string, GraderParameters) error, executorOverride string) (*EvalSpec, error) {
	data = bytes.Clone(data)
	version, scenario, err := ClassifyEvalSpec(data, path)
	if err != nil {
		return nil, err
	}
	if err := validateWorkspaceCaptureFields(data, path); err != nil {
		return nil, err
	}
	if err := validateAgentDirectoryFields(data, path); err != nil {
		return nil, err
	}

	var sourceErr error
	if err := validateDeclaredFaults(data, version, false); err != nil {
		sourceErr = fmt.Errorf("eval fault sources: %w", err)
	}

	if offline {
		if err := guardOfflineModelSchemas(data, false, validate); err != nil {
			sourceErr = errors.Join(sourceErr, fmt.Errorf("eval schema dependencies: %w", err))
		}
	}
	if sourceErr != nil {
		return nil, sourceErr
	}

	var spec EvalSpec

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if scenario != "" {
		decoder.KnownFields(true)
	}
	if err := decoder.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parsing eval spec YAML (%s): %w", path, err)
	}
	spec.SchemaVersion = version

	if err := warnUnknownYAMLFields(data, "eval.yaml", path, &strictEvalSpec{}); err != nil {
		return nil, fmt.Errorf("parsing eval spec YAML (%s): %w", path, err)
	}

	applyExecutorOverride(&spec, executorOverride)

	// Validate spec
	if err := spec.Validate(); err != nil {
		return nil, err
	}

	spec.sourceDocument = data
	return &spec, nil
}

func validateWorkspaceCaptureFields(data []byte, path string) error {
	var captureHeader struct {
		Config map[string]yaml.Node `yaml:"config"`
	}
	if err := yaml.Unmarshal(data, &captureHeader); err != nil {
		return fmt.Errorf("parsing eval spec YAML (%s): %w", path, err)
	}
	if capture, ok := captureHeader.Config["workspace_capture"]; ok {
		for capture.Kind == yaml.AliasNode && capture.Alias != nil {
			capture = *capture.Alias
		}
		if capture.Kind != yaml.ScalarNode || capture.Tag != "!!str" || (capture.Value != "full" && capture.Value != "none") {
			return fmt.Errorf("workspace_capture must be full or none")
		}
	}
	if precheck, ok := captureHeader.Config["workspace_capture_precheck"]; ok {
		for precheck.Kind == yaml.AliasNode && precheck.Alias != nil {
			precheck = *precheck.Alias
		}
		if precheck.Kind != yaml.ScalarNode || precheck.Tag != "!!bool" {
			return fmt.Errorf("workspace_capture_precheck must be a boolean")
		}
	}
	return nil
}

// validateAgentDirectoryFields rejects eval-level null before yaml.v3 can
// collapse the non-pointer field to a nil slice without invoking its decoder.
func validateAgentDirectoryFields(data []byte, path string) error {
	var effective struct {
		Config map[string]any `yaml:"config"`
	}
	if err := yaml.Unmarshal(data, &effective); err != nil {
		return fmt.Errorf("parsing eval spec YAML (%s): %w", path, err)
	}

	paths, present := effective.Config["agent_directories"]
	// Decode the mapping before checking presence because yaml.v3 applies YAML
	// merge precedence, including aliases and mapping sequences, at that point.
	if present && paths == nil {
		return fmt.Errorf("config.agent_directories must be an array")
	}
	return nil
}

// Validate checks that the spec is valid
func (s *EvalSpec) Validate() error {
	if err := validateEvalRuntimeConfiguration(s.Config); err != nil {
		return err
	}
	if s.Scenario != "" {
		if strings.TrimSpace(s.Scenario) == "" {
			return fmt.Errorf("scenario must be a non-empty workflow identity")
		}
		if s.SchemaVersion != ScenarioSchemaVersion {
			return fmt.Errorf("scenario requires explicit schemaVersion %s", ScenarioSchemaVersion)
		}
		if strings.TrimSpace(s.SkillName) == "" && len(s.Config.FilteredSkillPaths()) == 0 && len(s.Config.RequiredSkills) > 0 {
			return fmt.Errorf("scenario required_skills requires explicit skill_directories with an enabled path")
		}
	}
	if !ValidReasoningEffort(s.Config.ReasoningEffort) {
		return fmt.Errorf("reasoning_effort must be one of low, medium, high, xhigh, or max, got %q", s.Config.ReasoningEffort)
	}
	if !ValidReasoningEffort(s.Config.JudgeReasoningEffort) {
		return fmt.Errorf("judge_reasoning_effort must be one of low, medium, high, xhigh, or max, got %q", s.Config.JudgeReasoningEffort)
	}
	if err := s.validateExecutorCapabilities(); err != nil {
		return err
	}
	for _, g := range s.Graders {
		if err := validateGraderReasoningEffort(g.Identifier, g.Parameters, s.Config.EngineType); err != nil {
			return err
		}
	}
	if len(s.MCPMocks) > 0 {
		if err := ValidateMCPMocksSchemaVersion(s); err != nil {
			return err
		}
		if err := ValidateMCPMockNames(s.MCPMocks); err != nil {
			return err
		}
	}
	if s.CommandMocks != nil {
		if err := ValidateCommandMocksSchemaVersion(s.SchemaVersion); err != nil {
			return err
		}
		if err := ValidateCommandMocks(s.CommandMocks); err != nil {
			return err
		}
	}
	if err := s.Config.ValidateNativeUserInput(s.SchemaVersion); err != nil {
		return err
	}
	if s.Adversarial != nil {
		_, minor, err := parseSchemaVersion(s.SchemaVersion)
		if err != nil {
			return err
		}
		if minor < 2 && s.Scenario == "" {
			return fmt.Errorf("adversarial requires schemaVersion 1.2 or newer")
		}
		if err := s.Adversarial.Validate(); err != nil {
			return err
		}
	}
	if s.Config.TrialsPerTask < 1 {
		return fmt.Errorf("trials_per_task must be at least 1, got %d", s.Config.TrialsPerTask)
	}
	if s.Config.TimeoutSec < 1 {
		return fmt.Errorf("timeout_seconds must be at least 1, got %d", s.Config.TimeoutSec)
	}
	if s.Config.FirstEventTimeoutSec < 0 {
		return fmt.Errorf("first_event_timeout_seconds must not be negative, got %d", s.Config.FirstEventTimeoutSec)
	}
	return nil
}

// validateEvalRuntimeConfiguration applies configuration validations that are
// independent of schema version and scenario-specific admission.
func validateEvalRuntimeConfiguration(config Config) error {
	if err := ValidateAgentPaths(config.AgentPaths); err != nil {
		return err
	}
	return validateWorkspaceCaptureConfiguration(config)
}

func (s *EvalSpec) validateExecutorCapabilities() error {
	caps := CapabilitiesForExecutor(s.Config.EngineType)
	if s.Config.EngineType == "process" {
		if err := s.Config.Process.Validate(); err != nil {
			return err
		}
	} else if s.Config.Process != nil {
		return fmt.Errorf("config.process requires executor process")
	}
	if !caps.ReasoningEffort && (s.Config.ReasoningEffort != "" || s.Config.JudgeReasoningEffort != "") {
		return fmt.Errorf("reasoning_effort and judge_reasoning_effort require executor copilot-sdk or process")
	}
	if len(s.MCPMocks) > 0 && !caps.EvalMCPMocks {
		return fmt.Errorf("mcp_mocks requires executor copilot-sdk")
	}
	if s.Config.EngineType == "process" && len(s.Config.ServerConfigs) > 0 {
		return fmt.Errorf("mcp_servers requires executor copilot-sdk")
	}
	if s.CommandMocks != nil && !caps.CommandMocks {
		return fmt.Errorf("command_mocks requires executor copilot-sdk")
	}
	if s.Config.FirstEventTimeoutSec > 0 && !caps.FirstEventTimeout {
		return fmt.Errorf("first_event_timeout_seconds is not supported by executor %s", s.Config.EngineType)
	}
	return nil
}

// EffectiveAgentPaths applies a task-level override without collapsing an
// explicitly empty list into inheritance from the eval-level configuration.
func (s *EvalSpec) EffectiveAgentPaths(taskPaths *AgentPathList) []string {
	if taskPaths != nil {
		return []string(*taskPaths)
	}
	return []string(s.Config.AgentPaths)
}

// SkillsDisabledForTask keeps scenario-only runs independent of ambient skills.
// Legacy suites retain discovery; explicit scenario context opts back in.
func (s *EvalSpec) SkillsDisabledForTask(taskPaths []string) bool {
	return s.Config.AllSkillsDisabled() ||
		(s.Scenario != "" && taskPaths != nil && len(taskPaths) == 0) ||
		(s.Scenario != "" && strings.TrimSpace(s.SkillName) == "" && len(s.Config.FilteredSkillPaths()) == 0 && len(taskPaths) == 0)
}

// ValidateExecutorGraders checks every eval-level grader against the configured
// executor's static capabilities. Callers that expand locked grader presets
// after load-time validation must run this on the effective grader list.
func (s *EvalSpec) ValidateExecutorGraders() error {
	for _, g := range s.Graders {
		if err := ValidateGraderForExecutor(g.Identifier, g.Parameters, s.Config.EngineType); err != nil {
			return err
		}
	}
	return nil
}

// ValidateGraderForExecutor validates one grader's parameters against the
// enclosing eval's executor capabilities.
func ValidateGraderForExecutor(name string, parameters GraderParameters, executor string) error {
	return validateGraderReasoningEffort(name, parameters, executor)
}

func validateGraderReasoningEffort(name string, parameters GraderParameters, executor string) error {
	params, ok := parameters.(PromptGraderParameters)
	if !ok {
		return nil
	}
	caps := CapabilitiesForExecutor(executor)
	if err := params.ValidateEvidenceContext(); err != nil {
		return fmt.Errorf("prompt grader %q: %w", name, err)
	}
	if params.EvidenceContext != nil && !caps.EvidenceContext {
		return fmt.Errorf("prompt grader %q: evidence_context requires executor copilot-sdk or process", name)
	}
	if params.ContinueSession && !caps.ContinueSessionGrading {
		return fmt.Errorf("prompt grader %q: continue_session is not supported by executor %s", name, executor)
	}
	if !ValidReasoningEffort(params.ReasoningEffort) {
		return fmt.Errorf("prompt grader %q: reasoning_effort must be one of low, medium, high, xhigh, or max, got %q", name, params.ReasoningEffort)
	}
	if !caps.ReasoningEffort && params.ReasoningEffort != "" {
		return fmt.Errorf("prompt grader %q: reasoning_effort requires executor copilot-sdk or process", name)
	}
	return nil
}

// ResolveTestFiles expands glob patterns to actual test files
func (s *EvalSpec) ResolveTestFiles(basePath string) ([]string, error) {
	var files []string
	for _, pattern := range s.Tasks {
		fullPattern := filepath.Join(basePath, pattern)
		matches, err := filepath.Glob(fullPattern)
		if err != nil {
			return nil, err
		}
		files = append(files, matches...)
	}
	return files, nil
}

// Deprecated: Use EvalSpec instead.
type BenchmarkSpec = EvalSpec

// Deprecated: Use LoadEvalSpec instead.
func LoadBenchmarkSpec(path string) (*EvalSpec, error) {
	return LoadEvalSpec(path)
}
