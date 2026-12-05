package execution

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// runtimeOwnerEnv marks a spawned Copilot runtime with a per-client token so
// cleanup can identify exactly that direct child and never another process.
const runtimeOwnerEnv = "WAZA_RUNTIME_OWNER"

// runtimeReapTimeout bounds waiting for a killed or stopped runtime to be
// reaped by the SDK's process monitor. It stays below the runner's 5s
// shutdown bound so a stuck confirmation is reported within it as a
// shutdown error rather than hanging on a process that cannot die.
var runtimeReapTimeout = 2 * time.Second

// ErrRuntimeReapUnconfirmed means the owned runtime's cleanup could not be
// verified within the available lifecycle. It is not proof of a zombie.
var ErrRuntimeReapUnconfirmed = errors.New("copilot runtime cleanup unconfirmed")

// errRuntimeReapUnsupported reports a platform without this confirmation mechanism.
var errRuntimeReapUnsupported = errors.New("runtime reap confirmation is supported only on Linux")

// ownedRuntime is a located direct child runtime. wait returns nil once the
// SDK has reaped it, without reaping or signaling it itself. running reports
// whether it is still executing, rather than exited or reaped.
type ownedRuntime interface {
	wait(timeout time.Duration) error
	running() bool
}

// withRuntimeOwner returns options whose spawned runtime carries a fresh
// ownership token, and that token. Other transports are returned unchanged.
func withRuntimeOwner(options *copilot.ClientOptions) (*copilot.ClientOptions, string) {
	if options == nil {
		return options, ""
	}
	conn, ok := options.Runtime.(copilot.SpawnedStdioConnection)
	if !ok {
		return options, ""
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return options, ""
	}
	token := hex.EncodeToString(raw[:])
	env := conn.Env
	if env == nil {
		env = os.Environ()
	}
	conn.Env = append(append([]string{}, env...), runtimeOwnerEnv+"="+token)
	copied := *options
	copied.Runtime = conn
	return &copied, token
}

// runtimeReap is one shared barrier for a located runtime: every stop path
// waits on the same result, so a later Stop reports a ForceStop's failure.
type runtimeReap struct {
	owned    ownedRuntime
	err      error
	once     sync.Once
	resolved atomic.Bool
}

func (r *runtimeReap) wait() error {
	r.once.Do(func() {
		defer r.resolved.Store(true)
		if r.err != nil {
			return
		}
		err := r.owned.wait(runtimeReapTimeout)
		if errors.Is(err, errRuntimeReapUnsupported) {
			slog.Debug("copilot runtime reap confirmation unavailable", "error", err)
			err = nil
		}
		r.err = err
	})
	return r.err
}

// trackRuntime records the currently running owned runtime. It runs before
// any stop so the child's environment can still be read; a killed child no
// longer exposes it. Every distinct located child is tracked: the SDK can
// replace an unexpectedly exited runtime internally, without a wrapper Start,
// so a record of a former child never stands in for its replacement. A stop
// skips the full process scan while a tracked child is still running, since
// the SDK replaces its runtime only after the former one exited. After a
// (re)start, records whose wait already finished describe former children and
// are retired only after a successful confirmation.
func (w *copilotClientWrapper) trackRuntime(started bool) bool {
	if w.owner == "" || !runtimeReapSupported {
		return false
	}
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	if started {
		w.retireResolvedLocked()
	} else {
		for _, r := range w.runtimes {
			if r.owned != nil && !r.resolved.Load() && r.owned.running() {
				return true
			}
		}
	}
	owned, err := locateOwnedRuntime(w.owner)
	switch {
	case errors.Is(err, errRuntimeReapUnsupported):
		slog.Debug("copilot runtime reap confirmation unavailable", "error", err)
	case err != nil:
		w.runtimes = append(w.runtimes, &runtimeReap{err: err})
	case owned != nil:
		w.addRuntimeLocked(owned)
	}
	return owned != nil && err == nil
}

func (w *copilotClientWrapper) markReapUnconfirmed(reason string) {
	if w.owner == "" || !runtimeReapSupported {
		return
	}
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	w.markReapUnconfirmedLocked(reason)
}

func (w *copilotClientWrapper) markReapUnconfirmedLocked(reason string) {
	if w.reapErr == nil {
		w.reapErr = fmt.Errorf("%w: %s", ErrRuntimeReapUnconfirmed, reason)
	}
}

// Requests that can call SDK ensureConnected may spawn without a wrapper Start.
// Conservatively retain uncertainty when one overlaps cleanup: a post-kill
// procfs scan cannot identify a child that exited before its token was read.
func (w *copilotClientWrapper) beginRuntimeRequest() {
	if w.owner == "" || !runtimeReapSupported {
		return
	}
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	w.runtimeRequests++
	w.requestGeneration++
	if w.runtimeCleanups > 0 {
		w.markReapUnconfirmedLocked("an SDK auto-start-capable request overlapped cleanup")
	}
}

func (w *copilotClientWrapper) endRuntimeRequest() {
	if w.owner == "" || !runtimeReapSupported {
		return
	}
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	w.runtimeRequests--
}

// Each background cleanup owns a window through SDK teardown and reap
// observation. Caller timeouts and other cleanups must not close that window.
func (w *copilotClientWrapper) beginRuntimeCleanup() uint64 {
	if w.owner == "" || !runtimeReapSupported {
		return 0
	}
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	w.runtimeCleanups++
	if w.runtimeRequests > 0 {
		w.markReapUnconfirmedLocked("an SDK auto-start-capable request was pending during cleanup")
	}
	return w.requestGeneration
}

func (w *copilotClientWrapper) endRuntimeCleanup(generation uint64) error {
	if w.owner == "" || !runtimeReapSupported {
		return nil
	}
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	if generation != w.requestGeneration {
		w.markReapUnconfirmedLocked("an SDK auto-start-capable request overlapped cleanup")
	}
	w.runtimeCleanups--
	return w.reapErr
}

func (w *copilotClientWrapper) trackRuntimeForCleanup() {
	w.trackRuntime(false)
	if hook := runtimeCleanupTrackHook.Load(); hook != nil {
		(*hook)()
	}
}

func (w *copilotClientWrapper) reapFailure() error {
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	return w.reapErr
}

// addRuntimeLocked tracks owned unless an unresolved record already follows
// that same process. A resolved record of it is refreshed so it is waited on
// again. Records of other processes are kept: waiting never signals or reaps,
// and a former child that is already reaped is confirmed immediately.
func (w *copilotClientWrapper) addRuntimeLocked(owned ownedRuntime) {
	for i, r := range w.runtimes {
		if r.owned != owned {
			continue
		}
		if !r.resolved.Load() || r.err != nil {
			return
		}
		w.runtimes[i] = &runtimeReap{owned: owned}
		return
	}
	w.runtimes = append(w.runtimes, &runtimeReap{owned: owned})
}

func (w *copilotClientWrapper) retireResolvedLocked() {
	kept := w.runtimes[:0]
	for _, r := range w.runtimes {
		if !r.resolved.Load() || r.err != nil {
			kept = append(kept, r)
		}
	}
	clear(w.runtimes[len(kept):])
	w.runtimes = kept
}

// awaitRuntime blocks until the SDK has reaped every tracked runtime. A
// confirmed reap is forgotten so a restarted client tracks its new child;
// a failure is retained for the next Stop to report.
func (w *copilotClientWrapper) awaitRuntime() error {
	w.runtimeMu.Lock()
	tracked := append([]*runtimeReap(nil), w.runtimes...)
	w.runtimeMu.Unlock()
	var errs []error
	confirmed := map[*runtimeReap]bool{}
	for _, r := range tracked {
		if err := r.wait(); err != nil {
			w.markReapUnconfirmed("runtime reap could not be verified")
			errs = append(errs, err, w.reapFailure())
		} else {
			confirmed[r] = true
		}
	}
	if len(confirmed) > 0 {
		w.runtimeMu.Lock()
		kept := w.runtimes[:0]
		for _, r := range w.runtimes {
			if !confirmed[r] {
				kept = append(kept, r)
			}
		}
		clear(w.runtimes[len(kept):])
		w.runtimes = kept
		w.runtimeMu.Unlock()
	}
	return errors.Join(errs...)
}

// startLocatePollInterval is how often an in-flight Start looks for the child
// it may have spawned. The SDK reports no spawn, and a child killed before it
// is found no longer exposes its ownership token.
const startLocatePollInterval = 5 * time.Millisecond

var runtimeStartLocateHook atomic.Pointer[func()]
var runtimeCleanupTrackHook atomic.Pointer[func()]

// startAttempt follows one in-flight Start until it either spawns a newly
// located runtime or returns.
type startAttempt struct {
	settled     chan struct{}
	settleOnce  sync.Once
	returned    chan struct{}
	locatorDone chan struct{}
	located     atomic.Bool
}

func (a *startAttempt) settle() { a.settleOnce.Do(func() { close(a.settled) }) }

// gatedContext withholds the caller's cancellation from the SDK until the
// runtime its Start may spawn has been located, bounded by
// runtimeReapTimeout. SDK ForceStop can cancel its own derived start context
// directly, bypassing this gate; when that kills an as-yet unidentified child,
// the attempt must remain tainted as unconfirmed.
type gatedContext struct {
	context.Context
	attempt *startAttempt
	done    chan struct{}
}

func newGatedContext(parent context.Context, attempt *startAttempt) *gatedContext {
	g := &gatedContext{Context: parent, attempt: attempt, done: make(chan struct{})}
	go func() {
		select {
		case <-parent.Done():
		case <-attempt.returned:
			return
		}
		timer := time.NewTimer(runtimeReapTimeout)
		defer timer.Stop()
		select {
		case <-attempt.settled:
		case <-timer.C:
		}
		close(g.done)
	}()
	return g
}

func (g *gatedContext) Done() <-chan struct{} { return g.done }

// Err reports the caller's error, preserving context.DeadlineExceeded, once
// the withheld cancellation is released.
func (g *gatedContext) Err() error {
	select {
	case <-g.done:
		return g.Context.Err()
	default:
		return nil
	}
}

// Deadline is withheld until the attempt settles: a timeout derived from it
// would otherwise cancel the SDK before the runtime is located.
func (g *gatedContext) Deadline() (time.Time, bool) {
	select {
	case <-g.attempt.settled:
		return g.Context.Deadline()
	default:
		return time.Time{}, false
	}
}

// beginStart locates the runtime an SDK Start spawns while it is still alive.
// A runtime already running when Start begins is not attributed to it: Start
// then either keeps that runtime or retires it with a joined reap.
func (w *copilotClientWrapper) beginStart(ctx context.Context) (context.Context, *startAttempt) {
	if w.owner == "" || !runtimeReapSupported {
		return ctx, nil
	}
	baseline, err := locateOwnedRuntime(w.owner)
	if err != nil {
		w.markReapUnconfirmed("startup baseline could not be inspected")
	}
	attempt := &startAttempt{
		settled:     make(chan struct{}),
		returned:    make(chan struct{}),
		locatorDone: make(chan struct{}),
	}
	w.runtimeMu.Lock()
	w.attempt = attempt
	w.runtimeMu.Unlock()
	go w.locateStarted(attempt, baseline)
	return newGatedContext(ctx, attempt), attempt
}

func (w *copilotClientWrapper) locateStarted(attempt *startAttempt, baseline ownedRuntime) {
	defer close(attempt.locatorDone)
	if hook := runtimeStartLocateHook.Load(); hook != nil {
		(*hook)()
	}
	ticker := time.NewTicker(startLocatePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-attempt.returned:
			return
		default:
		}
		// A failed poll is retried; stopping reports a persistent failure.
		if owned, err := pollOwnedRuntime(w.owner); err == nil && owned != nil && owned != baseline {
			w.recordRuntime(owned)
			attempt.located.Store(true)
			attempt.settle()
			return
		}
		select {
		case <-attempt.returned:
			return
		case <-ticker.C:
		}
	}
}

// finishStart ends the attempt once the SDK Start has returned and reports
// whether it located a newly spawned runtime.
func (w *copilotClientWrapper) finishStart(attempt *startAttempt, startErr error) bool {
	if attempt == nil {
		return false
	}
	close(attempt.returned)
	<-attempt.locatorDone
	located := attempt.located.Load()
	if !located {
		if startErr != nil {
			w.markReapUnconfirmed("startup ended before its runtime was identified")
		} else if !w.trackRuntime(true) {
			w.markReapUnconfirmed("started runtime could not be identified")
		}
	}
	attempt.settle()
	w.runtimeMu.Lock()
	if w.attempt == attempt {
		w.attempt = nil
	}
	w.runtimeMu.Unlock()
	return located
}

// recordRuntime tracks a runtime newly spawned by a wrapper Start and retires
// records of former children whose wait already finished.
func (w *copilotClientWrapper) recordRuntime(owned ownedRuntime) {
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	w.retireResolvedLocked()
	w.addRuntimeLocked(owned)
}

// awaitStartSettled lets an in-flight Start spawn and locate its runtime
// before ForceStop kills it, bounded by runtimeReapTimeout.
func (w *copilotClientWrapper) awaitStartSettled() {
	w.runtimeMu.Lock()
	attempt := w.attempt
	w.runtimeMu.Unlock()
	if attempt == nil {
		return
	}
	timer := time.NewTimer(runtimeReapTimeout)
	defer timer.Stop()
	select {
	case <-attempt.settled:
	case <-timer.C:
		w.markReapUnconfirmed("startup was still pending at the cleanup deadline")
	}
}
