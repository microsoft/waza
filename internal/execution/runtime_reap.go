package execution

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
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
// shutdown bound so a stuck confirmation is reported within it.
var runtimeReapTimeout = 2 * time.Second

// ownedRuntime is a located direct child runtime. wait returns nil once the
// SDK has reaped it, without reaping or signaling it itself.
type ownedRuntime interface {
	wait(timeout time.Duration) error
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

// trackRuntime records the owned runtime once. It runs before any stop so the
// child's environment can still be read; a killed child no longer exposes it.
// After a (re)start, a record whose wait already finished describes a former
// child and is replaced.
func (w *copilotClientWrapper) trackRuntime(started bool) {
	if w.owner == "" {
		return
	}
	w.runtimeMu.Lock()
	defer w.runtimeMu.Unlock()
	if w.runtime != nil && (!started || !w.runtime.resolved.Load()) {
		return
	}
	w.runtime = nil
	owned, err := locateOwnedRuntime(w.owner)
	switch {
	case errors.Is(err, errRuntimeReapUnsupported):
		slog.Debug("copilot runtime reap confirmation unavailable", "error", err)
	case err != nil:
		w.runtime = &runtimeReap{err: err}
	case owned != nil:
		w.runtime = &runtimeReap{owned: owned}
	}
}

// awaitRuntime blocks until the SDK has reaped the tracked runtime. A
// confirmed reap is forgotten so a restarted client tracks its new child;
// a failure is retained for the next Stop to report.
func (w *copilotClientWrapper) awaitRuntime() error {
	w.runtimeMu.Lock()
	r := w.runtime
	w.runtimeMu.Unlock()
	if r == nil {
		return nil
	}
	err := r.wait()
	if err == nil {
		w.runtimeMu.Lock()
		if w.runtime == r {
			w.runtime = nil
		}
		w.runtimeMu.Unlock()
	}
	return err
}
