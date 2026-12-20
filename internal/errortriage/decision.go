package errortriage

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
)

// DecisionItemType is the gh-aw safe-output item a triage agent writes, and
// MaxAgentOutputBytes bounds the agent output file before decoding.
const (
	DecisionItemType    = "file_error_group_issue"
	MaxAgentOutputBytes = 64 << 10
)

// Outcomes of Approve. Stale means the plan changed after the agent read it.
const (
	OutcomeFile     = "file"
	OutcomeDeclined = "declined"
	OutcomeStale    = "stale"
)

var (
	errDecision    = errors.New("agent output is not exactly one bounded error triage decision")
	declineReasons = []string{"not_actionable", "needs_more_data"}
)

type decisionItem struct {
	Type                string `json:"type"`
	SnapshotGeneratedAt string `json:"snapshot_generated_at"`
	Group               string `json:"group"`
	Title               string `json:"title"`
	Decision            string `json:"decision"`
	Reason              string `json:"reason"`
}

// Approve returns the proposal to file only when the agent's single decision
// files the plan's current proposal: same snapshot, group and exact title.
// The proposal comes from the recomputed plan, never from agent text, and
// malformed or ambiguous agent output is an error rather than a decline.
func Approve(plan Plan, agentOutput []byte) (*Proposal, string, error) {
	var envelope struct {
		Items []decisionItem `json:"items"`
	}
	if len(agentOutput) > MaxAgentOutputBytes || jsonv2.Unmarshal(agentOutput, &envelope) != nil {
		return nil, "", errDecision
	}
	decisions := slices.DeleteFunc(envelope.Items, func(item decisionItem) bool { return item.Type != DecisionItemType })
	if len(decisions) != 1 {
		return nil, "", errDecision
	}
	decision := decisions[0]
	switch {
	case decision.Decision == "decline" && slices.Contains(declineReasons, decision.Reason):
		return nil, OutcomeDeclined, nil
	case decision.Decision != "file" || decision.Reason != "":
		return nil, "", errDecision
	}
	for _, action := range plan.Actions {
		if action.Action == "propose" && decision.SnapshotGeneratedAt == plan.SnapshotGeneratedAt &&
			decision.Group == action.Group && decision.Title == action.Proposal.Title {
			return action.Proposal, OutcomeFile, nil
		}
	}
	return nil, OutcomeStale, nil
}
