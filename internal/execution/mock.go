package execution

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/microsoft/waza/internal/agentevent"
	"github.com/microsoft/waza/internal/models"
)

// MockEngine is a simple mock implementation for testing
type MockEngine struct {
	modelID         string
	workspace       string
	gitResources    []GitResource
	keepWorkspace   bool
	workspaceRoot   string
	ownedWorkspaces map[string]struct{}
	mtx             *sync.Mutex
	initCalled      atomic.Bool
}

// NewMockEngine creates a new mock engine
func NewMockEngine(modelID string) *MockEngine {
	return &MockEngine{
		modelID:         modelID,
		ownedWorkspaces: make(map[string]struct{}),
		mtx:             &sync.Mutex{},
	}
}

// SetKeepWorkspace enables or disables workspace preservation on shutdown.
func (m *MockEngine) SetKeepWorkspace(keep bool) {
	m.mtx.Lock()
	defer m.mtx.Unlock()
	m.keepWorkspace = keep
}

// SetWorkspaceRoot configures the parent for newly allocated task workspaces.
func (m *MockEngine) SetWorkspaceRoot(root string) {
	m.mtx.Lock()
	defer m.mtx.Unlock()
	m.workspaceRoot = root
}

func (m *MockEngine) Initialize(ctx context.Context) error {
	m.initCalled.Store(true)
	return nil
}

func (m *MockEngine) Execute(ctx context.Context, req *ExecutionRequest) (*ExecutionResponse, error) {
	if !m.initCalled.Load() {
		return nil, fmt.Errorf("engine was not initialized. Initialize needs to be called before Execute")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	m.mtx.Lock()
	defer m.mtx.Unlock()

	start := time.Now()

	if err := m.prepareWorkspace(ctx, req); err != nil {
		return nil, err
	}

	if _, err := ResolveWorkDir(m.workspace, req.WorkDir); err != nil {
		return nil, err
	}

	if activity := ActivityObserverFrom(ctx); activity != nil {
		activity.ModelTurnStarted()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	// Simple mock response
	NotifyActorDispatch(ctx)
	NotifyActorStart(ctx)
	output := buildMockOutput(req)

	// Pass through session ID for follow-up continuity
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = fmt.Sprintf("mock-session-%d", time.Now().UnixNano())
	}

	var workspaceFiles map[string][]byte
	var workspaceCaptureErr error
	if !req.SkipWorkspaceCapture {
		workspaceFiles, workspaceCaptureErr = captureWorkspaceFiles(m.workspace, req.WorkspaceCapturePaths)
	}
	resp := &ExecutionResponse{
		FinalOutput:        output,
		Events:             []agentevent.Event{},
		ModelID:            m.modelID,
		DurationMs:         time.Since(start).Milliseconds(),
		ToolCalls:          []models.ToolCall{},
		Success:            workspaceCaptureErr == nil,
		ExecutionSucceeded: true,
		SessionID:          sessionID,
		WorkspaceDir:       m.workspace,
		WorkspaceFiles:     workspaceFiles,
	}
	if workspaceCaptureErr != nil {
		resp.ErrorMsg = workspaceCaptureErr.Error()
		resp.WorkspaceCaptureError = workspaceCaptureErr.Error()
		resp.WorkspaceCaptureCause = workspaceCaptureErr
	}
	if req.CaptureJudgeFiles != nil {
		resp.JudgeFiles = req.CaptureJudgeFiles(m.workspace)
	}

	return resp, nil
}

// buildMockOutput exposes task metadata and bounded request content so mock-run
// graders can exercise the same visible input categories as a real actor.
func buildMockOutput(req *ExecutionRequest) string {
	output := fmt.Sprintf("Mock response for: %s", req.Message)
	if req.TaskName != "" {
		output += fmt.Sprintf("\nTask: %s", req.TaskName)
	}
	if req.TaskDescription != "" {
		output += fmt.Sprintf("\nDescription: %s", req.TaskDescription)
	}
	if len(req.Context) > 0 {
		output += "\nContext:"
		for k, v := range req.Context {
			output += fmt.Sprintf("\n  %s: %v", k, v)
		}
	}
	if len(req.Resources) == 0 {
		return output
	}
	output += fmt.Sprintf("\nAnalyzed %d file(s):", len(req.Resources))
	for _, resource := range req.Resources {
		output += fmt.Sprintf("\n  - %s", resource.Path)
		if len(resource.Content) > 0 {
			preview := string(resource.Content)
			if len(preview) > 1024 {
				preview = preview[:1024] + "...(truncated)"
			}
			output += "\n" + preview
		}
	}
	return output
}

func (m *MockEngine) Shutdown(ctx context.Context) error {
	m.mtx.Lock()
	gitResources := m.gitResources
	ownedWorkspaces := m.ownedWorkspaces
	keepWorkspace := m.keepWorkspace
	m.gitResources = nil
	m.workspace = ""
	m.ownedWorkspaces = make(map[string]struct{})
	m.mtx.Unlock()

	for _, gr := range gitResources {
		if err := gr.Cleanup(ctx); err != nil {
			slog.Warn("failed to cleanup mock git resource", "error", err)
		}
	}
	if keepWorkspace {
		for workspace := range ownedWorkspaces {
			fmt.Fprintf(os.Stderr, "Workspace preserved: %s\n", workspace)
		}
		return nil
	}
	var cleanupErr error
	failed := make([]string, 0)
	for workspace := range ownedWorkspaces {
		if err := os.RemoveAll(workspace); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("failed to remove mock workspace %s: %w", workspace, err))
			failed = append(failed, workspace)
		}
	}
	if len(failed) != 0 {
		m.mtx.Lock()
		for _, workspace := range failed {
			m.ownedWorkspaces[workspace] = struct{}{}
		}
		m.mtx.Unlock()
	}
	return cleanupErr
}

// prepareWorkspace selects a caller-owned follow-up directory or allocates a
// fresh child. Allocated children remain registered until cleanup so a later
// follow-up request cannot erase the engine's ownership record.
func (m *MockEngine) prepareWorkspace(ctx context.Context, req *ExecutionRequest) error {
	if req.WorkspaceDir != "" {
		m.workspace = req.WorkspaceDir
		return nil
	}
	m.cleanupPreviousWorkspace(ctx)

	parentDir, err := EnsureWorkspaceRoot(m.workspaceRoot)
	if err != nil {
		return fmt.Errorf("preparing mock workspace root: %w", err)
	}
	tmpDir, err := os.MkdirTemp(parentDir, "waza-mock-*")
	if err != nil {
		return fmt.Errorf("failed to create mock workspace: %w", err)
	}
	m.workspace = tmpDir
	m.ownedWorkspaces[tmpDir] = struct{}{}

	if err := setupWorkspaceResources(tmpDir, req.Resources); err != nil {
		return fmt.Errorf("failed to setup mock workspace resources: %w", err)
	}
	gitRes, err := CloneGitResources(ctx, req.GitResources, tmpDir)
	if err != nil {
		return fmt.Errorf("failed to materialize mock git resources: %w", err)
	}
	m.gitResources = append(m.gitResources, gitRes...)
	return nil
}

// cleanupPreviousWorkspace releases a task workspace before a fresh
// independent turn. A caller-supplied directory is never in ownedWorkspaces
// and therefore survives.
func (m *MockEngine) cleanupPreviousWorkspace(ctx context.Context) {
	for _, gr := range m.gitResources {
		if err := gr.Cleanup(ctx); err != nil {
			slog.Warn("failed to cleanup previous git resource", "error", err)
		}
	}
	m.gitResources = nil
	if _, owned := m.ownedWorkspaces[m.workspace]; owned {
		if err := os.RemoveAll(m.workspace); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to remove old mock workspace %s: %v\n", m.workspace, err)
		} else {
			delete(m.ownedWorkspaces, m.workspace)
		}
	}
	m.workspace = ""
}

func (m *MockEngine) SessionUsage(sessionID string) *models.UsageStats {
	return nil
}
