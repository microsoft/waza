package reporting

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/microsoft/waza/internal/models"
)

// JUnit XML schema types

// JUnitTestSuites is the top-level container.
type JUnitTestSuites struct {
	XMLName    xml.Name         `xml:"testsuites"`
	Tests      int              `xml:"tests,attr"`
	Failures   int              `xml:"failures,attr"`
	Errors     int              `xml:"errors,attr"`
	Time       float64          `xml:"time,attr"`
	TestSuites []JUnitTestSuite `xml:"testsuite"`
}

// JUnitTestSuite maps to one evaluation run.
type JUnitTestSuite struct {
	XMLName    xml.Name        `xml:"testsuite"`
	Name       string          `xml:"name,attr"`
	Tests      int             `xml:"tests,attr"`
	Failures   int             `xml:"failures,attr"`
	Errors     int             `xml:"errors,attr"`
	Skipped    int             `xml:"skipped,attr"`
	Time       float64         `xml:"time,attr"`
	Timestamp  string          `xml:"timestamp,attr"`
	Properties []JUnitProperty `xml:"properties>property,omitempty"`
	TestCases  []JUnitTestCase `xml:"testcase"`
}

// JUnitTestCase maps to one eval task.
type JUnitTestCase struct {
	XMLName   xml.Name      `xml:"testcase"`
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	Time      float64       `xml:"time,attr"`
	Failure   *JUnitFailure `xml:"failure,omitempty"`
	Error     *JUnitError   `xml:"error,omitempty"`
	Skipped   *JUnitSkipped `xml:"skipped,omitempty"`
}

// JUnitFailure represents a test assertion failure.
type JUnitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// JUnitError represents an unexpected error during test execution.
type JUnitError struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// JUnitSkipped marks a test as skipped.
type JUnitSkipped struct {
	Message string `xml:"message,attr,omitempty"`
}

// JUnitProperty is a key-value metadata entry.
type JUnitProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type JUnitOutcome struct {
	Outcome             *models.EvaluationOutcome
	RequestedModelCount int
}

// ConvertToJUnit converts an EvaluationOutcome to JUnit XML format.
func ConvertToJUnit(outcome *models.EvaluationOutcome) *JUnitTestSuites {
	suites, _ := ConvertToJUnitOutcomes([]JUnitOutcome{{Outcome: outcome}})
	return suites
}

func ConvertToJUnitOutcomes(outcomes []JUnitOutcome) (*JUnitTestSuites, bool) {
	report := &JUnitTestSuites{}
	typeCounts := make(map[string]int, len(outcomes))
	for _, item := range outcomes {
		if item.Outcome == nil {
			continue
		}
		typeCounts[junitSuiteIdentityKey(item.Outcome, item.RequestedModelCount > 1)]++
	}
	typeOccurrences := make(map[string]int, len(typeCounts))
	usedFallback := false

	for _, item := range outcomes {
		outcome := item.Outcome
		if outcome == nil {
			continue
		}
		key := junitSuiteIdentityKey(outcome, item.RequestedModelCount > 1)
		typeOccurrences[key]++
		suiteOccurrence := 0
		if typeCounts[key] > 1 {
			suiteOccurrence = typeOccurrences[key]
			usedFallback = true
		}
		suite := convertOutcomeToJUnitSuite(outcome, item.RequestedModelCount > 1, suiteOccurrence)
		report.TestSuites = append(report.TestSuites, suite)
		report.Tests += suite.Tests
		report.Failures += suite.Failures
		report.Errors += suite.Errors
		report.Time += suite.Time
		if len(suite.TestCases) == 0 {
			continue
		}
		if strings.Contains(suite.TestCases[0].Name, ";occurrence=") {
			usedFallback = true
		} else {
			for _, tc := range suite.TestCases[1:] {
				if strings.Contains(tc.Name, ";occurrence=") {
					usedFallback = true
					break
				}
			}
		}
	}
	return report, usedFallback
}

func convertOutcomeToJUnitSuite(outcome *models.EvaluationOutcome, multiModel bool, suiteOccurrence int) JUnitTestSuite {
	durationSec := float64(outcome.Digest.DurationMs) / 1000.0
	name := outcome.BenchName
	if multiModel {
		name = fmt.Sprintf("%s [model=%s]", outcome.BenchName, url.QueryEscape(outcome.Setup.ModelID))
	}

	suite := JUnitTestSuite{
		Name:      name,
		Tests:     outcome.Digest.TotalTests,
		Failures:  outcome.Digest.Failed,
		Errors:    outcome.Digest.Errors,
		Skipped:   outcome.Digest.Skipped,
		Time:      durationSec,
		Timestamp: outcome.Timestamp.Format(time.RFC3339),
		Properties: []JUnitProperty{
			{Name: "skill", Value: outcome.SkillTested},
			{Name: "model", Value: outcome.Setup.ModelID},
			{Name: "engine", Value: outcome.Setup.EngineType},
			{Name: "score", Value: fmt.Sprintf("%.4f", outcome.Digest.EffectiveScore())},
		},
	}

	taskCounts := make(map[string]int, len(outcome.TestOutcomes))
	for _, to := range outcome.TestOutcomes {
		taskCounts[to.TestID]++
	}
	taskOccurrences := make(map[string]int, len(taskCounts))
	classname := outcome.SkillTested
	if strings.TrimSpace(classname) == "" {
		classname = outcome.BenchName
	}
	if strings.TrimSpace(classname) == "" {
		classname = "waza"
	}
	for _, to := range outcome.TestOutcomes {
		taskOccurrences[to.TestID]++
		occurrence := 0
		if to.TestID == "" || taskCounts[to.TestID] > 1 {
			occurrence = taskOccurrences[to.TestID]
		}
		tc := convertTestOutcome(classname, &to, outcome, multiModel, occurrence, suiteOccurrence)
		suite.TestCases = append(suite.TestCases, tc)
	}
	return suite
}

func convertTestOutcome(classname string, to *models.TestOutcome, outcome *models.EvaluationOutcome, multiModel bool, occurrence, suiteOccurrence int) JUnitTestCase {
	// Compute duration from stats or runs
	var durationSec float64
	if to.Stats != nil && to.Stats.AvgDurationMs > 0 {
		durationSec = float64(to.Stats.AvgDurationMs) / 1000.0
	} else if len(to.Runs) > 0 {
		var totalMs int64
		for _, r := range to.Runs {
			totalMs += r.DurationMs
		}
		durationSec = float64(totalMs) / float64(len(to.Runs)) / 1000.0
	}

	name := "eval=" + url.QueryEscape(outcome.BenchName) +
		";skill=" + url.QueryEscape(outcome.SkillTested) +
		";"
	if multiModel {
		name += "model=" + url.QueryEscape(outcome.Setup.ModelID) + ";"
	}
	name += "task=" + url.QueryEscape(to.TestID)
	if occurrence > 0 {
		name += fmt.Sprintf(";occurrence=%d", occurrence)
	}
	if suiteOccurrence > 0 {
		name += fmt.Sprintf(";suite=%d", suiteOccurrence)
	}

	tc := JUnitTestCase{
		Name:      name,
		Classname: classname,
		Time:      durationSec,
	}

	switch to.Status {
	case models.StatusFailed:
		tc.Failure = buildFailure(to)
	case models.StatusError:
		tc.Error = buildError(to)
	case models.StatusSkipped:
		tc.Skipped = &JUnitSkipped{Message: "grading skipped"}
	}

	return tc
}

func junitSuiteIdentityKey(outcome *models.EvaluationOutcome, multiModel bool) string {
	key := url.QueryEscape(outcome.BenchName) + "\x00" +
		url.QueryEscape(outcome.SkillTested)
	if multiModel {
		key += "\x00" + url.QueryEscape(outcome.Setup.ModelID)
	}
	return key
}

func buildFailure(to *models.TestOutcome) *JUnitFailure {
	// Collect failed graders from the first failed run
	var details string
	for _, run := range to.Runs {
		if run.Status != models.StatusPassed {
			details = formatFailedGraders(run.Validations)
			break
		}
	}

	score := 0.0
	if to.Stats != nil {
		score = to.Stats.EffectiveScore()
	}

	return &JUnitFailure{
		Message: fmt.Sprintf("%s: score=%.2f", to.DisplayName, score),
		Type:    "GraderFailure",
		Body:    details,
	}
}

func buildError(to *models.TestOutcome) *JUnitError {
	var msg string
	for _, run := range to.Runs {
		if run.ErrorMsg != "" {
			msg = run.ErrorMsg
			break
		}
	}
	if msg == "" {
		msg = "execution error"
	}

	return &JUnitError{
		Message: msg,
		Type:    "ExecutionError",
	}
}

func formatFailedGraders(validations map[string]models.GraderResults) string {
	if len(validations) == 0 {
		return ""
	}

	// Sort for deterministic output
	names := make([]string, 0, len(validations))
	for name := range validations {
		names = append(names, name)
	}
	sort.Strings(names)

	var result string
	for _, name := range names {
		g := validations[name]
		if !g.Passed {
			result += fmt.Sprintf("[FAIL] %s (%s): score=%.2f — %s\n", name, g.Type, g.Score, g.Feedback)
		}
	}
	return result
}

// WriteJUnitXML writes JUnit XML to the specified file path.
func WriteJUnitXML(outcome *models.EvaluationOutcome, path string) error {
	return writeJUnitXML(ConvertToJUnit(outcome), path)
}

func WriteJUnitXMLReport(suites *JUnitTestSuites, path string) error {
	return writeJUnitXML(suites, path)
}

func writeJUnitXML(suites *JUnitTestSuites, path string) error {
	data, err := xml.MarshalIndent(suites, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling JUnit XML: %w", err)
	}

	output := append([]byte(xml.Header), data...)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("creating JUnit XML directory: %w", err)
	}
	return os.WriteFile(path, output, 0644)
}
