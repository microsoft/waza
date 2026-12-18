package graders

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/schemaloader"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Grader is the interface for all validators
type Grader interface {
	// Identifier returns the validator name
	Name() string

	// Category returns the validator type
	Kind() models.GraderKind

	// Validate performs validation and returns a result
	Grade(ctx context.Context, gradingContext *Context) (*models.GraderResults, error)
}

// Executor is the narrow execution surface prompt graders need for judge turns.
type Executor interface {
	Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error)
}

// Context provides context for validation
type Context struct {
	TestCase   *models.TestCase
	Transcript []models.TranscriptEvent
	Output     string
	// OutputPresent opts independent prompt grading into byte-exact injection,
	// including an explicitly present empty output. False preserves legacy rendering.
	OutputPresent bool
	Outcome       map[string]any
	DurationMS    int64
	Metadata      map[string]any

	// WorkspaceDir is the sandbox folder we used for this session - it should contain any edits
	// or other changes we've made. This can be useful for things like the [FileGrader],
	// where you want to verify artifacts or outputs.
	WorkspaceDir string

	// WorkspaceFiles holds post-execution workspace file contents captured before the
	// session disconnects. Graders should prefer these over reading from WorkspaceDir
	// because the filesystem may be modified after session disconnect.
	WorkspaceFiles map[string][]byte

	// Session holds the session digest with tool call counts, token usage, and tools used.
	// Used by the behavior grader to validate agent behavior constraints.
	Session *models.SessionDigest

	// ToolEvents holds the canonical per-call tool records for this run. Newer
	// result files preserve arbitrary MCP/custom tool arguments here even when
	// legacy SessionDigest.ToolCalls only has typed built-in fields.
	ToolEvents []models.ToolEvent

	// ToolEvidenceUnavailable is true when the executor omitted tool observations
	// altogether rather than reporting an observed empty tool trace.
	ToolEvidenceUnavailable bool

	// SkillEvidenceUnavailable is true when the executor omitted skill observations
	// altogether rather than reporting an observed empty skill trace.
	SkillEvidenceUnavailable bool

	// UsageEvidenceUnavailable is true when the executor omitted token/turn usage
	// altogether rather than reporting measured token counts.
	UsageEvidenceUnavailable bool

	// HostLifecycle holds model-turn and host shell evidence; nil means unavailable.
	HostLifecycle *models.HostLifecycle

	// CommandInvocations holds sanitized arguments for mocked CLI calls.
	CommandInvocations []models.CommandInvocation

	// UserInputRequests holds native SDK user-input requests and the
	// scripted answers (or rejections) recorded for this run.
	UserInputRequests []models.UserInputRecord

	// SkillInvocations is a chronological list of skills invoked during the session.
	// Used by the skill_invocation grader to verify orchestration workflows.
	SkillInvocations []execution.SkillInvocation

	// SessionID from this evaluation run.
	SessionID string

	// BaselineOutput is the agent output from the baseline (no-skill) run.
	// BaselineOutputPresent distinguishes an observed empty output from missing evidence.
	BaselineOutput        string
	BaselineOutputPresent bool

	// Executor runs model-backed grader prompts through the same execution layer
	// as task prompts. Only prompt graders require it.
	Executor            Executor
	EvidenceExecutor    Executor
	JudgeModelFallback  string
	JudgeEvidence       *models.JudgeEvidence
	JudgeOrigin         models.EvidenceOrigin
	RecordPromptJudging func(models.PromptJudgeObservation)
	JudgingPurpose      string

	RecordUsage func(models.SessionDigest)
	// RecordResponseUsage preserves the engine's cumulative/per-turn semantics.
	// When set it supersedes RecordUsage.
	RecordResponseUsage func(*execution.ExecutionResponse)
	// ObserveResponseUsage receives the producer, requested session and possibly
	// nil response for every attempted execution, without changing billing.
	ObserveResponseUsage func(Executor, string, *execution.ExecutionResponse)
}

// Create creates a validator from the global registry
func Create(identifier string, params models.GraderParameters) (Grader, error) {
	if p, ok := params.(models.InlineScriptGraderParameters); ok {
		return NewInlineScriptGrader(identifier, p)
	}
	return createLocalGrader(identifier, params)
}

// ValidateConfig checks static parameters without filesystem, subprocess, or
// model I/O. Files, interpreter syntax, and live readiness need separate checks.
// It also rejects inert text checks and malformed regex/schema configuration
// that legacy constructors defer until Grade; Create retains its behavior.
func ValidateConfig(identifier string, params models.GraderParameters) error {
	switch p := params.(type) {
	case models.ProgramGraderParameters:
		return validateProgramParameters(identifier, p)
	case models.InlineScriptGraderParameters:
		if len(p.Assertions) == 0 {
			return fmt.Errorf("code grader %q has no assertions", identifier)
		}
		for _, assertion := range p.Assertions {
			if strings.TrimSpace(assertion) == "" {
				return fmt.Errorf("code grader %q has an empty assertion", identifier)
			}
		}
		switch p.Language {
		case "", models.LanguagePython, models.LanguageJavascript:
			return nil
		default:
			return fmt.Errorf("language '%s' is not yet supported with inline scripts", p.Language)
		}
	case models.TextGraderParameters:
		if len(p.Contains)+len(p.NotContains)+len(p.ContainsCS)+len(p.NotContainsCS)+len(p.RegexMatch)+len(p.RegexNotMatch) == 0 {
			return fmt.Errorf("text grader %q has no checks", identifier)
		}
		for _, checks := range [][]string{p.Contains, p.NotContains, p.ContainsCS, p.NotContainsCS, p.RegexMatch, p.RegexNotMatch} {
			if err := nonemptyChecks(checks); err != nil {
				return err
			}
		}
		for _, pattern := range append(append([]string{}, p.RegexMatch...), p.RegexNotMatch...) {
			if _, err := regexp.Compile(pattern); err != nil {
				return fmt.Errorf("text grader regex: %w", err)
			}
		}
	case models.FileGraderParameters:
		if err := nonemptyChecks(append(append([]string{}, p.MustExist...), p.MustNotExist...)); err != nil {
			return err
		}
		for _, content := range p.ContentPatterns {
			if content.Path == "" || len(content.MustMatch)+len(content.MustNotMatch) == 0 {
				return fmt.Errorf("file grader %q has an empty content check", identifier)
			}
			if err := nonemptyChecks(append(append([]string{}, content.MustMatch...), content.MustNotMatch...)); err != nil {
				return err
			}
			for _, pattern := range append(append([]string{}, content.MustMatch...), content.MustNotMatch...) {
				if _, err := regexp.Compile(pattern); err != nil {
					return fmt.Errorf("file grader regex: %w", err)
				}
			}
		}
	case models.JSONSchemaGraderParameters:
		if p.Schema != nil {
			compiler := jsonschema.NewCompiler()
			compiler.UseLoader(schemaloader.Offline{})
			const location = "memory://waza-grader-schema.json"
			if err := compiler.AddResource(location, p.Schema); err != nil {
				return fmt.Errorf("adding grader schema: %w", err)
			}
			if _, err := compiler.Compile(location); err != nil {
				return fmt.Errorf("compiling grader schema: %w", err)
			}
		}
	case models.ToolCallsGraderParameters:
		_, err := newToolCallsGraderWithLoader(identifier, p, schemaloader.Offline{})
		return err
	case models.ToolConstraintGraderParameters:
		_, err := newToolConstraintGraderWithLoader(identifier, p, schemaloader.Offline{})
		return err
	case models.TriggerHeuristicGraderParameters:
		_, _, err := validateTriggerParameters(identifier, p)
		return err
	case models.PromptGraderParameters:
		if err := validatePromptSeed(identifier, p); err != nil {
			return err
		}
		g := models.GraderConfig{Identifier: identifier, Kind: models.GraderKindPrompt, Parameters: p}
		return g.Validate()
	}
	_, err := createLocalGrader(identifier, params)
	return err
}

func nonemptyChecks(checks []string) error {
	for _, check := range checks {
		if check == "" {
			return fmt.Errorf("static grader configuration contains an empty check")
		}
	}
	return nil
}

func createLocalGrader(identifier string, params models.GraderParameters) (Grader, error) {
	switch p := params.(type) {
	case models.TextGraderParameters:
		return NewTextGrader(identifier, p)
	case models.FileGraderParameters:
		return NewFileGrader(identifier, p)
	case models.BehaviorGraderParameters:
		return NewBehaviorGrader(identifier, p)
	case models.ActionSequenceGraderParameters:
		return NewActionSequenceGrader(identifier, p)
	case models.SkillInvocationGraderParameters:
		return NewSkillInvocationGrader(identifier, p)
	case models.ToolConstraintGraderParameters:
		return NewToolConstraintGrader(identifier, p)
	case models.ToolCallsGraderParameters:
		return NewToolCallsGrader(identifier, p)
	case models.DiffGraderParameters:
		return NewDiffGrader(identifier, p)
	case models.PromptGraderParameters:
		return NewPromptGrader(identifier, p)
	case models.JSONSchemaGraderParameters:
		return NewJSONSchemaGrader(identifier, p)
	case models.ProgramGraderParameters:
		return NewProgramGrader(identifier, p)
	case models.TriggerHeuristicGraderParameters:
		return NewTriggerHeuristicGrader(identifier, p)
	default:
		return nil, fmt.Errorf("grader with identifier %q is using an unsupported grader type. Valid grader types: %s", identifier, strings.Join(models.AllGraderKinds(), ", "))
	}
}

// measureTime is a helper to measure validation duration
func measureTime(fn func() (*models.GraderResults, error)) (*models.GraderResults, error) {
	start := time.Now()
	result, err := fn()

	if result != nil {
		result.DurationMs = time.Since(start).Milliseconds()
	}

	return result, err
}
