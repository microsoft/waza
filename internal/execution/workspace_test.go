package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/fixturedir"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopilotShutdownStopFailureCleansWorkspaceAndReleasesRoot(t *testing.T) {
	stopFailure := errors.New("client stop failed")
	client := &startupBarrierClient{stopError: stopFailure}
	root := filepath.Join(t.TempDir(), "workspaces")
	engine := &CopilotEngine{
		ownsClient:    true,
		client:        client,
		workspaceRoot: root,
	}
	workspace, _, err := engine.setupWorkspace(t.Context(), nil, nil)
	require.NoError(t, err)
	sentinel := filepath.Join(workspace, "sentinel.txt")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep"), 0o600))

	err = engine.Shutdown(t.Context())
	require.ErrorIs(t, err, stopFailure)
	require.NoDirExists(t, workspace)

	engine.workspacesMu.Lock()
	workspaceCount := len(engine.workspaces)
	engine.workspacesMu.Unlock()
	require.Zero(t, workspaceCount)

	engine.workspaceParents.mu.Lock()
	poolClosed := engine.workspaceParents.closed
	parents := make([]*ownedWorkspaceParent, 0, len(engine.workspaceParents.parents)+len(engine.workspaceParents.retired))
	for _, parent := range engine.workspaceParents.parents {
		parents = append(parents, parent)
	}
	parents = append(parents, engine.workspaceParents.retired...)
	engine.workspaceParents.mu.Unlock()
	require.True(t, poolClosed)
	require.NotEmpty(t, parents)
	for _, parent := range parents {
		parent.refMu.Lock()
		refs := parent.refs
		parent.refMu.Unlock()
		parent.mu.RLock()
		parentRoot := parent.root
		parent.mu.RUnlock()
		require.Zero(t, refs)
		require.Nil(t, parentRoot)
	}

	moved := root + "-moved"
	t.Cleanup(func() { _ = fixturedir.RemoveAll(moved) })
	require.NoError(t, os.Rename(root, moved))
}

func canonicalTestPath(t *testing.T, path string) string {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return canonical
}

func TestSetupWorkspaceResources_WritesFiles(t *testing.T) {
	workspace := t.TempDir()

	resources := []ResourceFile{
		{Path: "root.txt", Content: []byte("root")},
		{Path: "nested/child.txt", Content: []byte("child")},
		{Path: "nested/sibling.txt", Content: []byte("sibling")},
		{Path: "", Content: []byte("ignored")},
	}

	err := setupWorkspaceResources(workspace, resources)
	require.NoError(t, err)

	rootContent, err := os.ReadFile(filepath.Join(workspace, "root.txt"))
	require.NoError(t, err)
	assert.Equal(t, "root", string(rootContent))

	childContent, err := os.ReadFile(filepath.Join(workspace, "nested", "child.txt"))
	require.NoError(t, err)
	assert.Equal(t, "child", string(childContent))

	siblingContent, err := os.ReadFile(filepath.Join(workspace, "nested", "sibling.txt"))
	require.NoError(t, err)
	assert.Equal(t, "sibling", string(siblingContent))
}

func TestWorkspaceRootValidationAndLazyCreation(t *testing.T) {
	t.Run("empty preserves system temp mode", func(t *testing.T) {
		root, err := ValidateWorkspaceRoot("")
		require.NoError(t, err)
		require.Empty(t, root)
		root, err = EnsureWorkspaceRoot("")
		require.NoError(t, err)
		require.Empty(t, root)
	})
	t.Run("missing root is validated but not created", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing")
		resolved, err := ValidateWorkspaceRoot(path)
		require.NoError(t, err)
		require.Equal(t, filepath.Clean(path), resolved)
		require.NoDirExists(t, path)
		resolved, err = EnsureWorkspaceRoot(path)
		require.NoError(t, err)
		require.Equal(t, filepath.Clean(path), resolved)
		require.DirExists(t, path)
	})
	t.Run("existing directory", func(t *testing.T) {
		path := t.TempDir()
		resolved, err := ValidateWorkspaceRoot(path)
		require.NoError(t, err)
		require.Equal(t, filepath.Clean(path), resolved)
	})
	t.Run("file rejected", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		_, err := ValidateWorkspaceRoot(path)
		require.ErrorContains(t, err, "not a directory")
	})
	t.Run("whitespace rejected", func(t *testing.T) {
		_, err := ValidateWorkspaceRoot("   ")
		require.ErrorContains(t, err, "whitespace-only")
	})
	t.Run("leading space is preserved", func(t *testing.T) {
		parent := t.TempDir()
		t.Chdir(parent)
		resolved, err := ValidateWorkspaceRoot(" workspaces")
		require.NoError(t, err)
		require.Equal(t, filepath.Join(parent, " workspaces"), resolved)
	})
}

func TestEnginesUsePrivateChildrenUnderCustomWorkspaceRoot(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allocate func(string) (executionWorkspaceOwner, string, error)
	}{
		{
			name: "copilot",
			allocate: func(root string) (executionWorkspaceOwner, string, error) {
				engine := &CopilotEngine{workspaceRoot: root}
				child, _, err := engine.setupWorkspace(t.Context(), nil, nil)
				return engine, child, err
			},
		},
		{
			name: "mock",
			allocate: func(root string) (executionWorkspaceOwner, string, error) {
				engine := NewMockEngine("mock")
				engine.SetWorkspaceRoot(root)
				require.NoError(t, engine.Initialize(t.Context()))
				response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "go"})
				return engine, response.WorkspaceDir, err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "workspaces")
			owner, child, err := tc.allocate(root)
			require.NoError(t, err)
			t.Cleanup(func() { _ = owner.Shutdown(context.Background()) })
			require.DirExists(t, root)
			require.DirExists(t, child)
			rel, err := filepath.Rel(canonicalTestPath(t, root), child)
			require.NoError(t, err)
			require.NotEqual(t, ".", rel)
			require.False(t, strings.HasPrefix(rel, ".."+string(filepath.Separator)))

			sibling := filepath.Join(root, "sibling.txt")
			require.NoError(t, os.WriteFile(sibling, []byte("keep"), 0o600))
			require.NoError(t, owner.Shutdown(t.Context()))
			require.DirExists(t, root)
			require.NoDirExists(t, child)
			require.FileExists(t, sibling)
		})
	}
}

type executionWorkspaceOwner interface {
	Shutdown(context.Context) error
}

func testOwnedWorkspace(t *testing.T, path string) *ownedWorkspace {
	t.Helper()
	parent, err := os.OpenRoot(filepath.Dir(path))
	require.NoError(t, err)
	parentIdentity, err := parent.Stat(".")
	require.NoError(t, err)
	root, err := parent.OpenRoot(filepath.Base(path))
	require.NoError(t, err)
	identity, err := root.Stat(".")
	require.NoError(t, err)
	require.NoError(t, root.Close())
	t.Cleanup(func() {
		_ = parent.Close()
	})
	return &ownedWorkspace{
		path: path, name: filepath.Base(path), parent: &ownedWorkspaceParent{path: filepath.Dir(path), root: parent, identity: parentIdentity, refs: 1}, identity: identity,
	}
}

func TestEnginesPreservePrivateWorkspaceWhenRequested(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allocate func(string) (AgentEngine, string, error)
	}{
		{
			name: "copilot",
			allocate: func(root string) (AgentEngine, string, error) {
				engine := &CopilotEngine{workspaceRoot: root}
				child, _, err := engine.setupWorkspace(t.Context(), nil, nil)
				engine.SetKeepWorkspace(true)
				return engine, child, err
			},
		},
		{
			name: "mock",
			allocate: func(root string) (AgentEngine, string, error) {
				engine := NewMockEngine("mock")
				engine.SetWorkspaceRoot(root)
				engine.SetKeepWorkspace(true)
				require.NoError(t, engine.Initialize(t.Context()))
				response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "go"})
				return engine, response.WorkspaceDir, err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			engine, child, err := tc.allocate(root)
			require.NoError(t, err)
			require.NoError(t, engine.Shutdown(t.Context()))
			require.DirExists(t, child)
			require.DirExists(t, root)
		})
	}
}

func TestOwnedWorkspaceCleanupSurvivesRenamedRootReplacement(t *testing.T) {
	for _, mode := range []string{"copilot shutdown", "mock shutdown", "mock previous workspace"} {
		t.Run(mode, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "root-a")
			require.NoError(t, os.Mkdir(root, 0o755))

			var cleanup func(context.Context) error
			var allocated string
			switch mode {
			case "copilot shutdown":
				engine := &CopilotEngine{workspaceRoot: root}
				var err error
				allocated, _, err = engine.setupWorkspace(t.Context(), nil, nil)
				require.NoError(t, err)
				cleanup = engine.Shutdown
			default:
				engine := NewMockEngine("mock")
				engine.SetWorkspaceRoot(root)
				require.NoError(t, engine.Initialize(t.Context()))
				response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "initial"})
				require.NoError(t, err)
				allocated = response.WorkspaceDir
				if mode == "mock shutdown" {
					cleanup = engine.Shutdown
				} else {
					cleanup = func(ctx context.Context) error {
						_, err := engine.Execute(ctx, &ExecutionRequest{Message: "independent"})
						if err != nil {
							return err
						}
						return engine.Shutdown(ctx)
					}
				}
			}

			name := filepath.Base(allocated)
			movedRoot := root + "-moved"
			if runtime.GOOS == "windows" {
				require.Error(t, os.Rename(root, movedRoot))
				require.NoError(t, cleanup(t.Context()))
				require.NoError(t, os.Rename(root, movedRoot))
				require.DirExists(t, movedRoot)
				return
			}
			require.NoError(t, os.Rename(root, movedRoot))
			require.NoError(t, os.Mkdir(root, 0o755))
			replacement := filepath.Join(root, name)
			require.NoError(t, os.Mkdir(replacement, 0o700))
			sentinel := filepath.Join(replacement, "sentinel.txt")
			require.NoError(t, os.WriteFile(sentinel, []byte("replacement"), 0o600))

			require.NoError(t, cleanup(t.Context()))
			require.NoDirExists(t, filepath.Join(movedRoot, name))
			require.DirExists(t, replacement)
			require.FileExists(t, sentinel)
		})
	}
}

func TestOwnedWorkspaceParentPoolUsesOneHandleForManyAllocations(t *testing.T) {
	root := t.TempDir()
	var pool workspaceParentPool
	workspaces := make([]*ownedWorkspace, 64)
	for i := range workspaces {
		workspace, err := allocateOwnedWorkspace(&pool, root, "trial-")
		require.NoError(t, err)
		workspaces[i] = workspace
	}
	require.Len(t, pool.parents, 1)
	parent := workspaces[0].parent
	for _, workspace := range workspaces[1:] {
		require.Same(t, parent, workspace.parent)
	}
	for _, workspace := range workspaces {
		require.NoError(t, workspace.Cleanup())
	}
	require.NoError(t, pool.Close())
}

func TestOwnedWorkspaceParentPoolRefreshesAfterRootReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows holds the open parent directory during rename")
	}
	base := t.TempDir()
	root := filepath.Join(base, "custom")
	require.NoError(t, os.Mkdir(root, 0o700))
	var pool workspaceParentPool

	first, err := allocateOwnedWorkspace(&pool, root, "trial-")
	require.NoError(t, err)
	require.NoError(t, setupWorkspaceResources(first.Path(), []ResourceFile{{Path: "first.txt", Content: []byte("first")}}))
	originalParent := first.parent
	moved := root + "-original"
	require.NoError(t, os.Rename(root, moved))
	require.NoError(t, os.Mkdir(root, 0o700))

	second, err := allocateOwnedWorkspace(&pool, root, "trial-")
	require.NoError(t, err)
	require.NotSame(t, originalParent, second.parent)
	require.NoError(t, setupWorkspaceResources(second.Path(), []ResourceFile{{Path: "second.txt", Content: []byte("second")}}))
	require.FileExists(t, filepath.Join(root, second.name, "second.txt"))
	require.NoFileExists(t, filepath.Join(moved, second.name, "second.txt"))

	require.NoError(t, first.Cleanup())
	require.NoError(t, second.Cleanup())
	require.DirExists(t, moved)
	require.DirExists(t, root)
	movedEntries, err := os.ReadDir(moved)
	require.NoError(t, err)
	require.Empty(t, movedEntries)
	rootEntries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, rootEntries)
	require.NoError(t, pool.Close())
	_, err = pool.get(root)
	require.ErrorIs(t, err, errWorkspaceParentPoolAlreadyClosed)
}

func TestOwnedWorkspaceCleanupDetectsReplacementAfterChildClose(t *testing.T) {
	root := t.TempDir()
	var pool workspaceParentPool
	workspace, err := allocateOwnedWorkspace(&pool, root, "trial-")
	require.NoError(t, err)
	moved := workspace.Path() + "-original"
	t.Cleanup(func() { _ = fixturedir.RemoveAll(moved) })
	workspace.beforeRemoveChild = func() {
		require.NoError(t, os.Rename(workspace.Path(), moved))
		require.NoError(t, os.Mkdir(workspace.Path(), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(workspace.Path(), "competing.txt"), []byte("keep"), 0o600))
	}

	err = workspace.Cleanup()
	require.ErrorIs(t, err, errWorkspaceOwnershipMismatch)
	require.FileExists(t, filepath.Join(workspace.Path(), "competing.txt"))
	require.NoError(t, pool.Close())
}

func TestMockEngineRetainsOnlyRetryableWorkspaceCleanupFailures(t *testing.T) {
	engine := NewMockEngine("mock")
	root := filepath.Join(t.TempDir(), "root")
	engine.SetWorkspaceRoot(root)
	require.NoError(t, engine.Initialize(t.Context()))
	response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "retry"})
	require.NoError(t, err)
	workspace := engine.ownedWorkspaces[response.WorkspaceDir]
	require.NotNil(t, workspace)

	closedRoot := workspace.parent.root
	workspace.parent.mu.Lock()
	require.NoError(t, closedRoot.Close())
	workspace.parent.mu.Unlock()
	err = engine.Shutdown(t.Context())
	require.Error(t, err)
	require.Contains(t, engine.ownedWorkspaces, response.WorkspaceDir)
	require.NotNil(t, workspace.parent)

	workspace.parent.mu.Lock()
	workspace.parent.root, err = os.OpenRoot(workspace.parent.path)
	workspace.parent.mu.Unlock()
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))
	require.Empty(t, engine.ownedWorkspaces)
	require.NoDirExists(t, response.WorkspaceDir)

	require.NoError(t, engine.Initialize(t.Context()))
	response, err = engine.Execute(t.Context(), &ExecutionRequest{Message: "mismatch"})
	require.NoError(t, err)
	require.Contains(t, engine.ownedWorkspaces, response.WorkspaceDir)
	require.NoError(t, os.Rename(response.WorkspaceDir, response.WorkspaceDir+"-moved"))
	require.NoError(t, os.Mkdir(response.WorkspaceDir, 0o700))
	err = engine.Shutdown(t.Context())
	require.ErrorIs(t, err, errWorkspaceOwnershipMismatch)
	require.Empty(t, engine.ownedWorkspaces)
	require.DirExists(t, response.WorkspaceDir)
}

func TestCopilotShutdownReleasesWorkspaceAfterAbandonedCleanupFailure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	engine := &CopilotEngine{workspaceRoot: root}
	_, _, err := engine.setupWorkspace(t.Context(), nil, nil)
	require.NoError(t, err)
	workspace := engine.workspaces[0]
	workspace.parent.mu.Lock()
	require.NoError(t, workspace.parent.root.Close())
	workspace.parent.mu.Unlock()

	require.NoError(t, engine.Shutdown(t.Context()))
	require.Nil(t, workspace.parent)
	moved := root + "-released"
	require.NoError(t, os.Rename(root, moved))
	require.DirExists(t, moved)
}

func TestMockEngineRejectsReplacementFileDuringCleanup(t *testing.T) {
	engine := NewMockEngine("mock")
	require.NoError(t, engine.Initialize(t.Context()))
	response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "replace"})
	require.NoError(t, err)
	workspace := engine.ownedWorkspaces[response.WorkspaceDir]
	require.NotNil(t, workspace)
	parent := workspace.parent

	require.NoError(t, fixturedir.RemoveAll(response.WorkspaceDir))
	require.NoError(t, os.WriteFile(response.WorkspaceDir, []byte("replacement"), 0o600))

	err = engine.Shutdown(t.Context())
	require.ErrorIs(t, err, errWorkspaceOwnershipMismatch)
	require.FileExists(t, response.WorkspaceDir)
	content, readErr := os.ReadFile(response.WorkspaceDir)
	require.NoError(t, readErr)
	require.Equal(t, []byte("replacement"), content)
	parent.mu.RLock()
	require.Nil(t, parent.root)
	parent.mu.RUnlock()
}

func TestWorkspaceGitCleanupDoesNotRemoveReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows holds the open parent directory during rename")
	}
	for _, engineName := range []string{"copilot", "mock"} {
		t.Run(engineName, func(t *testing.T) {
			repo := precheckSourceRepo(t)
			unrelated := filepath.Join(t.TempDir(), "unrelated")
			runOrFail(t, repo, "git", "worktree", "add", "--detach", unrelated)
			root := filepath.Join(t.TempDir(), "workspaces")
			require.NoError(t, os.Mkdir(root, 0o700))
			resource := []models.GitResource{{
				Type: models.GitResourceTypeWorktree, Source: repo, Dest: "checkout",
			}}

			var workspace string
			var shutdown func(context.Context) error
			if engineName == "copilot" {
				engine := &CopilotEngine{workspaceRoot: root}
				allocated, _, err := engine.setupWorkspace(t.Context(), nil, resource)
				require.NoError(t, err)
				workspace = allocated
				shutdown = engine.Shutdown
			} else {
				engine := NewMockEngine("mock")
				engine.SetWorkspaceRoot(root)
				require.NoError(t, engine.Initialize(t.Context()))
				response, err := engine.Execute(t.Context(), &ExecutionRequest{
					Message: "run", GitResources: resource,
				})
				require.NoError(t, err)
				workspace = response.WorkspaceDir
				shutdown = engine.Shutdown
			}

			movedRoot := root + "-original"
			require.NoError(t, os.Rename(root, movedRoot))
			originalWorkspace := filepath.Join(movedRoot, filepath.Base(workspace))
			replacementWorkspace := filepath.Join(root, filepath.Base(workspace))
			require.NoError(t, os.MkdirAll(replacementWorkspace, 0o700))
			require.NoError(t, os.CopyFS(replacementWorkspace, os.DirFS(originalWorkspace)))
			sentinel := filepath.Join(replacementWorkspace, "checkout", "replacement-only.txt")
			require.NoError(t, os.WriteFile(sentinel, []byte("replacement"), 0o600))

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			require.NoError(t, shutdown(ctx))
			require.NoDirExists(t, originalWorkspace)
			require.DirExists(t, filepath.Join(replacementWorkspace, "checkout"))
			require.FileExists(t, sentinel)
			require.DirExists(t, unrelated)
			output, err := runGit(t.Context(), repo, "worktree", "list", "--porcelain")
			require.NoError(t, err)
			require.Contains(t, output, unrelated)
			require.Equal(t, 2, strings.Count(output, "worktree "), output)
		})
	}
}

func TestWorkspaceGitKeepAndRollbackDoNotRemoveReplacementOrUnrelatedWorktree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows holds the open parent directory during rename")
	}
	for _, mode := range []string{"keep", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			repo := precheckSourceRepo(t)
			unrelated := filepath.Join(t.TempDir(), "unrelated")
			runOrFail(t, repo, "git", "worktree", "add", "--detach", unrelated)
			root := filepath.Join(t.TempDir(), "workspaces")
			require.NoError(t, os.Mkdir(root, 0o700))
			resource := []models.GitResource{{
				Type: models.GitResourceTypeWorktree, Source: repo, Dest: "checkout",
			}}
			engine := &CopilotEngine{workspaceRoot: root, keepWorkspace: mode == "keep"}

			workspacePath, resources, err := engine.setupWorkspace(t.Context(), nil, resource)
			require.NoError(t, err)
			workspace := engine.workspaces[0]
			movedRoot := root + "-original"
			require.NoError(t, os.Rename(root, movedRoot))
			originalWorkspace := filepath.Join(movedRoot, filepath.Base(workspacePath))
			replacementWorkspace := filepath.Join(root, filepath.Base(workspacePath))
			require.NoError(t, os.MkdirAll(replacementWorkspace, 0o700))
			require.NoError(t, os.CopyFS(replacementWorkspace, os.DirFS(originalWorkspace)))
			sentinel := filepath.Join(replacementWorkspace, "checkout", "replacement-only.txt")
			require.NoError(t, os.WriteFile(sentinel, []byte("replacement"), 0o600))

			if mode == "keep" {
				require.NoError(t, engine.Shutdown(t.Context()))
			} else {
				require.NoError(t, engine.cleanupWorkspaceAndGitResources(t.Context(), workspace, resources))
				require.NoError(t, engine.Shutdown(t.Context()))
			}
			require.FileExists(t, sentinel)
			require.DirExists(t, unrelated)
			output, err := runGit(t.Context(), repo, "worktree", "list", "--porcelain")
			require.NoError(t, err)
			require.Contains(t, output, unrelated)
		})
	}
}

func TestWorkspaceGitKeepDoesNotRemoveReplacedCheckout(t *testing.T) {
	repo := precheckSourceRepo(t)
	root := filepath.Join(t.TempDir(), "workspaces")
	engine := &CopilotEngine{workspaceRoot: root, keepWorkspace: true}
	workspace, _, err := engine.setupWorkspace(t.Context(), nil, []models.GitResource{{
		Type: models.GitResourceTypeWorktree, Source: repo, Dest: "checkout",
	}})
	require.NoError(t, err)
	checkout := filepath.Join(workspace, "checkout")
	require.NoError(t, fixturedir.RemoveAll(checkout))
	require.NoError(t, os.WriteFile(checkout, []byte("replacement"), 0o600))

	require.NoError(t, engine.Shutdown(t.Context()))
	require.FileExists(t, checkout)
	content, err := os.ReadFile(checkout)
	require.NoError(t, err)
	require.Equal(t, []byte("replacement"), content)
	output, err := runGit(t.Context(), repo, "worktree", "list", "--porcelain")
	require.NoError(t, err)
	require.NotContains(t, output, checkout)
	t.Cleanup(func() { _ = fixturedir.RemoveAll(workspace) })
}

func TestOwnedWorkspaceKeepWorkspaceClosesHandles(t *testing.T) {
	for _, mode := range []string{"copilot", "mock"} {
		t.Run(mode, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "root")
			var owned *ownedWorkspace
			var allocated string
			var shutdown func(context.Context) error
			if mode == "copilot" {
				engine := &CopilotEngine{workspaceRoot: root, keepWorkspace: true}
				var err error
				allocated, _, err = engine.setupWorkspace(t.Context(), nil, nil)
				require.NoError(t, err)
				owned = engine.workspaces[0]
				shutdown = engine.Shutdown
			} else {
				engine := NewMockEngine("mock")
				engine.SetWorkspaceRoot(root)
				engine.SetKeepWorkspace(true)
				require.NoError(t, engine.Initialize(t.Context()))
				response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "initial"})
				require.NoError(t, err)
				allocated = response.WorkspaceDir
				owned = engine.ownedWorkspaces[allocated]
				shutdown = engine.Shutdown
			}

			require.NoError(t, shutdown(t.Context()))
			require.DirExists(t, allocated)
			require.Nil(t, owned.parent)
			require.NoError(t, fixturedir.RemoveAll(allocated))
		})
	}
}

func TestMockEngineDoesNotOwnCallerWorkspace(t *testing.T) {
	external := t.TempDir()
	sibling := filepath.Join(external, "keep.txt")
	require.NoError(t, os.WriteFile(sibling, []byte("keep"), 0o600))
	engine := NewMockEngine("mock")
	require.NoError(t, engine.Initialize(t.Context()))
	_, err := engine.Execute(t.Context(), &ExecutionRequest{WorkspaceDir: external, Message: "go"})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))
	require.FileExists(t, sibling)
}

func TestMockEngineShutdownRemovesAllocatedWorkspaceAfterFollowUp(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspaces")
	engine := NewMockEngine("mock")
	engine.SetWorkspaceRoot(root)
	require.NoError(t, engine.Initialize(t.Context()))

	initial, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "initial"})
	require.NoError(t, err)
	sibling := filepath.Join(root, "sibling.txt")
	require.NoError(t, os.WriteFile(sibling, []byte("keep"), 0o600))

	followUp, err := engine.Execute(t.Context(), &ExecutionRequest{
		Message:      "follow up",
		SessionID:    initial.SessionID,
		WorkspaceDir: initial.WorkspaceDir,
	})
	require.NoError(t, err)
	require.Equal(t, initial.WorkspaceDir, followUp.WorkspaceDir)

	require.NoError(t, engine.Shutdown(t.Context()))
	require.NoDirExists(t, initial.WorkspaceDir)
	require.DirExists(t, root)
	require.FileExists(t, sibling)
}

func TestMockEngineExecuteAndShutdownAreConcurrentSafe(t *testing.T) {
	engine := NewMockEngine("mock")
	require.NoError(t, engine.Initialize(t.Context()))
	for i := range 32 {
		start := make(chan struct{})
		errors := make(chan error, 2)
		var workers sync.WaitGroup
		workers.Add(2)
		go func() {
			defer workers.Done()
			<-start
			_, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "concurrent"})
			errors <- err
		}()
		go func() {
			defer workers.Done()
			<-start
			errors <- engine.Shutdown(t.Context())
		}()
		close(start)
		workers.Wait()
		close(errors)
		for err := range errors {
			require.NoError(t, err, "iteration %d", i)
		}
	}
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestDefaultWorkspaceRootStillUsesSystemTempDirectory(t *testing.T) {
	t.Run("copilot", func(t *testing.T) {
		engine := &CopilotEngine{}
		child, _, err := engine.setupWorkspace(t.Context(), nil, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
		rel, err := filepath.Rel(canonicalTestPath(t, os.TempDir()), child)
		require.NoError(t, err)
		require.False(t, strings.HasPrefix(rel, ".."+string(filepath.Separator)))
		require.NoError(t, engine.Shutdown(t.Context()))
	})
	t.Run("mock", func(t *testing.T) {
		engine := NewMockEngine("mock")
		require.NoError(t, engine.Initialize(t.Context()))
		response, err := engine.Execute(t.Context(), &ExecutionRequest{Message: "go"})
		require.NoError(t, err)
		t.Cleanup(func() { _ = engine.Shutdown(context.Background()) })
		rel, err := filepath.Rel(canonicalTestPath(t, os.TempDir()), response.WorkspaceDir)
		require.NoError(t, err)
		require.False(t, strings.HasPrefix(rel, ".."+string(filepath.Separator)))
		require.NoError(t, engine.Shutdown(t.Context()))
	})
}

func TestSetupWorkspaceResources_RejectsAbsolutePath(t *testing.T) {
	absPath := "/etc/passwd"
	if runtime.GOOS == "windows" {
		absPath = `C:\etc\passwd`
	}
	err := setupWorkspaceResources(t.TempDir(), []ResourceFile{{Path: absPath, Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be relative")
}

func TestSetupWorkspaceResources_RejectsPathTraversal(t *testing.T) {
	err := setupWorkspaceResources(t.TempDir(), []ResourceFile{{Path: "../outside.txt", Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes workspace")
}

// filesystemRoot returns the root that contains dir: the volume root on
// Windows and "/" elsewhere.
func filesystemRoot(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return string(os.PathSeparator)
	}
	volume := filepath.VolumeName(dir)
	require.NotEmpty(t, volume, "temporary directory %q has no volume name", dir)
	return volume + string(os.PathSeparator)
}

func TestSetupWorkspaceResources_AcceptsFilesystemRootWorkspace(t *testing.T) {
	owned := t.TempDir()
	root := filesystemRoot(t, owned)
	target := filepath.Join(owned, "nested", "staged.txt")
	relPath, err := filepath.Rel(root, target)
	require.NoError(t, err)
	require.False(t, filepath.IsAbs(relPath))
	require.Equal(t, target, filepath.Join(root, relPath), "relative path must resolve inside test-owned storage")
	require.Equal(t, root, filepath.Clean(root), "workspace must be a root whose clean form keeps its separator")

	err = setupWorkspaceResources(root, []ResourceFile{{Path: relPath, Content: []byte("root")}})
	require.NoError(t, err)

	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "root", string(content))
}

func TestSetupWorkspaceResources_RootWorkspaceRejectsEscapes(t *testing.T) {
	owned := t.TempDir()
	root := filesystemRoot(t, owned)
	relOwned, err := filepath.Rel(root, filepath.Join(owned, "outside.txt"))
	require.NoError(t, err)
	sep := string(os.PathSeparator)
	// If traversal were accepted, Join would collapse each input back into
	// test-owned storage rather than writing at the filesystem root.
	inputs := []string{".." + sep + relOwned, "a" + sep + ".." + sep + ".." + sep + relOwned}
	if runtime.GOOS == "windows" {
		inputs = append(inputs, sep+".."+sep+relOwned, sep+relOwned)
	}
	for _, path := range inputs {
		err := setupWorkspaceResources(root, []ResourceFile{{Path: path, Content: []byte("x")}})
		require.Error(t, err, path)
		assert.Contains(t, err.Error(), "escapes workspace", path)
	}
	assert.NoFileExists(t, filepath.Join(owned, "outside.txt"))
}

func TestResolveResourcePath_UNCShareRoot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("UNC share roots exist only on Windows")
	}
	// Validation is pure, so the share is never contacted even if detection regresses.
	const share = `\\waza-test.invalid\share`
	for _, root := range []string{share, share + `\`} {
		cleanRoot := filepath.Clean(root)
		dest, err := resolveResourcePath(cleanRoot, `nested\f.txt`)
		require.NoError(t, err, root)
		assert.Equal(t, share+`\nested\f.txt`, dest, root)

		_, err = resolveResourcePath(cleanRoot, `\..\nested\f.txt`)
		require.Error(t, err, root)
		assert.Contains(t, err.Error(), "escapes workspace", root)
	}
}

func TestSetupWorkspaceResources_NonRootWorkspaceKeepsRootedPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("rooted relative paths exist only on Windows")
	}
	workspace := t.TempDir()
	require.NoError(t, setupWorkspaceResources(workspace, []ResourceFile{{Path: `\..\nested\f.txt`, Content: []byte("x")}}))
	assert.FileExists(t, filepath.Join(workspace, "nested", "f.txt"))
}

func TestSetupWorkspaceResources_RejectsVolumeQualifiedPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("volume-qualified relative paths exist only on Windows")
	}
	workspace := t.TempDir()
	err := setupWorkspaceResources(workspace, []ResourceFile{{Path: "D:fixture.txt", Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be relative")
	entries, err := os.ReadDir(workspace)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestResolveResourcePath_RejectsNormalizedVolumeQualifiedPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("volume-qualified relative paths exist only on Windows")
	}
	for _, root := range []string{`C:\`, `C:\ws`} {
		for _, path := range []string{`.\D:fixture.txt`, `nested\..\D:fixture.txt`} {
			// Check the lexical resolver so no resource can be written on failure.
			_, err := resolveResourcePath(root, path)
			assert.ErrorContains(t, err, "must be relative", "workspace %q, resource %q", root, path)
		}
	}
}

func TestSetupWorkspaceResources_RejectsSiblingPrefixEscape(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "ws")
	require.NoError(t, os.Mkdir(workspace, 0o755))

	err := setupWorkspaceResources(workspace, []ResourceFile{{Path: filepath.Join("..", "ws2", "f.txt"), Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes workspace")
	assert.NoFileExists(t, filepath.Join(parent, "ws2", "f.txt"))

	// Re-entering the workspace through its parent stays valid, as before.
	require.NoError(t, setupWorkspaceResources(workspace, []ResourceFile{{Path: filepath.Join("..", "ws", "f.txt"), Content: []byte("x")}}))
	assert.FileExists(t, filepath.Join(workspace, "f.txt"))
}

func TestResolveResourcePathRequiresExactWorkspaceSpelling(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("filepath.Rel folds case on Windows")
	}
	const workspace = `C:\ws`
	target, err := resolveResourcePath(workspace, `..\ws\f.txt`)
	require.NoError(t, err)
	assert.Equal(t, `C:\ws\f.txt`, target)

	_, err = resolveResourcePath(workspace, `..\WS\f.txt`)
	require.ErrorContains(t, err, "escapes workspace")
}

func TestPathWithinWorkspace(t *testing.T) {
	sep := string(os.PathSeparator)
	root := sep
	base := filepath.Join(sep, "ws")
	if runtime.GOOS == "windows" {
		root = `C:\`
		base = `C:\ws`
	}
	cases := []struct {
		name   string
		base   string
		target string
		want   bool
	}{
		{"child of root", root, filepath.Join(root, "tmp", "f.txt"), true},
		{"root itself", root, root, true},
		{"child of non-root", base, filepath.Join(base, "f.txt"), true},
		{"dot-dot prefixed name", base, filepath.Join(base, "..f.txt"), true},
		{"parent of non-root", base, root, false},
		{"sibling prefix", base, base + "2" + sep + "f.txt", false},
		{"unset workspace", ".", "f.txt", false},
		{"unset workspace itself", ".", ".", true},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, struct {
			name   string
			base   string
			target string
			want   bool
		}{"cross volume", root, `D:\f.txt`, false}, struct {
			name   string
			base   string
			target string
			want   bool
		}{"drive current directory", `C:`, `C:f.txt`, false})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, pathWithinWorkspace(filepath.Clean(tc.base), filepath.Clean(tc.target)))
		})
	}
}

func TestSetupWorkspaceResources_EmptyWorkspace(t *testing.T) {
	err := setupWorkspaceResources("", []ResourceFile{{Path: "file.txt", Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes workspace")
}

func BenchmarkSetupWorkspaceResourcesSharedDirectories(b *testing.B) {
	const fileCount = 2048
	resources := make([]ResourceFile, fileCount)
	for i := range resources {
		resources[i] = ResourceFile{
			Path:    filepath.Join("fixtures", fmt.Sprintf("group-%02d", i%16), fmt.Sprintf("file-%04d.txt", i)),
			Content: []byte("benchmark fixture"),
		}
	}

	root := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		workspace := filepath.Join(root, fmt.Sprintf("run-%d", i))
		if err := setupWorkspaceResources(workspace, resources); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		if err := os.RemoveAll(workspace); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
}

func TestCaptureWorkspaceFiles_CapturesAllFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "root.txt"), []byte("root content"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "nested.txt"), []byte("nested content"), 0o644))

	files, err := captureWorkspaceFiles(dir, nil)
	require.NoError(t, err)
	require.Len(t, files, 2)
	assert.Equal(t, "root content", string(files["root.txt"]))
	assert.Equal(t, "nested content", string(files["sub/nested.txt"]))
}

func TestCaptureWorkspaceFiles_EmptyDir(t *testing.T) {
	files, err := captureWorkspaceFiles(t.TempDir(), nil)
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestCaptureWorkspaceFiles_EmptyString(t *testing.T) {
	files, err := captureWorkspaceFiles("", nil)
	require.NoError(t, err)
	assert.Nil(t, files)
}

func TestCaptureWorkspaceFiles_UsesForwardSlashes(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "b", "c.txt"), []byte("deep"), 0o644))

	files, err := captureWorkspaceFiles(dir, nil)
	require.NoError(t, err)
	_, ok := files["a/b/c.txt"]
	assert.True(t, ok, "keys should use forward slashes regardless of OS")
}

func TestCaptureWorkspaceFiles_ExcludesMetadataAndDependencies(t *testing.T) {
	dir := t.TempDir()
	for path, content := range map[string]string{
		"src/main.go":                  "package main",
		".git/objects/large":           "repository metadata",
		"node_modules/pkg/index.js":    "dependency",
		"nested/node_modules/pkg/data": "nested dependency",
	} {
		name := filepath.Join(dir, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o755))
		require.NoError(t, os.WriteFile(name, []byte(content), 0o644))
	}

	files, err := captureWorkspaceFiles(dir, nil)
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"src/main.go": []byte("package main")}, files)
}

func TestCaptureWorkspaceFiles_PreservesGraderTargetInsideExcludedDirectory(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "node_modules", "generated", "result.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
	require.NoError(t, os.WriteFile(target, []byte("graded output"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(target), "dependency.js"), []byte("ignored"), 0o644))

	files, err := captureWorkspaceFiles(dir, []string{"node_modules/generated/result.txt"})
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"node_modules/generated/result.txt": []byte("graded output")}, files)
}

func TestCaptureWorkspaceFiles_RejectsIncompleteCapture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits workspaceCaptureLimits
		files  map[string]string
		want   string
		code   models.InfrastructureDiagnosticCode
		limit  int64
	}{
		{
			name:   "file count",
			limits: workspaceCaptureLimits{maxFiles: 1, maxEntries: 10, maxFileBytes: 10, maxTotalBytes: 20},
			files:  map[string]string{"a.txt": "a", "b.txt": "b"},
			want:   "file count exceeds limit",
			code:   models.CaptureFileCount, limit: 1,
		},
		{
			name:   "per file",
			limits: workspaceCaptureLimits{maxFiles: 2, maxEntries: 10, maxFileBytes: 3, maxTotalBytes: 20},
			files:  map[string]string{"large.txt": "four"},
			want:   "exceeds per-file limit",
			code:   models.CaptureFileBytes, limit: 3,
		},
		{
			name:   "total bytes",
			limits: workspaceCaptureLimits{maxFiles: 2, maxEntries: 10, maxFileBytes: 10, maxTotalBytes: 5},
			files:  map[string]string{"a.txt": "aaa", "b.txt": "bbb"},
			want:   "would exceed total limit",
			code:   models.CaptureTotalBytes, limit: 5,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for path, content := range tc.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, path), []byte(content), 0o644))
			}

			files, err := captureWorkspaceFilesWithLimits(dir, nil, tc.limits)
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, files, "partial captures must not reach graders")
			require.Equal(t, &models.InfrastructureDiagnostic{Code: tc.code, Limit: tc.limit}, CaptureDiagnostic(err))
		})
	}
}

func TestCaptureWorkspaceFiles_BoundsTraversalEntries(t *testing.T) {
	dir := t.TempDir()
	for i := range 4 {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.txt", i)), nil, 0o644))
	}

	files, err := captureWorkspaceFilesWithLimits(dir, nil, workspaceCaptureLimits{
		maxFiles: 10, maxEntries: 3, maxFileBytes: 10, maxTotalBytes: 10,
	})
	require.ErrorContains(t, err, "traversal entries exceed limit")
	require.Nil(t, files)
	require.Equal(t, &models.InfrastructureDiagnostic{Code: models.CaptureEntryCount, Limit: 3}, CaptureDiagnostic(err))
}

func TestCaptureWorkspaceFiles_PreservedSymlinkCannotEscapeWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("outside"), 0o644))
	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(dir, "output")))

	files, err := captureWorkspaceFiles(dir, []string{"output/outside.txt"})
	require.Error(t, err)
	require.Nil(t, files)
}

func TestCaptureWorkspaceFiles_PreservesConfinedSymlinkTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "target.txt"), []byte("ready"), 0o644))
	require.NoError(t, os.Symlink("target.txt", filepath.Join(dir, "result.txt")))

	files, err := captureWorkspaceFiles(dir, []string{"result.txt"})
	require.NoError(t, err)
	require.Equal(t, []byte("ready"), files["result.txt"])
}

func BenchmarkCaptureWorkspaceFilesDependencyTree(b *testing.B) {
	dir := b.TempDir()
	require.NoError(b, os.WriteFile(filepath.Join(dir, "source.go"), []byte("package sample\n"), 0o644))
	dependencies := filepath.Join(dir, "node_modules", "package")
	require.NoError(b, os.MkdirAll(dependencies, 0o755))
	content := make([]byte, 4<<10)
	for i := range 4096 {
		require.NoError(b, os.WriteFile(filepath.Join(dependencies, fmt.Sprintf("file-%04d.js", i)), content, 0o644))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_, err := captureWorkspaceFiles(dir, nil)
		if err != nil {
			b.Fatal(err)
		}
	}
}
