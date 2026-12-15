package main

import (
	"context"
	"fmt"
	"log/slog"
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
	mu          sync.Mutex
	factory     func() execution.AgentEngine
	engine      execution.AgentEngine
	initialized bool
	shutDown    bool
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

func (l *lazyHelperEngine) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	l.mu.Lock()
	if l.shutDown {
		l.mu.Unlock()
		return nil, fmt.Errorf("helper copilot engine has already shut down")
	}
	if !l.initialized {
		eng := l.factory()
		if err := eng.Initialize(ctx); err != nil {
			l.mu.Unlock()
			return nil, fmt.Errorf("initializing helper copilot engine: %w", err)
		}
		l.engine = eng
		l.initialized = true
	}
	eng := l.engine
	l.mu.Unlock()
	return eng.Execute(ctx, req)
}

func (l *lazyHelperEngine) Shutdown(ctx context.Context) error {
	l.mu.Lock()
	if l.shutDown {
		l.mu.Unlock()
		return nil
	}
	l.shutDown = true
	eng := l.engine
	l.mu.Unlock()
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

func (l *lazyHelperEngine) WasInitialized() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.initialized
}

// attachProcessHelperEngine wires a lazy Copilot helper engine for out-of-process
// executors and returns an idempotent finish function that shuts it down and
// refreshes any helper-session usage on outcome.
func attachProcessHelperEngine(ctx context.Context, spec *models.EvalSpec, runnerOpts *[]orchestration.RunnerOption) func(*models.EvaluationOutcome) {
	if spec.Config.EngineType != "process" {
		return func(*models.EvaluationOutcome) {}
	}
	helperModel := spec.Config.JudgeModel
	if helperModel == "" {
		helperModel = spec.Config.ModelID
	}
	helper := newLazyCopilotHelperEngine(helperModel)
	*runnerOpts = append(*runnerOpts, orchestration.WithHelperEngine(helper))
	var done bool
	return func(outcome *models.EvaluationOutcome) {
		if done {
			return
		}
		done = true
		used := helper.WasInitialized()
		if err := shutdownRunEngine(ctx, helper); err != nil {
			slog.Warn("helper engine shutdown failed", "error", err)
		}
		if used && outcome != nil {
			execution.UpdateOutcomeUsage(outcome, helper)
		}
	}
}
