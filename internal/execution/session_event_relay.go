package execution

import (
	"log/slog"
	"sync"
	"sync/atomic"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// sessionEventRelay delivers session events, including those emitted while the
// create/resume RPC is in flight. onOption is registered through
// SessionEventOptions.OnEvent before the RPC and buffers until attach. onSession
// is a session.On fallback for clients that ignore that option; the SDK
// dispatches serially in registration order, so once onOption has seen an
// event, onSession drops events to avoid duplicates.
type sessionEventRelay struct {
	deliverMu sync.Mutex // orders replay before later live events

	mu           sync.Mutex
	attached     bool
	optionDriven bool
	pending      []copilot.SessionEvent
	handlers     []*copilot.SessionEventHandler // nil entries are unsubscribed
}

// On adds a handler and returns a function that removes it.
func (r *sessionEventRelay) On(fn copilot.SessionEventHandler) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	index := len(r.handlers)
	r.handlers = append(r.handlers, &fn)
	return func() {
		r.mu.Lock()
		r.handlers[index] = nil
		r.mu.Unlock()
	}
}

func (r *sessionEventRelay) onOption(event copilot.SessionEvent) {
	r.mu.Lock()
	r.optionDriven = true
	if !r.attached {
		r.pending = append(r.pending, event)
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.deliverMu.Lock()
	defer r.deliverMu.Unlock()
	r.deliverLocked(event)
}

func (r *sessionEventRelay) onSession(event copilot.SessionEvent) {
	r.mu.Lock()
	optionDriven := r.optionDriven
	r.mu.Unlock()
	if !optionDriven {
		r.deliverMu.Lock()
		defer r.deliverMu.Unlock()
		r.deliverLocked(event)
	}
}

// attach replays buffered events, in order, to the handlers added so far and
// delivers later events live. Call it once.
func (r *sessionEventRelay) attach() {
	r.deliverMu.Lock()
	defer r.deliverMu.Unlock()
	r.mu.Lock()
	r.attached = true
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()
	r.deliverLocked(pending...)
}

// deliverLocked requires deliverMu.
func (r *sessionEventRelay) deliverLocked(events ...copilot.SessionEvent) {
	for _, event := range events {
		r.mu.Lock()
		handlers := append([]*copilot.SessionEventHandler(nil), r.handlers...)
		r.mu.Unlock()
		for _, fn := range handlers {
			if fn != nil {
				callSessionEventHandler(*fn, event)
			}
		}
	}
}

// callSessionEventHandler matches the SDK's per-handler panic isolation, so one
// handler cannot skip the others or escape a replay on the caller's goroutine.
func callSessionEventHandler(fn copilot.SessionEventHandler, event copilot.SessionEvent) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("session event handler panicked", "panic", r)
		}
	}()
	fn(event)
}

// turnStartSignal closes once the dispatched turn produces an event. Creation
// and resumption events can be queued past dispatch, so they never count.
type turnStartSignal struct {
	dispatched atomic.Bool
	once       sync.Once
	started    chan struct{}
}

func (s *turnStartSignal) observe(event copilot.SessionEvent) {
	switch event.Type() {
	case copilot.SessionEventTypeSessionStart, copilot.SessionEventTypeSessionResume:
		return
	}
	if s.dispatched.Load() {
		s.once.Do(func() { close(s.started) })
	}
}