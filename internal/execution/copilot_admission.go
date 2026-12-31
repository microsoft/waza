package execution

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const requestShutdownGrace = 30 * time.Second

var errEngineShuttingDown = errors.New("copilot engine is shutting down")

// errPrecheckCleanup marks a workspace cleanup failure behind a shutdown rejection.
var errPrecheckCleanup = errors.New("workspace cleanup failed")

func (e *CopilotEngine) validateActorRequest(ctx context.Context, client CopilotClient, modelID, effort string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return validateReasoningEffort(ctx, client, modelID, effort, e.provider.enabled())
}

// admitRequest counts a request and registers its cancellation under the
// admission lock, so shutdown closes admission and cancels it in one step.
func (e *CopilotEngine) admitRequest(ctx context.Context) (context.Context, func(), error) {
	requestCtx, cancel := context.WithCancelCause(ctx)
	e.workspacesMu.Lock()
	defer e.workspacesMu.Unlock()
	if e.shuttingDown {
		cancel(errEngineShuttingDown)
		return nil, nil, errEngineShuttingDown
	}
	if e.requestCancels == nil {
		e.requestCancels = make(map[*actorRequestContext]context.CancelCauseFunc)
	}
	admitted := &actorRequestContext{requestCtx, ctx}
	e.requestCancels[admitted] = cancel
	return admitted, func() { cancel(nil); e.releaseRequest(admitted) }, nil
}

func (e *CopilotEngine) releaseRequest(admitted *actorRequestContext) {
	e.workspacesMu.Lock()
	delete(e.requestCancels, admitted)
	e.signalRequestsDrained()
	e.workspacesMu.Unlock()
}

func (e *CopilotEngine) signalRequestsDrained() {
	if len(e.requestCancels) == 0 && e.cleanupLeases == 0 && e.requestsDrained != nil {
		close(e.requestsDrained)
		e.requestsDrained = nil
	}
}

// deferEphemeralCleanup joins an abandoned SDK call, then runs release (if any)
// and deletes the session while the client is live; release reports disconnect
// and may return a join for a disconnect that outlived ctx. The lease is held
// until that join returns, so teardown never races the disconnect.
func (e *CopilotEngine) deferEphemeralCleanup(ownedEphemeral bool, client CopilotClient, id string, join func() error, release func(context.Context, error) (func() error, error)) {
	if !ownedEphemeral || e.ownsClient {
		return
	}
	// Called while Execute is still admitted, even if shutdown has closed admission.
	e.workspacesMu.Lock()
	e.cleanupLeases++
	e.workspacesMu.Unlock()
	go func() {
		joinErr := join()
		ctx, cancel := context.WithTimeout(context.Background(), requestShutdownGrace)
		defer cancel()
		disconnectErr, deleteErr := joinErr, error(nil)
		var joinDisconnect func() error
		// Stopping the client cancels this work and waits for it, so deletion cannot reconnect it.
		liveErr := whileClientLive(ctx, client, func(ctx context.Context) {
			if release != nil {
				joinDisconnect, disconnectErr = release(ctx, joinErr)
			}
			if deleteErr = context.Cause(ctx); deleteErr == nil {
				deleteErr = client.DeleteSession(ctx, id)
			}
		})
		if joinDisconnect != nil { // a session RPC cannot reconnect, so join outside the live fence
			disconnectErr = errors.Join(disconnectErr, joinDisconnect())
		}
		err := e.ephemeralCleanupError(id, disconnectErr, errors.Join(liveErr, deleteErr))
		e.workspacesMu.Lock()
		if err != nil {
			e.deferredCleanupErr = errors.Join(e.deferredCleanupErr, err)
		}
		e.cleanupLeases--
		e.signalRequestsDrained()
		e.workspacesMu.Unlock()
	}()
}

func (e *CopilotEngine) ephemeralCleanupError(id string, disconnectErr, deleteErr error) error {
	if e.diagnostics != nil {
		op := &diagnosticOperation{state: e.diagnostics}
		if disconnectErr != nil {
			op.report(StageDisconnect, CodeCleanup, id)
		}
		if deleteErr != nil {
			op.report(StageEphemeralDelete, CodeCleanup, id)
		}
		return op.err()
	}
	if err := errors.Join(disconnectErr, deleteErr); err != nil {
		return fmt.Errorf("deferred ephemeral session cleanup failed: %w", err)
	}
	return nil
}

// releaseJoinedSend collects usage from an abandoned send that finished on a
// live client, so its billed usage is kept, then disconnects the session.
// Disconnect takes no context: it is skipped once ctx ends, and one that
// outlives ctx is reported and returned for the caller to join.
func (e *CopilotEngine) releaseJoinedSend(sessionID string, session CopilotSession) func(context.Context, error) (func() error, error) {
	return func(ctx context.Context, sendErr error) (func() error, error) {
		if sendErr == nil {
			e.usageCollectorsMu.RLock()
			collector := e.usageCollectors[sessionID]
			e.usageCollectorsMu.RUnlock()
			e.captureUsage(ctx, sessionID, session, collector, false)
		}
		if err := context.Cause(ctx); err != nil {
			return nil, fmt.Errorf("deferred disconnect skipped: %w", err)
		}
		done := make(chan error, 1)
		go func() { done <- session.Disconnect() }()
		select {
		case err := <-done:
			return nil, err
		case <-ctx.Done():
			return func() error { return <-done }, fmt.Errorf("deferred disconnect exceeded its cleanup budget: %w", context.Cause(ctx))
		}
	}
}

func (e *CopilotEngine) captureExecutionUsage(ctx context.Context, sessionID string, session CopilotSession, collector *SessionUsageCollector, ownedEphemeral, abandoned bool) {
	if abandoned && ownedEphemeral && !e.ownsClient {
		// Don't start another SDK operation on the abandoned shared session.
		if op := operationFrom(ctx); op != nil {
			op.report(StageUsageMetrics, CodeUsageMissingOrPartial, sessionID)
		}
		return
	}
	e.captureUsage(ctx, sessionID, session, collector, ownedEphemeral)
}

type actorRequestContext struct {
	context.Context
	parent context.Context
}

func (c *actorRequestContext) Err() error {
	// Budget observers can cancel custom parent contexts synchronously.
	if c.parent.Err() != nil {
		<-c.Done()
	}
	return c.Context.Err()
}

// drainRequests returns teardown's context, or hands teardown to a late worker.
func (e *CopilotEngine) drainRequests(ctx context.Context) (context.Context, func(), error) {
	e.workspacesMu.Lock()
	e.shuttingDown = true
	for _, cancel := range e.requestCancels {
		cancel(errEngineShuttingDown)
	}
	var drained chan struct{}
	if len(e.requestCancels) != 0 || e.cleanupLeases != 0 {
		drained = make(chan struct{})
		e.requestsDrained = drained
	}
	e.workspacesMu.Unlock()

	e.cancelPendingStartup()
	if drained == nil {
		return teardownContext(ctx)
	}
	waitCtx, stopWaiting := context.WithTimeout(ctx, requestShutdownGrace)
	defer stopWaiting()
	select {
	case <-drained:
	case <-waitCtx.Done():
		select {
		case <-drained:
		default:
			go e.lateTeardown(drained, trackLateTeardown())
			return nil, nil, fmt.Errorf("copilot shutdown cleanup deferred until admitted requests finish: %w", waitCtx.Err())
		}
	}
	return teardownContext(ctx)
}

// teardownContext gives teardown its own bounded context when the caller's has
// already ended, so client Stop and local cleanup still run.
func teardownContext(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if ctx.Err() != nil {
		ctx = context.WithoutCancel(ctx)
	}
	bounded, cancel := context.WithTimeout(ctx, requestShutdownGrace) // keeps an earlier caller deadline
	return bounded, cancel, nil
}

// lateTeardown force-stops the client, bounded, before cleaning up once the
// remaining requests release.
func (e *CopilotEngine) lateTeardown(drained <-chan struct{}, finished func(error)) {
	forced := make(chan struct{})
	go func() { defer close(forced); e.ForceStop() }()
	select {
	case <-forced:
	case <-time.After(sendCancellationGrace):
	}
	<-drained
	ctx, cancel := context.WithTimeout(context.Background(), requestShutdownGrace)
	defer cancel()
	err := e.teardown(ctx)
	if err != nil {
		slog.Warn("deferred Copilot shutdown cleanup failed", "error", err)
	}
	finished(err)
}

// stopClientBounded stops the client, returning when ctx ends even if a stuck
// force stop still holds the SDK's start/stop lock.
func stopClientBounded(ctx context.Context, client CopilotClient) error {
	if err := stopSharedClient(ctx, client); err != nil { // force-stops after ctx ends
		return fmt.Errorf("failed to stop client: %w", err)
	}
	return nil
}

var lateTeardowns struct {
	sync.Mutex
	pending   map[chan struct{}]struct{}
	completed error
}

func trackLateTeardown() func(error) {
	done := make(chan struct{})
	lateTeardowns.Lock()
	if lateTeardowns.pending == nil {
		lateTeardowns.pending = make(map[chan struct{}]struct{})
	}
	lateTeardowns.pending[done] = struct{}{}
	lateTeardowns.Unlock()
	return func(err error) {
		lateTeardowns.Lock()
		if err != nil {
			lateTeardowns.completed = errors.Join(lateTeardowns.completed, err)
		}
		delete(lateTeardowns.pending, done)
		close(done)
		lateTeardowns.Unlock()
	}
}

// awaitLateTeardowns joins deferred engine teardowns so the process does not
// exit before their workspace and git cleanup runs.
func awaitLateTeardowns(ctx context.Context, timeout time.Duration) (result error) {
	defer func() {
		lateTeardowns.Lock()
		result = errors.Join(result, lateTeardowns.completed)
		lateTeardowns.completed = nil
		lateTeardowns.Unlock()
	}()
	lateTeardowns.Lock()
	pending := make([]chan struct{}, 0, len(lateTeardowns.pending))
	for done := range lateTeardowns.pending {
		pending = append(pending, done)
	}
	lateTeardowns.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, done := range pending {
		select {
		case <-done:
		case <-timer.C:
			return errors.New("deferred Copilot shutdown cleanup did not finish")
		case <-ctx.Done():
			return fmt.Errorf("deferred Copilot shutdown cleanup did not finish: %w", ctx.Err())
		}
	}
	return nil
}

func (e *CopilotEngine) teardown(ctx context.Context) error {
	if e.diagnostics != nil {
		return errors.Join(e.deferredCleanupErr, e.shutdownDiagnostic(ctx))
	}
	return errors.Join(e.deferredCleanupErr, e.doShutdown(ctx))
}

func (e *CopilotEngine) checkActorAdmission(ctx context.Context, req *ExecutionRequest, workspace string, resources []GitResource) error {
	e.workspacesMu.Lock()
	closed := e.shuttingDown
	e.workspacesMu.Unlock()
	if !closed {
		return nil
	}
	if req.WorkspaceDir == "" {
		if err := e.cleanupPrecheckWorkspace(ctx, workspace, resources, true); err != nil {
			return errors.Join(errEngineShuttingDown, fmt.Errorf("%w: %w", errPrecheckCleanup, err))
		}
	}
	return errEngineShuttingDown
}

// callerCancellation ignores shutdown cancellation, which is not a cleanup failure.
func callerCancellation(ctx context.Context) error {
	if errors.Is(context.Cause(ctx), errEngineShuttingDown) {
		return nil
	}
	return ctx.Err()
}

func eventDrainFailure(sendCtx context.Context, err error) error {
	err = fmt.Errorf("session event callbacks did not finish: %w", err)
	if errors.Is(context.Cause(sendCtx), errEngineShuttingDown) {
		return fmt.Errorf("trial canceled by engine shutdown: %w", err)
	}
	return err
}

func cleanupCancellation(ctx context.Context) string {
	if errors.Is(context.Cause(ctx), errEngineShuttingDown) {
		return "trial canceled by engine shutdown during cleanup"
	}
	return "trial canceled during cleanup"
}
