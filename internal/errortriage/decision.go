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

var errDecision = errors.New("agent output is not exactly one bounded error triage decision")

// A plan holds no evidence that docs already explain a group, so thin data is the only decline it supports.
var declineReasons = []string{"needs_more_data"}

type decisionItem struct {
	Type                string `json:"type"`
	SnapshotGeneratedAt string `json:"snapshot_generated_at"`
	Group               string `json:"group"`
	Title               string `json:"title"`
	Body                string `json:"body"`
	Decision            string `json:"decision"`
	// Reason stays raw because a null reason would decode as "" and pass as
	// none on a file decision.
	Reason jsontext.Value `json:"reason"`
	// gh-aw adds only these; any other member, such as "Decision", is ambiguous.
	OutputID  jsontext.Value `json:"output_id"`
	DependsOn jsontext.Value `json:"depends-on"`
}

// Approve returns the proposal to file only when the agent's single decision
// files the plan's current proposal: same snapshot, group, title and body.
// The body binds counts and dates that a same-second regeneration can change.
// A decline binds the same way, so one made against an older plan is stale,
// not a verdict on the current proposal. The proposal comes from the
// recomputed plan, never from agent text, and malformed or ambiguous agent
// output is an error rather than a decline.
func Approve(plan Plan, agentOutput []byte) (*Proposal, string, error) {
	var envelope struct {
		Items []jsontext.Value `json:"items"`
	}
	if len(agentOutput) > MaxAgentOutputBytes || jsonv2.Unmarshal(agentOutput, &envelope) != nil {
		return nil, "", errDecision
	}
	var decisions []decisionItem
	for _, raw := range envelope.Items {
		var head, item = map[string]any{}, decisionItem{} // Only decision items decode strictly; other outputs keep their own members.
		if jsonv2.Unmarshal(raw, &head) != nil || head["type"] == DecisionItemType && jsonv2.Unmarshal(raw, &item, jsonv2.RejectUnknownMembers(true)) != nil {
			return nil, "", errDecision
		} else if head["type"] == DecisionItemType {
			decisions = append(decisions, item)
		}
	}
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
	return (files || declines) && d.SnapshotGeneratedAt != "" && d.Group != "" && d.Title != "" && d.Body != ""
}

// current returns the plan's proposal the decision names, or nil when the
// plan changed after the agent read it.
func (d decisionItem) current(plan Plan) *Proposal {
	if d.SnapshotGeneratedAt != plan.SnapshotGeneratedAt {
		return nil
	}
	for _, action := range plan.Actions {
		if action.Action == "propose" && d.Group == action.Group && d.Title == action.Proposal.Title && d.Body == action.Proposal.Body {
			return action.Proposal
		}
	}
	return nil
}
