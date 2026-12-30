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
	_, err = matcher.MatchExactNumber(json.Number("1e1000000000"))
	require.ErrorContains(t, err, "exponent")
}

func TestExactRangeWithNativeIntegerOperand(t *testing.T) {
	var matcher Matcher
	require.NoError(t, yaml.Unmarshal([]byte(`range: {gte: 9007199254740993}`), &matcher))
	matches, err := matcher.MatchExactNumber(int64(9007199254740992))
	require.NoError(t, err)
	require.False(t, matches)
}
