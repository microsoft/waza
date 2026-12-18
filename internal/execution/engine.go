package execution

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"

	"github.com/microsoft/waza/internal/agentevent"
	"github.com/microsoft/waza/internal/copilotevents"
	"github.com/microsoft/waza/internal/models"
)

// AgentEngine is the interface for executing test prompts
type AgentEngine interface {
	// Initialize sets up the engine
	Initialize(ctx context.Context) error

	// Execute runs a test with the given stimulus. The caller controls
	// cancellation and deadlines through ctx.
	Execute(ctx context.Context, req *ExecutionRequest) (*ExecutionResponse, error)

	// Shutdown cleans up resources. It is safe to call multiple times;
	// subsequent calls after the first are no-ops. After Shutdown returns,
	// SessionUsage results include data from session termination events.
	Shutdown(ctx context.Context) error

	// SessionUsage returns the final usage stats for a session, including
	// data from session.shutdown events that fire during Shutdown().
	// Returns nil if no usage data is available for the given session.
	SessionUsage(sessionID string) *models.UsageStats
}

// WorkspaceKeeper is an optional interface that engines can implement to support
// preserving temp workspaces after execution (for debugging).
type WorkspaceKeeper interface {
	SetKeepWorkspace(keep bool)
}

// MessageMode controls how a prompt is submitted to an existing session.
type MessageMode string

const (
	// MessageModeEnqueue sends the prompt using the Copilot SDK's enqueue mode.
	MessageModeEnqueue MessageMode = "enqueue"
)

// ExecutionRequest represents a test execution request
type ExecutionRequest struct {
	ModelID         string
	ReasoningEffort string
	Message         string
	Context         map[string]any
	Resources       []ResourceFile
	GitResources    []models.GitResource
	WorkDir         string
	Instructions    []InstructionFile
	Tools           []copilot.Tool

	MessageMode MessageMode
	Streaming   bool

	// FirstEventTimeout bounds how long Execute waits for the FIRST session
	// event before treating the run as a session-start hang and aborting it
	// with a distinct error. It is intentionally much shorter than the overall
	// turn deadline (the ctx passed to Execute), which must be sized for the
	// slowest legitimate full turn and therefore cannot also catch a
	// no-first-turn wedge quickly. Zero disables the check (the prior behavior).
	FirstEventTimeout time.Duration

	// EphemeralSession keeps one-off sessions out of engine shutdown tracking.
	// New ephemeral sessions are deleted at the end of Execute. Resumed
	// ephemeral sessions are only disconnected because the caller does not own
	// the original session data.
	EphemeralSession bool

	// SkipWorkspaceCapture avoids post-run workspace snapshots for callers that
	// only need model/tool output, such as prompt graders.
	SkipWorkspaceCapture bool
	// WorkspaceCapturePrecheck checks the staged initial workspace before actor creation.
	WorkspaceCapturePrecheck bool `json:"WorkspaceCapturePrecheck,omitempty"`
	// CaptureJudgeFiles freezes explicitly reviewed files before disconnect can
	// restore the actor workspace. The callback never runs in a judge session.
	CaptureJudgeFiles func(string) *models.JudgeFileCapture `json:"-"`

	SessionID    string
	WorkspaceDir string // Reuse an existing workspace directory (for follow-up prompts)
	SkillName    string

	// TaskName and TaskDescription carry test-case metadata so mock engines can
	// echo them, enabling output_contains expectations that reference task-level
	// concepts (e.g., "recursive") without a real model.
	TaskName        string
	TaskDescription string

	SourceDir  string   // used when looking for workspace items via relative path, like skills.
	SkillPaths []string // Directories to search for skills
	// AgentPaths lists directories containing custom agent profiles exposed
	// through Copilot SDK Agents.Directories. It remains nil for omission and
	// uses a non-nil empty slice on resume to clear retained agent roots.
	AgentPaths []string `json:"AgentPaths,omitempty"`
	NoSkills   bool     // When true, skip all skill loading
	// SuppressSkillBody prevents full target skill content from being appended
	// while still allowing skill discovery and compact summaries.
	SuppressSkillBody bool

	// TriggerSkillRouting appends an eval-only routing instruction that asks
	// the agent to invoke the target skill tool when the task falls within that
	// skill's scope. It is intended for trigger-precision evals where the skill
	// body is suppressed.
	TriggerSkillRouting bool

	// MCPServers configures MCP servers for the session. Keys are server names,
	// values follow the copilot SDK MCPServerConfig format (type/command/args).
	MCPServers map[string]copilot.MCPServerConfig

	CommandMocks        []models.CommandMockConfig
	CommandMocksBaseDir string

	// PermissionHandler called when the copilot SDK wants to determine if a tool can be used.
	// Default: allows all tools.
	PermissionHandler copilot.PermissionHandlerFunc

	// CancelOnSkillInvocation, when true, causes the execution context to be
	// canceled as soon as a SkillInvoked event is received. This allows trigger
	// tests to terminate early once the skill invocation they care about has been
	// detected, avoiding unnecessary wait for the agent to finish its full turn.
	CancelOnSkillInvocation bool

	// CancelOnSkillName, when non-empty, restricts CancelOnSkillInvocation to
	// invocations whose reported Name exactly equals this value (see
	// [SkillInvocation.MatchesName]). Other invocations, including events that
	// report only a Path, are recorded without ending the turn. Empty keeps
	// the generic cancel-on-first-invocation behavior. Ignored unless
	// CancelOnSkillInvocation is true. Omitted when empty so frozen native
	// CLIENT request bytes captured before this field existed still match.
	CancelOnSkillName string `json:"CancelOnSkillName,omitempty"`

	// WorkspaceCapturePaths lists grader-relevant files that must be preserved
	// even when they are inside an otherwise excluded metadata or dependency
	// directory. Missing paths remain absent rather than failing capture.
	WorkspaceCapturePaths []string `json:"WorkspaceCapturePaths,omitempty"`

	// ToolPolicy is the resolved tool-capability boundary derived from the
	// target .agent.md `tools:` declaration (see [NewToolPolicy]). Nil means
	// no policy was resolved and preserves the pre-existing unrestricted
	// behavior. Engines that support it (currently CopilotEngine) apply it to
	// both the native SDK session tool configuration and a fail-closed
	// OnPermissionRequest wrapper.
	ToolPolicy *ToolPolicy

	// UserInput scripts answers to native SDK user-input requests. Nil leaves
	// OnUserInputRequest unregistered. Callers share one script across the
	// initial and resumed turns of a run so order is preserved.
	UserInput *UserInputScript `json:"-"`
}

// ResourceFile represents a file resource
type ResourceFile struct {
	Path    string
	Content []byte
}

// InstructionFile represents a file whose content should be applied as agent instructions.
type InstructionFile struct {
	Path    string
	Content []byte
}

type SkillInvocation struct {
	// Name of the invoked skill
	Name string
	// Path of the invoked SKILL.md
	Path string
}

// MatchesName reports whether the invocation's reported Name exactly equals
// name. A Path-only invocation never matches: its skill identity is not
// resolved from the path.
func (si SkillInvocation) MatchesName(name string) bool {
	return name != "" && si.Name == name
}

// ExecutionResponse represents the result of an execution.
//
// Events carries engine-neutral [agentevent.Event] values rather than a
// concrete SDK type so additional agent engines (Claude Code, Codex, generic
// CLI) can plug in without leaking their native event types through this API.
// The Copilot engine wraps each SDK event into an Event via
// internal/copilotevents.FromSDK at the engine boundary; consumers that still
// need SDK-typed access unwrap via [copilotevents.ToSDK] or
// [copilotevents.AsSDKEvent].
type ExecutionResponse struct {
	FinalOutput      string
	Events           []agentevent.Event
	ModelID          string
	SkillInvocations []SkillInvocation
	DurationMs       int64
	ToolCalls        []models.ToolCall
	// ToolEvidenceUnavailable is true when the executor omitted tool observations
	// altogether (distinguished from an observed empty tool trace). Runtime-only.
	ToolEvidenceUnavailable bool `json:"-"`
	// SkillEvidenceUnavailable is true when the executor omitted skill observations
	// altogether (distinguished from an observed empty skill trace). Runtime-only.
	SkillEvidenceUnavailable bool `json:"-"`
	// UsageEvidenceUnavailable is true when the executor omitted token/turn usage
	// altogether so token-budget checks do not treat missing usage as zero. Runtime-only.
	UsageEvidenceUnavailable bool `json:"-"`
	// TurnEvidenceUnavailable is true when the executor omitted turn count
	// observations so views do not display an invented zero turn count. Runtime-only.
	TurnEvidenceUnavailable bool `json:"-"`
	ErrorMsg                string
	// ExecutionCause retains the in-process failure without changing artifacts.
	ExecutionCause error `json:"-"`
	Success        bool
	// ExecutionSucceeded records agent execution success independently of
	// workspace capture. It is runtime-only, not part of saved response bytes.
	ExecutionSucceeded bool              `json:"-"`
	WorkspaceDir       string            // Path to workspace directory (for file grading)
	WorkspaceFiles     map[string][]byte // Post-execution workspace file contents captured before session disconnect
	// WorkspaceCaptureError is set when bounded post-execution capture could
	// not produce a complete snapshot. Runners must not grade this response.
	WorkspaceCaptureError string
	// WorkspaceCaptureCause retains the safe diagnostic's typed cause at
	// runtime. It is never serialized into response or artifact bytes.
	WorkspaceCaptureCause error `json:"-"`
	// WorkspaceCapturePrecheckFailed records a rejection before any actor session.
	WorkspaceCapturePrecheckFailed bool `json:"-"`
	// AdditionalInfrastructureFailure records a separate later-turn failure.
	AdditionalInfrastructureFailure bool `json:"-"`
	JudgeFiles                      *models.JudgeFileCapture
	SessionID                       string // Copilot session ID
	Usage                           *models.UsageStats
	// UsageIsCumulative distinguishes a session snapshot from per-execution
	// usage. Engines that report per-turn usage leave this false.
	UsageIsCumulative bool
	UsageRevision     uint64
	// UsageObservation retains producer-owned presence after an isolated
	// executor releases its collector. It is not a saved artifact field.
	UsageObservation *SessionUsageObservation `json:"-"`
	usageAccumulator *UsageAccumulator
	GraderSessions   []models.SessionDigest

	// ToolPolicyMode is the effective ToolPolicy mode applied to this
	// execution ("unrestricted", "deny_all", or "allow_list"), empty when no
	// policy was resolved for the request.
	ToolPolicyMode string
	// ToolPolicyDenials records every tool-execution attempt the engine
	// denied under an active ToolPolicy. Empty when the policy was
	// unrestricted or no tool was ever denied.
	ToolPolicyDenials  []ToolPolicyDenial
	CommandInvocations []models.CommandInvocation
	// UserInputRequests is the cumulative record of native user-input
	// requests handled by [ExecutionRequest.UserInput].
	UserInputRequests []models.UserInputRecord
}

type executionResponseFailure struct {
	message string
	cause   error
}

func (e *executionResponseFailure) Error() string { return e.message }
func (e *executionResponseFailure) Unwrap() error { return e.cause }

// Failure returns the response failure and retains its in-process cause.
func (r *ExecutionResponse) Failure() error {
	if r == nil {
		return errors.New("empty engine response")
	}
	if r.Success && r.ErrorMsg == "" {
		return nil
	}
	message := r.ErrorMsg
	if strings.TrimSpace(message) == "" {
		message = "engine execution failed"
	}
	return &executionResponseFailure{message: message, cause: errors.Join(r.ExecutionCause, r.WorkspaceCaptureCause)}
}

// CaptureFailure returns the runtime diagnostic, or the recorded string for
// responses without a runtime cause (including historical/custom engines).
func (r *ExecutionResponse) CaptureFailure() error {
	if r.WorkspaceCaptureError == "" {
		return nil
	}
	if r.WorkspaceCaptureCause != nil {
		return r.WorkspaceCaptureCause
	}
	return errors.New(r.WorkspaceCaptureError)
}

// CommandMockFinalizer collects task-level command records and checks expected
// call counts after the final agent turn has completed.
type CommandMockFinalizer interface {
	FinalizeCommandMocks(workspace string) ([]models.CommandInvocation, error)
}

// ExtractMessages gets all non-empty assistant messages from events.
//
// Copilot SDK events are unwrapped through [copilotevents.AsSDKEvent] so the
// existing Content helper can extract structured fields. Events produced by
// other engines fall back to [agentevent.Event.Text], which delegates to the
// engine payload's optional [agentevent.TextProvider] implementation. This
// keeps ExtractMessages truly engine-neutral: a non-Copilot engine that
// emits KindAssistantMessage with a TextProvider payload will surface here
// instead of being silently dropped.
func (r *ExecutionResponse) ExtractMessages() []string {
	var messages []string
	for _, evt := range r.Events {
		if evt.Kind() != agentevent.KindAssistantMessage {
			continue
		}
		if sdkEvt, ok := copilotevents.AsSDKEvent(evt); ok {
			if content, ok := copilotevents.Content(sdkEvt); ok && content != "" {
				messages = append(messages, content)
			}
			continue
		}
		if content, ok := evt.Text(); ok && content != "" {
			messages = append(messages, content)
		}
	}
	return messages
}

// ContainsText checks if output contains text (case-insensitive)
func (r *ExecutionResponse) ContainsText(text string) bool {
	// Simple implementation - could be made more sophisticated
	return contains(r.FinalOutput, text)
}

func contains(haystack, needle string) bool {
	// Case-insensitive substring search
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

// ResolveWorkDir returns the effective working directory for the agent
// session. When workDir is empty, the workspace root is returned. Otherwise
// workDir is joined under workspaceDir and verified not to escape it via
// path traversal. `..` segments are rejected outright (even if they would
// resolve to a path still inside the workspace) so callers cannot rely on
// filesystem normalization to hide intent.
func ResolveWorkDir(workspaceDir, workDir string) (string, error) {
	if workDir == "" {
		return workspaceDir, nil
	}
	// filepath.IsAbs returns false for paths like "/foo" on Windows (rooted but
	// not fully qualified). Reject any path that starts with a separator too.
	if filepath.IsAbs(workDir) || strings.HasPrefix(workDir, "/") || strings.HasPrefix(workDir, `\`) {
		return "", fmt.Errorf("workdir %q must be a relative path", workDir)
	}
	// Reject `..` segments in the raw input so values like "foo/../bar"
	// — which filepath.Clean would normalize away — never reach the
	// session. The docs/schema document workdir as traversal-free.
	parts := strings.FieldsFunc(workDir, func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
	for _, seg := range parts {
		if seg == ".." {
			return "", fmt.Errorf("workdir %q must not contain '..' segments", workDir)
		}
	}
	cleanWorkspace := filepath.Clean(workspaceDir)
	resolved := filepath.Clean(filepath.Join(cleanWorkspace, workDir))
	rel, err := filepath.Rel(cleanWorkspace, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("workdir %q escapes the workspace", workDir)
	}
	return resolved, nil
}
