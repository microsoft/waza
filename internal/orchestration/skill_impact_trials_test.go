package orchestration

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func trialRun(n int, status models.Status, score float64) models.RunResult {
	prompt := "fix the bug"
	run := models.RunResult{RunNumber: n, Status: status, Prompt: &prompt}
	if status == models.StatusPassed || status == models.StatusFailed {
		run.Validations = map[string]models.GraderResults{"g": {Score: score, Passed: status == models.StatusPassed}}
	}
	return run
}

func mergeTrials(t *testing.T, trials int, pairwise bool, with, without [][]models.RunResult) *models.EvaluationOutcome {
	t.Helper()
	runner := NewEvalRunner(config.NewEvalConfig(&models.EvalSpec{Config: models.Config{TrialsPerTask: trials}}), nil)
	withSkills, withoutSkills := &models.EvaluationOutcome{}, &models.EvaluationOutcome{}
	for i := range with {
		id := string(rune('a' + i))
		withSkills.TestOutcomes = append(withSkills.TestOutcomes, models.TestOutcome{TestID: id, Runs: with[i]})
		withoutSkills.TestOutcomes = append(withoutSkills.TestOutcomes, models.TestOutcome{TestID: id, Runs: without[i]})
		if pairwise {
			runner.pairwiseTaskIDs = map[string]struct{}{id: {}}
			withoutSkills.TestOutcomes[i].Runs[0].Validations = nil // relative graders are stripped
			delete(withSkills.TestOutcomes[i].Runs[0].Validations, "g")
			withSkills.TestOutcomes[i].Runs[0].Validations["judge"] = models.GraderResults{
				Details: map[string]any{"mode": "pairwise", "pairwise": models.PairwiseResult{Winner: "skill", PositionConsistent: true}},
			}
		}
	}
	merged, err := runner.mergeBaselineOutcomes(withSkills, withoutSkills)
	require.NoError(t, err)
	return merged
}

func TestSkillImpactTrials_StableWins(t *testing.T) {
	var with, without []models.RunResult
	for n := 1; n <= 5; n++ {
		with = append(with, trialRun(n, models.StatusPassed, 1))
		without = append(without, trialRun(n, models.StatusFailed, 0.5))
	}
	merged := mergeTrials(t, 5, false, [][]models.RunResult{with}, [][]models.RunResult{without})

	assert.Equal(t, 5, merged.TestOutcomes[0].SkillImpact.Trials.Summary.CompletePairs)
	q := merged.TestOutcomes[0].SkillImpact.Trials.Summary.Quality
	assert.Equal(t, [3]int{5, 0, 0}, [3]int{q.Wins, q.Ties, q.Losses})
	assert.InDelta(t, 0.5, q.MeanScoreDelta, 1e-9)
	require.NotNil(t, q.ScoreDeltaStdDev, "a recorded zero SD must stay distinct from unavailable")
	assert.Zero(t, *q.ScoreDeltaStdDev)
	assert.False(t, q.LowSample)
	assert.Equal(t, [2]float64{1, 0}, [2]float64{q.CandidatePassRate, q.BaselinePassRate})
}

func TestSkillImpactTrials_MixedOutcomes(t *testing.T) {
	with := []models.RunResult{trialRun(1, models.StatusPassed, 1), trialRun(2, models.StatusPassed, 0.8), trialRun(3, models.StatusFailed, 0.2)}
	without := []models.RunResult{trialRun(1, models.StatusFailed, 0.4), trialRun(2, models.StatusPassed, 0.8), trialRun(3, models.StatusPassed, 0.6)}
	merged := mergeTrials(t, 3, false, [][]models.RunResult{with}, [][]models.RunResult{without})

	trials := merged.TestOutcomes[0].SkillImpact.Trials
	assert.Equal(t, []string{"win", "tie", "loss"}, []string{
		trials.Pairs[0].Quality.Outcome, trials.Pairs[1].Quality.Outcome, trials.Pairs[2].Quality.Outcome,
	})
	q := trials.Summary.Quality
	assert.InDelta(t, (0.6+0-0.4)/3, q.MeanScoreDelta, 1e-9)
	require.NotNil(t, q.ScoreDeltaStdDev)
	assert.InDelta(t, 0.5033, *q.ScoreDeltaStdDev, 1e-4)
	assert.True(t, q.LowSample)
}

func TestSkillImpactTrials_IncompleteFailedAndMismatchedPairs(t *testing.T) {
	other := "different prompt"
	mismatched := trialRun(3, models.StatusPassed, 1)
	mismatched.Prompt = &other
	with := []models.RunResult{trialRun(1, models.StatusPassed, 1), trialRun(2, models.StatusError, 0), mismatched, trialRun(4, models.StatusSkipped, 0)}
	without := []models.RunResult{trialRun(2, models.StatusFailed, 0), trialRun(3, models.StatusFailed, 0), trialRun(4, models.StatusFailed, 0)}
	merged := mergeTrials(t, 4, false, [][]models.RunResult{with}, [][]models.RunResult{without})

	trials := merged.TestOutcomes[0].SkillImpact.Trials
	got := make([][2]string, 0, len(trials.Pairs))
	for _, pair := range trials.Pairs {
		assert.Nil(t, pair.Quality, "pair %d is not complete evidence", pair.RunNumber)
		got = append(got, [2]string{pair.State, pair.Reason})
	}
	assert.Equal(t, [][2]string{
		{models.PairIncomplete, "baseline run missing"},
		{models.PairError, "candidate run error"},
		{models.PairMismatched, "prompt differs"},
		{models.PairIncomplete, "candidate run not graded"},
	}, got)
	assert.Empty(t, trials.Pairs[0].BaselineStatus, "a missing run has no status")
	summary := trials.Summary
	assert.Equal(t, [4]int{0, 2, 1, 1}, [4]int{summary.CompletePairs, summary.IncompletePairs, summary.ErrorPairs, summary.MismatchedPairs})
	assert.Nil(t, summary.Quality)
	assert.Equal(t, qualityNoCompletePairs, summary.QualityUnavailable)
	assert.Equal(t, qualityNoCompletePairs, merged.SkillImpactSummary.QualityUnavailable)

	raw, err := json.Marshal(summary)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"quality":`, "missing quality must not serialize as zero")
}

func TestSkillImpactTrials_PairwiseJudgedTaskOmitsQuality(t *testing.T) {
	merged := mergeTrials(t, 1, true,
		[][]models.RunResult{{trialRun(1, models.StatusPassed, 1)}},
		[][]models.RunResult{{trialRun(1, models.StatusPassed, 1)}})

	trials := merged.TestOutcomes[0].SkillImpact.Trials
	assert.Equal(t, models.PairComplete, trials.Pairs[0].State)
	assert.Nil(t, trials.Pairs[0].Quality)
	assert.Equal(t, qualityPairwiseJudged, trials.Summary.QualityUnavailable)
	assert.NotNil(t, merged.TestOutcomes[0].SkillImpact.PairwiseSummary)
	assert.Equal(t, qualityPairwiseJudged, merged.SkillImpactSummary.QualityUnavailable)

	extra := trialRun(1, models.StatusPassed, 1)
	extra.Validations["agent_tools_implicit"] = models.GraderResults{Score: 1}
	merged = mergeTrials(t, 1, true, [][]models.RunResult{{extra}}, [][]models.RunResult{{trialRun(1, models.StatusPassed, 1)}})
	assert.Equal(t, models.PairMismatched, merged.TestOutcomes[0].SkillImpact.Trials.Pairs[0].State, "only relative judges may differ")
}

func TestSkillImpactTrials_EvalSummaryWeightsTasksEqually(t *testing.T) {
	big, bigBase := []models.RunResult{}, []models.RunResult{}
	for n := 1; n <= 4; n++ {
		big = append(big, trialRun(n, models.StatusPassed, 1))
		bigBase = append(bigBase, trialRun(n, models.StatusFailed, 0))
	}
	small := []models.RunResult{trialRun(1, models.StatusFailed, 0)}
	smallBase := []models.RunResult{trialRun(1, models.StatusFailed, 0), trialRun(2, models.StatusFailed, 0)}
	merged := mergeTrials(t, 4, false, [][]models.RunResult{big, small}, [][]models.RunResult{bigBase, smallBase})

	s := merged.SkillImpactSummary
	require.NotNil(t, s)
	assert.Equal(t, [4]int{2, 8, 5, 3}, [4]int{s.Tasks, s.PlannedPairs, s.CompletePairs, s.IncompletePairs})
	require.NotNil(t, s.Quality)
	assert.InDelta(t, 0.5, s.Quality.MeanScoreDelta, 1e-9, "mean of task means (1 and 0), not of 5 pairs")
	assert.InDelta(t, 0.7071, *s.Quality.ScoreDeltaStdDev, 1e-4)
	assert.Equal(t, [3]int{4, 1, 0}, [3]int{s.Quality.Wins, s.Quality.Ties, s.Quality.Losses})
	assert.True(t, s.Quality.LowSample)
}

func TestFormatTrialSummary(t *testing.T) {
	sd := 0.11
	full := models.SkillImpactTrialSummary{PlannedPairs: 5, CompletePairs: 4, ErrorPairs: 1, Quality: &models.PairedQualitySummary{
		Wins: 3, Ties: 1, MeanScoreDelta: 0.2, ScoreDeltaStdDev: &sd, LowSample: true,
	}}
	assert.Equal(t, "trials: 4/5 pairs complete (0 incomplete, 1 error, 0 mismatched) · 3 win / 1 tie / 0 loss · score Δ +0.20 (sd 0.11) · low sample: descriptive only",
		formatTrialSummary("trials", full))
	missing := models.SkillImpactTrialSummary{PlannedPairs: 1, IncompletePairs: 1, QualityUnavailable: qualityNoCompletePairs}
	assert.Equal(t, "trials: 0/1 pairs complete (1 incomplete, 0 error, 0 mismatched) · quality unavailable: no_complete_pairs",
		formatTrialSummary("trials", missing))
}

func TestSkillImpactSummary_MixedPairwiseTasksAndRegrade(t *testing.T) {
	trials := func(summary models.SkillImpactTrialSummary) models.TestOutcome {
		return models.TestOutcome{SkillImpact: &models.SkillImpactMetric{Trials: &models.SkillImpactTrials{Summary: summary}}}
	}
	s := summarizeSkillImpactTrials([]models.TestOutcome{
		trials(models.SkillImpactTrialSummary{PlannedPairs: 2, CompletePairs: 2, QualityUnavailable: qualityPairwiseJudged}),
		trials(models.SkillImpactTrialSummary{PlannedPairs: 2, CompletePairs: 2, Quality: &models.PairedQualitySummary{Wins: 2, MeanScoreDelta: 0.4}}),
	})
	assert.Equal(t, [2]int{2, 4}, [2]int{s.Tasks, s.CompletePairs})
	require.NotNil(t, s.Quality, "pairwise tasks count pairs but contribute no quality")
	assert.Equal(t, [2]float64{2, 0.4}, [2]float64{float64(s.Quality.Wins), s.Quality.MeanScoreDelta})
	assert.Nil(t, s.Quality.ScoreDeltaStdDev)
	assert.Empty(t, s.QualityUnavailable)

	mixed := summarizeSkillImpactTrials([]models.TestOutcome{
		trials(models.SkillImpactTrialSummary{PlannedPairs: 2, CompletePairs: 2, QualityUnavailable: qualityPairwiseJudged}),
		trials(models.SkillImpactTrialSummary{PlannedPairs: 2, ErrorPairs: 2, QualityUnavailable: qualityNoCompletePairs}),
	})
	assert.Equal(t, 2, mixed.CompletePairs)
	assert.Equal(t, qualityPairwiseJudged, mixed.QualityUnavailable, "complete pairs exist, so the reason must not claim none")
	regraded := RegradeOutcome(&models.EvaluationOutcome{SkillImpactSummary: s}, nil, "", "")
	assert.Nil(t, regraded.SkillImpactSummary, "regrade drops per-task skill impact, so the aggregate must not survive")
}
