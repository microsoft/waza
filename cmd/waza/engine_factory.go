package main

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
)

var newRunEngine = func(cfg models.Config) (execution.AgentEngine, error) {
	switch cfg.EngineType {
	case "mock":
		return execution.NewMockEngine(cfg.ModelID), nil
	case "copilot-sdk":
		return execution.NewCopilotEngineBuilder(cfg.ModelID, &execution.CopilotEngineBuilderOptions{
			NewCopilotClient: newCopilotClientFn,
		}).Build(), nil
	case "process":
		return execution.NewProcessEngine(cfg.ModelID, cfg.Process), nil
	default:
		return nil, fmt.Errorf("unknown engine type: %s", cfg.EngineType)
	}
}

// lazyHelperEngine initializes a CopilotEngine on first Execute so out-of-process
// executors can use Waza's native adaptive responder and independent prompt graders
// without requiring Copilot SDK startup for deterministic-only runs.
type lazyHelperEngine struct {
	mu           sync.Mutex
	factory      func() execution.AgentEngine
	engine       execution.AgentEngine
	initialized  bool
	initReady    chan struct{}
	shutDown     bool
	shutDownDone bool
}

func newLazyCopilotHelperEngine(modelID string) *lazyHelperEngine {
	return &lazyHelperEngine{
		factory: func() execution.AgentEngine {
			return execution.NewCopilotEngineBuilder(modelID, &execution.CopilotEngineBuilderOptions{
				NewCopilotClient: newCopilotClientFn,
			}).Build()
		},
	}
}

func (l *lazyHelperEngine) Initialize(context.Context) error { return nil }

func (l *lazyHelperEngine) ensureInitialized(ctx context.Context) (execution.AgentEngine, error) {
	for {
		l.mu.Lock()
		if l.shutDown {
			l.mu.Unlock()
			return nil, fmt.Errorf("helper copilot engine has already shut down")
		}
		if l.initialized {
			eng := l.engine
			l.mu.Unlock()
			return eng, nil
		}
		if l.initReady != nil {
			ready := l.initReady
			l.mu.Unlock()
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		ready := make(chan struct{})
		l.initReady = ready
		factory := l.factory
		l.mu.Unlock()

		return l.runInit(ctx, factory, ready)
	}
}

func (l *lazyHelperEngine) runInit(ctx context.Context, factory func() execution.AgentEngine, ready chan struct{}) (execution.AgentEngine, error) {
	eng := factory()
	err := eng.Initialize(ctx)
	if err != nil {
		cleanupErr := execution.ShutdownBounded(context.Background(), eng, execution.DefaultShutdownGrace, execution.DefaultShutdownTimeout)
		l.mu.Lock()
		l.initReady = nil
		close(ready)
		l.mu.Unlock()
		return nil, fmt.Errorf("initializing helper copilot engine: %w", errors.Join(err, cleanupErr))
	}

	l.mu.Lock()
	l.initReady = nil
	l.engine = eng
	l.initialized = true
	shutDown := l.shutDown
	shutDownDone := l.shutDownDone
	close(ready)
	l.mu.Unlock()
	if shutDown {
		if shutDownDone {
			// Shutdown already exited (e.g. its context expired before init
			// finished); run bounded cleanup so eng is never leaked.
			_ = execution.ShutdownBounded(context.Background(), eng, execution.DefaultShutdownGrace, execution.DefaultShutdownTimeout)
		}
		return nil, fmt.Errorf("helper copilot engine has already shut down")
	}
	return eng, nil
}

func (l *lazyHelperEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	eng, err := l.ensureInitialized(ctx)
	if err != nil {
		return nil, err
	}
	return eng.Execute(ctx, req)
}

func (l *lazyHelperEngine) Shutdown(ctx context.Context) error {
	l.mu.Lock()
	if l.shutDown {
		l.mu.Unlock()
		return nil
	}
	l.shutDown = true
	ready := l.initReady
	eng := l.engine
	if ready == nil {
		l.shutDownDone = true
	}
	l.mu.Unlock()
	if ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			l.mu.Lock()
			eng = l.engine
			l.shutDownDone = true
			l.mu.Unlock()
			if eng != nil {
				// runInit published l.engine before observing shutDownDone=true,
				// so Shutdown owns its bounded cleanup outside the mutex.
				return errors.Join(ctx.Err(), execution.ShutdownBounded(context.Background(), eng, execution.DefaultShutdownGrace, execution.DefaultShutdownTimeout))
			}
			return ctx.Err()
		}
		l.mu.Lock()
		eng = l.engine
		l.shutDownDone = true
		l.mu.Unlock()
	}
	if eng == nil {
		return nil
	}
	return eng.Shutdown(ctx)
}

func (l *lazyHelperEngine) SessionUsage(sessionID string) *models.UsageStats {
	l.mu.Lock()
	eng := l.engine
	l.mu.Unlock()
	if eng == nil {
		return nil
	}
	return eng.SessionUsage(sessionID)
}

func (l *lazyHelperEngine) SessionUsageObservation(sessionID string) execution.SessionUsageObservation {
	l.mu.Lock()
	eng := l.engine
	l.mu.Unlock()
	if observer, ok := eng.(interface {
		SessionUsageObservation(string) execution.SessionUsageObservation
	}); ok {
		return observer.SessionUsageObservation(sessionID)
	}
	return execution.SessionUsageObservation{}
}

func (l *lazyHelperEngine) SessionUsageRevision(sessionID string) uint64 {
	l.mu.Lock()
	eng := l.engine
	l.mu.Unlock()
	if rev, ok := eng.(interface {
		SessionUsageRevision(string) uint64
	}); ok {
		return rev.SessionUsageRevision(sessionID)
	}
	return 0
}

func (l *lazyHelperEngine) DeleteSession(ctx context.Context, sessionID string) error {
	l.mu.Lock()
	eng := l.engine
	l.mu.Unlock()
	if deleter, ok := eng.(interface {
		DeleteSession(context.Context, string) error
	}); ok {
		return deleter.DeleteSession(ctx, sessionID)
	}
	return nil
}

func (l *lazyHelperEngine) WasInitialized() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.initialized
}

var newRunHelperEngine = func(cfg models.Config) (execution.AgentEngine, error) {
	if cfg.EngineType != "process" {
		return nil, nil
	}
	helperModel := cfg.JudgeModel
	if helperModel == "" {
		helperModel = cfg.ModelID
	}
	return newLazyCopilotHelperEngine(helperModel), nil
}

// attachProcessHelperEngine wires a lazy Copilot helper engine for out-of-process
// executors and returns an idempotent finish function that shuts it down,
// refreshes any helper-session usage on outcome, and returns any shutdown error.
func attachProcessHelperEngine(ctx context.Context, spec *models.EvalSpec, runnerOpts *[]orchestration.RunnerOption) func(*models.EvaluationOutcome) error {
	if spec.Config.EngineType != "process" {
		return func(*models.EvaluationOutcome) error { return nil }
	}
	helperModel := spec.Config.JudgeModel
	if helperModel == "" {
		helperModel = spec.Config.ModelID
	}
	helper := newLazyCopilotHelperEngine(helperModel)
	*runnerOpts = append(*runnerOpts, orchestration.WithHelperEngine(helper))
	var (
		done    bool
		shutErr error
	)
	return func(outcome *models.EvaluationOutcome) error {
		if !done {
			done = true
			shutErr = shutdownRunEngine(ctx, helper)
		}
		if helper.WasInitialized() && outcome != nil {
			execution.UpdateOutcomeUsage(outcome, helper)
		}
		return shutErr
	}
}

func finalizeRunEngines(
	ctx context.Context,
	outcome *models.EvaluationOutcome,
	engine execution.AgentEngine,
	shutdownEngine func() error,
	finishHelper func(*models.EvaluationOutcome) error,
	supplementalUsage *execution.UsageScope,
) error {
	if err := shutdownEngine(); err != nil {
		_ = finishHelper(nil)
		return fmt.Errorf("shutting down engine: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = finishHelper(nil)
		return err
	}
	if outcome.EvaluationUsage != nil {
		outcome.EvaluationUsage.Sessions = append(outcome.EvaluationUsage.Sessions, supplementalUsage.Snapshot().Sessions...)
	}
	execution.UpdateOutcomeUsage(outcome, engine)
	if err := finishHelper(outcome); err != nil {
		return fmt.Errorf("shutting down helper engine: %w", err)
	}
	return nil
}
