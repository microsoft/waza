package execution

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SpyEngine wraps an AgentEngine and tracks Shutdown calls.
// Exported so cmd/waza tests can use it if needed.
type SpyEngine struct {
	Inner         AgentEngine
	ShutdownCount atomic.Int32
	ShutdownErr   error // error to return from Shutdown
}

func NewSpyEngine(inner AgentEngine) *SpyEngine {
	return &SpyEngine{Inner: inner}
}

func (s *SpyEngine) Initialize(ctx context.Context) error {
	return s.Inner.Initialize(ctx)
}

func (s *SpyEngine) Execute(ctx context.Context, req *ExecutionRequest) (*ExecutionResponse, error) {
	return s.Inner.Execute(ctx, req)
}

func (s *SpyEngine) Shutdown(ctx context.Context) error {
	s.ShutdownCount.Add(1)
	if s.ShutdownErr != nil {
		return s.ShutdownErr
	}
	return s.Inner.Shutdown(ctx)
}

func (s *SpyEngine) SessionUsage(sessionID string) *models.UsageStats {
	return s.Inner.SessionUsage(sessionID)
}

func (s *SpyEngine) WasCalled() bool {
	return s.ShutdownCount.Load() > 0
}

func (s *SpyEngine) CallCount() int {
	return int(s.ShutdownCount.Load())
}

// ---------------------------------------------------------------------------
// MockEngine.Shutdown contract
// ---------------------------------------------------------------------------

func TestMockEngine_Shutdown_ReturnsNilError(t *testing.T) {
	engine := NewMockEngine("test-model")
	err := engine.Shutdown(context.Background())
	assert.NoError(t, err)
}

func TestMockEngine_Shutdown_Idempotent(t *testing.T) {
	engine := NewMockEngine("test-model")

	for i := 0; i < 5; i++ {
		err := engine.Shutdown(context.Background())
		assert.NoError(t, err, "Shutdown call %d should not error", i+1)
	}
}

func TestMockEngine_Shutdown_AfterExecute(t *testing.T) {
	engine := NewMockEngine("test-model")
	ctx := context.Background()

	err := engine.Initialize(context.Background())
	require.NoError(t, err)

	_, err = engine.Execute(ctx, &ExecutionRequest{
		Message: "hello",
	})
	require.NoError(t, err)

	err = engine.Shutdown(ctx)
	assert.NoError(t, err, "Shutdown after Execute should succeed")
}

func TestMockEngine_Shutdown_WithCancelledContext(t *testing.T) {
	engine := NewMockEngine("test-model")
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	err := engine.Shutdown(ctx)
	assert.NoError(t, err, "MockEngine.Shutdown should succeed even with canceled context")
}

// ---------------------------------------------------------------------------
// SpyEngine — verifies tracking works correctly
// ---------------------------------------------------------------------------

func TestSpyEngine_TracksShutdownCalls(t *testing.T) {
	inner := NewMockEngine("test-model")
	spy := NewSpyEngine(inner)

	assert.False(t, spy.WasCalled(), "Shutdown should not be called yet")
	assert.Equal(t, 0, spy.CallCount())

	err := spy.Shutdown(context.Background())
	require.NoError(t, err)

	assert.True(t, spy.WasCalled(), "Shutdown should have been called")
	assert.Equal(t, 1, spy.CallCount())
}

func TestSpyEngine_TracksMultipleShutdownCalls(t *testing.T) {
	inner := NewMockEngine("test-model")
	spy := NewSpyEngine(inner)

	for i := 0; i < 3; i++ {
		err := spy.Shutdown(context.Background())
		require.NoError(t, err)
	}

	assert.Equal(t, 3, spy.CallCount())
}

func TestSpyEngine_PropagatesShutdownError(t *testing.T) {
	inner := NewMockEngine("test-model")
	spy := NewSpyEngine(inner)
	spy.ShutdownErr = errors.New("shutdown failed: connection refused")

	err := spy.Shutdown(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shutdown failed")
	assert.True(t, spy.WasCalled(), "Shutdown should still be tracked even on error")
}

func TestSpyEngine_DelegatesExecute(t *testing.T) {
	inner := NewMockEngine("test-model")
	spy := NewSpyEngine(inner)

	err := spy.Initialize(context.Background())
	require.NoError(t, err)

	resp, err := spy.Execute(context.Background(), &ExecutionRequest{
		Message: "hello",
	})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.Contains(t, resp.FinalOutput, "Mock response")
}

// ---------------------------------------------------------------------------
// CopilotEngine.Shutdown contract (no SDK required)
// ---------------------------------------------------------------------------

func TestCopilotEngine_Shutdown_NoInit(t *testing.T) {
	// Shutdown on an engine that was never initialized should be safe.
	engine := NewCopilotEngineBuilder("test-model", nil).Build()
	err := engine.Shutdown(context.Background())
	assert.NoError(t, err, "Shutdown on uninitialized CopilotEngine should not error")
}

func TestCopilotEngine_Shutdown_Idempotent(t *testing.T) {
	engine := NewCopilotEngineBuilder("test-model", nil).Build()

	for i := 0; i < 3; i++ {
		err := engine.Shutdown(context.Background())
		assert.NoError(t, err, "Shutdown call %d should not error", i+1)
	}
}

func TestCopilotEngine_Shutdown_CleansWorkspace(t *testing.T) {
	engine := NewCopilotEngineBuilder("test-model", nil).Build()

	// Simulate a workspace existing (without running the full SDK)
	tmpDir := t.TempDir()
	engine.workspacesMu.Lock()
	engine.workspaces = append(engine.workspaces, testOwnedWorkspace(t, tmpDir))
	engine.workspacesMu.Unlock()

	err := engine.Shutdown(context.Background())
	require.NoError(t, err)

	// After shutdown, workspace should be cleared
	engine.workspacesMu.Lock()
	defer engine.workspacesMu.Unlock()
	require.Empty(t, engine.workspaces)
}

func TestCopilotEngine_Shutdown_WithCancelledContext(t *testing.T) {
	engine := NewCopilotEngineBuilder("test-model", nil).Build()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := engine.Shutdown(ctx)
	assert.NoError(t, err, "CopilotEngine.Shutdown should handle canceled context gracefully")
}

// ---------------------------------------------------------------------------
// KeepWorkspace — workspace preservation tests
// ---------------------------------------------------------------------------

func TestMockEngine_KeepWorkspace_PreservesDir(t *testing.T) {
	engine := NewMockEngine("test-model")
	engine.SetKeepWorkspace(true)

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{
		Message:   "hello",
		Resources: []ResourceFile{{Path: "file.txt", Content: []byte("data")}},
	})
	require.NoError(t, err)
	wsDir := resp.WorkspaceDir
	require.DirExists(t, wsDir)

	require.NoError(t, engine.Shutdown(context.Background()))

	// Workspace must still exist after shutdown
	assert.DirExists(t, wsDir)

	// Clean up manually since the engine didn't
	_ = os.RemoveAll(wsDir)
}

func TestMockEngine_DefaultBehavior_CleansUpDir(t *testing.T) {
	engine := NewMockEngine("test-model")
	// keepWorkspace defaults to false

	require.NoError(t, engine.Initialize(context.Background()))

	resp, err := engine.Execute(context.Background(), &ExecutionRequest{Message: "hello"})
	require.NoError(t, err)
	wsDir := resp.WorkspaceDir
	require.DirExists(t, wsDir)

	require.NoError(t, engine.Shutdown(context.Background()))

	// Workspace must be removed after shutdown (default behavior)
	_, statErr := os.Stat(wsDir)
	assert.True(t, os.IsNotExist(statErr), "workspace should be removed by default")
}

func TestCopilotEngine_KeepWorkspace_PreservesDir(t *testing.T) {
	engine := NewCopilotEngineBuilder("test-model", nil).Build()
	engine.SetKeepWorkspace(true)

	// Simulate a workspace existing (without running the full SDK)
	tmpDir := t.TempDir()
	engine.workspacesMu.Lock()
	engine.workspaces = append(engine.workspaces, testOwnedWorkspace(t, tmpDir))
	engine.workspacesMu.Unlock()

	err := engine.Shutdown(context.Background())
	require.NoError(t, err)

	// Workspace must still exist after shutdown
	assert.DirExists(t, tmpDir)
}

func TestCopilotEngine_KeepWorkspace_PrintsPath(t *testing.T) {
	engine := NewCopilotEngineBuilder("test-model", nil).Build()
	engine.SetKeepWorkspace(true)

	tmpDir := t.TempDir()
	engine.workspacesMu.Lock()
	engine.workspaces = append(engine.workspaces, testOwnedWorkspace(t, tmpDir))
	engine.workspacesMu.Unlock()

	// Capture stderr to verify "Workspace preserved:" message
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	err := engine.Shutdown(context.Background())
	require.NoError(t, err)

	_ = w.Close()
	var buf [4096]byte
	n, _ := r.Read(buf[:])
	os.Stderr = oldStderr

	output := string(buf[:n])
	assert.Contains(t, output, "Workspace preserved:")
	assert.Contains(t, output, tmpDir)
}

// ---------------------------------------------------------------------------
// AgentEngine interface compliance — static check
// ---------------------------------------------------------------------------

var (
	_ AgentEngine = (*MockEngine)(nil)
	_ AgentEngine = (*CopilotEngine)(nil)
	_ AgentEngine = (*SpyEngine)(nil)
)

// WorkspaceKeeper interface compliance — static check
var (
	_ WorkspaceKeeper     = (*MockEngine)(nil)
	_ WorkspaceKeeper     = (*CopilotEngine)(nil)
	_ WorkspaceRootSetter = (*MockEngine)(nil)
	_ WorkspaceRootSetter = (*CopilotEngine)(nil)
)
