package execution

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/stretchr/testify/require"
)

type startupBarrierClient struct {
	CopilotClient
	start     func(context.Context) error
	starts    atomic.Int32
	stops     atomic.Int32
	forces    atomic.Int32
	authCalls atomic.Int32
	force     func()
	stop      func() error
	auth      func(context.Context) (*copilot.GetAuthStatusResponse, error)
	authError error
	stopError error
}

func (c *startupBarrierClient) Start(ctx context.Context) error {
	c.starts.Add(1)
	return c.start(ctx)
}

func (c *startupBarrierClient) Stop() error {
	c.stops.Add(1)
	if c.stop != nil {
		return c.stop()
	}
	return c.stopError
}

func (c *startupBarrierClient) ForceStop() {
	c.forces.Add(1)
	if c.force != nil {
		c.force()
	}
}

func (c *startupBarrierClient) GetAuthStatus(ctx context.Context) (*copilot.GetAuthStatusResponse, error) {
	c.authCalls.Add(1)
	if c.auth != nil {
		return c.auth(ctx)
	}
	return &copilot.GetAuthStatusResponse{IsAuthenticated: true}, c.authError
}

type startupAfterStartClient struct {
	CopilotClient
	afterStart func()
}

func (c *startupAfterStartClient) Start(ctx context.Context) error {
	err := c.CopilotClient.Start(ctx)
	if err == nil {
		c.afterStart()
	}
	return err
}

func startupTestEngine(t *testing.T, client CopilotClient, diagnostic bool) *CopilotEngine {
	t.Helper()
	t.Setenv("COPILOT_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
	opts := &CopilotEngineBuilderOptions{
		NewCopilotClient: func(*copilot.ClientOptions) CopilotClient { return client },
	}
	if diagnostic {
		opts.DiagnosticObserver = func(ExecutionDiagnostic) error { return nil }
	}
	return NewCopilotEngineBuilder("test", opts).Build()
}

func awaitStartup(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("startup barrier did not settle")
	}
}

func startupResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Initialize did not return")
		return nil
	}
}

type startupWaitContext struct {
	context.Context
	registered chan struct{}
	once       sync.Once
}

func (c *startupWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.registered) })
	return c.Context.Done()
}

func TestCopilotEngineStartupPreCanceled(t *testing.T) {
	client := &startupBarrierClient{start: func(context.Context) error { t.Error("Start called"); return nil }}
	engine := startupTestEngine(t, client, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, engine.Initialize(ctx), context.Canceled)
	require.Zero(t, client.starts.Load())
	require.NoError(t, engine.Shutdown(context.Background()))
}

func TestCopilotEngineStartupCancellationCleansPartialClient(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "diagnostic"}[diagnostic], func(t *testing.T) {
			entered, forced := make(chan struct{}), make(chan struct{})
			var forceOnce sync.Once
			releaseForce := func() { forceOnce.Do(func() { close(forced) }) }
			t.Cleanup(releaseForce)
			client := &startupBarrierClient{
				start: func(ctx context.Context) error {
					close(entered)
					// Model SDK startup I/O that requires ForceStop as well as cancellation.
					<-forced
					return ctx.Err()
				},
				force: releaseForce,
			}
			engine := startupTestEngine(t, client, diagnostic)
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() { result <- engine.Initialize(ctx) }()
			awaitStartup(t, entered)
			cancel()
			require.Error(t, startupResult(t, result))
			require.NoError(t, engine.Shutdown(context.Background()))
			require.EqualValues(t, 1, client.forces.Load())
			require.EqualValues(t, 1, client.stops.Load())
			require.Error(t, engine.Initialize(context.Background()), "cancellation cannot resurrect the client")
			require.EqualValues(t, 1, client.starts.Load())
		})
	}
}

func TestManagedForceStopCancelsPendingStartup(t *testing.T) {
	entered := make(chan struct{})
	canceled := make(chan error, 1)
	client := &startupBarrierClient{
		start: func(ctx context.Context) error {
			close(entered)
			<-ctx.Done()
			canceled <- ctx.Err()
			return ctx.Err()
		},
	}
	managed := manageStartup(client)
	started := make(chan error, 1)
	go func() { started <- managed.Start(context.Background()) }()
	awaitStartup(t, entered)

	require.NoError(t, managed.ForceStop())
	require.ErrorIs(t, startupResult(t, canceled), context.Canceled)
	require.ErrorIs(t, startupResult(t, started), context.Canceled)
	require.Error(t, managed.Start(context.Background()), "force-stopped startup must not restart")
	require.NoError(t, managed.Stop())
}

func TestForceStopRunnerTextInterruptsAfterPendingStartupFinishes(t *testing.T) {
	entered, cleanupEntered, releaseCleanup, forced := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var cleanupOnce, forceOnce sync.Once
	unblockCleanup := func() { cleanupOnce.Do(func() { close(releaseCleanup) }) }
	unblockForce := func() { forceOnce.Do(func() { close(forced) }) }
	hook := func() { close(cleanupEntered); <-releaseCleanup }
	startupCleanupHook.Store(&hook)
	t.Cleanup(func() { startupCleanupHook.Store(nil); unblockCleanup(); unblockForce() })
	client := &startupBarrierClient{
		start: func(ctx context.Context) error { close(entered); <-ctx.Done(); return nil },
		force: unblockForce,
		stop:  func() error { <-forced; return nil },
	}
	engine := startupTestEngine(t, client, false)
	started := make(chan error, 1)
	go func() { started <- engine.Initialize(t.Context()) }()
	awaitStartup(t, entered)
	stopped := make(chan bool, 1)
	go func() { stopped <- engine.ForceStopRunnerText() }()
	awaitStartup(t, cleanupEntered)
	managed, ok := engine.client.(*startupClient)
	require.True(t, ok)
	managed.mu.Lock()
	done := managed.done
	managed.mu.Unlock()
	awaitStartup(t, done)
	require.Zero(t, client.forces.Load(), "startup must finish before cleanup decides whether to force")
	unblockCleanup()
	select {
	case interrupted := <-stopped:
		require.True(t, interrupted)
	case <-time.After(5 * time.Second):
		t.Fatal("runner transport force stop did not return")
	}
	require.EqualValues(t, 1, client.forces.Load(), "pending-start force intent must survive startup completion")
	awaitStartup(t, managed.stopDone)
	require.ErrorIs(t, startupResult(t, started), context.Canceled)
	require.NoError(t, engine.Shutdown(t.Context()))
}

func TestCopilotEngineStartupLifetimeIndependentOfCaller(t *testing.T) {
	var lifetime context.Context
	client := &startupBarrierClient{start: func(ctx context.Context) error { lifetime = ctx; return nil }}
	engine := startupTestEngine(t, client, false)
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, engine.Initialize(ctx))
	cancel()
	require.NoError(t, lifetime.Err(), "SDK issue 668: a healthy child must outlive its startup caller")
	require.NoError(t, engine.Initialize(context.Background()))
	require.EqualValues(t, 1, client.starts.Load())
	require.NoError(t, engine.Shutdown(context.Background()))
	require.ErrorIs(t, lifetime.Err(), context.Canceled)
}

func TestCopilotEngineStartupHealthyInitializeIgnoresCanceledCaller(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "diagnostic"}[diagnostic], func(t *testing.T) {
			client := &startupBarrierClient{start: func(context.Context) error { return nil }}
			engine := startupTestEngine(t, client, diagnostic)
			require.NoError(t, engine.Initialize(context.Background()))
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			require.NoError(t, engine.Initialize(ctx), "healthy initialization remains idempotent")
			require.EqualValues(t, 1, client.starts.Load())
			require.Zero(t, client.stops.Load())
			require.NoError(t, engine.Shutdown(context.Background()))
		})
	}
}

func TestCopilotEngineStartupFailurePersists(t *testing.T) {
	failure := errors.New("startup sentinel")
	client := &startupBarrierClient{start: func(context.Context) error { return failure }}
	engine := startupTestEngine(t, client, false)
	require.ErrorIs(t, engine.Initialize(context.Background()), failure)
	require.ErrorIs(t, engine.Initialize(context.Background()), failure)
	require.EqualValues(t, 1, client.starts.Load())
	require.NoError(t, engine.Shutdown(context.Background()))
	require.EqualValues(t, 1, client.stops.Load())
}

func TestCopilotEngineAuthenticationFailurePersists(t *testing.T) {
	failure := errors.New("authentication sentinel")
	client := &startupBarrierClient{start: func(context.Context) error { return nil }, authError: failure}
	engine := startupTestEngine(t, client, false)
	require.ErrorIs(t, engine.Initialize(context.Background()), failure)
	require.ErrorIs(t, engine.Initialize(context.Background()), failure)
	require.EqualValues(t, 1, client.starts.Load())
	require.EqualValues(t, 1, client.stops.Load(), "authentication failure cleans up immediately")
	require.NoError(t, engine.Shutdown(context.Background()))
	require.EqualValues(t, 2, client.stops.Load(), "shutdown still performs final cleanup after auth failure")
}

func TestCopilotEngineStartupShutdownRejectsLateSuccess(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "diagnostic"}[diagnostic], func(t *testing.T) {
			entered, forced := make(chan struct{}), make(chan struct{})
			var forceOnce sync.Once
			releaseForce := func() { forceOnce.Do(func() { close(forced) }) }
			t.Cleanup(releaseForce)
			client := &startupBarrierClient{
				start: func(context.Context) error { close(entered); <-forced; return nil },
				force: releaseForce,
			}
			engine := startupTestEngine(t, client, diagnostic)
			result := make(chan error, 1)
			go func() { result <- engine.Initialize(context.Background()) }()
			awaitStartup(t, entered)
			require.NoError(t, engine.Shutdown(context.Background()))
			require.Error(t, startupResult(t, result))
			require.Error(t, engine.Initialize(context.Background()))
			require.EqualValues(t, 1, client.stops.Load())
		})
	}
}

func TestCopilotEngineStartupSharedWaiterDoesNotCancelOwner(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")
	t.Setenv("COPILOT_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
	previousConstruct, previousPath := sharedConstruct, embeddedCLIPath
	t.Cleanup(func() { sharedConstruct, embeddedCLIPath = previousConstruct, previousPath })
	entered, release := make(chan struct{}), make(chan struct{})
	client := &startupBarrierClient{start: func(context.Context) error { close(entered); <-release; return nil }}
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return client }
	embeddedCLIPath = func() (string, error) { return "unused-embedded-cli", nil }
	owner, waiter := NewCopilotEngineBuilder("owner", nil).Build(), NewCopilotEngineBuilder("waiter", nil).Build()
	ownerResult, waiterResult := make(chan error, 1), make(chan error, 1)
	go func() { ownerResult <- owner.Initialize(context.Background()) }()
	awaitStartup(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	waitContext := &startupWaitContext{Context: ctx, registered: make(chan struct{})}
	go func() { waiterResult <- waiter.Initialize(waitContext) }()
	awaitStartup(t, waitContext.registered)
	cancel()
	require.ErrorIs(t, startupResult(t, waiterResult), context.Canceled)
	require.Zero(t, client.forces.Load())
	require.NoError(t, waiter.Shutdown(context.Background()))
	close(release)
	require.NoError(t, startupResult(t, ownerResult))
	require.NoError(t, owner.Shutdown(context.Background()))
	require.Zero(t, client.stops.Load(), "engines do not own the shared client")
	require.NoError(t, ShutdownSharedClient(context.Background()))
	require.EqualValues(t, 1, client.stops.Load())
}

func TestCopilotEngineDiagnosticShutdownKeepsSharedStartup(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")
	t.Setenv("COPILOT_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
	previousConstruct, previousPath := sharedConstruct, embeddedCLIPath
	t.Cleanup(func() { sharedConstruct, embeddedCLIPath = previousConstruct, previousPath })
	embeddedCLIPath = func() (string, error) { return "unused-embedded-cli", nil }
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		client := &startupBarrierClient{start: func(context.Context) error { close(entered); <-release; return nil }}
		sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return client }
		observe := &CopilotEngineBuilderOptions{DiagnosticObserver: func(ExecutionDiagnostic) error { return nil }}
		first, second := NewCopilotEngineBuilder("first", observe).Build(), NewCopilotEngineBuilder("second", observe).Build()
		require.Same(t, first.client, second.client)

		caller, cancelCaller := context.WithCancel(context.Background())
		defer cancelCaller()
		firstResult := make(chan error, 1)
		go func() { firstResult <- first.Initialize(caller) }()
		<-entered
		require.NoError(t, first.Shutdown(context.Background()))
		require.Error(t, <-firstResult, "shutdown ends the sole waiter's Initialize")
		cancelCaller() // after shutdown released the wait, the caller's cancellation is detached
		synctest.Wait()
		require.Zero(t, client.forces.Load(), "one engine's shutdown must not abandon the shared startup")

		close(release)
		require.NoError(t, second.Initialize(context.Background()))
		require.EqualValues(t, 1, client.starts.Load())
		require.NoError(t, second.Shutdown(context.Background()))
		require.Zero(t, client.stops.Load(), "engines do not own the shared client")
		require.NoError(t, ShutdownSharedClient(context.Background()))
		require.EqualValues(t, 1, client.stops.Load())
	})
}

func TestCopilotEngineDiagnosticCallerCancellationBeforeShutdown(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")
	t.Setenv("COPILOT_BASE_URL", "")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
	previousConstruct, previousPath := sharedConstruct, embeddedCLIPath
	t.Cleanup(func() { sharedConstruct, embeddedCLIPath = previousConstruct, previousPath })
	embeddedCLIPath = func() (string, error) { return "unused-embedded-cli", nil }
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		client := &startupBarrierClient{start: func(context.Context) error { close(entered); <-release; return nil }, force: func() { close(release) }}
		sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return client }
		engine := NewCopilotEngineBuilder("engine", &CopilotEngineBuilderOptions{DiagnosticObserver: func(ExecutionDiagnostic) error { return nil }}).Build()
		caller, cancelCaller := context.WithCancel(context.Background())
		result := make(chan error, 1)
		go func() { result <- engine.Initialize(caller) }()
		<-entered
		synctest.Wait()
		cancelCaller()
		require.NoError(t, engine.Shutdown(context.Background())) // lands before Initialize observes the caller
		err := <-result
		require.ErrorIs(t, err, context.Canceled)
		require.NotContains(t, err.Error(), string(CodeClosed), "the caller canceled before shutdown")
		synctest.Wait()
		require.EqualValues(t, 1, client.forces.Load(), "caller cancellation before shutdown still ends its sole startup wait")
		require.NoError(t, ShutdownSharedClient(context.Background()))
	})
}

// syncCanceledContext reports cancellation through Err before Done closes, as a
// budget observer canceling a custom caller context synchronously can.
type syncCanceledContext struct {
	context.Context
	canceled atomic.Bool
}

func (c *syncCanceledContext) Err() error {
	if c.canceled.Load() {
		return context.Canceled
	}
	return c.Context.Err()
}

func TestCopilotEngineDiagnosticInitializeDoesNotCacheCanceledResults(t *testing.T) {
	t.Run("shutdown before managed startup reports closed", func(t *testing.T) {
		for range 20 {
			entered, forced := make(chan struct{}), make(chan struct{})
			var forceOnce sync.Once
			client := &startupBarrierClient{
				start: func(context.Context) error { close(entered); <-forced; return nil },
				force: func() { forceOnce.Do(func() { close(forced) }) },
			}
			engine := startupTestEngine(t, client, true)
			result := make(chan error, 1)
			go func() { result <- engine.Initialize(context.Background()) }()
			awaitStartup(t, entered)
			require.NoError(t, engine.Shutdown(context.Background()))
			err := startupResult(t, result)
			require.ErrorIs(t, err, context.Canceled)
			require.NotContains(t, err.Error(), string(CodeStart), "shutdown must not be cached as a startup failure")
		}
	})
	t.Run("budget caller canceled during authentication", func(t *testing.T) {
		caller := &syncCanceledContext{Context: context.Background()}
		scoped, _ := NewUsageScope(caller)
		client := &startupBarrierClient{start: func(context.Context) error { return nil }}
		client.auth = func(context.Context) (*copilot.GetAuthStatusResponse, error) {
			if client.authCalls.Load() == 1 {
				caller.canceled.Store(true)
				return nil, errors.New("auth interrupted")
			}
			return &copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil
		}
		engine := startupTestEngine(t, client, true)
		t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
		err := engine.Initialize(scoped)
		require.ErrorIs(t, err, context.Canceled)
		require.NoError(t, engine.Initialize(context.Background()), "a canceled caller must not cache an authentication failure")
		require.EqualValues(t, 2, client.authCalls.Load())
	})
	t.Run("caller canceled while authentication failure stops the client", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		client := &startupBarrierClient{start: func(context.Context) error { return nil }, authError: errors.New("not logged in")}
		client.stop = func() error { cancel(); return nil }
		engine := startupTestEngine(t, client, true)
		t.Cleanup(func() { require.NoError(t, engine.Shutdown(context.Background())) })
		err := engine.Initialize(ctx)
		require.ErrorIs(t, err, context.Canceled, "cancellation during auth-failure cleanup must reach its caller")
		require.ErrorContains(t, err, string(CodeAuth))
		err = engine.Initialize(context.Background())
		require.ErrorContains(t, err, string(CodeAuth), "the stopped client's authentication failure stays cached")
		require.NotErrorIs(t, err, context.Canceled)
		require.EqualValues(t, 1, client.authCalls.Load())
	})
}

func TestCopilotEngineStartupSameEngineCanceledWaiterDoesNotPoisonInitialization(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "diagnostic"}[diagnostic], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testSameEngineCanceledWaiter(t, diagnostic)
			})
		})
	}
}

func testSameEngineCanceledWaiter(t *testing.T, diagnostic bool) {
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	client := &startupBarrierClient{start: func(context.Context) error {
		close(entered)
		<-release
		return nil
	}}
	engine := startupTestEngine(t, client, diagnostic)
	t.Cleanup(func() {
		unblock()
		require.NoError(t, engine.Shutdown(context.Background()))
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	canceledResult, remainingResult := make(chan error, 1), make(chan error, 1)
	go func() { canceledResult <- engine.Initialize(ctx) }()
	awaitStartup(t, entered)
	go func() { remainingResult <- engine.Initialize(context.Background()) }()
	// Diagnostic Initialize links each caller to engine shutdown, so a context's
	// first Done call does not prove the caller has joined startup.
	synctest.Wait()
	managed, ok := engine.client.(*startupClient)
	require.True(t, ok)
	managed.mu.Lock()
	waiters := managed.waiters
	managed.mu.Unlock()
	require.Equal(t, 2, waiters, "both callers must be waiting on the same startup")
	cancel()
	canceledErr := startupResult(t, canceledResult)
	require.Error(t, canceledErr)
	require.Zero(t, client.forces.Load())
	require.Zero(t, client.stops.Load())
	unblock()
	require.NoError(t, startupResult(t, remainingResult), "a canceled waiter must not consume engine-wide initialization")
	require.ErrorIs(t, canceledErr, context.Canceled)
	require.EqualValues(t, 1, client.authCalls.Load(), "the remaining caller must authenticate")
	require.NoError(t, engine.Initialize(context.Background()))
	require.EqualValues(t, 1, client.starts.Load())
	require.EqualValues(t, 1, client.authCalls.Load(), "successful authentication stays cached")
}

func TestCopilotEngineStartupCompletionCancellationDoesNotPoisonInitialization(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "diagnostic"}[diagnostic], func(t *testing.T) {
			client := &startupBarrierClient{start: func(context.Context) error { return nil }}
			engine := startupTestEngine(t, client, diagnostic)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			engine.client = &startupAfterStartClient{CopilotClient: engine.client, afterStart: cancel}
			require.ErrorIs(t, engine.Initialize(ctx), context.Canceled, "Start succeeded but the caller canceled before authentication")
			require.Zero(t, client.authCalls.Load())
			require.Zero(t, client.stops.Load())
			require.NoError(t, engine.Initialize(context.Background()))
			require.EqualValues(t, 1, client.authCalls.Load())
			require.NoError(t, engine.Shutdown(context.Background()))
		})
	}
}

func TestCopilotEngineAuthenticationCanceledWaiterDoesNotPoisonInitialization(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "diagnostic"}[diagnostic], func(t *testing.T) {
			authEntered, secondStarted := make(chan struct{}), make(chan struct{})
			client := &startupBarrierClient{start: func(context.Context) error { return nil }}
			client.auth = func(ctx context.Context) (*copilot.GetAuthStatusResponse, error) {
				if client.authCalls.Load() == 1 {
					close(authEntered)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return &copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil
			}
			engine := startupTestEngine(t, client, diagnostic)
			var starts atomic.Int32
			engine.client = &startupAfterStartClient{CopilotClient: engine.client, afterStart: func() {
				if starts.Add(1) == 2 {
					close(secondStarted)
				}
			}}
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			canceledResult, remainingResult := make(chan error, 1), make(chan error, 1)
			go func() { canceledResult <- engine.Initialize(ctx) }()
			awaitStartup(t, authEntered)
			go func() { remainingResult <- engine.Initialize(context.Background()) }()
			awaitStartup(t, secondStarted)
			cancel()
			require.ErrorIs(t, startupResult(t, canceledResult), context.Canceled)
			require.NoError(t, startupResult(t, remainingResult))
			require.EqualValues(t, 2, client.authCalls.Load(), "the remaining caller retries canceled authentication")
			require.Zero(t, client.stops.Load(), "caller cancellation must not stop another caller's healthy client")
			require.NoError(t, engine.Initialize(context.Background()))
			require.EqualValues(t, 2, client.authCalls.Load())
			require.NoError(t, engine.Shutdown(context.Background()))
		})
	}
}

func TestCopilotEngineAuthenticationWaitingCallerCanCancel(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "diagnostic"}[diagnostic], func(t *testing.T) {
			authEntered, secondStarted, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			client := &startupBarrierClient{
				start: func(context.Context) error { return nil },
				auth: func(context.Context) (*copilot.GetAuthStatusResponse, error) {
					close(authEntered)
					<-release
					return &copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil
				},
			}
			engine := startupTestEngine(t, client, diagnostic)
			var starts atomic.Int32
			engine.client = &startupAfterStartClient{CopilotClient: engine.client, afterStart: func() {
				if starts.Add(1) == 2 {
					close(secondStarted)
				}
			}}
			t.Cleanup(func() {
				unblock()
				require.NoError(t, engine.Shutdown(context.Background()))
			})
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			ownerResult, canceledResult := make(chan error, 1), make(chan error, 1)
			go func() { ownerResult <- engine.Initialize(context.Background()) }()
			awaitStartup(t, authEntered)
			go func() { canceledResult <- engine.Initialize(ctx) }()
			awaitStartup(t, secondStarted)
			cancel()
			require.ErrorIs(t, startupResult(t, canceledResult), context.Canceled, "cancellation cannot wait for another caller's authentication")
			require.Zero(t, client.stops.Load())
			unblock()
			require.NoError(t, startupResult(t, ownerResult))
			require.NoError(t, engine.Initialize(context.Background()))
			require.EqualValues(t, 1, client.authCalls.Load())
		})
	}
}

func TestCopilotEngineAuthenticationCompletionDoesNotEraseWaiterCancellation(t *testing.T) {
	for _, diagnostic := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			authEntered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			client := &startupBarrierClient{
				start: func(context.Context) error { return nil },
				auth: func(context.Context) (*copilot.GetAuthStatusResponse, error) {
					close(authEntered)
					<-release
					return &copilot.GetAuthStatusResponse{IsAuthenticated: true}, nil
				},
			}
			engine := startupTestEngine(t, client, diagnostic)
			t.Cleanup(func() {
				unblock()
				require.NoError(t, engine.Shutdown(context.Background()))
			})
			ownerResult := make(chan error, 1)
			go func() { ownerResult <- engine.Initialize(context.Background()) }()

			awaitStartup(t, authEntered)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			queued := make(chan error, 1)
			go func() { queued <- engine.Initialize(ctx) }()
			synctest.Wait() // the caller is queued behind the authenticating owner
			cancel()
			unblock()
			require.ErrorIs(t, startupResult(t, queued), context.Canceled, "owner completion cannot erase a queued caller's cancellation (diagnostic=%t)", diagnostic)
			require.NoError(t, startupResult(t, ownerResult))
			require.EqualValues(t, 1, client.authCalls.Load())
			require.NoError(t, engine.Initialize(context.Background()))
		})
	}
}

func TestCopilotEngineStartupCleanupBoundedForBrokenCustomClient(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	client := &startupBarrierClient{start: func(context.Context) error { close(entered); <-release; return nil }}
	engine := startupTestEngine(t, client, false)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- engine.Initialize(ctx) }()
	awaitStartup(t, entered)
	canceledAt := time.Now()
	cancel()
	initErr := startupResult(t, result)
	require.ErrorIs(t, initErr, context.Canceled)
	require.ErrorContains(t, initErr, "startup cleanup exceeded")
	require.Less(t, time.Since(canceledAt), 3*time.Second, "fixed caller budget, including scheduler margin")
	shutdownAt := time.Now()
	require.ErrorContains(t, engine.Shutdown(context.Background()), "startup cleanup exceeded")
	require.Less(t, time.Since(shutdownAt), 3*time.Second, "each cleanup caller has a fixed budget")
	releaseOnce.Do(func() { close(release) })
	managed, ok := engine.client.(*startupClient)
	require.True(t, ok)
	awaitStartup(t, managed.stopDone)
	require.EqualValues(t, 1, client.stops.Load(), "late completion is disposed")
}

func TestCopilotEngineStartupSharedCanceledOwnerCanBeReplaced(t *testing.T) {
	for _, mode := range []string{"cooperative", "late-success", "cleanup-failure"} {
		t.Run(mode, func(t *testing.T) {
			resetSharedClientForTest()
			t.Cleanup(resetSharedClientForTest)
			t.Setenv("COPILOT_CLI_PATH", "")
			t.Setenv("COPILOT_BASE_URL", "")
			t.Setenv("COPILOT_PROVIDER_BASE_URL", "")
			previousConstruct, previousPath := sharedConstruct, embeddedCLIPath
			t.Cleanup(func() { sharedConstruct, embeddedCLIPath = previousConstruct, previousPath })
			entered, forced, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
			first := &startupBarrierClient{
				start: func(ctx context.Context) error {
					close(entered)
					if mode != "late-success" {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-release:
							return errors.New("test cleanup released startup")
						}
					}
					<-release
					return nil
				},
				force: func() { close(forced) },
			}
			cleanupFailure := errors.New("shared startup cleanup sentinel")
			if mode == "cleanup-failure" {
				first.stopError = cleanupFailure
			}
			second := &startupBarrierClient{start: func(context.Context) error { return nil }}
			constructions := 0
			sharedConstruct = func(*copilot.ClientOptions) CopilotClient {
				constructions++
				if constructions == 1 {
					return first
				}
				return second
			}
			embeddedCLIPath = func() (string, error) { return "unused-embedded-cli", nil }
			old := NewCopilotEngineBuilder("old", nil).Build()
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() { result <- old.Initialize(ctx) }()
			awaitStartup(t, entered)
			cancel()
			if mode == "late-success" {
				awaitStartup(t, forced)
				require.Same(t, old.client, SharedClient(SharedClientOptions{}),
					"pending cleanup must remain tracked, not be discarded")
				require.Equal(t, 1, constructions)
				releaseOnce.Do(func() { close(release) })
			}
			initErr := startupResult(t, result)
			require.ErrorIs(t, initErr, context.Canceled)
			require.EqualValues(t, 1, first.stops.Load())
			if mode == "cleanup-failure" {
				require.ErrorIs(t, initErr, cleanupFailure)
				require.Same(t, old.client, SharedClient(SharedClientOptions{}),
					"failed cleanup must not be discarded by registry recovery")
				require.Equal(t, 1, constructions)
				require.ErrorIs(t, ShutdownSharedClient(context.Background()), cleanupFailure)
				require.EqualValues(t, 1, first.stops.Load())
				return
			}
			fresh := NewCopilotEngineBuilder("fresh", nil).Build()
			require.NotSame(t, old.client, fresh.client)
			require.Equal(t, 2, constructions)
			require.NoError(t, fresh.Initialize(context.Background()))
			require.Same(t, fresh.client, SharedClient(SharedClientOptions{}))
			require.Error(t, old.Initialize(context.Background()), "the abandoned instance cannot resurrect")
			require.NoError(t, old.Shutdown(context.Background()))
			require.Zero(t, second.stops.Load(), "retired engine does not own the replacement")
			require.NoError(t, fresh.Shutdown(context.Background()))
			require.NoError(t, ShutdownSharedClient(context.Background()))
			require.EqualValues(t, 1, first.stops.Load())
			require.EqualValues(t, 1, second.stops.Load())
			closed := SharedClient(SharedClientOptions{})
			require.ErrorIs(t, closed.Start(context.Background()), errSharedClientClosed)
			require.Equal(t, 2, constructions, "global shutdown cannot be bypassed by eviction")
		})
	}
}

func TestRetireSharedClientReplacesItAndPreservesShutdownOwnership(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")
	previousConstruct, previousPath := sharedConstruct, embeddedCLIPath
	t.Cleanup(func() { sharedConstruct, embeddedCLIPath = previousConstruct, previousPath })

	first := &startupBarrierClient{}
	second := &startupBarrierClient{}
	constructions := 0
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient {
		constructions++
		if constructions == 1 {
			return first
		}
		return second
	}
	embeddedCLIPath = func() (string, error) { return "unused-embedded-cli", nil }

	old := SharedClient(SharedClientOptions{})
	retireSharedClient(old)
	fresh := SharedClient(SharedClientOptions{})

	require.NotSame(t, old, fresh)
	require.Equal(t, 2, constructions)
	require.NoError(t, ShutdownSharedClient(context.Background()))
	require.EqualValues(t, 1, first.stops.Load())
	require.EqualValues(t, 1, second.stops.Load())
}
