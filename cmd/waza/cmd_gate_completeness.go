package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/microsoft/waza/internal/models"
)

const (
	gateComplete    = "complete"
	gateUnavailable = "completeness_unavailable"
	gateIncomplete  = "incomplete_execution"
	gateOperational = "operational_failure"
)

// GateCompleteness describes the candidate's recorded execution, not the
// planned task inventory or the freshness of cached trials.
type GateCompleteness struct {
	Status                string   `json:"status"`
	Reasons               []string `json:"reasons,omitempty"`
	ObservedTasks         int      `json:"observed_tasks"`
	ObservedTrials        int      `json:"observed_trials"`
	ExpectedTrialsPerTask *int     `json:"expected_trials_per_task,omitempty"`
}

func assessGateCompleteness(enabled bool, current *models.EvaluationOutcome) *GateCompleteness {
	if !enabled {
		return nil
	}
	c := &GateCompleteness{Status: gateComplete, ObservedTasks: len(current.TestOutcomes)}
	expected := current.Setup.RunsPerTest
	if recordedRuns(expected) != nil {
		c.ExpectedTrialsPerTask = &expected
	} else {
		c.add(gateUnavailable, "expected_trials_unavailable")
	}
	switch {
	case current.TestOutcomes == nil:
		c.add(gateUnavailable, "task_records_unavailable")
	case c.ObservedTasks == 0:
		c.add(gateIncomplete, "empty_execution")
	}
	if incomplete, _ := current.Metadata["incomplete"].(bool); incomplete {
		c.add(gateIncomplete, "marked_incomplete")
	}
	if current.Digest.Errors > 0 {
		c.add(gateOperational, "task_or_trial_error")
	}
	if current.Digest.Skipped > 0 {
		c.add(gateIncomplete, "skipped_work")
	}
	if (current.TriggerMetrics != nil && current.TriggerMetrics.Errors > 0) ||
		slices.ContainsFunc(current.TriggerResults, func(r models.TriggerResult) bool { return r.ErrorMsg != "" }) {
		c.add(gateOperational, "trigger_error")
	}
	seen := make(map[string]bool, c.ObservedTasks)
	for _, task := range current.TestOutcomes {
		if strings.TrimSpace(task.TestID) == "" || seen[task.TestID] {
			c.add(gateIncomplete, "invalid_task_identity")
		}
		seen[task.TestID] = true
		c.checkTask(task)
	}
	return c
}

func (c *GateCompleteness) checkTask(task models.TestOutcome) {
	if task.HasOperationalError() {
		c.add(gateOperational, "task_or_trial_error")
	}
	c.checkStatus(task.Status)
	if task.Runs == nil {
		c.add(gateUnavailable, "trial_records_unavailable")
		return
	}
	c.ObservedTrials += len(task.Runs)
	expected := c.ExpectedTrialsPerTask
	if expected != nil && len(task.Runs) != *expected {
		c.add(gateIncomplete, "trial_coverage_mismatch")
	}
	seen := make(map[int]bool, len(task.Runs))
	for _, run := range task.Runs {
		c.checkStatus(run.Status)
		switch {
		case run.RunNumber == 0:
			c.add(gateUnavailable, "trial_identity_unavailable")
		case run.RunNumber < 0 || seen[run.RunNumber] || (expected != nil && run.RunNumber > *expected):
			c.add(gateIncomplete, "trial_coverage_mismatch")
		}
		seen[run.RunNumber] = true
	}
}

func (c *GateCompleteness) checkStatus(status models.Status) {
	switch status {
	case models.StatusPassed, models.StatusFailed, models.StatusError:
	case models.StatusSkipped:
		c.add(gateIncomplete, "skipped_work")
	default:
		c.add(gateUnavailable, "status_unavailable")
	}
}

func (c *GateCompleteness) add(status, reason string) {
	if !slices.Contains(c.Reasons, reason) {
		c.Reasons = append(c.Reasons, reason)
	}
	switch {
	case status == gateOperational, c.Status == gateComplete, c.Status == gateUnavailable && status == gateIncomplete:
		c.Status = status
	}
}

func (c *GateCompleteness) description() string {
	expected := "unavailable"
	if c.ExpectedTrialsPerTask != nil {
		expected = strconv.Itoa(*c.ExpectedTrialsPerTask)
	}
	msg := fmt.Sprintf("%s: %d task row(s), %d trial record(s); %s expected per task",
		c.Status, c.ObservedTasks, c.ObservedTrials, expected)
	if len(c.Reasons) > 0 {
		msg += " (" + strings.Join(c.Reasons, ", ") + ")"
	}
	return msg
}
