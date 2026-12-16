package execution

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
)

// The SDK dispatches the option callback before session.On. Use the latter
// only for clients that ignore the option.
type sessionEventRelay struct {
	mu           sync.Mutex // serializes replay and live delivery
	optionDriven bool
	pending      []copilot.SessionEvent
	handlers     []copilot.SessionEventHandler
}

func (r *sessionEventRelay) onOption(event copilot.SessionEvent) { r.receive(event, true) }

func (r *sessionEventRelay) receive(event copilot.SessionEvent, option bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !option && r.optionDriven {
		return
	}
	r.optionDriven = option
	if r.handlers == nil {
		r.pending = append(r.pending, event)
		return
	}
	r.deliver(event)
}

func (r *sessionEventRelay) attach(handlers ...copilot.SessionEventHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers = handlers
	r.deliver(r.pending...)
	r.pending = nil
}

func (r *sessionEventRelay) deliver(events ...copilot.SessionEvent) {
	for _, event := range events {
		for _, fn := range r.handlers {
			callSessionEventHandler(fn, event)
		}
	}
}

func callSessionEventHandler(fn copilot.SessionEventHandler, event copilot.SessionEvent) {
	defer func() {
		if recover() != nil {
			slog.Error("session event handler panicked")
		}
	}()
	fn(event)
}

type turnStartSignal struct {
	dispatched            atomic.Bool
	startOnce, markerOnce sync.Once
	started, marker       chan struct{}
	resuming              bool
}

func (s *turnStartSignal) observe(event copilot.SessionEvent) {
	switch event.Data.(type) {
	case *copilot.SessionResumeData, *copilot.SessionStartData:
		if (event.Type() == copilot.SessionEventTypeSessionResume) == s.resuming {
			s.markerOnce.Do(func() { close(s.marker) })
		}
	// Warnings/errors are unbound (no send message ID); session.error ends the send.
	case *copilot.UserMessageData, *copilot.AssistantTurnStartData, *copilot.AssistantMessageData,
		*copilot.AssistantMessageDeltaData, *copilot.SkillInvokedData, *copilot.ToolExecutionStartData:
		if s.dispatched.Load() {
			s.startOnce.Do(func() { close(s.started) })
		}
	}
}

// Undrained sends may queue the marker; wait for it within half the remaining deadline.
func (s *turnStartSignal) waitForMarker(ctx context.Context, sendErr error, response *copilot.SessionEvent) {
	if sendErr == nil && response != nil {
		return
	}
	wait := sendCancellationGrace
	if deadline, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(deadline)/2)
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	select {
	case <-s.marker:
	case <-ctx.Done():
	}
}
