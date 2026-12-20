package errortriage

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/microsoft/waza/schemas"
)

// Issue index bounds and labels. An issue tracks a group only through labels,
// which only maintainers can apply: GroupLabel plus GroupLabelPrefix followed
// by the group's error code. Issue text is never read, because its author can
// still edit it after a maintainer labels the issue.
const (
	MaxIssues          = 1000
	MaxIssueIndexBytes = 16 << 20
	GroupLabel         = "telemetry:error-group"
	GroupLabelPrefix   = "error-group:"
)

var (
	errIssueIndex    = errors.New("issue index is not a bounded gh issue list result")
	errTaxonomyCodes = errors.New("taxonomy names an error code in more than one group")
)

// Issue is all the planner keeps of a GitHub issue.
type Issue struct {
	Number int
	Open   bool
	Groups []string
}

type issueLabel struct {
	Name string `json:"name"`
}

type taxonomyEntry struct {
	Category       string `json:"category"`
	Severity       string `json:"severity"`
	Classification string `json:"classification"`
}

type taxonomy struct {
	byKey  map[string]taxonomyEntry
	byCode map[string]string
}

// loadTaxonomy indexes the static taxonomy entries by grouping tuple and by
// error code. A per-group label names only the code, so each code must belong
// to exactly one group.
var loadTaxonomy = sync.OnceValues(func() (taxonomy, error) {
	index := taxonomy{byKey: map[string]taxonomyEntry{}, byCode: map[string]string{}}
	for _, document := range []string{schemas.UsageErrorTelemetryTaxonomyJSON, schemas.UsageErrorTelemetryTaxonomy11JSON} {
		var parsed struct {
			Entries []struct {
				taxonomyEntry `json:",inline"`
				Coordinates   []Group `json:"coordinates"`
			} `json:"entries"`
		}
		if err := jsonv2.Unmarshal([]byte(document), &parsed); err != nil {
			return taxonomy{}, err
		}
		for _, entry := range parsed.Entries {
			for _, coordinate := range entry.Coordinates {
				if key, seen := index.byCode[coordinate.ErrorCode]; seen && key != coordinate.Key() {
					return taxonomy{}, errTaxonomyCodes
				}
				index.byKey[coordinate.Key()] = entry.taxonomyEntry
				index.byCode[coordinate.ErrorCode] = coordinate.Key()
			}
		}
	}
	return index, nil
})

// ParseIssueIndex reads `gh issue list --json number,state,labels` output.
func ParseIssueIndex(body []byte) ([]Issue, error) {
	if len(body) > MaxIssueIndexBytes {
		return nil, errIssueIndex
	}
	var raw []struct {
		Number int           `json:"number"`
		State  string        `json:"state"`
		Labels *[]issueLabel `json:"labels"`
	}
	if jsonv2.Unmarshal(body, &raw) != nil || raw == nil || len(raw) > MaxIssues {
		return nil, errIssueIndex
	}
	index, err := loadTaxonomy()
	if err != nil {
		return nil, err
	}
	issues := make([]Issue, 0, len(raw))
	for _, item := range raw {
		if item.Number < 1 || (item.State != "OPEN" && item.State != "CLOSED") || item.Labels == nil ||
			slices.ContainsFunc(*item.Labels, func(label issueLabel) bool { return label.Name == "" }) {
			return nil, errIssueIndex
		}
		issue := Issue{Number: item.Number, Open: item.State == "OPEN"}
		if slices.ContainsFunc(*item.Labels, func(label issueLabel) bool { return label.Name == GroupLabel }) {
			issue.Groups = groupsFromLabels(*item.Labels, index.byCode)
		}
		issues = append(issues, issue)
	}
	return issues, nil
}

func groupsFromLabels(labels []issueLabel, byCode map[string]string) (groups []string) {
	for _, label := range labels {
		code, isGroupLabel := strings.CutPrefix(label.Name, GroupLabelPrefix)
		if key, known := byCode[code]; isGroupLabel && known {
			groups = append(groups, key)
		}
	}
	return groups
}
