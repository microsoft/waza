package scripts

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestGHAWLockJobTimeouts(t *testing.T) {
	// gh-aw does not emit a bound for these existing jobs (#1341).
	// Remove entries as compiler support lands; do not extend the baseline.
	baseline := map[string][]string{
		"ci-doctor.lock.yml":                   {"activation", "ci_doctor_effect", "conclusion", "pre_activation"},
		"functional-pragmatist.lock.yml":       {"activation", "conclusion", "pre_activation"},
		"go-fan.lock.yml":                      {"activation", "conclusion", "pre_activation"},
		"repository-quality-reviewer.lock.yml": {"activation", "conclusion", "pre_activation"},
		"typist.lock.yml":                      {"activation", "conclusion", "pre_activation"},
		"waza-ci-coach.lock.yml":               {"activation", "conclusion", "publish_ci_coach_report"},
		"waza-decision-review.lock.yml":        {"activation", "apply_decision_review", "conclusion", "pre_activation"},
		"waza-planner.lock.yml":                {"activation", "apply_release_plan", "conclusion"},
		"waza-standup.lock.yml":                {"activation", "conclusion", "publish_standup_report"},
		"waza-triage.lock.yml":                 {"activation", "apply_triage", "conclusion"},
		"waza-watchdog.lock.yml":               {"activation", "conclusion", "publish_watchdog_report"},
	}
	locks, err := filepath.Glob(filepath.Join("..", "workflows", "*.lock.yml"))
	require.NoError(t, err)
	require.NotEmpty(t, locks)
	for _, path := range locks {
		name := filepath.Base(path)
		want := baseline[name]
		delete(baseline, name)
		t.Run(name, func(t *testing.T) {
			source, err := os.ReadFile(path)
			require.NoError(t, err)
			jobs := unboundedGHAWJobs(t, source)
			require.Equal(t, want, jobs, "bound new jobs in the workflow source and remove obsolete exceptions")
		})
	}
	require.Empty(t, baseline, "remove exceptions for deleted workflow locks")
}

func unboundedGHAWJobs(t *testing.T, source []byte) []string {
	t.Helper()
	type step struct {
		Timeout any `yaml:"timeout-minutes"`
	}
	var workflow struct {
		Jobs map[string]struct {
			Timeout any    `yaml:"timeout-minutes"`
			Steps   []step `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(source, &workflow))
	require.NotEmpty(t, workflow.Jobs)
	bounded := func(timeout any) bool {
		minutes, ok := timeout.(int)
		return ok && minutes > 0 && minutes <= 360
	}
	var jobs []string
	for name, job := range workflow.Jobs {
		if !bounded(job.Timeout) && (len(job.Steps) == 0 || slices.ContainsFunc(job.Steps, func(s step) bool {
			return !bounded(s.Timeout)
		})) {
			jobs = append(jobs, name)
		}
	}
	slices.Sort(jobs)
	return jobs
}

func TestGHAWLockTimeoutControls(t *testing.T) {
	source := []byte(`jobs:
  bounded-job:
    timeout-minutes: 12
    steps: [{name: Download agent output artifact}, {timeout-minutes: 8}]
  bounded-steps:
    steps: [{timeout-minutes: 3}, {timeout-minutes: 8}]
  unbounded-download:
    steps: [{name: Download agent output artifact}, {timeout-minutes: 8}]
  invalid-bound:
    timeout-minutes: 0
    steps: [{timeout-minutes: "8"}]
  missing-steps:
    runs-on: ubuntu-latest
`)
	require.Equal(t, []string{"invalid-bound", "missing-steps", "unbounded-download"}, unboundedGHAWJobs(t, source))
}
