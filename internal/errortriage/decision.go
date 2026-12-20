package errortriage

import (
	"encoding/json/jsontext"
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
	// Reason stays raw because a null reason would decode as "" and pass as
	// none on a file decision.
	Reason jsontext.Value `json:"reason"`
}

// Approve returns the proposal to file only when the agent's single decision
// files the plan's current proposal: same snapshot, group and exact title.
// A decline binds the same way, so one made against an older plan is stale,
// not a verdict on the current proposal. The proposal comes from the
// recomputed plan, never from agent text, and malformed or ambiguous agent
// output is an error rather than a decline.
func Approve(plan Plan, agentOutput []byte) (*Proposal, string, error) {
	var envelope struct {
		Items []decisionItem `json:"items"`
	}
	if len(agentOutput) > MaxAgentOutputBytes || jsonv2.Unmarshal(agentOutput, &envelope) != nil {
		return nil, "", errDecision
	}
	decisions := slices.DeleteFunc(envelope.Items, func(item decisionItem) bool { return item.Type != DecisionItemType })
	if len(decisions) != 1 || !decisions[0].wellFormed() {
		return nil, "", errDecision
	}
	switch proposal := decisions[0].current(plan); {
	case proposal == nil:
		return nil, OutcomeStale, nil
	case decisions[0].Decision == "decline":
		return nil, OutcomeDeclined, nil
	default:
		return proposal, OutcomeFile, nil
	}
}

// wellFormed rejects omitted and null members, which decode as "": no plan
// value equals "", so they would otherwise read as a stale decision.
func (d decisionItem) wellFormed() bool {
	var reason string
	files := d.Decision == "file" && d.Reason == nil
	declines := d.Decision == "decline" && jsonv2.Unmarshal(d.Reason, &reason) == nil && slices.Contains(declineReasons, reason)
	return (files || declines) && d.SnapshotGeneratedAt != "" && d.Group != "" && d.Title != ""
}

// current returns the plan's proposal the decision names, or nil when the
// plan changed after the agent read it.
func (d decisionItem) current(plan Plan) *Proposal {
	if d.SnapshotGeneratedAt != plan.SnapshotGeneratedAt {
		return nil
	}
	for _, action := range plan.Actions {
		if action.Action == "propose" && d.Group == action.Group && d.Title == action.Proposal.Title {
			return action.Proposal
		}
	}
	return nil
}
