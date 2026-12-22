package orchestration

import (
	"fmt"
	"io"
	"strings"

	"github.com/microsoft/waza/internal/models"
)

// summarizeSkillImpactTrials sums pair counts across tasks. Its mean and SD are
// over per-task mean deltas, so tasks with more trials do not dominate.
func summarizeSkillImpactTrials(outcomes []models.TestOutcome) *models.SkillImpactTrialSummary {
	summary := &models.SkillImpactTrialSummary{}
	var taskMeans []float64
	var quality models.PairedQualitySummary
	lowSample, pairwiseOnly := false, true
	var tasks []*models.SkillImpactTrials
	for i := range outcomes {
		impact := outcomes[i].SkillImpact
		if impact == nil || impact.Trials == nil {
			continue
		}
		tasks = append(tasks, impact.Trials)
		task := impact.Trials.Summary
		summary.Tasks++
		summary.PlannedPairs += task.PlannedPairs
		summary.CompletePairs += task.CompletePairs
		summary.IncompletePairs += task.IncompletePairs
		summary.ErrorPairs += task.ErrorPairs
		summary.MismatchedPairs += task.MismatchedPairs
		pairwiseOnly = pairwiseOnly && task.QualityUnavailable == qualityPairwiseJudged
		if task.Quality == nil {
			continue
		}
		quality.Wins += task.Quality.Wins
		quality.Ties += task.Quality.Ties
		quality.Losses += task.Quality.Losses
		quality.CandidatePassRate += task.Quality.CandidatePassRate
		quality.BaselinePassRate += task.Quality.BaselinePassRate
		lowSample = lowSample || task.Quality.LowSample
		taskMeans = append(taskMeans, task.Quality.MeanScoreDelta)
	}
	if summary.Tasks == 0 {
		return nil
	}
	summary.Efficiency = summarizeTaskEfficiency(tasks)
	if len(taskMeans) == 0 {
		// Without per-task quality, any complete pairs came from pairwise tasks.
		summary.QualityUnavailable = qualityNoCompletePairs
		if pairwiseOnly || summary.CompletePairs > 0 {
			summary.QualityUnavailable = qualityPairwiseJudged
		}
		return summary
	}
	n := float64(len(taskMeans))
	quality.CandidatePassRate /= n
	quality.BaselinePassRate /= n
	quality.MeanScoreDelta, quality.ScoreDeltaStdDev = meanAndSampleSD(taskMeans)
	quality.LowSample = lowSample || len(taskMeans) < minPairsForStableSummary
	summary.Quality = &quality
	return summary
}

// printTrialSummary prints pair counts, descriptive paired quality and efficiency.
func printTrialSummary(w io.Writer, label string, trials *models.SkillImpactTrials) {
	if trials == nil {
		return
	}
	_, _ = fmt.Fprintln(w, formatTrialSummary(label, trials.Summary))
	if eff := trials.Summary.Efficiency; eff != nil {
		indent := label[:len(label)-len(strings.TrimLeft(label, " "))]
		_, _ = fmt.Fprintln(w, formatEfficiency(indent+"efficiency", eff))
	}
}

func formatTrialSummary(label string, s models.SkillImpactTrialSummary) string {
	line := fmt.Sprintf("%s: %d/%d pairs complete", label, s.CompletePairs, s.PlannedPairs)
	if other := s.IncompletePairs + s.ErrorPairs + s.MismatchedPairs; other > 0 {
		line += fmt.Sprintf(" (%d incomplete, %d error, %d mismatched)", s.IncompletePairs, s.ErrorPairs, s.MismatchedPairs)
	}
	if q := s.Quality; q != nil {
		line += fmt.Sprintf(" · %d win / %d tie / %d loss · score Δ %+.2f", q.Wins, q.Ties, q.Losses, q.MeanScoreDelta)
		if q.ScoreDeltaStdDev != nil {
			line += fmt.Sprintf(" (sd %.2f)", *q.ScoreDeltaStdDev)
		}
		if q.LowSample {
			line += " · low sample: descriptive only"
		}
	} else if s.QualityUnavailable != "" {
		line += " · quality unavailable: " + s.QualityUnavailable
	}
	return line
}
