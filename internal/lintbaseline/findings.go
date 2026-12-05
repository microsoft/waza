package lintbaseline

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
)

type Finding struct {
	FromLinter string
	Text       string
	Pos        struct {
		Filename string
		Line     int
		Column   int
	}
}

var complexityFinding = regexp.MustCompile(fmt.Sprintf("^cyclomatic complexity ([0-9]+) of func `(.+)` is high \\(> %d\\)$", Threshold))

func Filter(root string, data []byte, baseline Baseline) ([]Finding, error) {
	if err := validate(baseline); err != nil {
		return nil, err
	}
	var report struct {
		Issues []Finding
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("decode full-tree lint findings: %w", err)
	}
	// An absent Issues field is not a certified empty report.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("decode full-tree lint report fields: %w", err)
	}
	if _, ok := fields["Issues"]; !ok {
		return nil, fmt.Errorf("full-tree lint report lacks Issues")
	}
	expected := entryMap(baseline.Entries)
	measured := map[string]map[string]int{}
	var remaining []Finding
	for _, issue := range report.Issues {
		admitted, err := admitFinding(root, issue, expected, measured)
		if err != nil {
			return nil, err
		}
		if !admitted {
			remaining = append(remaining, issue)
		}
	}
	return remaining, nil
}

func admitFinding(root string, issue Finding, expected map[string]int, measured map[string]map[string]int) (bool, error) {
	if issue.FromLinter != "gocyclo" {
		return false, nil
	}
	match := complexityFinding.FindStringSubmatch(issue.Text)
	if match == nil {
		return false, fmt.Errorf("unrecognized pinned gocyclo finding: %s", issue.Text)
	}
	file := issue.Pos.Filename
	if !filepath.IsAbs(file) {
		file = filepath.Join(root, file)
	}
	relative, err := filepath.Rel(root, file)
	if err != nil || !filepath.IsLocal(relative) {
		return false, fmt.Errorf("gocyclo finding outside repository: %s", file)
	}
	value, err := strconv.Atoi(match[1])
	if err != nil {
		return false, fmt.Errorf("invalid gocyclo complexity: %w", err)
	}
	identity := filepath.ToSlash(relative) + ":" + match[2]
	recorded, exists := expected[identity]
	if !exists || recorded != value {
		return false, nil
	}
	actual, found := measured[relative]
	if !found {
		entries, err := MeasureFile(root, relative)
		if err != nil {
			return false, err
		}
		actual = entryMap(entries)
		measured[relative] = actual
	}
	return actual[identity] == value, nil
}
