package main

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
)

func TestPrintUsageSummaryKeepsFractionalRequests(t *testing.T) {
	tests := []struct {
		name     string
		requests float64
		want     string
	}{
		{name: "tiny nonzero 0.001", requests: 0.001, want: "0.001"},
		{name: "rounding boundary 0.005", requests: 0.005, want: "0.01"},
		{name: "accumulated 0.1+0.2", requests: 0.1 + 0.2, want: "0.3"},
		{name: "0.33", requests: 0.33, want: "0.33"},
		{name: "0.66", requests: 0.66, want: "0.66"},
		{name: "0.99", requests: 0.33 + 0.33 + 0.33, want: "0.99"},
		{name: "1.25", requests: 1.25, want: "1.25"},
		{name: "7.5", requests: 7.5, want: "7.5"},
		{name: "10", requests: 10, want: "10"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			printUsageSummary(&out, &models.UsageStats{PremiumRequests: tt.requests})

			assert.Regexp(t, `(?m)^  Premium Requests: +`+regexp.QuoteMeta(tt.want)+`$`, out.String())
		})
	}
}

func TestPrintModelComparisonKeepsFractionalRequests(t *testing.T) {
	out := captureStdout(t, func() {
		printModelComparison([]modelResult{
			{
				modelID: "claude-haiku-4.5",
				outcome: &models.EvaluationOutcome{
					Digest: models.OutcomeDigest{Usage: &models.UsageStats{PremiumRequests: 0.33}},
				},
			},
			{
				modelID: "gpt-4.1-mini",
				outcome: &models.EvaluationOutcome{
					Digest: models.OutcomeDigest{Usage: &models.UsageStats{PremiumRequests: 0.001}},
				},
			},
		})
	})

	assert.Regexp(t, `(?m)claude-haiku-4\.5 .* 0\.33$`, out)
	assert.Regexp(t, `(?m)gpt-4\.1-mini .* 0\.001$`, out)
}

// The per-model Requests column is an API request count (an SDK int64), while
// Premium Requests is the fractional premium cost, so they format differently.
func TestPrintUsageSummaryPerModelRequestsAreCounts(t *testing.T) {
	var out bytes.Buffer
	printUsageSummary(&out, &models.UsageStats{
		PremiumRequests: 0.33,
		ModelMetrics: map[string]models.ModelUsage{
			"claude-haiku-4.5": {InputTokens: 100, OutputTokens: 50, RequestCount: 3, RequestCost: 0.33},
			"gpt-4.1":          {InputTokens: 200, OutputTokens: 80, RequestCount: 3, RequestCost: 0},
		},
	})
	text := out.String()

	assert.Regexp(t, `(?m)^  Premium Requests: +0\.33$`, text)
	assert.Regexp(t, `(?m)^  claude-haiku-4\.5 +100 +50 +3 +n/a$`, text)
	assert.Regexp(t, `(?m)^  gpt-4\.1 +200 +80 +3 +n/a$`, text)
	assert.NotRegexp(t, `(?m)^  (claude-haiku-4\.5|gpt-4\.1) .* 0(\.33)? +n/a$`, text)
}
