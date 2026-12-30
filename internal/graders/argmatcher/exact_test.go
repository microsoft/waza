package argmatcher

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestExactNumberComparisonsPreserveLegacyMatching(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, actual string
		legacy, exact      bool
	}{
		{"inclusive adjacent bound", `range: {gte: 9007199254740993}`, `9007199254740992`, true, false},
		{"aliased exclusive bound", `range: {gte: &bound 18446744073709551616, gt: *bound}`, `18446744073709551617`, false, true},
		{"nested numeric equivalence", `equals: {values: [1.0, 9007199254740993]}`, `{"values":[1,9007199254740993]}`, true, true},
		{"nested adjacent values", `equals: {values: [1.0, 9007199254740993]}`, `{"values":[1,9007199254740992]}`, true, false},
		{"signed YAML decimal", `equals: +1.`, `1`, true, true},
		{"YAML fraction without leading digit", `equals: .5`, `0.5`, true, true},
		{"signed YAML exponent", `equals: 5_0E-2`, `0.5`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var matcher Matcher
			require.NoError(t, yaml.Unmarshal([]byte(tc.yaml), &matcher))
			var value any
			require.NoError(t, decodeNumbers([]byte(tc.actual), &value))
			legacy, _ := matcher.Match(value)
			require.Equal(t, tc.legacy, legacy)
			exact, err := matcher.MatchExactNumber(value)
			require.NoError(t, err)
			require.Equal(t, tc.exact, exact)
		})
	}
}

func TestExactJSONRangeRetainsBoundAndRejectsUnboundedExponent(t *testing.T) {
	var matcher Matcher
	require.NoError(t, json.Unmarshal([]byte(`{"range":{"gte":9007199254740993}}`), &matcher))
	matches, err := matcher.MatchExactNumber(json.Number("9007199254740992"))
	require.NoError(t, err)
	require.False(t, matches)
	for _, tc := range []struct{ operand, diagnostic string }{
		{"1p1000000000", "decimal syntax"},
		{"0x1p4", "decimal syntax"},
		{"1/3", "decimal syntax"},
		{"1e1000000000", "exponent"},
		{"1E-1000000000", "exponent"},
	} {
		t.Run(tc.operand, func(t *testing.T) {
			_, err := matcher.MatchExactNumber(json.Number(tc.operand))
			require.ErrorContains(t, err, tc.diagnostic)
		})
	}
}

// An infinite legacy bound must mean a genuine .inf, never a rounded finite
// token: matchExactRange treats it as unbounded before reading exact tokens.
func TestRangeLoadersRejectFiniteBoundsBeyondFloat64(t *testing.T) {
	var fromYAML Matcher
	require.ErrorContains(t, yaml.Unmarshal([]byte(`range: {gte: 1e400}`), &fromYAML), "1e400")
	var fromJSON Matcher
	require.ErrorContains(t, json.Unmarshal([]byte(`{"range":{"lte":1e400}}`), &fromJSON), "1e400")

	var unbounded Matcher
	require.NoError(t, yaml.Unmarshal([]byte(`range: {gte: -.inf, lt: .inf}`), &unbounded))
	matches, err := unbounded.MatchExactNumber(json.Number("1e400"))
	require.NoError(t, err)
	require.True(t, matches)
}

func TestExactRangeWithNativeIntegerOperand(t *testing.T) {
	var matcher Matcher
	require.NoError(t, yaml.Unmarshal([]byte(`range: {gte: 9007199254740993}`), &matcher))
	matches, err := matcher.MatchExactNumber(int64(9007199254740992))
	require.NoError(t, err)
	require.False(t, matches)
}
