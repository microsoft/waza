package main

import (
	"bytes"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
)

func TestPrintUsageSummaryKeepsFractionalRequests(t *testing.T) {
	tests := []struct {
		requests float64
		want     string
	}{
		{requests: 0.33, want: "0.33"},
		{requests: 0.66, want: "0.66"},
		{requests: 0.33 + 0.33 + 0.33, want: "0.99"},
		{requests: 1.25, want: "1.25"},
		{requests: 7.5, want: "7.5"},
		{requests: 10, want: "10"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			var out bytes.Buffer
			printUsageSummary(&out, &models.UsageStats{PremiumRequests: tt.requests})

			assert.Regexp(t, `Premium Requests: +`+tt.want+`\n`, out.String())
		})
	}
}

func TestPrintModelComparisonKeepsFractionalRequests(t *testing.T) {
	out := captureStdout(t, func() {
		printModelComparison([]modelResult{{
			modelID: "claude-haiku-4.5",
			outcome: &models.EvaluationOutcome{
				Digest: models.OutcomeDigest{Usage: &models.UsageStats{PremiumRequests: 0.33}},
			},
		}})
	})

	assert.Regexp(t, `claude-haiku-4\.5 .* 0\.33\n`, out)
}
