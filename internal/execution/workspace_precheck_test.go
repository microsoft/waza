package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func writePrecheckSizedFile(t *testing.T, path string, size int64) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	file, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, file.Truncate(size))
	require.NoError(t, file.Close())
}

func TestWorkspacePrecheckMatchesBoundedCapture(t *testing.T) {
	for _, tc := range []struct {
		name     string
		files    map[string]string
		preserve []string
		limits   workspaceCaptureLimits
		code     models.InfrastructureDiagnosticCode
		limit    int64
	}{
		{"exact limits and duplicate preserved path", map[string]string{"a": "aaa", "b": "bb"}, []string{"a", "a"}, workspaceCaptureLimits{2, 10, 3, 5}, "", 0},
		{"per-file bytes", map[string]string{"large": "four"}, nil, workspaceCaptureLimits{2, 10, 3, 10}, models.CaptureFileBytes, 3},
		{"aggregate bytes", map[string]string{"a": "aaa", "b": "bbb"}, nil, workspaceCaptureLimits{2, 10, 3, 5}, models.CaptureTotalBytes, 5},
		{"file count", map[string]string{"a": "a", "b": "b"}, nil, workspaceCaptureLimits{1, 10, 10, 20}, models.CaptureFileCount, 1},
		{"entry count", map[string]string{"a": "a", "b": "b"}, nil, workspaceCaptureLimits{10, 1, 10, 20}, models.CaptureEntryCount, 1},
		{"excluded file", map[string]string{"node_modules/large": "four", ".git/ignored": "four", "a": "a"}, nil, workspaceCaptureLimits{2, 10, 3, 10}, "", 0},
		{"preserved excluded file", map[string]string{"node_modules/large": "four"}, []string{"node_modules/large"}, workspaceCaptureLimits{2, 10, 3, 10}, models.CaptureFileBytes, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files {
				path := filepath.Join(dir, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			}
			discarded, precheckErr := captureWorkspace(dir, tc.preserve, tc.limits, false)
			snapshot, captureErr := captureWorkspace(dir, tc.preserve, tc.limits, true)
			require.Nil(t, discarded, "precheck must not retain snapshot contents")
			if tc.code == "" {
				require.NoError(t, precheckErr)
				require.NoError(t, captureErr)
				require.NotNil(t, snapshot)
				return
			}
			require.Error(t, precheckErr)
			require.Error(t, captureErr)
			require.Nil(t, snapshot, "incomplete snapshots must not be returned")
			require.Equal(t, &models.InfrastructureDiagnostic{Code: tc.code, Limit: tc.limit}, CaptureDiagnostic(precheckErr))
			require.Equal(t, CaptureDiagnostic(captureErr), CaptureDiagnostic(precheckErr))
			require.Equal(t, captureErr.Error(), precheckErr.Error())
		})
	}
}

func TestWorkspacePrecheckPreservedSymlinks(t *testing.T) {
	dir := t.TempDir()
	excluded := filepath.Join(dir, "node_modules")
	require.NoError(t, os.Mkdir(excluded, 0o700))
	writePrecheckSizedFile(t, filepath.Join(excluded, "large"), 4)
	link := filepath.Join(excluded, "link")
	if err := os.Symlink("large", link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	writePrecheckSizedFile(t, outside, 4)
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "escape")))
	limits := workspaceCaptureLimits{10, 10, 3, 10}
	_, err := captureWorkspace(dir, nil, limits, false)
	require.NoError(t, err, "excluded files and unpreserved symlinks are not captured")
	_, err = captureWorkspace(dir, []string{"node_modules/link"}, limits, false)
	require.Error(t, err)
	require.Equal(t, &models.InfrastructureDiagnostic{Code: models.CaptureFileBytes, Limit: 3}, CaptureDiagnostic(err))
	_, err = captureWorkspace(dir, []string{"escape"}, limits, false)
	require.Error(t, err)
	require.NotContains(t, err.Error(), outside)
}

func precheckMockEngine(t *testing.T) (*CopilotEngine, *MockCopilotClient) {
	t.Helper()
	client := newClientMock(gomock.NewController(t))
	engine := NewCopilotEngineBuilder("actor-model", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
	return engine, client
}

func expectPrecheckActor(t *testing.T, client *MockCopilotClient, resumed bool, action func(string) error) {
	t.Helper()
	session := newSessionMock(gomock.NewController(t))
	var workdir string
	if resumed {
		client.EXPECT().ResumeSessionWithOptions(gomock.Any(), "existing", gomock.Any()).DoAndReturn(
			func(_ context.Context, _ string, cfg *copilot.ResumeSessionOptions) (CopilotSession, error) {
				workdir = cfg.WorkingDirectory
				return session, nil
			})
	} else {
		client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
				workdir = cfg.WorkingDirectory
				return session, nil
			})
		client.EXPECT().DeleteSession(gomock.Any(), "actor").Return(nil)
	}
	session.EXPECT().SessionID().Return("actor").AnyTimes()
	session.EXPECT().On(gomock.Any()).Return(func() {}).AnyTimes()
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
			if action != nil {
				if err := action(workdir); err != nil {
					return nil, err
				}
			}
			return &copilot.SessionEvent{}, nil
		})
	session.EXPECT().Disconnect().Return(nil)
}

func TestCopilotWorkspacePrecheckInitialAndLaterCapture(t *testing.T) {
	for _, tc := range []struct {
		name     string
		precheck bool
		skip     bool
		initial  int
		remove   bool
		add      bool
		reject   bool
		postFail bool
	}{
		{"opt-in rejects before actor", true, false, maxWorkspaceCaptureFileBytes + 1, false, false, true, false},
		{"default lets actor remove oversized file", false, false, maxWorkspaceCaptureFileBytes + 1, true, false, false, false},
		{"exact byte limit", true, false, maxWorkspaceCaptureFileBytes, false, false, false, false},
		{"opt-in still checks actor-created oversized file", true, false, 1, false, true, false, true},
		{"default still checks actor-created oversized file", false, false, 1, false, true, false, true},
		{"skipped capture never prechecks", true, true, maxWorkspaceCaptureFileBytes + 1, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, client := precheckMockEngine(t)
			if tc.reject {
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Times(0)
			} else {
				expectPrecheckActor(t, client, false, func(dir string) error {
					path := filepath.Join(dir, "initial")
					if tc.remove {
						return os.Remove(path)
					}
					if tc.add {
						return os.Truncate(path, maxWorkspaceCaptureFileBytes+1)
					}
					return nil
				})
			}
			ctx, scope := NewUsageScope(t.Context())
			resp, err := ExecuteRecorded(ctx, engine, &ExecutionRequest{
				Message: "inspect", NoSkills: true, EphemeralSession: true,
				Resources:                []ResourceFile{{Path: "initial", Content: make([]byte, tc.initial)}},
				WorkspaceCapturePrecheck: tc.precheck, SkipWorkspaceCapture: tc.skip,
			})
			require.NoError(t, err)
			require.NotNil(t, resp)
			require.Equal(t, tc.reject, resp.WorkspaceCapturePrecheckFailed)
			require.Equal(t, !tc.reject && !tc.postFail, resp.Success)
			if tc.reject || tc.postFail {
				require.Contains(t, resp.WorkspaceCaptureError, `"initial"`)
				require.Equal(t, &models.InfrastructureDiagnostic{Code: models.CaptureFileBytes, Limit: maxWorkspaceCaptureFileBytes}, CaptureDiagnostic(resp.CaptureFailure()))
				require.Nil(t, resp.WorkspaceFiles)
			} else if !tc.skip && !tc.remove {
				require.Len(t, resp.WorkspaceFiles["initial"], tc.initial)
			}
			if tc.reject {
				require.False(t, resp.ExecutionSucceeded)
				require.Empty(t, scope.Snapshot().Sessions)
				require.Nil(t, resp.Usage)
				require.Empty(t, resp.SessionID)
				require.NoDirExists(t, resp.WorkspaceDir)
			} else {
				require.Len(t, scope.Snapshot().Sessions, 1)
			}
		})
	}
}

func TestCopilotWorkspacePrecheckExcludesReusedAndResumedWorkspaces(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(fmt.Sprintf("resumed=%t", resumed), func(t *testing.T) {
			dir := t.TempDir()
			writePrecheckSizedFile(t, filepath.Join(dir, "large"), maxWorkspaceCaptureFileBytes+1)
			engine, client := precheckMockEngine(t)
			expectPrecheckActor(t, client, resumed, func(workdir string) error {
				return os.Remove(filepath.Join(workdir, "large"))
			})
			req := &ExecutionRequest{Message: "continue", NoSkills: true, EphemeralSession: true,
				WorkspaceDir: dir, WorkspaceCapturePrecheck: true}
			if resumed {
				req.SessionID = "existing"
			}
			resp, err := engine.Execute(t.Context(), req)
			require.NoError(t, err)
			require.True(t, resp.Success, resp.ErrorMsg)
			require.False(t, resp.WorkspaceCapturePrecheckFailed)
		})
	}
}

func precheckGitOutput(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func precheckSourceRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	repo := t.TempDir()
	runOrFail(t, repo, "git", "init", "--initial-branch=main")
	runOrFail(t, repo, "git", "config", "core.longpaths", "true")
	runOrFail(t, repo, "git", "config", "core.autocrlf", "false")
	runOrFail(t, repo, "git", "config", "core.safecrlf", "false")
	runOrFail(t, repo, "git", "config", "user.email", "waza-test@example.com")
	runOrFail(t, repo, "git", "config", "user.name", "Waza Test")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("fixture\n"), 0o600))
	runOrFail(t, repo, "git", "add", "README.md")
	runOrFail(t, repo, "git", "commit", "-m", "small fixture")
	return repo
}

func TestCopilotWorkspacePrecheckUsesSelectedGitRevision(t *testing.T) {
	repo := precheckSourceRepo(t)
	smallRevision := precheckGitOutput(t, repo, "rev-parse", "HEAD")
	writePrecheckSizedFile(t, filepath.Join(repo, "large.bin"), maxWorkspaceCaptureFileBytes+1)
	runOrFail(t, repo, "git", "add", "large.bin")
	runOrFail(t, repo, "git", "commit", "-m", "large fixture")
	largeRevision := precheckGitOutput(t, repo, "rev-parse", "HEAD")
	writePrecheckSizedFile(t, filepath.Join(repo, "large.bin"), 1)

	engine, client := precheckMockEngine(t)
	expectPrecheckActor(t, client, false, func(workdir string) error {
		if _, err := os.Stat(filepath.Join(workdir, "large.bin")); err == nil {
			return errors.New("selected small revision unexpectedly contains large.bin")
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("checking selected small revision's large.bin: %w", err)
		}
		return nil
	})
	req := &ExecutionRequest{Message: "inspect", NoSkills: true, EphemeralSession: true, WorkDir: "checkout",
		WorkspaceCapturePrecheck: true, GitResources: []models.GitResource{{
			Type: models.GitResourceTypeWorktree, Source: repo, Dest: "checkout", Commit: largeRevision,
		}}}
	ctx, scope := NewUsageScope(t.Context())
	resp, err := ExecuteRecorded(ctx, engine, req)
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.True(t, resp.WorkspaceCapturePrecheckFailed)
	require.Contains(t, resp.WorkspaceCaptureError, `"checkout/large.bin"`)
	require.Equal(t, &models.InfrastructureDiagnostic{Code: models.CaptureFileBytes, Limit: maxWorkspaceCaptureFileBytes}, CaptureDiagnostic(resp.CaptureFailure()))
	require.Empty(t, scope.Snapshot().Sessions)
	require.NoDirExists(t, resp.WorkspaceDir)
	require.NotContains(t, precheckGitOutput(t, repo, "worktree", "list", "--porcelain"), resp.WorkspaceDir)
	info, err := os.Stat(filepath.Join(repo, "large.bin"))
	require.NoError(t, err)
	require.EqualValues(t, 1, info.Size(), "dirty source must remain unchanged")

	req.GitResources[0].Commit = smallRevision
	resp, err = engine.Execute(t.Context(), req)
	require.NoError(t, err)
	require.True(t, resp.Success, resp.ErrorMsg)
	require.False(t, resp.WorkspaceCapturePrecheckFailed)
}

func TestCopilotWorkspacePrecheckParallelGitCleanup(t *testing.T) {
	repo := precheckSourceRepo(t)
	writePrecheckSizedFile(t, filepath.Join(repo, "large.bin"), maxWorkspaceCaptureFileBytes+1)
	runOrFail(t, repo, "git", "add", "large.bin")
	runOrFail(t, repo, "git", "commit", "-m", "large fixture")
	engine, client := precheckMockEngine(t)
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Times(0)
	req := &ExecutionRequest{NoSkills: true, WorkspaceCapturePrecheck: true,
		GitResources: []models.GitResource{{Type: models.GitResourceTypeWorktree, Source: repo, Dest: "checkout"}}}
	type result struct {
		response *ExecutionResponse
		err      error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			resp, err := engine.Execute(t.Context(), req)
			results <- result{resp, err}
		}()
	}
	first, second := <-results, <-results
	for _, result := range []result{first, second} {
		require.NoError(t, result.err)
		require.True(t, result.response.WorkspaceCapturePrecheckFailed)
		require.NoDirExists(t, result.response.WorkspaceDir)
		require.NotContains(t, precheckGitOutput(t, repo, "worktree", "list", "--porcelain"), result.response.WorkspaceDir)
	}
	require.NotEqual(t, first.response.WorkspaceDir, second.response.WorkspaceDir)
	require.FileExists(t, filepath.Join(repo, "large.bin"))
}

type precheckRaceCleanupResource struct {
	calls atomic.Int32
}

func (r *precheckRaceCleanupResource) Cleanup(context.Context) error {
	r.calls.Add(1)
	return nil
}

func TestPrecheckCleanupClaimsGitResourcesAfterShutdownDrain(t *testing.T) {
	engine := NewCopilotEngineBuilder("actor-model", nil).Build()
	entered := make(chan string)
	release := make(chan struct{})
	resource := &precheckRaceCleanupResource{}
	engine.cloneGitResources = func(_ context.Context, _ []models.GitResource, workspace string) ([]GitResource, error) {
		entered <- workspace
		<-release
		return []GitResource{resource}, nil
	}

	setupResult := make(chan struct {
		workspace string
		resources []GitResource
		err       error
	}, 1)
	go func() {
		workspace, resources, err := engine.setupWorkspace(t.Context(), nil, nil)
		setupResult <- struct {
			workspace string
			resources []GitResource
			err       error
		}{workspace, resources, err}
	}()

	stagingWorkspace := <-entered
	require.NoError(t, engine.Shutdown(t.Context()))
	require.DirExists(t, stagingWorkspace, "shutdown must hand staging-owned workspace cleanup back to the request")
	require.Zero(t, resource.calls.Load())
	close(release)
	result := <-setupResult
	require.ErrorIs(t, result.err, errEngineShutdownDuringWorkspaceStaging)
	require.Empty(t, result.workspace)
	require.Empty(t, result.resources)
	require.NoDirExists(t, stagingWorkspace)
	require.Equal(t, int32(1), resource.calls.Load())
	require.Empty(t, engine.gitResources)
}

type precheckCleanupObservation struct {
	workspaceExistedBefore bool
	workspaceExistedAfter  bool
	worktreeExistedAfter   bool
	worktreeListedAfter    bool
	err                    error
}

type precheckObservingGitResource struct {
	resource     GitResource
	source       string
	workspace    string
	worktree     string
	observations chan<- precheckCleanupObservation
}

func (r *precheckObservingGitResource) Cleanup(ctx context.Context) error {
	_, beforeErr := os.Stat(r.workspace)
	cleanupErr := r.resource.Cleanup(ctx)
	cmd := exec.CommandContext(ctx, "git", "worktree", "list", "--porcelain")
	cmd.Dir = r.source
	output, listErr := cmd.CombinedOutput()
	_, workspaceAfterErr := os.Stat(r.workspace)
	_, worktreeAfterErr := os.Stat(r.worktree)
	r.observations <- precheckCleanupObservation{
		workspaceExistedBefore: beforeErr == nil,
		workspaceExistedAfter:  workspaceAfterErr == nil,
		worktreeExistedAfter:   worktreeAfterErr == nil,
		worktreeListedAfter:    strings.Contains(string(output), filepath.Clean(r.worktree)),
		err:                    errors.Join(cleanupErr, listErr),
	}
	return cleanupErr
}

func TestWorkspaceCapturePrecheckShutdownDuringGitStaging(t *testing.T) {
	for _, keepWorkspace := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep_workspace=%t", keepWorkspace), func(t *testing.T) {
			repo := precheckSourceRepo(t)
			engine, client := precheckMockEngine(t)
			engine.SetKeepWorkspace(keepWorkspace)
			client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Times(0)

			entered := make(chan string)
			var stagingCtx context.Context
			release := make(chan struct{})
			observations := make(chan precheckCleanupObservation, 2)
			engine.cloneGitResources = func(ctx context.Context, resources []models.GitResource, workspace string) ([]GitResource, error) {
				cloned, err := CloneGitResources(ctx, resources, workspace)
				if err != nil {
					return nil, err
				}
				worktree := filepath.Join(workspace, "checkout")
				wrapped := make([]GitResource, len(cloned))
				for i, resource := range cloned {
					wrapped[i] = &precheckObservingGitResource{
						resource: resource, source: repo, workspace: workspace, worktree: worktree,
						observations: observations,
					}
				}
				stagingCtx = ctx
				entered <- workspace
				<-release
				return wrapped, nil
			}

			type executeResult struct {
				response *ExecutionResponse
				err      error
			}
			executed := make(chan executeResult, 1)
			go func() {
				response, err := engine.Execute(t.Context(), &ExecutionRequest{
					NoSkills:                 true,
					WorkspaceCapturePrecheck: true,
					GitResources: []models.GitResource{{
						Type: models.GitResourceTypeWorktree, Source: repo, Dest: "checkout",
					}},
				})
				executed <- executeResult{response: response, err: err}
			}()

			workspace := <-entered
			precheckErr := precheckWorkspaceFiles(workspace, nil)
			require.NoError(t, precheckErr, "the staged workspace must otherwise pass the configured precheck")
			shutdown := make(chan error, 1)
			go func() { shutdown <- engine.Shutdown(t.Context()) }()
			awaitStartup(t, stagingCtx.Done())
			require.DirExists(t, workspace, "shutdown must not remove a staging-owned workspace")
			close(release)

			result := <-executed
			require.Nil(t, result.response)
			require.ErrorIs(t, result.err, errEngineShutdownDuringWorkspaceStaging)
			require.NoError(t, <-shutdown)
			require.Empty(t, engine.sessions)
			observation := <-observations
			require.NoError(t, observation.err)
			require.True(t, observation.workspaceExistedBefore, "git cleanup must start while the workspace exists")
			require.True(t, observation.workspaceExistedAfter, "git cleanup must finish before workspace removal")
			require.False(t, observation.worktreeExistedAfter, "git cleanup must remove the worktree directory")
			require.False(t, observation.worktreeListedAfter, "git cleanup must remove worktree bookkeeping")
			require.NotContains(t, precheckGitOutput(t, repo, "worktree", "list", "--porcelain"), filepath.Join(workspace, "checkout"))
			if keepWorkspace {
				require.DirExists(t, workspace)
				require.NoError(t, os.RemoveAll(workspace))
			} else {
				require.NoDirExists(t, workspace)
			}
		})
	}
}

type precheckCleanupResource struct {
	err       error
	workspace string
	calls     int
}

func (r *precheckCleanupResource) Cleanup(context.Context) error {
	r.calls++
	if _, err := os.Stat(r.workspace); err != nil {
		return err
	}
	return r.err
}

func TestPrecheckCleanupFailureIsReportedAndPreservesOwnedResidue(t *testing.T) {
	dir, sibling := t.TempDir(), t.TempDir()
	failing := &precheckCleanupResource{workspace: dir, err: errors.New("injected cleanup failure")}
	other := &precheckCleanupResource{workspace: sibling}
	engine := NewCopilotEngineBuilder("actor-model", nil).Build()
	ownedDir := testOwnedWorkspace(t, dir)
	ownedSibling := testOwnedWorkspace(t, sibling)
	t.Cleanup(func() {
		_ = ownedSibling.Preserve()
	})
	engine.workspaces = []*ownedWorkspace{ownedDir, ownedSibling}
	engine.gitResources = []GitResource{failing, other}
	cause := captureLimitError(models.CaptureFileBytes, 3, `file "large" exceeds limit`)
	resp := engine.precheckFailureResponse(t.Context(), dir, []GitResource{failing}, "actor-model", time.Now(), cause)
	require.True(t, resp.WorkspaceCapturePrecheckFailed)
	require.True(t, resp.AdditionalInfrastructureFailure)
	require.Contains(t, resp.ErrorMsg, "staged workspace cleanup failed")
	require.Equal(t, cause.Error(), resp.WorkspaceCaptureError)
	require.Equal(t, &models.InfrastructureDiagnostic{Code: models.CaptureFileBytes, Limit: 3}, CaptureDiagnostic(resp.CaptureFailure()))
	require.Equal(t, 1, failing.calls)
	require.Zero(t, other.calls)
	require.DirExists(t, dir)
	require.DirExists(t, sibling)
	require.Equal(t, []*ownedWorkspace{ownedSibling}, engine.workspaces)
	require.Equal(t, []GitResource{other}, engine.gitResources)
}

func TestPrecheckKeepWorkspacePreservesParentAfterGitCleanup(t *testing.T) {
	repo := precheckSourceRepo(t)
	writePrecheckSizedFile(t, filepath.Join(repo, "large.bin"), maxWorkspaceCaptureFileBytes+1)
	runOrFail(t, repo, "git", "add", "large.bin")
	runOrFail(t, repo, "git", "commit", "-m", "large fixture")
	engine, client := precheckMockEngine(t)
	engine.SetKeepWorkspace(true)
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Times(0)
	resp, err := engine.Execute(t.Context(), &ExecutionRequest{NoSkills: true, WorkspaceCapturePrecheck: true,
		GitResources: []models.GitResource{{Type: models.GitResourceTypeWorktree, Source: repo, Dest: "checkout"}}})
	require.NoError(t, err)
	require.True(t, resp.WorkspaceCapturePrecheckFailed)
	require.DirExists(t, resp.WorkspaceDir)
	require.NoDirExists(t, filepath.Join(resp.WorkspaceDir, "checkout"))
	require.NotContains(t, precheckGitOutput(t, repo, "worktree", "list", "--porcelain"), resp.WorkspaceDir)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(resp.WorkspaceDir)) })
}
