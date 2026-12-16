package execution

import (
	"sync"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// sessionEventRelay delivers session events, including those emitted while
// the create/resume RPC is in flight (session.start, session.resume). onOption
// is registered through SessionEventOptions.OnEvent before the RPC and buffers
// until attach. onSession is a session.On fallback for clients that ignore the
// option; the SDK dispatches serially in registration order, so once onOption
// has seen an event, onSession drops events to avoid duplicates.
type sessionEventRelay struct {
	deliverMu sync.Mutex // orders replay before later live events

	mu           sync.Mutex
	attached     bool
	optionDriven bool
	pending      []copilot.SessionEvent
	handlers     []*relayHandler
}

type relayHandler struct {
	fn      copilot.SessionEventHandler
	removed bool
}

// On adds a handler and returns a function that removes it.
func (r *sessionEventRelay) On(fn copilot.SessionEventHandler) func() {
	h := &relayHandler{fn: fn}
	r.mu.Lock()
	r.handlers = append(r.handlers, h)
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		h.removed = true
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
	r.deliver(event)
}

func (r *sessionEventRelay) onSession(event copilot.SessionEvent) {
	r.mu.Lock()
	optionDriven := r.optionDriven
	r.mu.Unlock()
	if !optionDriven {
		r.deliver(event)
	}
}

// attach replays buffered events to the current handlers and delivers later
// events live. Call it once, after adding the handlers.
func (r *sessionEventRelay) attach() {
	r.deliverMu.Lock()
	defer r.deliverMu.Unlock()
	r.mu.Lock()
	r.attached = true
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()
	for _, event := range pending {
		r.deliverLocked(event)
	}
}

func (r *sessionEventRelay) deliver(event copilot.SessionEvent) {
	r.deliverMu.Lock()
	defer r.deliverMu.Unlock()
	r.deliverLocked(event)
}

func (r *sessionEventRelay) deliverLocked(event copilot.SessionEvent) {
	r.mu.Lock()
	handlers := make([]copilot.SessionEventHandler, 0, len(r.handlers))
	for _, h := range r.handlers {
		if !h.removed {
			handlers = append(handlers, h.fn)
		}
	}
	r.mu.Unlock()
	for _, fn := range handlers {
		fn(event)
	}
}
