package errortriage

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/microsoft/waza/schemas"
)

// PlanVersion is the version of the plan BuildPlan writes. Expected
// configuration errors need more occurrences before a proposal because their
// usual fix is documentation rather than code.
const (
	PlanVersion            = "1.0"
	OperationalThreshold   = 10
	ConfigurationThreshold = 50
)

// thresholds omits unknown classifications so they are never proposed.
var thresholds = map[string]int{"operational": OperationalThreshold, "expected_configuration": ConfigurationThreshold}

var (
	errUnknownGroup  = errors.New("error groups snapshot names a group outside the taxonomy")
	errPlanInvariant = errors.New("triage plan repeats a group or labels a proposal for another group")
)

// Plan is the only input a PM triage agent acts on: one action per group.
type Plan struct {
	PlanVersion         string   `json:"plan_version"`
	SnapshotGeneratedAt string   `json:"snapshot_generated_at"`
	WindowDays          int      `json:"window_days"`
	Actions             []Action `json:"actions"`
}

// Action is link, propose, defer or skip.
type Action struct {
	Action         string    `json:"action"`
	Group          string    `json:"group"`
	Occurrences    int       `json:"occurrences"`
	Classification string    `json:"classification"`
	Issue          *IssueRef `json:"issue,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	Proposal       *Proposal `json:"proposal,omitempty"`
}

// IssueRef names the issue a group links to.
type IssueRef struct {
	Number int    `json:"number"`
	State  string `json:"state"`
}

// Proposal is a new issue built only from identifiers, counts, dates and fixed text.
type Proposal struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Labels []string `json:"labels"`
}

const proposalBody = "Usage telemetry recorded %d occurrences of `%s` error `%s` (stage %s, taxonomy %s) from %s to %s. " +
	"Category %s, severity %s, classification %s.\n\n" +
	"Occurrences count events, not users. The group carries no message, path, version or user identifier, " +
	"so reproduce it before changing behavior. The labels link this issue to the group; keep them while it tracks it.\n"

// BuildPlan returns one action per group in tuple order, following the link,
// propose, defer and skip rules in docs/USAGE-TELEMETRY.md.
func BuildPlan(snapshot Snapshot, issues []Issue) (Plan, error) {
	index, err := loadTaxonomy()
	if err != nil {
		return Plan{}, err
	}
	open, closed := issuesByGroup(issues)
	groups := slices.SortedFunc(slices.Values(snapshot.Groups), func(a, b Group) int { return strings.Compare(a.Key(), b.Key()) })
	plan := Plan{PlanVersion: PlanVersion, SnapshotGeneratedAt: snapshot.GeneratedAt, WindowDays: int(snapshot.WindowDays), Actions: make([]Action, 0, len(groups))}
	chosen := -1
	for _, group := range groups {
		entry, ok := index.byKey[group.Key()]
		if !ok {
			return Plan{}, errUnknownGroup
		}
		action := Action{Group: group.Key(), Occurrences: int(group.Occurrences), Classification: entry.Classification}
		limit, eligible := thresholds[entry.Classification]
		switch {
		case open[group.Key()] > 0:
			action.Action, action.Issue = "link", &IssueRef{Number: open[group.Key()], State: "open"}
		case closed[group.Key()] > 0:
			action.Action, action.Issue = "link", &IssueRef{Number: closed[group.Key()], State: "closed"}
		case !eligible || action.Occurrences < limit:
			action.Action, action.Reason = "skip", "below_threshold"
		default:
			action.Action, action.Reason = "defer", "one_proposal_per_run"
			if chosen < 0 || action.Occurrences > plan.Actions[chosen].Occurrences {
				chosen = len(plan.Actions)
			}
		}
		plan.Actions = append(plan.Actions, action)
	}
	if chosen >= 0 {
		group, entry := groups[chosen], index.byKey[groups[chosen].Key()]
		plan.Actions[chosen].Action, plan.Actions[chosen].Reason = "propose", ""
		plan.Actions[chosen].Proposal = &Proposal{
			Title: fmt.Sprintf("Investigate %s error %s", group.Command, group.ErrorCode),
			Body: fmt.Sprintf(proposalBody, group.Occurrences, group.Command, group.ErrorCode, group.ErrorStage, group.TaxonomyVersion,
				group.FirstSeen, group.LastSeen, entry.Category, entry.Severity, entry.Classification),
			Labels: []string{GroupLabel, GroupLabelPrefix + group.ErrorCode},
		}
	}
	return plan, nil
}

// MarshalPlan writes a plan as indented JSON only when it satisfies schema 1.0
// and the invariants the schema cannot express, so a planner regression fails
// the workflow before any agent reads the plan.
func MarshalPlan(plan Plan) ([]byte, error) {
	out, err := jsonv2.Marshal(plan, jsontext.Multiline(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, err
	}
	if err := schemas.ValidateUsageErrorTriagePlan(out); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(plan.Actions))
	for _, action := range plan.Actions {
		// The schema pins groups to four-part tuples and proposals to two labels.
		if seen[action.Group] || action.Proposal != nil && action.Proposal.Labels[1] != GroupLabelPrefix+strings.Split(action.Group, "/")[2] {
			return nil, errPlanInvariant
		}
		seen[action.Group] = true
	}
	return append(out, '\n'), nil
}

func issuesByGroup(issues []Issue) (open, closed map[string]int) {
	open, closed = map[string]int{}, map[string]int{}
	for _, issue := range issues {
		index := closed
		if issue.Open {
			index = open
		}
		for _, group := range issue.Groups {
			if current, ok := index[group]; !ok || issue.Number < current {
				index[group] = issue.Number
			}
		}
	}
	return open, closed
}
