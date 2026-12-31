package execution

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const startupCleanupTimeout = 2 * time.Second

var startupCleanupHook atomic.Pointer[func()]

type initializationMutex struct {
	once sync.Once
	gate chan struct{}
}

func (m *initializationMutex) lock(ctx context.Context) error {
	m.once.Do(func() { m.gate = make(chan struct{}, 1) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case m.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			m.unlock()
			return err
		}
		return nil
	}
}

func (m *initializationMutex) unlock() {
	<-m.gate
}

// startupClient owns the lifetime context, not any individual Start caller.
// Implementations supplied through NewCopilotClient must unblock Start on
// context cancellation (or ForceStop). Cleanup bounds caller waiting, not the
// lifetime of goroutines inside a noncooperating custom implementation.
// The SDK additionally needs ForceStop: Stop takes the same mutex as Start,
// whereas ForceStop kills before locking.
type startupClient struct {
	CopilotClient
	mu         sync.Mutex
	done       chan struct{}
	cancel     context.CancelFunc
	waiters    int
	finished   bool
	forceStop  bool
	closed     bool
	closedDone chan struct{}
	err        error
	stopMu     sync.Mutex
	stopOnce   sync.Once
	stopDone   chan struct{}
	stopErr    error
	liveOps    map[*int]context.CancelCauseFunc
	liveIdle   chan struct{}
}

var errClientStopping = errors.New("copilot client is stopping; session operation skipped")

// whileClientLive runs op only while a managed client has not begun stopping.
// The SDK reconnects for some calls when a whole Stop completes between their
// context check and stop fence, so closing cancels op and the SDK Stop then
// waits for op to return (awaitLiveOps).
func whileClientLive(ctx context.Context, client CopilotClient, op func(context.Context)) error {
	managed, ok := client.(*startupClient)
	if !ok {
		op(ctx)
		return nil
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	key := new(int)
	managed.mu.Lock()
	if managed.closed {
		managed.mu.Unlock()
		return errClientStopping
	}
	if managed.liveOps == nil {
		managed.liveOps = make(map[*int]context.CancelCauseFunc)
	}
	managed.liveOps[key] = cancel
	managed.mu.Unlock()
	op(ctx)
	managed.mu.Lock()
	delete(managed.liveOps, key)
	if len(managed.liveOps) == 0 && managed.liveIdle != nil {
		close(managed.liveIdle)
		managed.liveIdle = nil
	}
	managed.mu.Unlock()
	if errors.Is(context.Cause(ctx), errClientStopping) {
		return errClientStopping
	}
	return nil
}

func (c *startupClient) closeLocked() {
	for _, cancel := range c.liveOps {
		cancel(errClientStopping)
	}
	if c.done != nil && !c.finished {
		c.forceStop = true
	}
	if !c.closed {
		c.closed = true
		close(c.closedDone)
	}
}

// awaitLiveOps waits for canceled live operations before an SDK stop begins.
// ForceStop bounds the wait so the escape hatch cannot hang.
func (c *startupClient) awaitLiveOps(bounded bool) {
	c.mu.Lock()
	if len(c.liveOps) == 0 {
		c.mu.Unlock()
		return
	}
	if c.liveIdle == nil {
		c.liveIdle = make(chan struct{})
	}
	idle := c.liveIdle
	c.mu.Unlock()
	if !bounded {
		<-idle
		return
	}
	timer := time.NewTimer(sendCancellationGrace)
	defer timer.Stop()
	select {
	case <-idle:
	case <-timer.C:
	}
}

func manageStartup(client CopilotClient) *startupClient {
	if managed, ok := client.(*startupClient); ok {
		return managed
	}
	return &startupClient{CopilotClient: client, stopDone: make(chan struct{}), closedDone: make(chan struct{})}
}

func (c *startupClient) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("copilot client startup has been closed")
	}
	if c.finished && c.err == nil {
		c.mu.Unlock()
		return nil
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	if c.done == nil {
		lifetime, cancel := context.WithCancel(context.Background())
		c.cancel = cancel
		c.done = make(chan struct{})
		go c.start(lifetime)
	}
	c.waiters++
	done := c.done
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		c.mu.Lock()
		c.waiters--
		abandon := c.waiters == 0 && !c.finished && !c.closed
		if abandon {
			c.closeLocked()
			c.cancel()
		}
		c.mu.Unlock()
		if abandon {
			c.stop()
			return errors.Join(ctx.Err(), c.waitStop(true))
		}
		return ctx.Err()
	case <-c.closedDone:
		c.mu.Lock()
		c.waiters--
		c.mu.Unlock()
		return context.Canceled
	case <-done:
		c.mu.Lock()
		c.waiters--
		err := c.err
		if c.closed && err == nil {
			err = context.Canceled
		}
		c.mu.Unlock()
		if err != nil {
			c.stop()
			return errors.Join(err, c.waitStop(true))
		}
		return err
	}
}

func (c *startupClient) start(ctx context.Context) {
	err := c.CopilotClient.Start(ctx)
	c.mu.Lock()
	closed := c.closed
	if closed && err == nil {
		err = context.Canceled
	}
	c.err = err
	if err != nil {
		c.cancel()
	}
	c.finished = true
	close(c.done)
	c.mu.Unlock()
	if closed || err != nil {
		c.stop()
	}
}

// stop launches exactly one partial-start cleanup, including for a late success.
// Explicit Stop calls after completed startup retain the SDK's cleanup semantics.
func (c *startupClient) stop() (started bool) {
	c.stopOnce.Do(func() {
		started = true
		go func() {
			if hook := startupCleanupHook.Load(); hook != nil {
				(*hook)()
			}
			c.awaitLiveOps(false)
			c.mu.Lock()
			pending := c.done != nil && !c.finished
			force := pending || c.forceStop
			done := c.done
			cancel := c.cancel
			c.mu.Unlock()
			var forceErr error
			if force {
				_, forceErr = forceStopClient(c.CopilotClient)
			}
			if pending {
				<-done
			}
			c.stopErr = errors.Join(forceErr, c.CopilotClient.Stop())
			if cancel != nil {
				cancel()
			}
			close(c.stopDone)
		}()
	})
	return started
}

func (c *startupClient) Stop() error {
	c.mu.Lock()
	bounded := c.done != nil && (!c.finished || c.err != nil)
	healthy := c.finished && c.err == nil
	c.closeLocked()
	if !healthy && c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	if healthy {
		// Authentication failure stops an owned client immediately. Its later
		// engine shutdown must still perform final cleanup, as before wrapping.
		// Keep the lifetime alive through the first graceful SDK Stop.
		c.stopMu.Lock()
		defer c.stopMu.Unlock()
		if !c.stop() {
			c.awaitLiveOps(false)
			return c.CopilotClient.Stop()
		}
		return c.waitStop(false)
	}
	c.stop()
	return c.waitStop(bounded)
}

func (c *startupClient) ForceStop() error {
	if c.cancelPending() {
		return c.waitStop(true)
	}
	c.awaitLiveOps(true)
	_, err := forceStopClient(c.CopilotClient)
	return err
}

func (c *startupClient) cancelPending() bool {
	c.mu.Lock()
	pending := c.done != nil && !c.finished
	c.closeLocked()
	if pending {
		c.cancel()
	}
	c.mu.Unlock()
	if pending {
		c.stop()
	}
	return pending
}

// replaceable keeps pending cleanup in the shared registry's ownership. A
// successfully cleaned abandoned client can be replaced without affecting
// healthy owners. Failed cleanup remains available to global shutdown.
func (c *startupClient) replaceable() bool {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if !closed {
		return false
	}
	select {
	case <-c.stopDone:
		return c.stopErr == nil
	default:
		return false
	}
}

func (e *CopilotEngine) cancelPendingStartup() {
	if e.ownsClient {
		if client, ok := e.client.(*startupClient); ok {
			client.cancelPending()
		}
	}
}

func (c *startupClient) waitStop(bounded bool) error {
	if !bounded {
		<-c.stopDone
		return c.stopErr
	}
	timer := time.NewTimer(startupCleanupTimeout)
	defer timer.Stop()
	select {
	case <-c.stopDone:
		return c.stopErr
	case <-timer.C:
		err := errors.New("copilot client startup cleanup exceeded 2s; client must unblock Start on cancellation or ForceStop")
		if owned, ok := c.CopilotClient.(*copilotClientWrapper); ok {
			owned.markReapUnconfirmed("startup cleanup exceeded its deadline")
			return errors.Join(err, owned.reapFailure())
		}
		return err
	}
}
