package errortriage

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/microsoft/waza/schemas"
)

// Issue index bounds. MaxIssueBodyBytes admits any GitHub issue body, which
// is at most 65,536 characters of up to four bytes each. GroupLabel is the
// label a maintainer applies to an issue that tracks an error group. Markers
// on unlabeled issues are ignored, so anyone who can open an issue cannot
// suppress a real proposal by forging a marker.
const (
	MaxIssues          = 1000
	MaxIssueBodyBytes  = 4 * 65536
	MaxIssueIndexBytes = 16 << 20
	GroupLabel         = "telemetry:error-group"
	markerPrefix       = "<!-- waza-error-group: "
	markerSuffix       = " -->"
)

var errIssueIndex = errors.New("issue index is not a bounded gh issue list result")

// Issue is all the planner keeps of a GitHub issue. Its text is discarded
// after marker matching, so no issue content can reach a plan.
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

// taxonomyEntries maps each grouping tuple to its static taxonomy entry.
var taxonomyEntries = sync.OnceValues(func() (map[string]taxonomyEntry, error) {
	entries := map[string]taxonomyEntry{}
	for _, document := range []string{schemas.UsageErrorTelemetryTaxonomyJSON, schemas.UsageErrorTelemetryTaxonomy11JSON} {
		var taxonomy struct {
			Entries []struct {
				taxonomyEntry `json:",inline"`
				Coordinates   []Group `json:"coordinates"`
			} `json:"entries"`
		}
		if err := jsonv2.Unmarshal([]byte(document), &taxonomy); err != nil {
			return nil, err
		}
		for _, entry := range taxonomy.Entries {
			for _, coordinate := range entry.Coordinates {
				entries[coordinate.Key()] = entry.taxonomyEntry
			}
		}
	}
	return entries, nil
})

// ParseIssueIndex reads `gh issue list --json number,state,labels,body`
// output. Only exact whole-line markers for a taxonomy coordinate, on issues
// carrying GroupLabel, link an issue to a group.
func ParseIssueIndex(body []byte) ([]Issue, error) {
	if len(body) > MaxIssueIndexBytes {
		return nil, errIssueIndex
	}
	var raw []struct {
		Number int           `json:"number"`
		State  string        `json:"state"`
		Labels *[]issueLabel `json:"labels"`
		Body   *string       `json:"body"`
	}
	if jsonv2.Unmarshal(body, &raw) != nil || raw == nil || len(raw) > MaxIssues {
		return nil, errIssueIndex
	}
	known, err := taxonomyEntries()
	if err != nil {
		return nil, err
	}
	issues := make([]Issue, 0, len(raw))
	for _, item := range raw {
		if item.Number < 1 || (item.State != "OPEN" && item.State != "CLOSED") || item.Labels == nil || item.Body == nil ||
			len(*item.Body) > MaxIssueBodyBytes || slices.ContainsFunc(*item.Labels, func(label issueLabel) bool { return label.Name == "" }) {
			return nil, errIssueIndex
		}
		issue := Issue{Number: item.Number, Open: item.State == "OPEN"}
		if slices.ContainsFunc(*item.Labels, func(label issueLabel) bool { return label.Name == GroupLabel }) {
			issue.Groups = markedGroups(*item.Body, known)
		}
		issues = append(issues, issue)
	}
	return issues, nil
}

func markedGroups(body string, known map[string]taxonomyEntry) []string {
	var groups []string
	for line := range strings.Lines(body) {
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		key, hasPrefix := strings.CutPrefix(line, markerPrefix)
		key, hasSuffix := strings.CutSuffix(key, markerSuffix)
		if _, isKnown := known[key]; hasPrefix && hasSuffix && isKnown {
			groups = append(groups, key)
		}
	}
	return groups
}
