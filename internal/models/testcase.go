package models

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// TestCase represents a single evaluation test
type TestCase struct {
	Active           *bool           `yaml:"enabled,omitempty" json:"active,omitempty"`
	ContextRoot      string          `yaml:"context_dir,omitempty" json:"context_root,omitempty"`
	DisplayName      string          `yaml:"name" json:"display_name"`
	Expectation      TaskExpectation `yaml:"expected,omitempty" json:"expectation,omitempty"`
	InstructionFiles []string        `yaml:"instruction_files,omitempty" json:"instruction_files,omitempty"`
	SkillPaths       []string        `yaml:"skill_directories,omitempty" json:"skill_paths,omitempty"`
	AgentPaths       *AgentPathList  `yaml:"agent_directories,omitempty" json:"agent_paths,omitempty"`
	Stimulus         TaskStimulus    `yaml:"inputs" json:"stimulus"`
	Summary          string          `yaml:"description,omitempty" json:"summary,omitempty"`
	Tags             []string        `yaml:"tags,omitempty" json:"labels,omitempty"`
	TestID           string          `yaml:"id" json:"test_id"`
	// Golden marks a task as a "must always pass" regression gate. When set
	// to true, `waza gate` treats any non-pass status as a hard failure
	// (exit code 2) regardless of the aggregate pass-rate threshold.
	Golden     bool `yaml:"golden,omitempty" json:"golden,omitempty"`
	TimeoutSec *int `yaml:"timeout_seconds,omitempty" json:"timeout_sec,omitempty"`
	// FirstEventTimeoutSec overrides Config.FirstEventTimeoutSec for this task.
	// nil inherits the eval-level value; 0 disables the check for this task.
	FirstEventTimeoutSec *int                 `yaml:"first_event_timeout_seconds,omitempty" json:"first_event_timeout_sec,omitempty"`
	CommandMocks         *[]CommandMockConfig `yaml:"command_mocks,omitempty" json:"command_mocks,omitempty"`
	// UserInputResponses scripts answers to native SDK user-input requests.
	// The eval's config.native_user_input controls whether the callback is
	// registered. nil or an empty list means no scripted answers; the task's
	// adaptive responder, if configured, still answers questions.
	UserInputResponses *[]UserInputResponseConfig `yaml:"user_input_responses,omitempty" json:"user_input_responses,omitempty"`
	// MCPMocks replace same-named eval mcp_mocks for this task and add new
	// names; other eval mocks still apply. See EffectiveMCPMocks.
	MCPMocks   []MCPMockConfig   `yaml:"mcp_mocks,omitempty" json:"mcp_mocks,omitempty"`
	Validators []ValidatorInline `yaml:"graders,omitempty" json:"validators,omitempty"`
	// Checkpoints attach graders to intermediate turn boundaries in a
	// multi-turn run. Each checkpoint specifies `after_turn: N` (1-based,
	// where turn 1 is the initial prompt) and a list of graders that run
	// against the cumulative conversation state at the end of that turn.
	// Checkpoints are additive — task-level `graders:` still run against
	// the final state after all turns complete.
	Checkpoints          []Checkpoint  `yaml:"checkpoints,omitempty" json:"checkpoints,omitempty"`
	Requirements         []Requirement `yaml:"requirements,omitempty" json:"requirements,omitempty"`
	sourceDocument       []byte
	capturedInlinePrompt bool
}

// SourceBytes returns the original input, before prompt-file resolution.
func (tc *TestCase) SourceBytes() []byte {
	return bytes.Clone(tc.sourceDocument)
}

// HasCapturedInlinePrompt distinguishes an explicit (possibly empty) prompt
// in strictly parsed captured source from omission or resolved prompt_file text.
func (tc *TestCase) HasCapturedInlinePrompt() bool {
	return tc.capturedInlinePrompt
}

// CheckpointOnFailure controls multi-turn behavior when a checkpoint fails.
type CheckpointOnFailure string

const (
	// CheckpointContinue (default) records the failure and continues with the
	// remaining turns and the final grader pass.
	CheckpointContinue CheckpointOnFailure = "continue"
	// CheckpointStop records the failure, sets the run's error message, and
	// short-circuits the multi-turn loop so no further turns execute.
	CheckpointStop CheckpointOnFailure = "stop"
)

// Checkpoint runs a slice of graders against the conversation state at the
// end of a specific turn. See TestCase.Checkpoints for details.
type Checkpoint struct {
	// AfterTurn is the 1-based turn index at whose boundary the graders run.
	// Turn 1 is the initial prompt; turns 2..N are follow-ups or responder
	// replies. Must be >= 1.
	AfterTurn int `yaml:"after_turn" json:"after_turn"`
	// Graders is the slice of grader configurations to run at this turn
	// boundary. Required. Reuses the same ValidatorInline shape as task-level
	// `graders:` so any existing grader type is supported.
	Graders []ValidatorInline `yaml:"graders" json:"graders"`
	// OnFailure controls multi-turn behavior when any grader in this
	// checkpoint fails. "continue" (default) records the failure and keeps
	// going. "stop" short-circuits the multi-turn loop after the failure.
	OnFailure CheckpointOnFailure `yaml:"on_failure,omitempty" json:"on_failure,omitempty"`
}

// EffectiveOnFailure returns the OnFailure value to use, defaulting to
// CheckpointContinue when unset.
func (c *Checkpoint) EffectiveOnFailure() CheckpointOnFailure {
	if c.OnFailure == "" {
		return CheckpointContinue
	}
	return c.OnFailure
}

// Validate checks the checkpoint has the required fields. Reuses
// ValidatorInline.Validate for inner grader validation.
func (c *Checkpoint) Validate() error {
	if c.AfterTurn < 1 {
		return fmt.Errorf("after_turn must be at least 1, got %d", c.AfterTurn)
	}
	if len(c.Graders) == 0 {
		return fmt.Errorf("after_turn %d: graders is required and must contain at least one grader", c.AfterTurn)
	}
	switch c.OnFailure {
	case "", CheckpointContinue, CheckpointStop:
	default:
		return fmt.Errorf("after_turn %d: on_failure must be %q or %q, got %q",
			c.AfterTurn, CheckpointContinue, CheckpointStop, c.OnFailure)
	}
	for i := range c.Graders {
		if params, ok := c.Graders[i].Parameters.(PromptGraderParameters); ok && params.EvidenceContext != nil {
			return fmt.Errorf("after_turn %d: evidence_context is supported only by final graders, not checkpoints", c.AfterTurn)
		}
		if err := c.Graders[i].Validate(); err != nil {
			return fmt.Errorf("after_turn %d: grader[%d]: %w", c.AfterTurn, i, err)
		}
	}
	return nil
}

// TaskStimulus defines the input for a task.
//
// Deprecated alias: TestStimulus is provided for backward compatibility.
type TaskStimulus struct {
	Message     string         `yaml:"prompt" json:"message"`
	MessageFile string         `yaml:"prompt_file,omitempty" json:"message_file,omitempty"`
	Metadata    map[string]any `yaml:"context,omitempty" json:"metadata,omitempty"`
	Resources   []ResourceRef  `yaml:"files,omitempty" json:"resources,omitempty"`
	Repos       []GitResource  `yaml:"repos,omitempty" json:"repos,omitempty"`
	WorkDir     string         `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	// Environment is retained for compatibility but is not applied during execution.
	Environment map[string]string `yaml:"environment,omitempty" json:"environment,omitempty"`
	FollowUps   []string          `yaml:"follow_up_prompts,omitempty" json:"follow_ups,omitempty"`
	Responder   *ResponderConfig  `yaml:"responder,omitempty" json:"responder,omitempty"`
}

// ResponderConfig configures an LLM-backed surrogate user that answers a
// skill's follow-up questions during a multi-turn run. It is mutually
// exclusive with TaskStimulus.FollowUps.
type ResponderConfig struct {
	// Model is the model used for the responder LLM. Optional; when empty the
	// eval-level config.model is used.
	Model string `yaml:"model,omitempty" json:"model,omitempty"`
	// Instructions describe the target configuration the responder represents
	// and the rule for abstaining. Required.
	Instructions string `yaml:"instructions" json:"instructions"`
	// MaxFollowups caps how many times the responder may reply before the loop
	// stops. Required; must be >= 1.
	MaxFollowups int `yaml:"max_followups" json:"max_followups"`
}

// ResourceRef points to a file or inline content
type ResourceRef struct {
	Location string `yaml:"path,omitempty" json:"location,omitempty"`
	Body     string `yaml:"content,omitempty" json:"body,omitempty"`
}

// GitResourceType identifies how a git resource is materialized.
type GitResourceType string

const (
	// GitResourceTypeWorktree materializes the resource via `git worktree add`
	// against a local source repository. It is cheap and requires no network.
	GitResourceTypeWorktree GitResourceType = "worktree"
)

// GitResource describes a git repository to materialize into the per-task
// workspace before the agent runs. Currently only the `worktree` strategy is
// supported; additional strategies (e.g. HTTPS clone) can be added later
// without breaking the YAML surface.
type GitResource struct {
	// Type selects the materialization strategy. Required. Only "worktree"
	// is currently supported.
	Type GitResourceType `yaml:"type" json:"type"`
	// Source is the local path to a git repository. Required for the
	// "worktree" strategy.
	Source string `yaml:"source" json:"source"`
	// Commit is an optional commit SHA, branch, or tag to check out.
	// Defaults to the source repo's HEAD when empty.
	Commit string `yaml:"commit,omitempty" json:"commit,omitempty"`
	// Dest is an optional subdirectory under the workspace to materialize
	// the repo into. When empty, the repo is materialized at the workspace
	// root. Must be a relative path that does not escape the workspace.
	Dest string `yaml:"dest,omitempty" json:"dest,omitempty"`
}

// Validate verifies that the git resource has the required fields and that
// its destination path is safe (relative, no traversal segments).
func (g *GitResource) Validate() error {
	switch g.Type {
	case GitResourceTypeWorktree:
		if g.Source == "" {
			return fmt.Errorf("git resource (type=worktree): source is required")
		}
		// Worktree requires a non-empty dest because `git worktree add`
		// refuses targets that already exist, and the engine creates the
		// workspace directory before materializing resources into it.
		if g.Dest == "" {
			return fmt.Errorf("git resource (type=worktree): dest is required (must point at a subdirectory under the workspace)")
		}
	case "":
		return fmt.Errorf("git resource: type is required (only %q is currently supported)", GitResourceTypeWorktree)
	default:
		return fmt.Errorf("git resource: unsupported type %q (only %q is supported)", g.Type, GitResourceTypeWorktree)
	}

	if g.Dest != "" {
		// filepath.IsAbs returns false for paths like "/foo" on Windows (rooted but
		// not fully qualified). Reject any path that starts with a separator too.
		if filepath.IsAbs(g.Dest) || strings.HasPrefix(g.Dest, "/") || strings.HasPrefix(g.Dest, `\`) {
			return fmt.Errorf("git resource: dest %q must be a relative path", g.Dest)
		}
		// Check the RAW input for `..` segments so inputs like
		// "foo/../bar" are rejected even though filepath.Clean would
		// silently normalize them away before any later check sees them.
		if containsTraversalSegmentInPath(g.Dest) {
			return fmt.Errorf("git resource: dest %q must not contain '..' segments", g.Dest)
		}
	}

	return nil
}

// containsTraversalSegmentInPath reports whether the path contains any `..`
// component. It looks at the raw input (split on both `/` and the OS
// separator) so it catches traversal that filepath.Clean would otherwise
// normalize away.
func containsTraversalSegmentInPath(p string) bool {
	parts := strings.FieldsFunc(p, func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
	for _, seg := range parts {
		if seg == ".." {
			return true
		}
	}
	return false
}

// TaskExpectation defines expected outcomes.
//
// Deprecated alias: TestExpectation is provided for backward compatibility.
type TaskExpectation struct {
	OutcomeSpecs    []OutcomeSpec  `yaml:"outcomes,omitempty" json:"outcome_specs,omitempty"`
	ToolPatterns    map[string]any `yaml:"tool_calls,omitempty" json:"tool_patterns,omitempty"`
	BehaviorRules   BehaviorRules  `yaml:"behavior,omitempty" json:"behavior_rules,omitempty"`
	MustInclude     []string       `yaml:"output_contains,omitempty" json:"must_include,omitempty"`
	MustExclude     []string       `yaml:"output_not_contains,omitempty" json:"must_exclude,omitempty"`
	MayInclude      []string       `yaml:"output_contains_any,omitempty" json:"may_include,omitempty"`
	ExpectedTrigger *bool          `yaml:"should_trigger,omitempty" json:"expected_trigger,omitempty"`
}

type OutcomeSpec struct {
	Category  string `yaml:"type" json:"category"`
	Value     any    `yaml:"value,omitempty" json:"value,omitempty"`
	Predicate string `yaml:"condition,omitempty" json:"predicate,omitempty"`
}

type BehaviorRules struct {
	MaxToolInvocations int      `yaml:"max_tool_calls,omitempty" json:"max_tool_invocations,omitempty"`
	MaxRounds          int      `yaml:"max_iterations,omitempty" json:"max_rounds,omitempty"`
	MaxTokens          int      `yaml:"max_tokens,omitempty" json:"max_tokens,omitempty"`
	MaxResponseTimeMs  int64    `yaml:"max_response_time_ms,omitempty" json:"max_response_time_ms,omitempty"`
	MustUseTool        []string `yaml:"required_tools,omitempty" json:"must_use_tool,omitempty"`
	ForbidTool         []string `yaml:"forbidden_tools,omitempty" json:"forbid_tool,omitempty"`
}

// HasRules reports whether any behavioral constraint is configured.
func (b BehaviorRules) HasRules() bool {
	return b.MaxToolInvocations > 0 || b.MaxRounds > 0 || b.MaxTokens > 0 ||
		b.MaxResponseTimeMs > 0 || len(b.MustUseTool) > 0 || len(b.ForbidTool) > 0
}

// ValidatorInline is a validator embedded in a test case
type ValidatorInline struct {
	Identifier           string           `yaml:"name" json:"identifier"`
	Kind                 GraderKind       `yaml:"type,omitempty" json:"kind,omitempty"`
	Checks               []string         `yaml:"assertions,omitempty" json:"checks,omitempty"`
	Rubric               string           `yaml:"rubric,omitempty" json:"rubric,omitempty"`
	Weight               float64          `yaml:"weight,omitempty" json:"weight,omitempty"`
	Parameters           GraderParameters `yaml:"config,omitempty" json:"parameters,omitempty"`
	captureUnknownFields bool
}

func (v *ValidatorInline) EffectiveWeight() float64 {
	if v.Weight <= 0 {
		return 1.0
	}
	return v.Weight
}

func (v *ValidatorInline) UnmarshalYAML(node *yaml.Node) error {
	// Decode through a raw struct because ValidatorInline has flexible fields based on the Kind.
	type rawValidatorInline struct {
		Identifier string     `yaml:"name"`
		Kind       GraderKind `yaml:"type,omitempty"`
		Checks     []string   `yaml:"assertions,omitempty"`
		Rubric     string     `yaml:"rubric,omitempty"`
		Weight     float64    `yaml:"weight,omitempty"`
		Parameters yaml.Node  `yaml:"config,omitempty"`
	}

	var raw rawValidatorInline

	// Serialize the node back to bytes to leverage KnownFields strict parsing on the raw struct
	bytesData, err := yaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("failed to marshal validator config: %w", err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(bytesData))
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	if err := warnUnknownYAMLFields(bytesData, "task validator", fmt.Sprintf("validator %q", raw.Identifier), &rawValidatorInline{}); err != nil {
		return err
	}

	params, err := decodeGraderParameters(raw.Kind, &raw.Parameters)
	if err != nil {
		return fmt.Errorf("invalid grader config for %q (type %q): %w", raw.Identifier, raw.Kind, err)
	}

	v.Identifier = raw.Identifier
	v.Kind = raw.Kind
	v.Checks = raw.Checks
	v.Rubric = raw.Rubric
	v.Weight = raw.Weight
	v.Parameters = params
	v.captureUnknownFields = captureGraderUnknownFields(bytesData, &raw, &raw.Parameters, params)

	// Validate grader-type-specific required fields
	if err := v.Validate(); err != nil {
		return err
	}

	return nil
}

// Validate checks that the validator config has required fields for its type.
func (v *ValidatorInline) Validate() error {
	switch v.Kind {
	case GraderKindInlineScript:
		params, ok := v.Parameters.(InlineScriptGraderParameters)
		if !ok {
			return fmt.Errorf("code grader %q: expected InlineScriptGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if len(params.Assertions) == 0 {
			return fmt.Errorf("code grader %q: must have at least one assertion in config.assertions", v.Identifier)
		}

	case GraderKindDiff:
		params, ok := v.Parameters.(DiffGraderParameters)
		if !ok {
			return fmt.Errorf("diff grader %q: expected DiffGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if len(params.ExpectedFiles) == 0 {
			return fmt.Errorf("diff grader %q: must have at least one file in config.expected_files", v.Identifier)
		}

	case GraderKindJSONSchema:
		params, ok := v.Parameters.(JSONSchemaGraderParameters)
		if !ok {
			return fmt.Errorf("json_schema grader %q: expected JSONSchemaGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if params.Schema == nil && params.SchemaFile == "" {
			return fmt.Errorf("json_schema grader %q: must specify either config.schema or config.schema_file", v.Identifier)
		}

	case GraderKindProgram:
		params, ok := v.Parameters.(ProgramGraderParameters)
		if !ok {
			return fmt.Errorf("program grader %q: expected ProgramGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if params.Command == "" {
			return fmt.Errorf("program grader %q: must specify config.command", v.Identifier)
		}

	case GraderKindTrigger:
		params, ok := v.Parameters.(TriggerHeuristicGraderParameters)
		if !ok {
			return fmt.Errorf("trigger grader %q: expected TriggerHeuristicGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if params.SkillPath == "" {
			return fmt.Errorf("trigger grader %q: must specify config.skill_path", v.Identifier)
		}

	case GraderKindActionSequence:
		params, ok := v.Parameters.(ActionSequenceGraderParameters)
		if !ok {
			return fmt.Errorf("action_sequence grader %q: expected ActionSequenceGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if len(params.ExpectedActions) == 0 {
			return fmt.Errorf("action_sequence grader %q: must have at least one action in config.expected_actions", v.Identifier)
		}

	case GraderKindSkillInvocation:
		params, ok := v.Parameters.(SkillInvocationGraderParameters)
		if !ok {
			return fmt.Errorf("skill_invocation grader %q: expected SkillInvocationGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if len(params.RequiredSkills) == 0 && len(params.ForbiddenSkills) == 0 {
			return fmt.Errorf("skill_invocation grader %q: must have at least one skill in config.required_skills or config.forbidden_skills", v.Identifier)
		}

	case GraderKindToolConstraint:
		params, ok := v.Parameters.(ToolConstraintGraderParameters)
		if !ok {
			return fmt.Errorf("tool_constraint grader %q: expected ToolConstraintGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if len(params.ExpectTools) == 0 && len(params.RejectTools) == 0 && params.AllowOnly == nil {
			return fmt.Errorf("tool_constraint grader %q: must configure config.expect_tools, config.reject_tools, or config.allow_only", v.Identifier)
		}

	case GraderKindFile:
		params, ok := v.Parameters.(FileGraderParameters)
		if !ok {
			return fmt.Errorf("file grader %q: expected FileGraderParameters, got %T", v.Identifier, v.Parameters)
		}
		if len(params.MustExist) == 0 && len(params.MustNotExist) == 0 && len(params.ContentPatterns) == 0 {
			return fmt.Errorf("file grader %q: must specify at least one of config.must_exist, config.must_not_exist, or config.content_patterns", v.Identifier)
		}

	case GraderKindPrompt:
		g := GraderConfig{Identifier: v.Identifier, Kind: v.Kind, Parameters: v.Parameters}
		return g.Validate()

		// GraderKindText and GraderKindBehavior allow empty configs
	}

	return nil
}

// ValidateForExecutor checks judge settings against the enclosing eval's executor.
func (tc *TestCase) ValidateForExecutor(executor string) error {
	if tc.CommandMocks != nil && executor != "copilot-sdk" {
		return fmt.Errorf("test case %q: command_mocks requires executor copilot-sdk", tc.TestID)
	}
	if tc.UserInputResponses != nil && executor != "copilot-sdk" {
		return fmt.Errorf("test case %q: user_input_responses requires executor copilot-sdk", tc.TestID)
	}
	if len(tc.MCPMocks) > 0 && executor != "copilot-sdk" {
		return fmt.Errorf("test case %q: mcp_mocks requires executor copilot-sdk", tc.TestID)
	}
	for _, v := range tc.Validators {
		if err := validateGraderReasoningEffort(v.Identifier, v.Parameters, executor); err != nil {
			return fmt.Errorf("test case %q: %w", tc.TestID, err)
		}
	}
	for i, checkpoint := range tc.Checkpoints {
		for _, v := range checkpoint.Graders {
			if err := validateGraderReasoningEffort(v.Identifier, v.Parameters, executor); err != nil {
				return fmt.Errorf("test case %q: checkpoints[%d]: %w", tc.TestID, i, err)
			}
		}
	}
	return nil
}

// Validate checks task-level timeout constraints.
func (tc *TestCase) Validate() error {
	if tc.CommandMocks != nil || tc.AgentPaths != nil {
		if err := validateTaskCommandMocksAndAgentPaths(tc); err != nil {
			return fmt.Errorf("test case %q: %w", tc.TestID, err)
		}
	}
	if tc.UserInputResponses != nil {
		if err := ValidateUserInputResponses(*tc.UserInputResponses); err != nil {
			return fmt.Errorf("test case %q: %w", tc.TestID, err)
		}
	}
	if tc.MCPMocks != nil {
		if len(tc.MCPMocks) == 0 {
			return fmt.Errorf("test case %q: mcp_mocks must not be empty; omit it to use the eval mcp_mocks", tc.TestID)
		}
		if err := ValidateMCPMockNames(tc.MCPMocks); err != nil {
			return fmt.Errorf("test case %q: %w", tc.TestID, err)
		}
	}
	if taskTimeoutIsInvalid(tc.TimeoutSec) {
		name := tc.TestID
		if name == "" {
			name = tc.DisplayName
		}

		if name != "" {
			return fmt.Errorf("test case %q timeout_seconds must be at least 1, got %d", name, *tc.TimeoutSec)
		}
		return fmt.Errorf("timeout_seconds must be at least 1, got %d", *tc.TimeoutSec)
	}
	if tc.FirstEventTimeoutSec != nil && *tc.FirstEventTimeoutSec < 0 {
		name := tc.TestID
		if name == "" {
			name = tc.DisplayName
		}
		if name != "" {
			return fmt.Errorf("test case %q first_event_timeout_seconds must not be negative, got %d", name, *tc.FirstEventTimeoutSec)
		}
		return fmt.Errorf("first_event_timeout_seconds must not be negative, got %d", *tc.FirstEventTimeoutSec)
	}

	if r := tc.Stimulus.Responder; r != nil {
		name := tc.TestID
		if name == "" {
			name = tc.DisplayName
		}
		prefix := "test case"
		if name != "" {
			prefix = fmt.Sprintf("test case %q", name)
		}
		if strings.TrimSpace(r.Instructions) == "" {
			return fmt.Errorf("%s: responder.instructions is required", prefix)
		}
		if r.MaxFollowups < 1 {
			return fmt.Errorf("%s: responder.max_followups must be at least 1, got %d", prefix, r.MaxFollowups)
		}
		if len(tc.Stimulus.FollowUps) > 0 {
			return fmt.Errorf("%s: inputs.responder and inputs.follow_up_prompts are mutually exclusive; use one or the other", prefix)
		}
	}

	// Validate checkpoints. When follow-up prompts (not a responder) drive
	// the multi-turn run, the turn count is known statically so we can also
	// reject checkpoints that exceed it.
	if len(tc.Checkpoints) > 0 {
		name := tc.TestID
		if name == "" {
			name = tc.DisplayName
		}
		prefix := "test case"
		if name != "" {
			prefix = fmt.Sprintf("test case %q", name)
		}

		// Static turn count: 1 initial + len(FollowUps) follow-ups when no
		// responder is configured. Responder is dynamic — skip the upper bound.
		maxTurns := 0
		if tc.Stimulus.Responder == nil {
			maxTurns = 1 + len(tc.Stimulus.FollowUps)
		}

		seen := make(map[int]bool, len(tc.Checkpoints))
		for i := range tc.Checkpoints {
			if err := tc.Checkpoints[i].Validate(); err != nil {
				return fmt.Errorf("%s: checkpoints[%d]: %w", prefix, i, err)
			}
			at := tc.Checkpoints[i].AfterTurn
			if seen[at] {
				return fmt.Errorf("%s: checkpoints[%d]: duplicate after_turn %d (each turn may have at most one checkpoint)", prefix, i, at)
			}
			seen[at] = true
			if maxTurns > 0 && at > maxTurns {
				return fmt.Errorf("%s: checkpoints[%d].after_turn %d exceeds total turns (1 initial + %d follow_up_prompts = %d turns)",
					prefix, i, at, len(tc.Stimulus.FollowUps), maxTurns)
			}
		}
	}

	return nil
}

// validateTaskCommandMocksAndAgentPaths keeps strict task declaration checks
// independent of each other while preserving the task's familiar error prefix.
func validateTaskCommandMocksAndAgentPaths(tc *TestCase) error {
	if tc.AgentPaths != nil {
		if err := ValidateAgentPaths(*tc.AgentPaths); err != nil {
			return err
		}
	}
	if tc.CommandMocks != nil {
		return ValidateCommandMocks(*tc.CommandMocks)
	}
	return nil
}

// taskTimeoutIsInvalid keeps nil as inheritance and rejects explicit
// non-positive task deadlines.
func taskTimeoutIsInvalid(timeout *int) bool {
	return timeout != nil && *timeout < 1
}

// LoadTestCase loads a test case from YAML
func LoadTestCase(path string) (*TestCase, error) {
	return loadTestCase(path, false)
}

// LoadTestCaseOffline guards eager schema dependencies before native decoding.
func LoadTestCaseOffline(path string) (*TestCase, error) {
	return loadTestCase(path, true)
}

func loadTestCase(path string, offline bool) (*TestCase, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	tc, err := parseTestCase(data, path, offline, os.ReadFile, nil)
	if err != nil {
		return nil, invalidTestCase(err)
	}
	return tc, nil
}

// ParseCapturedTestCaseOffline resolves prompt_file through a captured-byte reader.
// The reader receives the same task-directory-relative path as the loader.
func ParseCapturedTestCaseOffline(data []byte, path string, readFile func(string) ([]byte, error)) (*TestCase, error) {
	if readFile == nil {
		return nil, fmt.Errorf("offline task parsing requires a source reader")
	}
	source, err := validateCapturedModelSource(data, true)
	if err != nil {
		return nil, err
	}
	tc, err := parseTestCase(data, path, true, readFile, nil)
	if err != nil {
		return nil, err
	}
	metadata, err := capturedTaskMetadata(tc.Stimulus.Metadata)
	if err != nil {
		return nil, err
	}
	tc.Stimulus.Metadata = metadata
	tc.capturedInlinePrompt = mappingValue(mappingValue(source, "inputs"), "prompt").Kind != 0
	return tc, nil
}

// ParseTestCase preserves native task loading and path-relative prompt resolution.
func ParseTestCase(data []byte, path string) (*TestCase, error) {
	return parseTestCase(data, path, false, os.ReadFile, nil)
}

// ParseTestCaseOffline examines immutable bytes with offline schema loading.
// validate checks static configuration when external dependencies block native decode.
func ParseTestCaseOffline(data []byte, path string, validate func(string, GraderParameters) error) (*TestCase, error) {
	return parseTestCase(data, path, true, os.ReadFile, validate)
}

func parseTestCase(data []byte, path string, offline bool, readFile func(string) ([]byte, error), validate func(string, GraderParameters) error) (*TestCase, error) {
	data = bytes.Clone(data)
	var sourceErr error
	if err := ValidateUserInputResponsesDocument(data); err != nil {
		sourceErr = fmt.Errorf("task user input: %w", err)
	}
	if err := validateDeclaredFaults(data, "", true); err != nil {
		sourceErr = errors.Join(sourceErr, fmt.Errorf("task fault sources: %w", err))
	}
	if offline {
		if err := guardOfflineModelSchemas(data, true, validate); err != nil {
			sourceErr = errors.Join(sourceErr, fmt.Errorf("task schema dependencies: %w", err))
		}
	}
	if sourceErr != nil {
		return nil, sourceErr
	}

	var tc TestCase
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&tc); err != nil {
		return nil, fmt.Errorf("parsing test case YAML: %w", err)
	}

	if err := warnUnknownYAMLFields(data, "task YAML", path, &TestCase{}); err != nil {
		return nil, fmt.Errorf("parsing test case YAML: %w", err)
	}

	// Note: Active field defaults to nil when not specified in YAML.
	// The runner treats nil as true (enabled by default).
	// Only explicitly set "enabled: false" will disable a test.

	if err := tc.Validate(); err != nil {
		return nil, err
	}
	if len(tc.Stimulus.Environment) > 0 {
		slog.Warn("inputs.environment is unsupported and is not applied during task execution")
	}

	// Resolve prompt_file into the prompt message
	if err := tc.Stimulus.resolvePromptFileWithReader(filepath.Dir(path), readFile); err != nil {
		return nil, fmt.Errorf("test case %s: %w", path, err)
	}

	// Validate git resources (cheap structural checks; deep checks happen at runtime).
	for i := range tc.Stimulus.Repos {
		if err := tc.Stimulus.Repos[i].Validate(); err != nil {
			return nil, fmt.Errorf("test case %s: repos[%d]: %w", path, i, err)
		}
	}

	// Validate workdir does not contain path traversal — full bounded check
	// happens at execution time against the actual workspace. Check the raw
	// input so `foo/../bar` style values are rejected too.
	if wd := tc.Stimulus.WorkDir; wd != "" {
		if filepath.IsAbs(wd) {
			return nil, fmt.Errorf("test case %s: workdir %q must be a relative path", path, wd)
		}
		if containsTraversalSegmentInPath(wd) {
			return nil, fmt.Errorf("test case %s: workdir %q must not contain '..' segments", path, wd)
		}
	}

	tc.sourceDocument = data
	return &tc, nil
}

// resolvePromptFileWithReader loads prompt content if prompt_file is set.
// The path is resolved relative to baseDir. Absolute and traversal paths are
// rejected, consistent with resource path validation in the runner.
func (s *TaskStimulus) resolvePromptFileWithReader(baseDir string, readFile func(string) ([]byte, error)) error {
	if s.MessageFile == "" {
		return nil
	}
	if s.Message != "" {
		return fmt.Errorf("cannot specify both prompt and prompt_file")
	}

	target := s.MessageFile
	if filepath.IsAbs(target) {
		return fmt.Errorf("prompt_file must be a relative path, got %q", target)
	}
	clean := filepath.Clean(target)
	if strings.Contains(clean, "..") {
		return fmt.Errorf("prompt_file must not contain path traversal, got %q", target)
	}

	resolved := filepath.Join(baseDir, clean)

	data, err := readFile(resolved)
	if err != nil {
		return fmt.Errorf("reading prompt_file %q: %w", s.MessageFile, err)
	}

	s.Message = string(data)
	s.MessageFile = "" // clear to avoid leaking file paths in serialized output
	return nil
}

// Deprecated: Use TaskStimulus instead.
type TestStimulus = TaskStimulus

// Deprecated: Use TaskExpectation instead.
type TestExpectation = TaskExpectation
