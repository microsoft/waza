// Copyright (c) Microsoft Corporation. All rights reserved.
// Licensed under the MIT License. See LICENSE in the project root for license information.

package validation

import (
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"github.com/stretchr/testify/require"
)

const redactedTaskBase = "id: t\nname: T\ninputs:\n  prompt: x\n"

func TestValidateTaskBytesRedacted(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		want        []string
		hidden      []string
	}{
		{
			name:   "map keys are redacted even when declared elsewhere or numeric",
			extra:  "  environment: {PRIVATE_SETTING: 7, name: 8, \"0\": 9}\n",
			want:   []string{"/inputs/environment/*: got number, want string"},
			hidden: []string{"PRIVATE_SETTING", "/name", "/0"},
		},
		{
			name:  "declared nested path stays readable",
			extra: "graders: [{name: g, type: text, config: {contains: 5}}]\n",
			want:  []string{"/graders/0/config/contains: got number, want array"},
		},
		{
			name:   "pattern names the keyword, not the value",
			extra:  "command_mocks: [{name: \"!secret-sentinel\", responses: [{args: [], stdout: ok}]}]\n",
			want:   []string{"/command_mocks/0/name: value does not satisfy 'pattern'"},
			hidden: []string{"secret-sentinel"},
		},
		{
			name:   "additional properties are counted, not named",
			extra:  "config_unused: secret-sentinel\nother_unused: 1\n",
			want:   []string{"/: 2 additional properties not allowed"},
			hidden: []string{"config_unused", "other_unused", "secret-sentinel"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Join(ValidateTaskBytes([]byte(redactedTaskBase+tc.extra)), "\n")
			got := ValidateTaskBytesRedacted([]byte(redactedTaskBase + tc.extra))
			require.NotEmpty(t, got, "raw: %s", raw)
			joined := strings.Join(got, "\n")
			for _, want := range tc.want {
				require.Contains(t, got, want, "raw: %s", raw)
			}
			for _, hidden := range tc.hidden {
				require.NotContains(t, joined, hidden)
			}
			require.Len(t, got, len(tc.want), "duplicates must collapse: %s", joined)
		})
	}
}

func TestValidateEvalBytesRedacted(t *testing.T) {
	require.Equal(t, []string{"/: missing property 'metrics'"},
		ValidateEvalBytesRedacted([]byte("name: e\nskill: s\nconfig: {executor: mock, model: m, trials_per_task: 1, timeout_seconds: 10}\ntasks: [t.yaml]\n")))
	require.Equal(t, []string{"/: YAML could not be parsed"}, ValidateEvalBytesRedacted([]byte("name: [secret")))
}

func TestValidateEvalBytesRedactedUserKeysAcrossRef(t *testing.T) {
	const base = "name: e\nskill: s\nconfig: {executor: mock, model: m, trials_per_task: 1, timeout_seconds: 10}\nmetrics: [{name: a, weight: 1, threshold: 0.5}]\ntasks: [t.yaml]\n"
	for name, regex := range map[string]string{
		"single":  "{SECRET_FIELD: 5}",
		"grouped": "{SECRET_FIELD: 5, OTHER_SECRET: 6}",
	} {
		t.Run(name, func(t *testing.T) {
			eval := base + "mcp_mocks: [{name: m, tools: {responses: {responses: [{return: 1, match_regex: " + regex + "}]}}}]\n"
			got := ValidateEvalBytesRedacted([]byte(eval))
			require.Equal(t, []string{"/mcp_mocks/0/tools/*/responses/0/match_regex/*: got number, want string"}, got,
				"raw: %v", ValidateEvalBytes([]byte(eval)))
		})
	}
}

func TestValidateEvalBytesRedactedSortsViolations(t *testing.T) {
	eval := []byte("name: []\nskill: []\nconfig: []\nmetrics: []\ntasks: []\n")
	first := ValidateEvalBytesRedacted(eval)
	require.Greater(t, len(first), 1)
	require.IsNonDecreasing(t, first)
	for range 20 {
		require.Equal(t, first, ValidateEvalBytesRedacted(eval))
	}
}

func TestRedactedReasonAllowlistOmitsInstanceValues(t *testing.T) {
	const sentinel = "secret-sentinel"
	for _, k := range []jsonschema.ErrorKind{
		&kind.Enum{Got: sentinel, Want: []any{"a", "b"}},
		&kind.Enum{Got: sentinel, Want: []any{"a"}},
		&kind.Const{Got: sentinel, Want: "a"},
		&kind.UniqueItems{Duplicates: [2]int{0, 1}},
	} {
		reason := redactedReason(k)
		require.NotEmpty(t, reason)
		require.NotContains(t, reason, sentinel)
	}
	got := ValidateEvalBytesRedacted([]byte("name: e\nskill: s\nconfig: {executor: " + sentinel + ", model: m, trials_per_task: 1, timeout_seconds: 10}\nmetrics: [{name: a, weight: 1, threshold: 0.5}]\ntasks: [t.yaml]\n"))
	require.NotEmpty(t, got)
	require.NotContains(t, strings.Join(got, "\n"), sentinel)
}
