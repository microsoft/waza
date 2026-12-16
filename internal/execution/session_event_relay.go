package execution

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// sessionEventRelay delivers session events, including those emitted while the
// create/resume RPC is in flight. onOption is registered through
// SessionEventOptions.OnEvent before the RPC and buffers until attach. onSession
// is a session.On fallback for clients that ignore that option; the SDK
// dispatches serially in registration order, so once onOption has seen an
// event, onSession drops events to avoid duplicates.
type sessionEventRelay struct {
	mu           sync.Mutex // serializes replay and live delivery
	attached     bool
	optionDriven bool
	pending      []copilot.SessionEvent
	handlers     []copilot.SessionEventHandler
}

func (r *sessionEventRelay) onOption(event copilot.SessionEvent) {
	r.receive(event, true)
}

func (r *sessionEventRelay) onSession(event copilot.SessionEvent) {
	r.receive(event, false)
}

func (r *sessionEventRelay) receive(event copilot.SessionEvent, option bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !option && r.optionDriven {
		return
	}
	r.optionDriven = option
	if !r.attached {
		r.pending = append(r.pending, event)
		return
	}
	r.deliver(event)
}

func (r *sessionEventRelay) attach(handlers ...copilot.SessionEventHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers = handlers
	r.attached = true
	r.deliver(r.pending...)
	r.pending = nil
}

// deliver requires mu.
func (r *sessionEventRelay) deliver(events ...copilot.SessionEvent) {
	for _, event := range events {
		for _, fn := range r.handlers {
			callSessionEventHandler(fn, event)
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

type turnStartSignal struct {
	dispatched atomic.Bool
	startOnce  sync.Once
	markerOnce sync.Once
	started    chan struct{}
	marker     chan struct{}
}

func (s *turnStartSignal) observe(event copilot.SessionEvent) {
	switch event.Type() {
	case copilot.SessionEventTypeSessionResume:
		s.markerOnce.Do(func() { close(s.marker) })
	case copilot.SessionEventTypeUserMessage, copilot.SessionEventTypeAssistantTurnStart,
		copilot.SessionEventTypeAssistantMessage, copilot.SessionEventTypeAssistantMessageDelta,
		copilot.SessionEventTypeSkillInvoked, copilot.SessionEventTypeToolExecutionStart:
		if s.dispatched.Load() {
			s.startOnce.Do(func() { close(s.started) })
		}
	}
}

// The SDK exposes no callback-queue barrier when a send has no completion ID.
// Give the opening marker a bounded chance to arrive, without assuming it exists.
func (s *turnStartSignal) waitForFailedResume(ctx context.Context, sessionID string, sendErr error) {
	if sessionID == "" || sendErr == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 50*time.Millisecond)
	defer cancel()
	select {
	case <-s.marker:
	case <-ctx.Done():
	}
}
