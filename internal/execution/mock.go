package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/microsoft/waza/internal/agentevent"
	"github.com/microsoft/waza/internal/models"
)

// MockEngine is a simple mock implementation for testing
type MockEngine struct {
	modelID          string
	workspace        string
	gitResources     []GitResource
	keepWorkspace    bool
	workspaceRoot    string
	ownedWorkspaces  map[string]*ownedWorkspace
	workspaceParents workspaceParentPool
	mtx              *sync.Mutex
	initCalled       atomic.Bool
}

// NewMockEngine creates a new mock engine
func NewMockEngine(modelID string) *MockEngine {
	return &MockEngine{
		modelID:         modelID,
		ownedWorkspaces: make(map[string]*ownedWorkspace),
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
	if m.workspaceParents.closed && len(m.ownedWorkspaces) == 0 {
		m.workspaceParents = workspaceParentPool{}
	}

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

func (m *MockEngine) Shutdown(ctx context.Context) (result error) {
	m.mtx.Lock()
	defer m.mtx.Unlock()
	gitResources := m.gitResources
	ownedWorkspaces := m.ownedWorkspaces
	keepWorkspace := m.keepWorkspace
	m.gitResources = nil
	m.workspace = ""

	var cleanupErr error
	if keepWorkspace {
		gitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		workspaces := make([]*ownedWorkspace, 0, len(ownedWorkspaces))
		for _, workspace := range ownedWorkspaces {
			workspaces = append(workspaces, workspace)
		}
		for _, gr := range gitResources {
			if err := cleanupGitResourceForWorkspace(gitCtx, gr, workspaceForGitResource(workspaces, gr)); err != nil {
				m.gitResources = append(m.gitResources, gr)
				cleanupErr = errors.Join(cleanupErr, err)
			}
		}
		for _, workspace := range ownedWorkspaces {
			fmt.Fprintf(os.Stderr, "Workspace preserved: %s\n", workspace.Path())
			if err := workspace.Preserve(); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
			}
			delete(m.ownedWorkspaces, workspace.Path())
		}
		cleanupErr = errors.Join(cleanupErr, m.workspaceParents.Close())
		m.workspaceParents = workspaceParentPool{}
		return cleanupErr
	}
	for _, workspace := range ownedWorkspaces {
		if err := workspace.Cleanup(); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("failed to remove mock workspace %s: %w", workspace.Path(), err))
			if errors.Is(err, errWorkspaceOwnershipMismatch) {
				delete(m.ownedWorkspaces, workspace.Path())
			}
		} else {
			delete(m.ownedWorkspaces, workspace.Path())
		}
	}
	cleanupErr = errors.Join(cleanupErr, m.cleanupRemovedGitResources(ctx, gitResources))
	if len(m.ownedWorkspaces) == 0 {
		cleanupErr = errors.Join(cleanupErr, m.workspaceParents.Close())
		m.workspaceParents = workspaceParentPool{}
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
	if err := m.cleanupPreviousWorkspace(ctx); err != nil {
		return err
	}

	workspace, err := allocateOwnedWorkspace(&m.workspaceParents, m.workspaceRoot, "waza-mock-")
	if err != nil {
		return fmt.Errorf("failed to create mock workspace: %w", err)
	}
	tmpDir := workspace.Path()
	m.workspace = tmpDir
	m.ownedWorkspaces[tmpDir] = workspace

	if err := setupWorkspaceResources(tmpDir, req.Resources); err != nil {
		setupErr := fmt.Errorf("failed to setup mock workspace resources: %w", err)
		return errors.Join(setupErr, m.cleanupOwnedWorkspace(ctx, workspace, nil))
	}
	gitRes, err := CloneGitResources(ctx, req.GitResources, tmpDir, workspace)
	if err != nil {
		setupErr := fmt.Errorf("failed to materialize mock git resources: %w", err)
		if len(gitRes) != 0 {
			m.gitResources = append(m.gitResources, gitRes...)
			return setupErr
		}
		return errors.Join(setupErr, m.cleanupOwnedWorkspace(ctx, workspace, nil))
	}
	m.gitResources = append(m.gitResources, gitRes...)
	return nil
}

// cleanupPreviousWorkspace releases a task workspace before a fresh
// independent turn. A caller-supplied directory is never in ownedWorkspaces
// and therefore survives.
func (m *MockEngine) cleanupPreviousWorkspace(ctx context.Context) error {
	if workspace, owned := m.ownedWorkspaces[m.workspace]; owned {
		err := workspace.Cleanup()
		if err == nil || errors.Is(err, errWorkspaceOwnershipMismatch) {
			delete(m.ownedWorkspaces, m.workspace)
		}
		if err != nil && !errors.Is(err, errWorkspaceOwnershipMismatch) {
			fmt.Fprintf(os.Stderr, "Warning: failed to remove old mock workspace %s: %v\n", m.workspace, err)
		}
	}
	resources := m.gitResources
	m.gitResources = nil
	m.workspace = ""
	return m.cleanupRemovedGitResources(ctx, resources)
}

func (m *MockEngine) cleanupRemovedGitResources(ctx context.Context, resources []GitResource) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var cleanupErr error
	for _, resource := range resources {
		if err := cleanupGitResourceAfterWorkspaceRemoval(ctx, resource); err != nil {
			m.gitResources = append(m.gitResources, resource)
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	return cleanupErr
}

// cleanupOwnedWorkspace rolls back one allocation and keeps its ownership entry
// only when cleanup can be retried safely.
func (m *MockEngine) cleanupOwnedWorkspace(ctx context.Context, workspace *ownedWorkspace, resources []GitResource) error {
	for _, resource := range resources {
		if err := cleanupGitResourceForWorkspace(ctx, resource, workspace); err != nil {
			return err
		}
	}
	err := workspace.Cleanup()
	if err == nil || errors.Is(err, errWorkspaceOwnershipMismatch) {
		delete(m.ownedWorkspaces, workspace.Path())
	}
	return err
}

func (m *MockEngine) SessionUsage(sessionID string) *models.UsageStats {
	return nil
}
