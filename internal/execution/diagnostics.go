package execution

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/microsoft/waza/internal/models"
)

type DiagnosticStage string
type DiagnosticCode string

const (
	StageInitialize         DiagnosticStage = "initialize"
	StageExecute            DiagnosticStage = "execute"
	StageDisconnect         DiagnosticStage = "disconnect"
	StageEphemeralDelete    DiagnosticStage = "ephemeral_delete"
	StageUsageMetrics       DiagnosticStage = "usage_metrics"
	StageShutdownUsage      DiagnosticStage = "shutdown_usage"
	StageShutdownDelete     DiagnosticStage = "shutdown_delete"
	StageClientStop         DiagnosticStage = "client_stop"
	StageCommandMockCleanup DiagnosticStage = "commandmock_cleanup"
	StageGitCleanup         DiagnosticStage = "git_cleanup"
	StageWorkspaceCleanup   DiagnosticStage = "workspace_cleanup"
)

const (
	CodeProvider                  DiagnosticCode = "provider_failed"
	CodeStart                     DiagnosticCode = "start_failed"
	CodeAuth                      DiagnosticCode = "auth_failed"
	CodeCreate                    DiagnosticCode = "create_failed"
	CodeResume                    DiagnosticCode = "resume_failed"
	CodeSend                      DiagnosticCode = "send_failed"
	CodeExecute                   DiagnosticCode = "execute_failed"
	CodeCleanup                   DiagnosticCode = "cleanup_failed"
	CodeExpectedSkillCancellation DiagnosticCode = "expected_skill_cancellation"
	CodeUsageMissingOrPartial     DiagnosticCode = "usage_missing_or_partial"
	CodeModelAttributionMissing   DiagnosticCode = "model_attribution_missing"
	CodeShutdownRPC               DiagnosticCode = "shutdown_rpc_failed"
	CodeHistory                   DiagnosticCode = "history_failed"
	CodeFallbackDisconnect        DiagnosticCode = "fallback_disconnect_failed"
	CodeObserverFailed            DiagnosticCode = "observer_failed"
	CodeClosed                    DiagnosticCode = "engine_closed"
	CodeSessionBusy               DiagnosticCode = "session_busy"
)

// ExecutionDiagnostic contains only allowlisted classifications. SessionID is
// available for internal correlation but never serialized.
type ExecutionDiagnostic struct {
	Stage     DiagnosticStage `json:"stage"`
	Code      DiagnosticCode  `json:"code"`
	SessionID string          `json:"-"`
}

// DiagnosticError deliberately does not unwrap provider or observer causes.
type DiagnosticError struct{ Diagnostic ExecutionDiagnostic }

func (e *DiagnosticError) Error() string {
	stage, code := e.Diagnostic.Stage, e.Diagnostic.Code
	switch stage {
	case StageInitialize, StageExecute, StageDisconnect, StageEphemeralDelete, StageUsageMetrics,
		StageShutdownUsage, StageShutdownDelete, StageClientStop, StageCommandMockCleanup, StageGitCleanup, StageWorkspaceCleanup:
	default:
		stage = StageExecute
	}
	switch code {
	case CodeProvider, CodeStart, CodeAuth, CodeCreate, CodeResume, CodeSend, CodeExecute, CodeCleanup,
		CodeExpectedSkillCancellation, CodeUsageMissingOrPartial, CodeModelAttributionMissing,
		CodeShutdownRPC, CodeHistory, CodeFallbackDisconnect, CodeObserverFailed, CodeClosed, CodeSessionBusy:
	default:
		code = CodeExecute
	}
	return "copilot diagnostic: " + string(stage) + "/" + string(code)
}

type diagnosticState struct {
	mu           sync.Mutex
	observerMu   sync.Mutex
	observer     func(ExecutionDiagnostic) error
	busy         map[string]bool
	pending      map[string]bool
	initMu       initializationMutex
	initErr      error
	initComplete atomic.Bool
}

// Each lifecycle invocation owns its aggregate, including pre-session failures
// with no ID. SessionID is correlation data, never the diagnostic ownership key.
type diagnosticOperation struct {
	state     *diagnosticState
	mu        sync.Mutex
	errs      []error
	modelHint string
}

type diagnosticOperationKey struct{}

func operationFrom(ctx context.Context) *diagnosticOperation {
	op, _ := ctx.Value(diagnosticOperationKey{}).(*diagnosticOperation)
	return op
}

func (o *diagnosticOperation) report(stage DiagnosticStage, code DiagnosticCode, id string) {
	d := ExecutionDiagnostic{Stage: stage, Code: code, SessionID: id}
	if code != CodeExpectedSkillCancellation {
		o.mu.Lock()
		o.errs = append(o.errs, &DiagnosticError{Diagnostic: d})
		o.mu.Unlock()
	}
	o.state.observerMu.Lock()
	err := o.state.observer(d)
	o.state.observerMu.Unlock()
	if err != nil {
		o.mu.Lock()
		o.errs = append(o.errs, &DiagnosticError{Diagnostic: ExecutionDiagnostic{Stage: stage, Code: CodeObserverFailed, SessionID: id}})
		o.mu.Unlock()
	}
}

func (o *diagnosticOperation) err() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	err := errors.Join(o.errs...)
	if err != nil && o.modelHint != "" {
		return fmt.Errorf("%w; %s", err, o.modelHint)
	}
	return err
}

func (o *diagnosticOperation) recordModelFailure(err error, eventMessage, requested, sessionModel string, customProvider bool) {
	if !isModelUnavailable(err, eventMessage, requested, sessionModel, customProvider) {
		return
	}
	o.mu.Lock()
	o.modelHint = modelUnavailableHint(customProvider)
	o.mu.Unlock()
}

func (e *CopilotEngine) admitDiagnostic(ctx context.Context, id string) (context.Context, func(), DiagnosticCode) {
	ctx, release, err := e.admitRequest(ctx)
	if err != nil {
		return nil, nil, CodeClosed
	}
	s := e.diagnostics
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" && s.busy[id] {
		release()
		return nil, nil, CodeSessionBusy
	}
	if id != "" {
		s.busy[id] = true
	}
	return ctx, func() {
		s.mu.Lock()
		delete(s.busy, id)
		s.mu.Unlock()
		release()
	}, ""
}

// SessionUsageObservation describes presence before SDK pointer fields are
// flattened into UsageStats. Models are observed SDK keys, never requested IDs.
// Complete describes usage presence, not lifecycle success; consumers must also
// reject observations affected by execution or engine-lifecycle diagnostics.
type SessionUsageObservation struct {
	Source                   string   `json:"source"`
	Complete                 bool     `json:"complete"`
	ModelAttributionComplete bool     `json:"model_attribution_complete"`
	Models                   []string `json:"models"`
}

func (e *CopilotEngine) SessionUsageObservation(id string) SessionUsageObservation {
	e.usageCollectorsMu.RLock()
	collector := e.usageCollectors[id]
	e.usageCollectorsMu.RUnlock()
	if collector == nil {
		return SessionUsageObservation{}
	}
	return collector.Observation()
}

// SessionEventModelObservation describes received SDK model attribution,
// independently of authoritative usage snapshots. Complete requires at least
// one supported attribution event and usable IDs in every such received event.
// It does not guarantee exhaustive event delivery or establish billed usage.
type SessionEventModelObservation struct {
	Models         []string `json:"models"`
	EventsObserved uint64   `json:"events_observed"`
	Complete       bool     `json:"complete"`
}

func (e *CopilotEngine) SessionEventModelObservation(id string) SessionEventModelObservation {
	e.usageCollectorsMu.RLock()
	collector := e.usageCollectors[id]
	e.usageCollectorsMu.RUnlock()
	if collector == nil {
		return SessionEventModelObservation{}
	}
	return collector.EventModelObservation()
}

func (e *CopilotEngine) initializeDiagnostic(ctx context.Context) error {
	s := e.diagnostics
	// Admission only tracks Initialize; deriving from ctx would observe its Done early.
	admitted, done, code := e.admitDiagnostic(context.WithoutCancel(ctx), "")
	op := &diagnosticOperation{state: s}
	if code != "" {
		op.report(StageInitialize, code, "")
		return op.err()
	}
	defer done()
	if s.initComplete.Load() {
		return s.initErr
	}
	var startErr error
	caller := ctx
	if e.provider.err == nil {
		var stop func()
		ctx, stop = diagnosticInitializeContext(ctx, admitted)
		defer stop()
		startErr = e.startDiagnosticClient(caller, admitted, ctx)
	}
	lockContext := ctx
	if e.provider.err != nil {
		lockContext = admitted
	}
	if err := s.initMu.lock(lockContext); err != nil {
		op.report(StageInitialize, shutdownCode(admitted, err, CodeStart), "")
		return errors.Join(err, op.err())
	}
	defer s.initMu.unlock()
	if s.initComplete.Load() {
		return s.initErr
	}
	if err := initializeCanceled(caller, admitted, ctx); e.provider.err == nil && err != nil {
		op.report(StageInitialize, shutdownCode(admitted, err, CodeStart), "")
		return errors.Join(err, op.err())
	}
	stopped := false
	switch {
	case e.provider.err != nil:
		op.report(StageInitialize, CodeProvider, "")
	case startErr != nil:
		op.report(StageInitialize, CodeStart, "")
	default:
		if !e.provider.enabled() {
			auth, err := e.client.GetAuthStatus(ctx)
			if canceled := initializeCanceled(caller, admitted, ctx); canceled != nil {
				op.report(StageInitialize, shutdownCode(admitted, canceled, CodeAuth), "")
				return errors.Join(canceled, op.err())
			}
			if err != nil || auth == nil || !auth.IsAuthenticated {
				op.report(StageInitialize, CodeAuth, "")
				if e.ownsClient {
					stopped = true
					if err := e.client.Stop(); err != nil {
						op.report(StageClientStop, CodeCleanup, "")
					}
				}
			}
		}
	}
	return e.cacheInitialize(op, admitted, initializeCanceled(caller, admitted, ctx), startErr != nil, stopped)
}

// cacheInitialize rechecks cancellation immediately before caching, because a
// caller or shutdown can cancel while an authentication failure stops the
// client. A canceled failure is not cached unless the client was stopped and
// cannot be retried; the canceled caller still receives its cancellation.
func (e *CopilotEngine) cacheInitialize(op *diagnosticOperation, admitted context.Context, canceled error, startFailed, stopped bool) error {
	s := e.diagnostics
	if canceled != nil && e.provider.err == nil && op.err() != nil && !stopped {
		code := CodeAuth
		if startFailed {
			code = CodeStart
		}
		op.report(StageInitialize, shutdownCode(admitted, canceled, code), "")
		return errors.Join(canceled, op.err())
	}
	s.initErr = op.err()
	s.initComplete.Store(true)
	if canceled != nil && s.initErr != nil {
		return errors.Join(canceled, s.initErr)
	}
	return s.initErr
}

// initializeCanceled checks the original contexts directly. The operation
// context learns of shutdown asynchronously, and a custom caller (such as a
// budget observer) can report Err before its Done propagates, so a startup or
// authentication result observed first must not be cached as a failure.
func initializeCanceled(caller, admitted, operation context.Context) error {
	for _, ctx := range []context.Context{operation, caller, admitted} {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

// startDiagnosticClient lets shutdown cancel an owned client's startup. Shared
// startup belongs to the shared registry: canceling its sole waiter would close
// the client for every engine, so shutdown only stops this caller waiting, and
// the detached waiter then ignores later caller cancellation. Shutdown cancels
// admitted synchronously, so checking it orders the two cancellations.
func (e *CopilotEngine) startDiagnosticClient(caller, admitted, operation context.Context) error {
	if e.ownsClient {
		return e.client.Start(operation)
	}
	waiter, cancelWaiter := context.WithCancelCause(context.WithoutCancel(caller))
	cancelForCaller := func() {
		if admitted.Err() == nil {
			cancelWaiter(context.Cause(caller))
		}
	}
	stopCallerLink := context.AfterFunc(caller, cancelForCaller)
	started := make(chan error, 1)
	go func() {
		defer cancelWaiter(nil)
		started <- e.client.Start(waiter)
	}()
	select {
	case err := <-started:
		stopCallerLink()
		return err
	case <-operation.Done():
		if err := caller.Err(); err != nil && admitted.Err() == nil {
			cancelForCaller() // caller cancellation preceded shutdown
			return err
		}
		stopCallerLink()
		return operation.Err()
	}
}

func diagnosticInitializeContext(ctx, admitted context.Context) (context.Context, func()) {
	operation, cancel := context.WithCancelCause(ctx)
	cancelOnShutdown := func() { cancel(context.Cause(admitted)) }
	stop := context.AfterFunc(admitted, cancelOnShutdown)
	if admitted.Err() != nil {
		cancelOnShutdown()
	}
	return operation, func() {
		stop()
		cancel(nil)
	}
}

func (e *CopilotEngine) executeDiagnostic(ctx context.Context, req *ExecutionRequest) (resp *ExecutionResponse, err error) {
	s := e.diagnostics
	id := ""
	if req != nil {
		id = req.SessionID
	}
	op := &diagnosticOperation{state: s}
	ctx, done, code := e.admitDiagnostic(ctx, id)
	if code != "" {
		op.report(StageExecute, code, id)
		return nil, op.err()
	}
	defer done()
	ctx = context.WithValue(ctx, diagnosticOperationKey{}, op)
	resp, err = e.execute(ctx, req, e.currentClient())
	if err != nil && op.err() == nil {
		op.report(StageExecute, shutdownCode(ctx, err, CodeExecute), id)
	}
	if errors.Is(err, errPrecheckCleanup) {
		op.report(StageWorkspaceCleanup, CodeCleanup, id)
	}
	err = op.err()
	if resp != nil && err != nil {
		resp.Success = false
		resp.ErrorMsg = err.Error()
	}
	return resp, err
}

// shutdownCode reports a failure caused by engine shutdown as engine_closed
// rather than as the failing step.
func shutdownCode(ctx context.Context, err error, code DiagnosticCode) DiagnosticCode {
	if errors.Is(err, errEngineShuttingDown) || errors.Is(context.Cause(ctx), errEngineShuttingDown) {
		return CodeClosed
	}
	return code
}

func reportUsageObservation(op *diagnosticOperation, stage DiagnosticStage, id string, observation SessionUsageObservation) {
	if !observation.Complete {
		op.report(stage, CodeUsageMissingOrPartial, id)
	}
	if !observation.ModelAttributionComplete {
		op.report(stage, CodeModelAttributionMissing, id)
	}
}

func (e *CopilotEngine) shutdownDiagnostic(ctx context.Context) (result error) {
	defer func() {
		result = errors.Join(result, e.workspaceParents.Close())
	}()
	s := e.diagnostics
	op := &diagnosticOperation{state: s}
	ctx = context.WithValue(ctx, diagnosticOperationKey{}, op)
	e.sessionsMu.Lock()
	sessions := e.sessions
	e.sessions = nil
	e.sessionsMu.Unlock()
	for id, session := range sessions {
		e.usageCollectorsMu.RLock()
		collector := e.usageCollectors[id]
		e.usageCollectorsMu.RUnlock()
		if collector != nil && !collector.hasMetrics() {
			e.captureShutdownUsage(ctx, id, session, collector)
		}

		if err := e.client.DeleteSession(ctx, id); err != nil {
			op.report(StageShutdownDelete, CodeCleanup, id)
		}
	}
	s.mu.Lock()
	pending := s.pending
	s.pending = make(map[string]bool)
	s.mu.Unlock()
	for id := range pending {
		if err := e.client.DeleteSession(ctx, id); err != nil {
			op.report(StageShutdownDelete, CodeCleanup, id)
		}
	}
	if e.ownsClient {
		if err := stopClientBounded(ctx, e.client); err != nil {
			op.report(StageClientStop, CodeCleanup, "")
		}
	}
	e.commandMocksMu.Lock()
	commandSessions := e.commandMockSessions
	e.commandMockSessions = nil
	e.commandMocksMu.Unlock()
	for _, session := range commandSessions {
		if _, err := session.Close(); err != nil {
			op.report(StageCommandMockCleanup, CodeCleanup, "")
		}
	}
	e.workspacesMu.Lock()
	workspaces, gitResources := e.workspaces, e.gitResources
	e.workspaces, e.gitResources = nil, nil
	e.workspacesMu.Unlock()
	e.cleanupDiagnosticResources(ctx, op, workspaces, gitResources)
	return op.err()
}

// cleanupDiagnosticResources mirrors cleanupShutdownResources with diagnostic reporting.
func (e *CopilotEngine) cleanupDiagnosticResources(ctx context.Context, op *diagnosticOperation, workspaces []*ownedWorkspace, gitResources []GitResource) {
	// An expired teardown context (e.g. after a timed-out Stop) must not cut git bookkeeping short.
	gitCtx, cancelGit := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancelGit()
	var failed []GitResource
	for _, resource := range gitResources {
		if !e.keepWorkspace {
			if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); deferred {
				continue
			}
		}
		if err := cleanupGitResourceForWorkspace(gitCtx, resource, workspaceForGitResource(workspaces, resource)); err != nil {
			op.report(StageGitCleanup, CodeCleanup, "")
			failed = append(failed, resource)
		}
	}
	if len(failed) != 0 {
		// Removing workspaces would strand the source repository's worktree bookkeeping.
		e.workspacesMu.Lock()
		e.gitResources = append(e.gitResources, failed...)
		e.workspaces = append(e.workspaces, workspaces...)
		e.workspacesMu.Unlock()
		return
	}
	for _, workspace := range workspaces {
		if e.keepWorkspace {
			if err := workspace.Preserve(); err != nil {
				op.report(StageWorkspaceCleanup, CodeCleanup, "")
			}
		} else if err := workspace.CleanupAndRelease(); err != nil {
			op.report(StageWorkspaceCleanup, CodeCleanup, "")
		}
	}
	if !e.keepWorkspace {
		gitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		var failedAfterRemoval []GitResource
		for _, resource := range gitResources {
			if _, deferred := resource.(gitResourceAfterWorkspaceRemoval); !deferred {
				continue
			}
			if err := cleanupGitResourceAfterWorkspaceRemoval(gitCtx, resource); err != nil {
				op.report(StageGitCleanup, CodeCleanup, "")
				failedAfterRemoval = append(failedAfterRemoval, resource)
			}
		}
		if len(failedAfterRemoval) != 0 {
			e.retainFailedCleanup(true, failedAfterRemoval, nil, false)
		}
	}
}

func (e *CopilotEngine) deleteSessionDiagnostic(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	op := &diagnosticOperation{state: e.diagnostics}
	ctx, done, code := e.admitDiagnostic(ctx, id)
	if code != "" {
		op.report(StageShutdownDelete, code, id)
		return op.err()
	}

	defer done()
	ctx = context.WithValue(ctx, diagnosticOperationKey{}, op)
	if err := e.deleteSession(ctx, id); err != nil {
		op.report(StageShutdownDelete, CodeCleanup, id)
	}
	return op.err()
}

func (e *CopilotEngine) finalizeCommandMocksDiagnostic(workspace string) ([]models.CommandInvocation, error) {
	op := &diagnosticOperation{state: e.diagnostics}
	_, done, code := e.admitDiagnostic(context.Background(), "")
	if code != "" {
		op.report(StageCommandMockCleanup, code, "")
		return nil, op.err()
	}
	defer done()
	invocations, err := e.finalizeCommandMocks(workspace)
	if err != nil {
		op.report(StageCommandMockCleanup, CodeCleanup, "")
	}
	return invocations, op.err()
}
