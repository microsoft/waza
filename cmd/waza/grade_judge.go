package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
)

var newGradeJudgeEngine = func(modelID string) execution.AgentEngine {
	return execution.NewCopilotEngineBuilder(modelID, nil).Build()
}

// lazyGradeJudge starts the judge runtime for legacy prompt graders on first
// use, so deterministic regrades never initialize Copilot.
type lazyGradeJudge struct {
	model   string
	once    sync.Once
	engine  execution.AgentEngine
	initErr error
}

func newLazyGradeJudge(judgeModel, actorModel string) *lazyGradeJudge {
	if judgeModel == "" {
		judgeModel = actorModel
	}
	return &lazyGradeJudge{model: judgeModel}
}

// recordsRegradeUsage reports whether this regrade may start judge sessions
// whose usage belongs in regrade_usage.
func recordsRegradeUsage(evidenceRequested bool, configs []models.GraderConfig, tasks []*models.TestCase) bool {
	if evidenceRequested {
		return true
	}
	for _, task := range tasks {
		if usesLegacyPromptJudge(configs, task) {
			return true
		}
	}
	return false
}

func (j *lazyGradeJudge) Execute(ctx context.Context, req *execution.ExecutionRequest) (*execution.ExecutionResponse, error) {
	j.once.Do(func() {
		j.engine = newGradeJudgeEngine(j.model)
		if err := j.engine.Initialize(ctx); err != nil {
			j.initErr = fmt.Errorf("starting prompt grader judge: %w", err)
		}
	})
	if j.initErr != nil {
		return nil, j.initErr
	}
	return j.engine.Execute(ctx, req)
}

// Close shuts down a judge runtime that was started; it is a no-op otherwise.
func (j *lazyGradeJudge) Close() error {
	if j.engine == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := errors.Join(j.engine.Shutdown(ctx), execution.ShutdownSharedClient(ctx))
	if err != nil {
		return fmt.Errorf("shutting down prompt grader judge: %w", err)
	}
	return nil
}

// usesLegacyPromptJudge reports whether a task selects a prompt grader that
// judges the saved output directly rather than a frozen evidence bundle.
func usesLegacyPromptJudge(configs []models.GraderConfig, task *models.TestCase) bool {
	for _, config := range configs {
		if parameters, ok := config.Parameters.(models.PromptGraderParameters); ok && parameters.EvidenceContext == nil {
			return true
		}
	}
	for _, validator := range task.Validators {
		if parameters, ok := validator.Parameters.(models.PromptGraderParameters); ok && parameters.EvidenceContext == nil {
			return true
		}
	}
	return false
}

// legacyGradeExecutor returns the judge for prompt graders without
// evidence_context; evidence regrades use their isolated executor instead.
func legacyGradeExecutor(source evidenceGradeSource, usesEvidence bool) graders.Executor {
	if usesEvidence {
		return nil
	}
	return source.LegacyExecutor
}
