package harborimport

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
)

// rewardKind marks verifier rewards that have no matching configured grader.
const rewardKind models.GraderKind = "harbor_reward"

const aggregateRewardKey = "aggregate"

// unsupportedGrader records a configured grader the import could not
// evaluate faithfully, with the reason it was not run.
type unsupportedGrader struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Reason string `json:"reason"`
}

// trialEvidence is what one Harbor trial makes available to graders.
type trialEvidence struct {
	traj       *trajectoryEvidence
	usage      *models.UsageStats
	durationMs int64
	hasDur     bool
	multiStep  bool
	prompt     string
}

type gradeOptions struct {
	judgeModel string
	executor   graders.Executor
}

// gradeTrial merges verifier rewards with host-side grading of the
// transcript-dependent graders and returns the unsupported ones separately.
func gradeTrial(ctx context.Context, tg *taskGraders, taskName string, rewards map[string]float64, ev trialEvidence, opts gradeOptions) (map[string]models.GraderResults, []unsupportedGrader, error) {
	results := map[string]models.GraderResults{}
	configured := map[string]bool{}
	var host []models.GraderConfig
	var unsupported []unsupportedGrader

	if tg != nil {
		for _, g := range tg.Graders {
			cfg := g.config
			configured[cfg.Identifier] = true
			if score, ok := rewards[cfg.Identifier]; ok {
				results[cfg.Identifier] = verifierGraderResult(cfg.Identifier, cfg.Kind, score, cfg.EffectiveWeight())
				continue
			}
			if g.decodeErr != nil {
				unsupported = append(unsupported, unsupportedGrader{cfg.Identifier, string(cfg.Kind), "configuration could not be decoded offline: " + g.decodeErr.Error()})
				continue
			}
			if g.verifier {
				unsupported = append(unsupported, unsupportedGrader{cfg.Identifier, string(cfg.Kind), "Harbor verifier reported no reward for this grader"})
				continue
			}
			if reason := hostSupport(cfg, ev, opts); reason != "" {
				unsupported = append(unsupported, unsupportedGrader{cfg.Identifier, string(cfg.Kind), reason})
				continue
			}
			host = append(host, cfg)
		}
	}
	for name, score := range rewards {
		if name == aggregateRewardKey || configured[name] {
			continue
		}
		results[name] = verifierGraderResult(name, rewardKind, score, 1)
	}

	var expectation models.TaskExpectation
	if tg != nil {
		expectation = tg.Expectation
	}
	hasExpectations := len(expectation.MustInclude)+len(expectation.MustExclude)+len(expectation.MayInclude) > 0
	if hasExpectations && (ev.traj == nil || ev.multiStep) {
		unsupported = append(unsupported, unsupportedGrader{"_expectations", "expectations", noTrajectoryReason(ev)})
		expectation = models.TaskExpectation{}
		hasExpectations = false
	}
	if len(host) == 0 && !hasExpectations {
		return results, unsupported, nil
	}

	tc := &models.TestCase{TestID: taskName, Expectation: expectation, Stimulus: models.TaskStimulus{Message: ev.prompt}}
	gCtx := graderContext(tc, ev, opts)
	hostResults, err := graders.RunAll(ctx, host, tc, gCtx, opts.judgeModel, "", false)
	for name, r := range hostResults {
		results[name] = r
	}
	return results, unsupported, err
}

func verifierGraderResult(name string, kind models.GraderKind, score, weight float64) models.GraderResults {
	return models.GraderResults{
		Name:     name,
		Type:     kind,
		Score:    score,
		Weight:   weight,
		Passed:   score >= 1-1e-9,
		Feedback: fmt.Sprintf("Harbor verifier reward %s", formatScore(score)),
		Details:  map[string]any{"source": "harbor_verifier"},
	}
}

func formatScore(score float64) string {
	if math.Trunc(score) == score {
		return fmt.Sprintf("%.1f", score)
	}
	return fmt.Sprintf("%g", score)
}

func noTrajectoryReason(ev trialEvidence) string {
	if ev.multiStep {
		return "multi-step Harbor trials are not supported for host-side grading"
	}
	return "no ATIF trajectory was recorded for this trial"
}

// hostSupport returns "" when cfg can be graded faithfully from the imported
// evidence, otherwise the reason it cannot. Missing evidence is never treated
// as a pass: limits that need usage or duration require those values.
func hostSupport(cfg models.GraderConfig, ev trialEvidence, opts gradeOptions) string {
	if cfg.Ref != "" {
		return "grader references are not resolved during import"
	}
	switch cfg.Kind {
	case models.GraderKindFile, models.GraderKindDiff, models.GraderKindInlineScript, models.GraderKindProgram:
		return "requires the agent workspace and Harbor verifier reported no reward for it"
	case models.GraderKindTrigger:
		return "trigger graders need skill-routing evaluation that Harbor does not record"
	}
	if ev.multiStep || ev.traj == nil {
		return noTrajectoryReason(ev)
	}
	switch cfg.Kind {
	case models.GraderKindText, models.GraderKindJSONSchema, models.GraderKindActionSequence,
		models.GraderKindToolConstraint, models.GraderKindToolCalls:
		return ""
	case models.GraderKindSkillInvocation:
		if len(ev.traj.SkillInvocations) == 0 {
			return "the trajectory records no explicit skill invocation; Harbor's converter may have dropped it, so absence cannot be graded"
		}
		return ""
	case models.GraderKindBehavior:
		p, ok := behaviorParams(cfg.Parameters)
		if !ok {
			return "unexpected behavior grader parameters"
		}
		if p.MaxTokens > 0 && ev.usage == nil {
			return "max_tokens needs token usage, which Harbor did not report"
		}
		if p.MaxDurationMS > 0 && !ev.hasDur {
			return "max_duration_ms needs agent execution timing, which Harbor did not report"
		}
		return ""
	case models.GraderKindPrompt:
		return promptSupport(cfg, opts)
	default:
		return fmt.Sprintf("grader type %q is not supported for Harbor imports", cfg.Kind)
	}
}

func behaviorParams(p models.GraderParameters) (models.BehaviorGraderParameters, bool) {
	switch v := p.(type) {
	case models.BehaviorGraderParameters:
		return v, true
	case *models.BehaviorGraderParameters:
		if v != nil {
			return *v, true
		}
	}
	return models.BehaviorGraderParameters{}, false
}

func promptSupport(cfg models.GraderConfig, opts gradeOptions) string {
	var p models.PromptGraderParameters
	switch v := cfg.Parameters.(type) {
	case models.PromptGraderParameters:
		p = v
	case *models.PromptGraderParameters:
		if v == nil {
			return "unexpected prompt grader parameters"
		}
		p = *v
	default:
		return "unexpected prompt grader parameters"
	}
	switch {
	case p.Mode == models.PromptGraderModePairwise:
		return "pairwise prompt grading needs a baseline run, which Harbor does not record"
	case p.ContinueSession:
		return "continue_session cannot resume a Harbor agent session"
	case p.EvidenceContext != nil:
		return "evidence_context is not available for Harbor imports"
	case strings.ContainsAny(p.Rubric, `/\`) || strings.HasSuffix(strings.ToLower(p.Rubric), ".md"):
		return "rubric files are not resolved during import"
	case opts.executor == nil:
		return "prompt graders need a judge; pass --judge-model to grade the imported final output"
	}
	return ""
}

func graderContext(tc *models.TestCase, ev trialEvidence, opts gradeOptions) *graders.Context {
	traj := ev.traj
	skills := make([]execution.SkillInvocation, 0, len(traj.SkillInvocations))
	for _, s := range traj.SkillInvocations {
		skills = append(skills, execution.SkillInvocation{Name: s.Name, Path: s.Path})
	}
	return &graders.Context{
		TestCase:           tc,
		Transcript:         traj.Transcript,
		Output:             traj.FinalOutput,
		OutputPresent:      true,
		DurationMS:         ev.durationMs,
		Metadata:           map[string]any{},
		Session:            sessionDigest(traj, ev.usage),
		ToolEvents:         traj.ToolEvents,
		SkillInvocations:   skills,
		SessionID:          traj.SessionID,
		Executor:           opts.executor,
		JudgeModelFallback: opts.judgeModel,
	}
}

func sessionDigest(traj *trajectoryEvidence, usage *models.UsageStats) *models.SessionDigest {
	digest := &models.SessionDigest{Errors: []string{}, ToolsUsed: []string{}, Usage: usage}
	if traj == nil {
		return digest
	}
	digest.ToolCallCount = len(traj.ToolCalls)
	digest.ToolsUsed = append(digest.ToolsUsed, traj.ToolsUsed...)
	digest.ToolCalls = traj.ToolCalls
	digest.SessionID = traj.SessionID
	return digest
}

func sortedUnsupported(u []unsupportedGrader) []unsupportedGrader {
	sort.SliceStable(u, func(i, j int) bool { return u[i].Name < u[j].Name })
	return u
}

func describeUnsupported(u []unsupportedGrader) string {
	parts := make([]string, 0, len(u))
	for _, g := range u {
		parts = append(parts, fmt.Sprintf("%s (%s): %s", g.Name, g.Type, g.Reason))
	}
	return "unsupported graders for Harbor import: " + strings.Join(parts, "; ")
}
