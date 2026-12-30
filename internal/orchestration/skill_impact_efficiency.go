package orchestration

import (
	"fmt"
	"strings"

	"github.com/microsoft/waza/internal/models"
)

// Reasons a measure is unavailable for a pair; missing values are never zero.
const (
	effNotReported         = "not_reported"
	effCached              = "cached"
	effRetried             = "retried"
	effProviderDiffers     = "provider_differs"
	effGraderSharedSession = "grader_shared_session"
	effIncompleteToolEvent = "incomplete_tool_events"
)

type efficiencyMeasure struct {
	name, unit, source string
	usage              bool
	extract            func(*models.RunResult) (float64, string)
}

var efficiencyMeasures = []efficiencyMeasure{
	{"input_tokens", "tokens", "actor-session SDK usage", true, func(r *models.RunResult) (float64, string) {
		return tokenMeasure(r, func(u *models.UsageStats) int { return u.InputTokens })
	}},
	{"output_tokens", "tokens", "actor-session SDK usage", true, func(r *models.RunResult) (float64, string) {
		return tokenMeasure(r, func(u *models.UsageStats) int { return u.OutputTokens })
	}},
	{"ai_credits", "AI credits", "provider-reported actor-session usage", true, func(r *models.RunResult) (float64, string) {
		if r.Usage == nil || r.Usage.AICredits == nil {
			return 0, effNotReported
		}
		return *r.Usage.AICredits, ""
	}},
	{"duration_ms", "ms", "run wall clock", false, func(r *models.RunResult) (float64, string) {
		if r.DurationUnavailable {
			return 0, effNotReported
		}
		return float64(r.DurationMs), ""
	}},
	{"tool_calls", "calls", "session_digest.tool_call_count", false, func(r *models.RunResult) (float64, string) {
		return float64(r.SessionDigest.ToolCallCount), ""
	}},
	{"tool_errors", "calls", "failed tool_events", false, func(r *models.RunResult) (float64, string) {
		if len(r.ToolEvents) != r.SessionDigest.ToolCallCount {
			return 0, effIncompleteToolEvent
		}
		failed := 0
		for _, event := range r.ToolEvents {
			if event.Success {
				continue
			}
			// A start without a completion is also recorded as unsuccessful.
			if event.Error == "" && event.Result == nil && event.DurationMs == 0 {
				return 0, effIncompleteToolEvent
			}
			failed++
		}
		return float64(failed), ""
	}},
}

// tokenMeasure treats a zero token count as unreported: the SDK collector can
// report input and output counts independently or as zero-valued partial usage,
// so a zero cannot be told apart from missing.
func tokenMeasure(r *models.RunResult, field func(*models.UsageStats) int) (float64, string) {
	if r.Usage == nil || field(r.Usage) == 0 {
		return 0, effNotReported
	}
	return float64(field(r.Usage)), ""
}

// pairEfficiency compares a complete pair. Cached or retried runs keep only
// historical or final-attempt measurements, so no measure is comparable.
func pairEfficiency(candidate, baseline *models.RunResult, cached bool) *models.PairEfficiency {
	blanket := ""
	if cached {
		blanket = effCached
	} else if candidate.Attempts > 1 || baseline.Attempts > 1 {
		blanket = effRetried
	}
	eff := &models.PairEfficiency{}
	for _, m := range efficiencyMeasures {
		cv, reason := m.extract(candidate)
		bv, baselineReason := m.extract(baseline)
		if reason == "" {
			reason = baselineReason
		}
		if reason == "" && m.usage {
			reason = usageComparability(candidate, baseline)
		}
		if blanket != "" {
			reason = blanket
		}
		if reason != "" {
			if eff.Unavailable == nil {
				eff.Unavailable = map[string]string{}
			}
			eff.Unavailable[m.name] = reason
			continue
		}
		delta := models.MeasureDelta{Candidate: cv, Baseline: bv, Delta: cv - bv}
		delta.RelativeDelta = relative(delta.Delta, bv)
		if eff.Measures == nil {
			eff.Measures = map[string]models.MeasureDelta{}
		}
		eff.Measures[m.name] = delta
	}
	return eff
}

func usageComparability(candidate, baseline *models.RunResult) string {
	if graderSharedSession(candidate) || graderSharedSession(baseline) {
		return effGraderSharedSession
	}
	if candidate.Usage.Provider != baseline.Usage.Provider {
		return effProviderDiffers
	}
	return ""
}

// graderSharedSession reports a grader whose usage was merged into the actor's.
func graderSharedSession(r *models.RunResult) bool {
	id := r.SessionDigest.SessionID
	for _, session := range r.GraderSessions {
		if id != "" && session.SessionID == id {
			return true
		}
	}
	return false
}

func relative(delta, base float64) *float64 {
	if base == 0 {
		return nil
	}
	r := delta / base
	return &r
}

// measureSample is one comparable value set: a pair, or a task's means.
type measureSample struct{ candidate, baseline, delta float64 }

// summarizeMeasures builds one summary per measure from samples, counting
// pairs and unavailable entries separately so missing values are never zero.
func summarizeMeasures(samples map[string][]measureSample, pairs, unavailable map[string]int) *models.PairedEfficiencySummary {
	summary := &models.PairedEfficiencySummary{}
	for _, m := range efficiencyMeasures {
		values := samples[m.name]
		if len(values) == 0 {
			if unavailable[m.name] > 0 {
				summary.Unavailable = append(summary.Unavailable, m.name)
			}
			continue
		}
		var candidate, baseline float64
		deltas := make([]float64, 0, len(values))
		for _, v := range values {
			candidate += v.candidate
			baseline += v.baseline
			deltas = append(deltas, v.delta)
		}
		n := float64(len(values))
		ms := models.PairedMeasureSummary{
			Unit: m.unit, Source: m.source, Pairs: pairs[m.name], Unavailable: unavailable[m.name],
			CandidateMean: candidate / n, BaselineMean: baseline / n,
		}
		ms.MeanDelta, ms.DeltaStdDev = meanAndSampleSD(deltas)
		ms.RelativeMeanDelta = relative(ms.MeanDelta, ms.BaselineMean)
		if summary.Measures == nil {
			summary.Measures = map[string]models.PairedMeasureSummary{}
		}
		summary.Measures[m.name] = ms
	}
	if summary.Measures == nil && summary.Unavailable == nil {
		return nil
	}
	return summary
}

func summarizePairEfficiency(pairs []models.SkillImpactPair) *models.PairedEfficiencySummary {
	samples := map[string][]measureSample{}
	for _, pair := range pairs {
		if pair.Efficiency != nil {
			for name, d := range pair.Efficiency.Measures {
				samples[name] = append(samples[name], measureSample{d.Candidate, d.Baseline, d.Delta})
			}
		}
	}
	counts, unavailable := countPairMeasures(pairs)
	return summarizeMeasures(samples, counts, unavailable)
}

// summarizeTaskEfficiency counts every task's pairs but weights each task's
// means equally, matching the eval-level quality summary.
func summarizeTaskEfficiency(tasks []*models.SkillImpactTrials) *models.PairedEfficiencySummary {
	samples := map[string][]measureSample{}
	var pairs []models.SkillImpactPair
	for _, task := range tasks {
		pairs = append(pairs, task.Pairs...)
		if eff := task.Summary.Efficiency; eff != nil {
			for name, m := range eff.Measures {
				samples[name] = append(samples[name], measureSample{m.CandidateMean, m.BaselineMean, m.MeanDelta})
			}
		}
	}
	counts, unavailable := countPairMeasures(pairs)
	return summarizeMeasures(samples, counts, unavailable)
}

func countPairMeasures(pairs []models.SkillImpactPair) (counts, unavailable map[string]int) {
	counts, unavailable = map[string]int{}, map[string]int{}
	for _, pair := range pairs {
		if pair.Efficiency == nil {
			continue
		}
		for name := range pair.Efficiency.Measures {
			counts[name]++
		}
		for name := range pair.Efficiency.Unavailable {
			unavailable[name]++
		}
	}
	return counts, unavailable
}

func formatEfficiency(label string, s *models.PairedEfficiencySummary) string {
	parts := make([]string, 0, len(efficiencyMeasures))
	for _, m := range efficiencyMeasures {
		if ms, ok := s.Measures[m.name]; ok {
			part := fmt.Sprintf("%s Δ %+.4g", m.name, ms.MeanDelta)
			if ms.RelativeMeanDelta != nil {
				part += fmt.Sprintf(" (%+.1f%%)", *ms.RelativeMeanDelta*100)
			}
			parts = append(parts, part)
		}
	}
	for _, name := range s.Unavailable {
		parts = append(parts, name+" unavailable")
	}
	return label + ": " + strings.Join(parts, " · ")
}

// setTrialEfficiency (re)computes pair and task efficiency from the runs.
func setTrialEfficiency(trials *models.SkillImpactTrials, with, without *models.TestOutcome) {
	candidates, baselines := runsByNumber(with), runsByNumber(without)
	for i := range trials.Pairs {
		pair := &trials.Pairs[i]
		pair.Efficiency = nil
		if pair.State == models.PairComplete {
			pair.Efficiency = pairEfficiency(candidates[pair.RunNumber], baselines[pair.RunNumber], with.Cached || without.Cached)
		}
	}
	trials.Summary.Efficiency = summarizePairEfficiency(trials.Pairs)
}

// RefreshSkillImpactEfficiency recomputes efficiency after final session usage
// replaces the per-turn usage seen when the baseline was merged.
func RefreshSkillImpactEfficiency(outcome *models.EvaluationOutcome) {
	if outcome == nil || outcome.BaselineOutcome == nil {
		return
	}
	baselines := make(map[string]*models.TestOutcome, len(outcome.BaselineOutcome.TestOutcomes))
	for i := range outcome.BaselineOutcome.TestOutcomes {
		baselines[outcome.BaselineOutcome.TestOutcomes[i].TestID] = &outcome.BaselineOutcome.TestOutcomes[i]
	}
	for i := range outcome.TestOutcomes {
		with := &outcome.TestOutcomes[i]
		if without := baselines[with.TestID]; without != nil && with.SkillImpact != nil && with.SkillImpact.Trials != nil {
			setTrialEfficiency(with.SkillImpact.Trials, with, without)
		}
	}
	if outcome.SkillImpactSummary != nil {
		outcome.SkillImpactSummary = summarizeSkillImpactTrials(outcome.TestOutcomes)
	}
}
