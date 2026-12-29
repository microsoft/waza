package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
	closed  bool
}

// judgeAttempted reports whether grading reached a judge that may have
// recorded paid observations, so later failures must still be published.
func judgeAttempted(prior, usesEvidence bool, judge *lazyGradeJudge) bool {
	return prior || usesEvidence || judge.started()
}

// finalizeLegacyJudge shuts the judge down before results are published. A
// shutdown failure leaves the judge's final usage unconfirmed, so every task
// it judged is reported as a grading error in both the summary and --output.
func finalizeLegacyJudge(judge *lazyGradeJudge, configs []models.GraderConfig, tasks []*models.TestCase,
	results map[string]models.GradeOutcome, outcomes []models.TestOutcome) []error {
	err := judge.Close()
	if err == nil {
		return nil
	}
	for _, task := range tasks {
		if !usesLegacyPromptJudge(configs, task) {
			continue
		}
		if result, ok := results[task.TestID]; ok {
			result.Status, result.Passed, result.GraderAverages = models.StatusError, false, nil
			result.Error = "Prompt grader judge shutdown failed; no complete verdict is available."
			results[task.TestID] = result
		}
		for i := range outcomes {
			if outcomes[i].TestID == task.TestID {
				outcomes[i].Status = models.StatusError
				outcomes[i].Runs = withdrawnVerdicts(outcomes[i].Runs, err)
			}
		}
	}
	return []error{err}
}

// withdrawnVerdicts keeps completed grader results only as partial evidence,
// as an interrupted regrade does, so no run reports a scored verdict.
func withdrawnVerdicts(runs []models.RunResult, err error) []models.RunResult {
	withdrawn := make([]models.RunResult, len(runs))
	for i, run := range runs {
		partial := maps.Clone(run.PartialValidations)
		if partial == nil {
			partial = map[string]models.GraderResults{}
		}
		maps.Copy(partial, run.Validations)
		run.PartialValidations = partial
		run.Validations = map[string]models.GraderResults{}
		run.ErrorMsg = errors.Join(errorText(run.ErrorMsg), err).Error()
		run.Status = models.StatusError
		withdrawn[i] = run
	}
	return withdrawn
}

// errorText restores a recorded run error so it is kept, not replaced; an
// empty message adds nothing.
func errorText(msg string) error {
	if msg == "" {
		return nil
	}
	return errors.New(msg)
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

// started reports whether a judge runtime was created, so a paid session may
// have run.
func (j *lazyGradeJudge) started() bool { return j.engine != nil }

// Close shuts down a judge runtime that was started, once; it is a no-op
// otherwise.
func (j *lazyGradeJudge) Close() error {
	if j.engine == nil || j.closed {
		return nil
	}
	j.closed = true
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

// savedOutputPresent reports whether a saved run's final output is a complete
// candidate, which requires that it recorded no execution error.
func savedOutputPresent(run *models.RunResult) bool {
	return run.ErrorMsg == "" && run.Status != models.StatusError
}

// keepsRecordedError reports whether a run that recorded an execution error
// stays an error instead of being regraded. Legacy prompt graders need its
// output as the candidate, even when mixed with evidence_context graders.
func keepsRecordedError(configs []models.GraderConfig, task *models.TestCase, run *models.RunResult, usesEvidence bool) bool {
	if savedOutputPresent(run) {
		return false
	}
	return !usesEvidence || usesLegacyPromptJudge(configs, task)
}

// regradeUsageSnapshot omits regrade_usage when only legacy judging was
// possible and no judge session ran; evidence regrades always report it.
func regradeUsageSnapshot(scope *execution.UsageScope, evidenceRequested bool) *models.EvaluationUsage {
	snapshot := scope.Snapshot()
	if !evidenceRequested && len(snapshot.Sessions) == 0 {
		return nil
	}
	return snapshot
}

// rejectUnsupportedRegrade refuses prompt graders that saved-result regrading
// cannot run: pairwise comparisons and graders that resume the actor session,
// which ended with the original run.
func rejectUnsupportedRegrade(configs []models.GraderConfig, task *models.TestCase) error {
	if graders.HasPairwisePromptGraders(configs, task) {
		return withSentinel(errGradeUnsupportedMode, errors.New("pairwise prompt graders require an in-process `waza run --baseline` comparison; saved-result regrading is unsupported"))
	}
	type named struct {
		name       string
		parameters any
	}
	all := make([]named, 0, len(configs)+len(task.Validators))
	for _, config := range configs {
		all = append(all, named{config.Identifier, config.Parameters})
	}
	for _, validator := range task.Validators {
		all = append(all, named{validator.Identifier, validator.Parameters})
	}
	for _, grader := range all {
		if prompt, ok := grader.parameters.(models.PromptGraderParameters); ok && prompt.ContinueSession {
			return withSentinel(errGradeUnsupportedMode, fmt.Errorf("prompt grader %q uses continue_session, which saved-result regrading cannot resume; rerun the eval with `waza run` instead", grader.name))
		}
	}
	return nil
}
