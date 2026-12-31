package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestSharedEphemeralShutdownJoinsAbandonedOperation(t *testing.T) {
	for _, phase := range []string{"send", "disconnect"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				client := NewMockCopilotClient(ctrl)
				session := NewMockCopilotSession(ctrl)
				if phase != "send" {
					session = newSessionMock(ctrl)
				}
				engine := &CopilotEngine{client: client, defaultModelID: "actor-model"}
				var workspace string
				client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, cfg *copilot.CreateSessionOptions) (CopilotSession, error) {
						workspace = cfg.WorkingDirectory
						return session, nil
					})
				session.EXPECT().SessionID().Return("ephemeral")
				session.EXPECT().On(gomock.Any()).Times(2).Return(func() {})
				entered, release := make(chan struct{}), make(chan struct{})
				wait := func() { close(entered); <-release }
				if phase == "send" {
					usage := session.EXPECT().UsageMetrics(gomock.Any()).Return(completeDiagnosticMetrics(), nil)
					session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
						func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
							wait()
							return &copilot.SessionEvent{}, nil // finishes late on a healthy client
						})
					session.EXPECT().Disconnect().After(usage).Return(nil)
				} else {
					session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).Return(&copilot.SessionEvent{}, nil)
					session.EXPECT().Disconnect().DoAndReturn(func() error { wait(); return nil })
				}
				deleteErr := errors.New("injected deferred delete failure")
				client.EXPECT().DeleteSession(gomock.Any(), "ephemeral").DoAndReturn(func(_ context.Context, _ string) error {
					if _, err := os.Stat(workspace); err != nil {
						t.Error("workspace was removed before ephemeral deletion:", err)
					}
					if phase == "disconnect" {
						return deleteErr
					}
					return nil
				})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				executed := make(chan *ExecutionResponse, 1)
				go func() {
					resp, err := engine.Execute(ctx, &ExecutionRequest{NoSkills: true, EphemeralSession: true, SkipWorkspaceCapture: true})
					if err != nil {
						t.Error(err)
					}
					executed <- resp
				}()
				<-entered
				cancel()
				resp := <-executed
				shutdown := make(chan error, 1)
				go func() { shutdown <- engine.Shutdown(t.Context()) }()
				synctest.Wait()
				_, workspaceErr := os.Stat(workspace)
				close(release)
				err := <-shutdown
				require.NotNil(t, resp)
				require.False(t, resp.Success)
				require.NoError(t, workspaceErr, "shutdown must retain the workspace during the blocked SDK call")
				require.NoDirExists(t, workspace)
				if phase == "disconnect" {
					require.ErrorIs(t, err, deleteErr)
				} else {
					require.NoError(t, err)
					require.True(t, engine.SessionUsageObservation("ephemeral").Complete, "the joined send's billed usage must be collected before deletion")
				}
			})
		})
	}
}

func TestCopilotExecuteRejectsResumeAfterShutdown(t *testing.T) {
	engine, client := precheckMockEngine(t)
	require.NoError(t, engine.Shutdown(t.Context()))
	workspace := t.TempDir()
	client.EXPECT().ResumeSessionWithOptions(gomock.Any(), "existing", gomock.Any()).Times(0)
	_, err := engine.Execute(t.Context(), &ExecutionRequest{
		NoSkills: true, WorkspaceDir: workspace, SessionID: "existing", ReasoningEffort: "high",
	})
	require.ErrorIs(t, err, errEngineShuttingDown)
	require.DirExists(t, workspace, "a rejected resume must not clean up a caller-owned workspace")
}

type shutdownCleanupResource struct{ calls, fail atomic.Int32 }

func (r *shutdownCleanupResource) Cleanup(context.Context) error {
	if r.calls.Add(1) <= r.fail.Load() {
		return errors.New("injected git cleanup failure")
	}
	return nil
}

func TestCopilotShutdownRejectsCreateAfterWorkspaceHandoff(t *testing.T) {
	// A failed request-side cleanup stays owned by shutdown, which retries it.
	for failures, calls := range map[int32]int32{0: 1, 1: 2} {
		t.Run(fmt.Sprintf("failures=%d", failures), func(t *testing.T) {
			engine, client := precheckMockEngine(t)
			client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Times(0)
			resource := &shutdownCleanupResource{}
			resource.fail.Store(failures)
			engine.cloneGitResources = func(context.Context, []models.GitResource, string) ([]GitResource, error) {
				return []GitResource{resource}, nil
			}
			entered, release := make(chan struct{}), make(chan struct{})
			var workspace string
			var requestCtx context.Context
			engine.checkWorkspace = func(ctx context.Context, dir string, paths []string) error {
				workspace, requestCtx = dir, ctx
				close(entered)
				<-release
				return precheckWorkspaceFiles(dir, paths)
			}
			executed := make(chan error, 1)
			go func() {
				_, err := engine.Execute(t.Context(), &ExecutionRequest{NoSkills: true, WorkspaceCapturePrecheck: true})
				executed <- err
			}()
			awaitStartup(t, entered)
			shutdown := make(chan error, 1)
			go func() { shutdown <- engine.Shutdown(t.Context()) }()
			awaitStartup(t, requestCtx.Done())
			require.DirExists(t, workspace)
			close(release)
			err := startupResult(t, executed)
			require.ErrorIs(t, err, errEngineShuttingDown)
			require.Equal(t, failures > 0, strings.Contains(err.Error(), "injected git cleanup failure"))
			require.NoError(t, startupResult(t, shutdown))
			require.NoDirExists(t, workspace)
			require.Equal(t, calls, resource.calls.Load())
			require.Empty(t, engine.workspaces)
			require.Empty(t, engine.gitResources)
		})
	}
}

func TestDiagnosticShutdownRejectsCreateAfterWorkspaceHandoff(t *testing.T) {
	engine, client := precheckMockEngine(t)
	var seen []ExecutionDiagnostic
	engine.diagnostics = &diagnosticState{observer: func(d ExecutionDiagnostic) error { seen = append(seen, d); return nil }}
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Times(0)
	entered, release := make(chan struct{}), make(chan struct{})
	var workspace string
	var requestCtx context.Context
	engine.checkWorkspace = func(ctx context.Context, dir string, paths []string) error {
		workspace, requestCtx = dir, ctx
		close(entered)
		<-release
		return precheckWorkspaceFiles(dir, paths)
	}
	executed := make(chan error, 1)
	go func() {
		_, err := engine.Execute(t.Context(), &ExecutionRequest{NoSkills: true, WorkspaceCapturePrecheck: true})
		executed <- err
	}()
	awaitStartup(t, entered)
	shutdown := make(chan error, 1)
	go func() { shutdown <- engine.Shutdown(t.Context()) }()
	awaitStartup(t, requestCtx.Done())
	close(release)
	require.ErrorContains(t, startupResult(t, executed), "execute/engine_closed")
	require.NoError(t, startupResult(t, shutdown))
	require.NoDirExists(t, workspace)
	require.Contains(t, seen, ExecutionDiagnostic{Stage: StageExecute, Code: CodeClosed})
}

func TestDiagnosticShutdownReportsHandoffCleanupFailure(t *testing.T) {
	engine, _ := precheckMockEngine(t)
	var seen []ExecutionDiagnostic
	engine.diagnostics = &diagnosticState{observer: func(d ExecutionDiagnostic) error { seen = append(seen, d); return nil }}
	entered, release := make(chan struct{}), make(chan struct{})
	var requestCtx context.Context
	engine.checkWorkspace = func(ctx context.Context, dir string, paths []string) error {
		requestCtx = ctx
		t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
		engine.workspacesMu.Lock()
		engine.workspaces = slices.DeleteFunc(engine.workspaces, func(w *ownedWorkspace) bool { return w.Path() == dir }) // claimed elsewhere: cleanup fails
		engine.workspacesMu.Unlock()
		close(entered)
		<-release
		return precheckWorkspaceFiles(dir, paths)
	}
	executed := make(chan error, 1)
	go func() {
		_, err := engine.Execute(t.Context(), &ExecutionRequest{NoSkills: true, WorkspaceCapturePrecheck: true})
		executed <- err
	}()
	awaitStartup(t, entered)
	shutdown := make(chan error, 1)
	go func() { shutdown <- engine.Shutdown(t.Context()) }()
	awaitStartup(t, requestCtx.Done())
	close(release)
	err := startupResult(t, executed)
	require.ErrorContains(t, err, "execute/engine_closed")
	require.ErrorContains(t, err, "workspace_cleanup/cleanup_failed")
	require.NoError(t, startupResult(t, shutdown))
	require.Contains(t, seen, ExecutionDiagnostic{Stage: StageWorkspaceCleanup, Code: CodeCleanup})
}

func TestDiagnosticShutdownDuringCreateReportsClosed(t *testing.T) {
	engine, client := precheckMockEngine(t)
	var seen []ExecutionDiagnostic
	engine.diagnostics = &diagnosticState{observer: func(d ExecutionDiagnostic) error { seen = append(seen, d); return nil }}
	entered := make(chan struct{})
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ *copilot.CreateSessionOptions) (CopilotSession, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	executed := make(chan error, 1)
	go func() {
		_, err := engine.Execute(t.Context(), &ExecutionRequest{NoSkills: true})
		executed <- err
	}()
	awaitStartup(t, entered)
	require.NoError(t, engine.Shutdown(t.Context()))
	err := startupResult(t, executed)
	require.ErrorContains(t, err, "execute/engine_closed")
	require.NotContains(t, err.Error(), "create_failed")
	require.NotContains(t, seen, ExecutionDiagnostic{Stage: StageExecute, Code: CodeCreate})
}

func TestCopilotShutdownCancelsAndDrainsActiveSend(t *testing.T) {
	cases := map[string]struct {
		disconnectErr error
		afterSend     bool // shutdown begins in cleanup, after a successful send
		want          string
	}{
		"clean":             {want: "trial canceled by engine shutdown: context canceled"},
		"disconnect_failed": {disconnectErr: errors.New("injected disconnect failure"), want: "session teardown failed: injected disconnect failure"},
		"after_send":        {afterSend: true, want: "trial canceled by engine shutdown during cleanup"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			engine, client := precheckMockEngine(t)
			session := newSessionMock(gomock.NewController(t))
			started, shutdown := make(chan struct{}), make(chan error, 1)
			session.EXPECT().SessionID().Return("active")
			session.EXPECT().On(gomock.Any()).Return(func() {}).AnyTimes()
			var workspace string
			var sendContext context.Context
			client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, options *copilot.CreateSessionOptions) (CopilotSession, error) {
					workspace = options.WorkingDirectory
					return session, nil
				})
			session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
				func(sendCtx context.Context, _ copilot.MessageOptions) (*copilot.SessionEvent, error) {
					sendContext = sendCtx
					close(started)
					if tc.afterSend {
						return nil, nil
					}
					<-sendCtx.Done()
					return nil, sendCtx.Err()
				})
			gomock.InOrder(
				session.EXPECT().Disconnect().Return(tc.disconnectErr),
				client.EXPECT().DeleteSession(gomock.Any(), "active"),
			)
			req := &ExecutionRequest{NoSkills: true, SkipWorkspaceCapture: true}
			if tc.afterSend {
				req.CaptureJudgeFiles = func(string) *models.JudgeFileCapture {
					go func() { shutdown <- engine.Shutdown(t.Context()) }()
					<-sendContext.Done()
					return nil
				}
			}
			executed := make(chan *ExecutionResponse, 1)
			go func() {
				resp, _ := engine.Execute(t.Context(), req)
				executed <- resp
			}()
			awaitStartup(t, started)
			if !tc.afterSend {
				shutdown <- engine.Shutdown(t.Context())
			}
			require.NoError(t, <-shutdown)
			require.NoDirExists(t, workspace)
			resp := <-executed
			require.False(t, resp.Success)
			require.Contains(t, resp.ErrorMsg, tc.want)
			require.NotContains(t, resp.ErrorMsg, "session teardown failed: context canceled")
		})
	}
}
func TestCopilotShutdownCancelsRequestContextsAtClosure(t *testing.T) {
	engine := &CopilotEngine{}
	admitted, release, err := engine.admitRequest(t.Context())
	require.NoError(t, err)
	locked := make(chan bool, 1)
	for key, cancel := range engine.requestCancels {
		engine.requestCancels[key] = func(cause error) {
			held := !engine.workspacesMu.TryLock()
			if !held {
				engine.workspacesMu.Unlock()
			}
			cancel(cause)
			locked <- held
		}
	}
	drained := make(chan error, 1)
	go func() { _, _, err := engine.drainRequests(t.Context()); drained <- err }()
	require.True(t, <-locked, "closure and cancellation must share one critical section")
	require.ErrorIs(t, context.Cause(admitted), errEngineShuttingDown)
	_, _, err = engine.admitRequest(t.Context())
	require.ErrorIs(t, err, errEngineShuttingDown)
	release()
	require.NoError(t, startupResult(t, drained))
}

func TestCopilotShutdownBoundsRequestDrain(t *testing.T) {
	for _, tc := range []struct{ forceStopHangs, diagnostic bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		forceStopHangs := tc.forceStopHangs
		t.Run(fmt.Sprintf("force_stop_hangs=%t/diagnostic=%t", forceStopHangs, tc.diagnostic), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				forced, unblock := make(chan struct{}), make(chan struct{})
				defer close(unblock)
				mock := NewMockCopilotClient(gomock.NewController(t))
				engine := &CopilotEngine{ownsClient: true, client: &forceStopTestClient{MockCopilotClient: mock, forceStop: func() {
					close(forced)
					if forceStopHangs {
						<-unblock
					}
				}}}
				request, release, err := engine.admitRequest(t.Context())
				if tc.diagnostic {
					release()
					engine.diagnostics = &diagnosticState{observer: func(ExecutionDiagnostic) error { return nil }}
					var code DiagnosticCode
					request, release, code = engine.admitDiagnostic(t.Context(), "")
					require.Empty(t, code)
				}
				require.NoError(t, err)
				shutdownErr := engine.Shutdown(t.Context())
				require.ErrorIs(t, shutdownErr, context.DeadlineExceeded, "the engine must cap an unbounded caller")
				<-forced
				require.ErrorIs(t, context.Cause(request), errEngineShuttingDown)
				mock.EXPECT().Stop().Return(errors.New("injected stop failure")).Times(1)
				workspace := t.TempDir()
				engine.workspaces = []*ownedWorkspace{testOwnedWorkspace(t, workspace)}
				release() // the late worker tears down exactly once, after a bounded force stop
				time.Sleep(sendCancellationGrace)
				synctest.Wait()
				require.NoDirExists(t, workspace, "a failed client stop must not skip workspace cleanup")
				require.ErrorContains(t, awaitLateTeardowns(t.Context(), time.Second),
					map[bool]string{false: "injected stop failure", true: "client_stop/cleanup_failed"}[tc.diagnostic],
					"shared shutdown must report the late teardown failure")
				require.Equal(t, shutdownErr, engine.Shutdown(t.Context()))
			})
		})
	}
}

type hookedGitResource struct{ cleanup func(context.Context) error }

func (r *hookedGitResource) Cleanup(ctx context.Context) error { return r.cleanup(ctx) }

func TestPrecheckFailureDuringShutdownRetainsFailedCleanup(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancelCause(t.Context())
	failing := &hookedGitResource{func(context.Context) error {
		cancel(errEngineShuttingDown) // shutdown begins while cleanup runs
		return errors.New("injected cleanup failure")
	}}
	engine := NewCopilotEngineBuilder("actor-model", nil).Build()
	owned := testOwnedWorkspace(t, dir)
	engine.workspaces, engine.gitResources = []*ownedWorkspace{owned}, []GitResource{failing}
	resp := engine.precheckFailureResponse(ctx, dir, []GitResource{failing}, "actor-model", time.Now(), errors.New("too large"))
	require.True(t, resp.AdditionalInfrastructureFailure)
	require.Equal(t, []*ownedWorkspace{owned}, engine.workspaces, "shutdown must still own the uncleaned workspace")
	require.Equal(t, []GitResource{failing}, engine.gitResources)
}

func TestShutdownCleanupOutlivesCancellation(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	var rollbackErr error
	_, err := rollbackGitResources(canceled, []GitResource{&hookedGitResource{func(ctx context.Context) error { rollbackErr = ctx.Err(); return nil }}}, nil, nil)
	require.NoError(t, err)
	require.NoError(t, rollbackErr, "staging rollback must not inherit the canceled request context")

	for _, diagnostic := range []bool{false, true} {
		t.Run(fmt.Sprintf("diagnostic=%t", diagnostic), func(t *testing.T) { synctestStuckStopCleanup(t, diagnostic) })
	}
}

func synctestStuckStopCleanup(t *testing.T, diagnostic bool) {
	synctest.Test(t, func(t *testing.T) {
		unblock := make(chan struct{})
		defer close(unblock)
		mock := NewMockCopilotClient(gomock.NewController(t))
		mock.EXPECT().Stop().DoAndReturn(func() error { <-unblock; return nil }) // stuck behind a force stop
		engine := &CopilotEngine{ownsClient: true, client: mock}
		if diagnostic {
			engine.diagnostics = &diagnosticState{observer: func(ExecutionDiagnostic) error { return nil }}
		}
		workspace := t.TempDir()
		engine.workspaces = []*ownedWorkspace{testOwnedWorkspace(t, workspace)}
		gitErr := errors.New("git cleanup did not run")
		engine.gitResources = []GitResource{&hookedGitResource{func(ctx context.Context) error {
			time.Sleep(3 * sendCancellationGrace) // slower than the caller-cancel grace
			gitErr = ctx.Err()
			return nil
		}}}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := engine.teardown(ctx); diagnostic {
			require.ErrorContains(t, err, "client_stop/cleanup_failed")
		} else {
			require.ErrorIs(t, err, context.DeadlineExceeded)
		}
		require.NoError(t, gitErr, "git cleanup must not inherit the expired stop context")
		require.NoDirExists(t, workspace, "a stuck client stop must not block local cleanup")
	})
}
func TestEventDrainFailureNamesShutdown(t *testing.T) {
	shutdown, cancel := context.WithCancelCause(t.Context())
	cancel(errEngineShuttingDown)
	require.ErrorContains(t, eventDrainFailure(shutdown, context.Canceled), "trial canceled by engine shutdown: session event callbacks did not finish")
	caller, cancelCaller := context.WithCancel(t.Context())
	cancelCaller()
	require.EqualError(t, eventDrainFailure(caller, context.Canceled), "session event callbacks did not finish: context canceled")
}
func TestCopilotShutdownOutlivingCallerUsesFreshTeardownContext(t *testing.T) {
	client := NewMockCopilotClient(gomock.NewController(t))
	client.EXPECT().Start(gomock.Any())
	client.EXPECT().GetAuthStatus(gomock.Any()).Return(&copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil)
	engine := NewCopilotEngineBuilder("actor-model", &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}).Build()
	require.NoError(t, engine.Initialize(t.Context()))
	session := newSessionMock(gomock.NewController(t))
	started, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	session.EXPECT().SessionID().Return("active")
	session.EXPECT().On(gomock.Any()).Return(func() {}).AnyTimes()
	client.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(session, nil)
	session.EXPECT().SendAndWait(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, copilot.MessageOptions) (*copilot.SessionEvent, error) {
			close(started)
			<-release // outlives the shutdown caller's context
			return nil, nil
		})
	session.EXPECT().Disconnect()
	var teardownErr error
	client.EXPECT().DeleteSession(gomock.Any(), "active").DoAndReturn(func(ctx context.Context, _ string) error {
		teardownErr = ctx.Err()
		return nil
	})
	client.EXPECT().Stop().Do(func() { close(stopped) })
	executed := make(chan *ExecutionResponse, 1)
	go func() {
		response, _ := engine.Execute(t.Context(), &ExecutionRequest{NoSkills: true, SkipWorkspaceCapture: true})
		executed <- response
	}()
	awaitStartup(t, started)
	caller, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, engine.Shutdown(caller), context.Canceled)
	close(release)
	awaitStartup(t, stopped)
	response := <-executed
	require.NotNil(t, response)
	require.NotEmpty(t, response.WorkspaceDir)
	// Workspace removal is the late worker's last step; waiting keeps it from outliving the test.
	require.Eventually(t, func() bool { _, err := os.Stat(response.WorkspaceDir); return os.IsNotExist(err) }, 5*time.Second, time.Millisecond)
	require.NoError(t, teardownErr, "teardown must not inherit the expired caller context")
}

func TestCleanupContextKeepsBudgetAfterShutdownCancel(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cause        error
		afterCreated bool // shutdown begins while cleanup is already running
		live         bool
	}{
		{name: "shutdown", cause: errEngineShuttingDown, live: true},
		{name: "shutdown_during_cleanup", cause: errEngineShuttingDown, afterCreated: true, live: true},
		{name: "caller", cause: context.Canceled},
		{name: "caller_during_cleanup", cause: context.Canceled, afterCreated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent, cancel := context.WithCancelCause(context.Background())
				if !tc.afterCreated {
					cancel(tc.cause)
				}
				ctx, stop := cleanupContext(parent, 30*time.Second)
				defer stop()
				cancel(tc.cause)
				time.Sleep(3 * sendCancellationGrace)
				require.Equal(t, tc.live, ctx.Err() == nil)
			})
		})
	}
}

func TestDiagnosticShutdownCancelsActiveDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := NewMockCopilotClient(gomock.NewController(t))
		engine := &CopilotEngine{ownsClient: true, client: mock, sessions: map[string]CopilotSession{"s": nil}, diagnostics: &diagnosticState{
			observer: func(ExecutionDiagnostic) error { return nil }, busy: map[string]bool{}, pending: map[string]bool{},
		}}
		entered := make(chan struct{})
		gomock.InOrder(
			mock.EXPECT().DeleteSession(gomock.Any(), "s").DoAndReturn(func(ctx context.Context, _ string) error {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			}),
			mock.EXPECT().DeleteSession(gomock.Any(), "s").Return(nil), // teardown retries the still-registered session
		)
		mock.EXPECT().Stop().Return(nil)
		deleted := make(chan error, 1)
		go func() { deleted <- engine.DeleteSession(t.Context(), "s") }()
		<-entered
		require.NoError(t, engine.Shutdown(t.Context()), "shutdown must cancel the delete instead of waiting out the drain cap")
		require.Error(t, <-deleted)
	})
}

func TestShutdownBoundsLiveTeardownStop(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(fmt.Sprintf("diagnostic=%t", diagnostic), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				unblock, forced := make(chan struct{}), make(chan struct{})
				mock := NewMockCopilotClient(gomock.NewController(t))
				mock.EXPECT().Stop().DoAndReturn(func() error { <-unblock; return nil }) // needs a force stop
				engine := &CopilotEngine{ownsClient: true, client: &forceStopTestClient{MockCopilotClient: mock, forceStop: func() {
					close(forced)
					close(unblock)
				}}}
				if diagnostic {
					engine.diagnostics = &diagnosticState{observer: func(ExecutionDiagnostic) error { return nil }}
					require.ErrorContains(t, engine.Shutdown(context.Background()), "client_stop/cleanup_failed")
				} else {
					require.ErrorIs(t, engine.Shutdown(context.Background()), context.DeadlineExceeded, "a live caller still gets a bounded teardown")
				}
				select {
				case <-forced:
				default:
					t.Fatal("a stuck Stop must be force-stopped before shutdown gives up")
				}
			})
		})
	}
}

func TestShutdownRetainsWorkspaceOnGitCleanupFailure(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(fmt.Sprintf("diagnostic=%t", diagnostic), func(t *testing.T) {
			workspace := t.TempDir()
			var failing GitResource = &hookedGitResource{func(context.Context) error { return errors.New("injected git failure") }}
			want := "injected git failure"
			if diagnostic {
				failing, want = diagnosticFailingGitResource{}, "git_cleanup/cleanup_failed"
			}
			owned := testOwnedWorkspace(t, workspace)
			engine := &CopilotEngine{workspaces: []*ownedWorkspace{owned}, gitResources: []GitResource{failing}}
			if diagnostic {
				engine.diagnostics = &diagnosticState{observer: func(ExecutionDiagnostic) error { return nil }}
			}
			err := engine.Shutdown(t.Context())
			require.ErrorContains(t, err, want)
			require.NotContains(t, err.Error(), privateDiagnosticSentinel)
			require.DirExists(t, workspace, "removing the workspace would strand worktree bookkeeping")
			require.Equal(t, []*ownedWorkspace{owned}, engine.workspaces)
			require.Equal(t, []GitResource{failing}, engine.gitResources)
		})
	}
}

func TestPrecheckCleanupRetainsWhileEngineShutsDown(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the caller canceled before shutdown began
	failing := &hookedGitResource{func(context.Context) error { return errors.New("injected cleanup failure") }}
	owned := testOwnedWorkspace(t, dir)
	engine := &CopilotEngine{workspaces: []*ownedWorkspace{owned}, gitResources: []GitResource{failing}, shuttingDown: true}
	require.Error(t, engine.cleanupPrecheckWorkspace(ctx, dir, []GitResource{failing}, false))
	require.Equal(t, []*ownedWorkspace{owned}, engine.workspaces)
	require.Equal(t, []GitResource{failing}, engine.gitResources)
}

func TestShutdownSharedClientJoinsLateTeardown(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	synctest.Test(t, func(t *testing.T) {
		mock := NewMockCopilotClient(gomock.NewController(t))
		mock.EXPECT().Stop().Return(nil)
		engine := &CopilotEngine{ownsClient: true, client: &forceStopTestClient{MockCopilotClient: mock, forceStop: func() {}}}
		workspace := t.TempDir()
		engine.workspaces = []*ownedWorkspace{testOwnedWorkspace(t, workspace)}
		_, release, err := engine.admitRequest(t.Context())
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		require.Error(t, engine.Shutdown(ctx), "the drain times out and defers teardown")
		go func() {
			time.Sleep(10 * time.Second) // the request outlives the drain cap
			release()
		}()
		require.NoError(t, ShutdownSharedClient(context.Background()))
		require.NoDirExists(t, workspace, "process exit must not precede deferred cleanup")
	})
}

func TestShutdownSharedClientJoinHonorsCallerDeadline(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	synctest.Test(t, func(t *testing.T) {
		finished := trackLateTeardown() // a deferred teardown that outlives the caller
		defer finished(nil)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		require.ErrorIs(t, ShutdownSharedClient(ctx), context.DeadlineExceeded)
		require.Equal(t, time.Second, time.Since(start))
	})
}

func TestDeferredEphemeralCleanupBoundsDisconnect(t *testing.T) {
	for _, stopDuringUsage := range []bool{true, false} {
		t.Run(fmt.Sprintf("stop_during_usage=%t", stopDuringUsage), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				managed := manageStartup(NewMockCopilotClient(ctrl)) // DeleteSession is never reached
				session := NewMockCopilotSession(ctrl)
				release, sendErr, want := make(chan struct{}), error(nil), errClientStopping
				if stopDuringUsage { // Disconnect is unexpected on a stopping client
					session.EXPECT().UsageMetrics(gomock.Any()).Do(func(context.Context) { managed.cancelPending() }).Return(nil, errors.New("usage unavailable"))
				} else {
					sendErr, want = errors.New("send failed"), context.DeadlineExceeded
					session.EXPECT().Disconnect().DoAndReturn(func() error { <-release; return nil })
				}
				engine := &CopilotEngine{}
				engine.deferEphemeralCleanup(true, managed, "ephemeral", func() error { return sendErr }, engine.releaseJoinedSend("ephemeral", session))
				time.Sleep(requestShutdownGrace + time.Second)
				synctest.Wait()
				held, _ := cleanupState(engine)
				close(release)
				synctest.Wait()
				leases, err := cleanupState(engine)
				require.Equal(t, map[bool]int{true: 0, false: 1}[stopDuringUsage], held, "an abandoned disconnect keeps its lease until it returns")
				require.Zero(t, leases, "deferred cleanup must release its lease")
				require.ErrorIs(t, err, want)
			})
		})
	}
}

func cleanupState(engine *CopilotEngine) (int, error) {
	engine.workspacesMu.Lock()
	defer engine.workspacesMu.Unlock()
	return engine.cleanupLeases, engine.deferredCleanupErr
}

func TestDeferredEphemeralDeleteFencesClientStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := NewMockCopilotClient(ctrl)
		client.EXPECT().Start(gomock.Any()).Return(nil)
		managed := manageStartup(client)
		require.NoError(t, managed.Start(t.Context()))
		var deleting atomic.Bool
		entered := make(chan struct{})
		client.EXPECT().DeleteSession(gomock.Any(), "ephemeral").DoAndReturn(func(ctx context.Context, _ string) error {
			deleting.Store(true)
			close(entered)
			<-ctx.Done()
			time.Sleep(time.Second) // still between the SDK's ctx check and its stop fence
			deleting.Store(false)
			return ctx.Err()
		})
		client.EXPECT().Stop().DoAndReturn(func() error {
			if deleting.Load() {
				t.Error("SDK Stop began while DeleteSession could still reconnect")
			}
			return nil
		})
		engine := &CopilotEngine{}
		engine.deferEphemeralCleanup(true, managed, "ephemeral", func() error { return nil }, nil)
		<-entered
		require.NoError(t, managed.Stop())
		synctest.Wait()
		leases, err := cleanupState(engine)
		require.Zero(t, leases)
		require.ErrorIs(t, err, errClientStopping)
	})
}
