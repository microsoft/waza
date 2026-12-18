package models

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestComputeStdDev(t *testing.T) {
	tests := []struct {
		name   string
		values []float64
		want   float64
	}{
		{name: "empty", values: []float64{}, want: 0.0},
		{name: "single value", values: []float64{0.5}, want: 0.0},
		{name: "identical values", values: []float64{0.8, 0.8, 0.8}, want: 0.0},
		{name: "known values", values: []float64{2.0, 4.0, 4.0, 4.0, 5.0, 5.0, 7.0, 9.0}, want: 2.0},
		{name: "two values", values: []float64{0.0, 1.0}, want: 0.5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ComputeStdDev(tt.values)
			require.InDelta(t, tt.want, got, 1e-9)
		})
	}
}

func TestComputeRunScore(t *testing.T) {
	tests := []struct {
		name string
		run  RunResult
		want float64
	}{
		{name: "no validations", run: RunResult{}, want: 0.0},
		{
			name: "single validation",
			run:  RunResult{Validations: map[string]GraderResults{"check": {Score: 0.75, Passed: true}}},
			want: 0.75,
		},
		{
			name: "multiple validations",
			run: RunResult{Validations: map[string]GraderResults{
				"a": {Score: 1.0, Passed: true},
				"b": {Score: 0.5, Passed: false},
			}},
			want: 0.75,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.run.ComputeRunScore()
			require.InDelta(t, tt.want, got, 1e-9)
		})
	}
}

func TestComputeWeightedRunScore(t *testing.T) {
	tests := []struct {
		name string
		run  RunResult
		want float64
	}{
		{name: "no validations", run: RunResult{}, want: 0.0},
		{
			name: "single validation default weight",
			run:  RunResult{Validations: map[string]GraderResults{"check": {Score: 0.75, Weight: 1.0}}},
			want: 0.75,
		},
		{
			name: "equal weights same as unweighted",
			run: RunResult{Validations: map[string]GraderResults{
				"a": {Score: 1.0, Weight: 1.0},
				"b": {Score: 0.5, Weight: 1.0},
			}},
			want: 0.75,
		},
		{
			name: "weighted favoring higher scorer",
			run: RunResult{Validations: map[string]GraderResults{
				"a": {Score: 1.0, Weight: 3.0},
				"b": {Score: 0.0, Weight: 1.0},
			}},
			want: 0.75, // (1.0*3 + 0.0*1) / (3+1) = 0.75
		},
		{
			name: "zero weight defaults to 1.0",
			run: RunResult{Validations: map[string]GraderResults{
				"a": {Score: 1.0, Weight: 0.0},
				"b": {Score: 0.5, Weight: 0.0},
			}},
			want: 0.75, // treated as equal weight 1.0
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.run.ComputeWeightedRunScore()
			require.InDelta(t, tt.want, got, 1e-9)
		})
	}
}

func TestAllValidationsPassed(t *testing.T) {
	tests := []struct {
		name string
		run  RunResult
		want bool
	}{
		{name: "no validations passes", run: RunResult{}, want: true},
		{
			name: "all passed",
			run:  RunResult{Validations: map[string]GraderResults{"a": {Passed: true}, "b": {Passed: true}}},
			want: true,
		},
		{
			name: "one failed",
			run:  RunResult{Validations: map[string]GraderResults{"a": {Passed: true}, "b": {Passed: false}}},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.run.AllValidationsPassed()
			require.Equal(t, tt.want, got)
		})
	}
}

func TestTestStatsStdDevScore(t *testing.T) {
	scores := []float64{1.0, 0.5, 0.5}
	got := ComputeStdDev(scores)

	mean := (1.0 + 0.5 + 0.5) / 3.0
	variance := ((1.0-mean)*(1.0-mean) + (0.5-mean)*(0.5-mean) + (0.5-mean)*(0.5-mean)) / 3.0
	want := math.Sqrt(variance)

	require.InDelta(t, want, got, 1e-9)
}

func TestUsageStats_IsZero(t *testing.T) {
	require.True(t, (&UsageStats{}).IsZero())
	require.False(t, (&UsageStats{InputTokens: 1}).IsZero())
	require.False(t, (&UsageStats{PremiumRequests: 1}).IsZero())
}

func TestAggregateUsageStats(t *testing.T) {
	stats := []*UsageStats{
		{
			InputTokens:     1000,
			OutputTokens:    500,
			PremiumRequests: 2,
			ModelMetrics: map[string]ModelUsage{
				"gpt-4o": {InputTokens: 1000, OutputTokens: 500, RequestCost: 2},
			},
		},
		{
			InputTokens:     800,
			OutputTokens:    300,
			CacheReadTokens: 100,
			PremiumRequests: 1,
			ModelMetrics: map[string]ModelUsage{
				"gpt-4o":          {InputTokens: 400, OutputTokens: 150, RequestCost: 0.5},
				"claude-sonnet-4": {InputTokens: 400, OutputTokens: 150, RequestCost: 0.5},
			},
		},
		nil, // should be skipped
	}

	agg := AggregateUsageStats(stats)
	require.NotNil(t, agg)
	require.Equal(t, 1800, agg.InputTokens)
	require.Equal(t, 800, agg.OutputTokens)
	require.Equal(t, 100, agg.CacheReadTokens)
	require.Equal(t, 3.0, agg.PremiumRequests)
	require.Len(t, agg.ModelMetrics, 2)
	require.Equal(t, 1400, agg.ModelMetrics["gpt-4o"].InputTokens)
}

func TestAggregateUsageStats_PreservesCustomProviderWhenConsistent(t *testing.T) {
	stats := []*UsageStats{
		{
			InputTokens:     100,
			PremiumRequests: 1,
			Provider:        UsageProviderCustom,
			ProviderHost:    "waza-test-resource.openai.azure.com",
		},
		{
			OutputTokens:    50,
			PremiumRequests: 1,
			Provider:        UsageProviderCustom,
			ProviderHost:    "waza-test-resource.openai.azure.com",
		},
	}

	agg := AggregateUsageStats(stats)
	require.NotNil(t, agg)
	require.Equal(t, UsageProviderCustom, agg.Provider)
	require.Equal(t, "waza-test-resource.openai.azure.com", agg.ProviderHost)
}

func TestAggregateUsageStats_MarksProviderMixedWhenInconsistent(t *testing.T) {
	stats := []*UsageStats{
		{
			InputTokens:     100,
			PremiumRequests: 1,
		},
		{
			OutputTokens:    50,
			PremiumRequests: 1,
			Provider:        UsageProviderCustom,
			ProviderHost:    "waza-test-resource.openai.azure.com",
		},
	}

	agg := AggregateUsageStats(stats)
	require.NotNil(t, agg)
	require.Equal(t, UsageProviderMixed, agg.Provider)
	require.Empty(t, agg.ProviderHost)
}

func TestAggregateUsageStats_AllNil(t *testing.T) {
	require.Nil(t, AggregateUsageStats([]*UsageStats{nil, nil}))
}

func TestAggregateUsageStats_Empty(t *testing.T) {
	require.Nil(t, AggregateUsageStats(nil))
}

func TestResponderInfoSerializes(t *testing.T) {
	rr := RunResult{
		RunNumber: 1,
		Status:    StatusError,
		Responder: &ResponderInfo{
			FollowupsSent: 3,
			Outcome:       "abstained",
			Reason:        "brief too vague",
		},
	}
	data, err := json.Marshal(rr)
	require.NoError(t, err)
	require.Contains(t, string(data), `"responder"`)
	require.Contains(t, string(data), `"outcome":"abstained"`)

	data2, err := json.Marshal(RunResult{RunNumber: 1, Status: StatusPassed})
	require.NoError(t, err)
	require.NotContains(t, string(data2), `"responder"`)
}

func TestAggregateUsageStats_AICredits(t *testing.T) {
	credits := func(v float64) *float64 { return &v }

	agg := AggregateUsageStats([]*UsageStats{
		{
			InputTokens: 100,
			AICredits:   credits(1.5),
			ModelMetrics: map[string]ModelUsage{
				"gpt-4o": {InputTokens: 100, AICredits: credits(1.5)},
			},
		},
		{
			// Legacy stats make the aggregate incomplete.
			InputTokens: 50,
			ModelMetrics: map[string]ModelUsage{
				"gpt-4o": {InputTokens: 50},
			},
		},
		{
			InputTokens: 25,
			AICredits:   credits(0.5),
			ModelMetrics: map[string]ModelUsage{
				"gpt-4o": {InputTokens: 25, AICredits: credits(0.5)},
			},
		},
	})

	require.NotNil(t, agg)
	require.Nil(t, agg.AICredits)
	require.Nil(t, agg.ModelMetrics["gpt-4o"].AICredits)
	require.Equal(t, 175, agg.InputTokens)
}

func TestAggregateUsageStats_AICreditsUnavailable(t *testing.T) {
	agg := AggregateUsageStats([]*UsageStats{{InputTokens: 100, PremiumRequests: 1}})

	require.NotNil(t, agg)
	require.Nil(t, agg.AICredits)
}

func TestAggregateUsageStats_TokensUnavailablePropagates(t *testing.T) {
	agg := AggregateUsageStats([]*UsageStats{
		{InputTokens: 100, OutputTokens: 50, Turns: 1, Provider: UsageProviderCustom},
		{Turns: 2, TokensUnavailable: true, Provider: UsageProviderCustom},
	})
	require.NotNil(t, agg)
	require.True(t, agg.TokensUnavailable)
	require.Equal(t, 0, agg.InputTokens)
	require.Equal(t, 0, agg.OutputTokens)
	require.Equal(t, 3, agg.Turns)

	// Zero-counter sentinel with TokensUnavailable is retained (not collapsed to nil)
	// so a later merge cannot report only later tokens as a complete total.
	zeroSentinel := AggregateUsageStats([]*UsageStats{
		{InputTokens: 10, OutputTokens: 5, Provider: UsageProviderCustom},
		{TokensUnavailable: true, Provider: UsageProviderCustom},
	})
	require.NotNil(t, zeroSentinel)
	require.False(t, zeroSentinel.IsZero())
	require.True(t, zeroSentinel.TokensUnavailable)
	require.Equal(t, 0, zeroSentinel.InputTokens)
	require.Equal(t, 0, zeroSentinel.OutputTokens)

	mergedLater := AggregateUsageStats([]*UsageStats{
		zeroSentinel,
		{InputTokens: 20, OutputTokens: 10, Provider: UsageProviderCustom},
	})
	require.NotNil(t, mergedLater)
	require.True(t, mergedLater.TokensUnavailable)
	require.Equal(t, 0, mergedLater.InputTokens)
	require.Equal(t, 0, mergedLater.OutputTokens)

	// Explicit measured zero counters with a non-empty provider survive aggregation.
	explicitZero := AggregateUsageStats([]*UsageStats{
		{InputTokens: 0, OutputTokens: 0, Turns: 0, Provider: UsageProviderCustom},
	})
	require.NotNil(t, explicitZero)
	require.False(t, explicitZero.TokensUnavailable)
	require.Equal(t, UsageProviderCustom, explicitZero.Provider)
	require.Equal(t, 0, explicitZero.InputTokens)
	require.Equal(t, 0, explicitZero.OutputTokens)
}
