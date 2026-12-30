package runnerunit

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/microsoft/waza/internal/executionlifecycle"
	"github.com/microsoft/waza/internal/runnerterminal"
)

const (
	defaultRuntimeShutdownBound = 5 * time.Second
	lifecycleShutdownWrites     = 5 // One active append, one queued heartbeat and three final events.
	publicationShutdownBound    = 10 * time.Second
	terminalDeliveryBound       = 5 * time.Second

	// SubmissionShutdownBound covers runtime cleanup, the maximum pending
	// lifecycle writes, publication and terminal delivery, with 5s overhead.
	SubmissionShutdownBound = defaultRuntimeShutdownBound +
		lifecycleShutdownWrites*executionlifecycle.DefaultWriteBound +
		publicationShutdownBound + terminalDeliveryBound + 5*time.Second
)

// runtimeShutdownBound limits runtime Shutdown after execution; exceeding it
// is recorded as a forced stop.
var runtimeShutdownBound = defaultRuntimeShutdownBound

// lifecycleRecorder appends journal events in order off the execution path,
// so storage latency never consumes the attempt's deadline. A pending event
// already proves liveness, so heartbeats coalesce behind it.
type lifecycleRecorder struct {
	journal *executionlifecycle.Journal
	ctx     context.Context
	// appended, when set by tests, observes each event the journal committed,
	// so tests wait on journal progress instead of sleeping.
	appended func(executionlifecycle.Event)

	mu      sync.Mutex
	queue   []executionlifecycle.Event
	running bool
	closed  bool
	idle    chan struct{} // closed when no drain is running
}

func newLifecycleRecorder(ctx context.Context, journal *executionlifecycle.Journal) *lifecycleRecorder {
	idle := make(chan struct{})
	close(idle)
	return &lifecycleRecorder{journal: journal, ctx: context.WithoutCancel(ctx), idle: idle}
}

func (r *lifecycleRecorder) record(event executionlifecycle.Event) {
	if r.journal == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || (event.Event == executionlifecycle.Heartbeat && len(r.queue) > 0) {
		return
	}
	r.queue = append(r.queue, event)
	if !r.running {
		r.running = true
		r.idle = make(chan struct{})
		go r.drain()
	}
}

func (r *lifecycleRecorder) drain() {
	for {
		r.mu.Lock()
		if len(r.queue) == 0 {
			r.queue, r.running = nil, false
			close(r.idle)
			r.mu.Unlock()
			return
		}
		event := r.queue[0]
		r.queue = r.queue[1:]
		r.mu.Unlock()
		r.append(event)
	}
}

// append writes one event; failures are retained by journal.Err and end later
// appends. The test observer sees only events the journal committed.
func (r *lifecycleRecorder) append(event executionlifecycle.Event) {
	if r.appended == nil {
		_ = r.journal.Append(r.ctx, event)
		return
	}
	committed := r.journal.Events()
	if err := r.journal.Append(r.ctx, event); err == nil && r.journal.Events() > committed {
		r.appended(event)
	}
}

// close seals the finite queue and joins its drain. Each outstanding append
// has its own bound; sharing one deadline would drop healthy writes.
func (r *lifecycleRecorder) close() {
	r.mu.Lock()
	r.closed = true
	idle := r.idle
	r.mu.Unlock()
	<-idle
}

// trackLifecycle records owner liveness and cancellation around one dispatched
// execution. Journal failures never change the execution outcome; the first
// failure ends recording and is reported by journal.Err.
func trackLifecycle(ctx context.Context, recorder *lifecycleRecorder, interval time.Duration,
	run func(context.Context) Report,
) Report {
	now := func() time.Time { return time.Now().UTC() }
	started := executionlifecycle.Event{Event: executionlifecycle.Started, At: now(),
		HeartbeatIntervalMS: max(interval.Milliseconds(), 1)}
	if deadline, ok := ctx.Deadline(); ok {
		deadline = deadline.UTC()
		started.DeadlineAt = &deadline
	}
	recorder.record(started)

	done := make(chan struct{})
	var heartbeats sync.WaitGroup
	heartbeats.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				recorder.record(executionlifecycle.Event{Event: executionlifecycle.Heartbeat, At: now()})
			}
		}
	})
	requested := false
	request := func() {
		reason := executionlifecycle.ReasonCaller
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = executionlifecycle.ReasonDeadline
		}
		requested = true
		recorder.record(executionlifecycle.Event{Event: executionlifecycle.CancelRequested, At: now(), Reason: reason})
	}
	requestDone := make(chan struct{})
	stopRequest := context.AfterFunc(ctx, func() {
		defer close(requestDone)
		request()
	})

	report := run(ctx)

	// stop also wins when ctx is done but the callback has not started, as
	// when run returns on Done first; the stop was still requested. Only a
	// stop observed before disarming counts, as with the callback itself.
	stoppedBeforeDisarm := ctx.Err() != nil
	if !stopRequest() {
		<-requestDone
	} else if stoppedBeforeDisarm {
		request()
	}
	close(done)
	heartbeats.Wait()
	switch {
	case report.forced:
		recorder.record(executionlifecycle.Event{Event: executionlifecycle.Forced, At: now()})
	case requested:
		recorder.record(executionlifecycle.Event{Event: executionlifecycle.CancelAcknowledged, At: now()})
	}
	return report
}

func finishLifecycle(recorder *lifecycleRecorder, outcome runnerterminal.Outcome) {
	recorder.record(executionlifecycle.Event{Event: executionlifecycle.Finished,
		At: time.Now().UTC(), Outcome: outcome})
}
