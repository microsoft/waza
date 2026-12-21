package orchestration

import (
	"math"
	"slices"

	"github.com/microsoft/waza/internal/models"
)

// minPairsForStableSummary marks smaller samples as descriptive-only. It is a
// reporting convention, not a statistical adequacy threshold.
const minPairsForStableSummary = 5

const (
	qualityNoCompletePairs = "no_complete_pairs"
	qualityPairwiseJudged  = "pairwise_judged"
)

// pairSkillImpactTrials pairs run N of each arm for planned runs 1..planned.
// Pairwise-judged tasks keep pair states but no pass/score quality, because
// the baseline arm cannot apply relative graders.
func pairSkillImpactTrials(with, without *models.TestOutcome, planned int, pairwise bool) *models.SkillImpactTrials {
	candidates, baselines := runsByNumber(with), runsByNumber(without)
	trials := &models.SkillImpactTrials{Pairs: make([]models.SkillImpactPair, 0, planned)}
	var deltas []float64
	var quality models.PairedQualitySummary
	for n := 1; n <= planned; n++ {
		pair := classifyPair(n, candidates[n], baselines[n], pairwise)
		if pair.State == models.PairComplete {
			pair.Efficiency = pairEfficiency(candidates[n], baselines[n], with.Cached || without.Cached)
		}
		if pair.State == models.PairComplete && !pairwise {
			pair.Quality = pairQuality(candidates[n], baselines[n])
			deltas = append(deltas, pair.Quality.ScoreDelta)
			tallyPair(&quality, pair.Quality, candidates[n], baselines[n])
		}
		countPair(&trials.Summary, pair.State)
		trials.Pairs = append(trials.Pairs, pair)
	}
	trials.Summary.PlannedPairs = planned
	trials.Summary.Efficiency = summarizePairEfficiency(trials.Pairs)
	switch {
	case pairwise:
		trials.Summary.QualityUnavailable = qualityPairwiseJudged
	case len(deltas) == 0:
		trials.Summary.QualityUnavailable = qualityNoCompletePairs
	default:
		n := float64(len(deltas))
		quality.CandidatePassRate /= n
		quality.BaselinePassRate /= n
		quality.MeanScoreDelta, quality.ScoreDeltaStdDev = meanAndSampleSD(deltas)
		quality.LowSample = len(deltas) < minPairsForStableSummary
		trials.Summary.Quality = &quality
	}
	return trials
}

func runsByNumber(outcome *models.TestOutcome) map[int]*models.RunResult {
	runs := make(map[int]*models.RunResult, len(outcome.Runs))
	for i := range outcome.Runs {
		runs[outcome.Runs[i].RunNumber] = &outcome.Runs[i]
	}
	return runs
}

func classifyPair(n int, candidate, baseline *models.RunResult, pairwise bool) models.SkillImpactPair {
	pair := models.SkillImpactPair{RunNumber: n}
	if candidate != nil {
		pair.CandidateStatus = candidate.Status
	}
	if baseline != nil {
		pair.BaselineStatus = baseline.Status
	}
	switch {
	case candidate == nil:
		pair.State, pair.Reason = models.PairIncomplete, "candidate run missing"
	case baseline == nil:
		pair.State, pair.Reason = models.PairIncomplete, "baseline run missing"
	case candidate.Status == models.StatusError:
		pair.State, pair.Reason = models.PairError, "candidate run error"
	case baseline.Status == models.StatusError:
		pair.State, pair.Reason = models.PairError, "baseline run error"
	case !gradedRun(candidate, false):
		pair.State, pair.Reason = models.PairIncomplete, "candidate run not graded"
	case !gradedRun(baseline, pairwise):
		pair.State, pair.Reason = models.PairIncomplete, "baseline run not graded"
	default:
		pair.State, pair.Reason = models.PairMismatched, inputMismatch(candidate, baseline, pairwise)
		if pair.Reason == "" {
			pair.State = models.PairComplete
		}
	}
	return pair
}

func gradedRun(run *models.RunResult, mayBeUngraded bool) bool {
	return (run.Status == models.StatusPassed || run.Status == models.StatusFailed) && (mayBeUngraded || len(run.Validations) > 0)
}

// inputMismatch names the first recorded input that differs between arms.
func inputMismatch(candidate, baseline *models.RunResult, pairwise bool) string {
	switch {
	case (candidate.Prompt == nil) != (baseline.Prompt == nil) ||
		(candidate.Prompt != nil && *candidate.Prompt != *baseline.Prompt):
		return "prompt differs"
	case !slices.Equal(candidate.DependencyModes, baseline.DependencyModes):
		return "dependency modes differ"
	case !slices.Equal(graderNames(candidate, pairwise), graderNames(baseline, false)):
		return "graders differ"
	}
	return ""
}

// graderNames omits relative judges only when the baseline arm cannot run them.
func graderNames(run *models.RunResult, skipRelative bool) []string {
	names := make([]string, 0, len(run.Validations))
	for name, result := range run.Validations {
		if !skipRelative || result.Details["mode"] != "pairwise" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func pairQuality(candidate, baseline *models.RunResult) *models.PairQuality {
	q := &models.PairQuality{
		CandidateScore: candidate.ComputeWeightedRunScore(),
		BaselineScore:  baseline.ComputeWeightedRunScore(),
	}
	q.ScoreDelta = q.CandidateScore - q.BaselineScore
	candidatePassed, baselinePassed := candidate.Status == models.StatusPassed, baseline.Status == models.StatusPassed
	switch {
	case candidatePassed && !baselinePassed:
		q.Outcome = "win"
	case !candidatePassed && baselinePassed:
		q.Outcome = "loss"
	default:
		q.Outcome = "tie"
	}
	return q
}

// tallyPair accumulates counts and pass totals; rates are divided later.
func tallyPair(summary *models.PairedQualitySummary, q *models.PairQuality, candidate, baseline *models.RunResult) {
	switch q.Outcome {
	case "win":
		summary.Wins++
	case "loss":
		summary.Losses++
	default:
		summary.Ties++
	}
	if candidate.Status == models.StatusPassed {
		summary.CandidatePassRate++
	}
	if baseline.Status == models.StatusPassed {
		summary.BaselinePassRate++
	}
}

func countPair(summary *models.SkillImpactTrialSummary, state string) {
	switch state {
	case models.PairComplete:
		summary.CompletePairs++
	case models.PairError:
		summary.ErrorPairs++
	case models.PairMismatched:
		summary.MismatchedPairs++
	default:
		summary.IncompletePairs++
	}
}

func meanAndSampleSD(values []float64) (float64, *float64) {
	var sum float64
	for _, v := range values {
		sum += v
	}
	mean := sum / float64(len(values))
	if len(values) < 2 {
		return mean, nil
	}
	var squares float64
	for _, v := range values {
		squares += (v - mean) * (v - mean)
	}
	sd := math.Sqrt(squares / float64(len(values)-1))
	return mean, &sd
}
