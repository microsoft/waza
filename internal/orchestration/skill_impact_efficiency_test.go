package orchestration

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func effRun(in, out, durationMs int, credits *float64, calls int, failed ...bool) models.RunResult {
	run := trialRun(1, models.StatusPassed, 1)
	run.Attempts, run.DurationMs = 1, int64(durationMs)
	run.Usage = &models.UsageStats{InputTokens: in, OutputTokens: out, AICredits: credits, Provider: "copilot"}
	run.SessionDigest = models.SessionDigest{ToolCallCount: calls, SessionID: "actor"}
	for _, f := range failed {
		run.ToolEvents = append(run.ToolEvents, models.ToolEvent{Success: !f, Error: map[bool]string{true: "boom"}[f]})
	}
	return run
}

func TestPairEfficiency_ZeroMissingAndMixedAvailability(t *testing.T) {
	credits := 0.2
	candidate := effRun(100, 50, 900, &credits, 2, false, true)
	baseline := effRun(200, 0, 0, nil, 0)
	baseline.DurationUnavailable = true

	eff := pairEfficiency(&candidate, &baseline, false)
	assert.Equal(t, map[string]string{"ai_credits": effNotReported, "duration_ms": effNotReported, "output_tokens": effNotReported}, eff.Unavailable, "a missing output count is not a measured zero")
	in := eff.Measures["input_tokens"]
	assert.Equal(t, -100.0, in.Delta)
	require.NotNil(t, in.RelativeDelta)
	assert.InDelta(t, -0.5, *in.RelativeDelta, 1e-9)
	assert.Equal(t, models.MeasureDelta{Candidate: 2, Baseline: 0, Delta: 2}, eff.Measures["tool_calls"], "zero baseline is measured; relative delta omitted")
	assert.Equal(t, 1.0, eff.Measures["tool_errors"].Delta)

	raw, err := json.Marshal(eff.Measures)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "ai_credits", "unavailable measures must not serialize as values")
}

func TestPairEfficiency_UnavailableReasons(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate  func(candidate, baseline *models.RunResult) bool
		measure string
		reason  string
	}{
		"all-zero usage":   {func(c, _ *models.RunResult) bool { c.Usage = &models.UsageStats{}; return false }, "input_tokens", effNotReported},
		"provider differs": {func(c, _ *models.RunResult) bool { c.Usage.Provider = "byok"; return false }, "output_tokens", effProviderDiffers},
		"grader shared session": {func(_, b *models.RunResult) bool {
			b.GraderSessions = []models.SessionDigest{{SessionID: "actor"}}
			return false
		}, "input_tokens", effGraderSharedSession},
		"incomplete events": {func(c, _ *models.RunResult) bool { c.SessionDigest.ToolCallCount = 3; return false }, "tool_errors", effIncompleteToolEvent},
		"start without completion": {func(c, _ *models.RunResult) bool {
			c.ToolEvents[0] = models.ToolEvent{ToolName: "bash"}
			return false
		}, "tool_errors", effIncompleteToolEvent},
		"retried": {func(_, b *models.RunResult) bool { b.Attempts = 2; return false }, "tool_calls", effRetried},
		"cached":  {func(_, _ *models.RunResult) bool { return true }, "duration_ms", effCached},
	} {
		t.Run(name, func(t *testing.T) {
			candidate, baseline := effRun(10, 5, 100, nil, 1, false), effRun(10, 5, 100, nil, 1, false)
			cached := tc.mutate(&candidate, &baseline)
			eff := pairEfficiency(&candidate, &baseline, cached)
			assert.Equal(t, tc.reason, eff.Unavailable[tc.measure])
			assert.NotContains(t, eff.Measures, tc.measure)
		})
	}
}

func TestSkillImpactEfficiency_TaskAndEvalSummaries(t *testing.T) {
	c1, c2 := effRun(100, 10, 1000, nil, 1, false), effRun(300, 10, 1000, nil, 1, false)
	c2.RunNumber = 2
	b1, b2 := effRun(200, 10, 1000, nil, 1, false), effRun(200, 10, 1000, nil, 1, false)
	b2.RunNumber = 2
	small, smallBase := effRun(50, 10, 500, nil, 0), effRun(150, 10, 500, nil, 0)
	merged := mergeTrials(t, 2, false,
		[][]models.RunResult{{c1, c2}, {small}}, [][]models.RunResult{{b1, b2}, {smallBase}})

	task := merged.TestOutcomes[0].SkillImpact.Trials.Summary.Efficiency
	require.NotNil(t, task)
	in := task.Measures["input_tokens"]
	assert.Equal(t, [2]int{2, 0}, [2]int{in.Pairs, in.Unavailable})
	assert.Equal(t, [3]float64{200, 200, 0}, [3]float64{in.CandidateMean, in.BaselineMean, in.MeanDelta})
	require.NotNil(t, in.DeltaStdDev)
	assert.InDelta(t, 141.42, *in.DeltaStdDev, 0.01)
	assert.Equal(t, "tokens", in.Unit)
	assert.Equal(t, []string{"ai_credits"}, task.Unavailable)

	eval := merged.SkillImpactSummary.Efficiency
	require.NotNil(t, eval)
	in = eval.Measures["input_tokens"]
	assert.Equal(t, 3, in.Pairs)
	assert.Equal(t, -50.0, in.MeanDelta, "mean of task means (0 and -100), not of 3 pairs")
	assert.Equal(t, 3, eval.Measures["tool_calls"].Pairs)

	var out bytes.Buffer
	printTrialSummary(&out, "    trials", merged.TestOutcomes[0].SkillImpact.Trials)
	printTrialSummary(&out, "Paired trials", &models.SkillImpactTrials{Summary: *merged.SkillImpactSummary})
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	require.Len(t, lines, 4)
	assert.True(t, strings.HasPrefix(lines[0], "    trials: 2/2 pairs complete"), lines[0])
	assert.Equal(t, "    efficiency: input_tokens Δ +0 (+0.0%) · output_tokens Δ +0 (+0.0%) · duration_ms Δ +0 (+0.0%) · tool_calls Δ +0 (+0.0%) · tool_errors Δ +0 · ai_credits unavailable", lines[1])
	assert.True(t, strings.HasPrefix(lines[2], "Paired trials: 3/4 pairs complete (1 incomplete"), lines[2])
	assert.Equal(t, "efficiency: input_tokens Δ -50 (-28.6%) · output_tokens Δ +0 (+0.0%) · duration_ms Δ +0 (+0.0%) · tool_calls Δ +0 (+0.0%) · tool_errors Δ +0 · ai_credits unavailable", lines[3])
}

func TestRefreshSkillImpactEfficiency_UsesShutdownUsage(t *testing.T) {
	candidate, baseline := effRun(0, 0, 100, nil, 0), effRun(0, 0, 100, nil, 0)
	merged := mergeTrials(t, 1, false, [][]models.RunResult{{candidate}}, [][]models.RunResult{{baseline}})
	trials := merged.TestOutcomes[0].SkillImpact.Trials
	require.Equal(t, effNotReported, trials.Pairs[0].Efficiency.Unavailable["input_tokens"])

	credits := 1.5
	merged.TestOutcomes[0].Runs[0].Usage = &models.UsageStats{InputTokens: 120, OutputTokens: 30, AICredits: &credits, Provider: "copilot"}
	merged.BaselineOutcome.TestOutcomes[0].Runs[0].Usage = &models.UsageStats{InputTokens: 200, OutputTokens: 30, AICredits: &credits, Provider: "copilot"}
	RefreshSkillImpactEfficiency(merged)
	assert.Equal(t, -80.0, trials.Pairs[0].Efficiency.Measures["input_tokens"].Delta)
	assert.Empty(t, trials.Pairs[0].Efficiency.Unavailable)
	assert.Equal(t, -80.0, trials.Summary.Efficiency.Measures["input_tokens"].MeanDelta)
	assert.Empty(t, trials.Summary.Efficiency.Unavailable)
	assert.Equal(t, -80.0, merged.SkillImpactSummary.Efficiency.Measures["input_tokens"].MeanDelta, "eval summary is refreshed too")
}
