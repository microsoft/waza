package graders

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/graders/argmatcher"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestToolConstraintCanonicalArguments(t *testing.T) {
	spec := models.ToolSpecParameters{Tool: "^search$", Args: map[string]argmatcher.Matcher{
		"query": {Kind: argmatcher.KindEquals, Equals: "auth"},
	}}
	for _, polarity := range []string{"expect", "reject"} {
		t.Run(polarity, func(t *testing.T) {
			params := models.ToolConstraintGraderParameters{}
			if polarity == "expect" {
				params.ExpectTools = []models.ToolSpecParameters{spec}
			} else {
				params.RejectTools = []models.ToolSpecParameters{spec}
			}
			grader, err := NewToolConstraintGrader("canonical", params)
			require.NoError(t, err)
			for _, tc := range []struct {
				name      string
				call      models.ToolCall
				events    []models.ToolEvent
				want      bool
				wantError bool
			}{
				{"live extra", models.ToolCall{ID: "1", Name: "search", Arguments: models.ToolCallArgs{Extra: map[string]any{"query": "auth"}}}, nil, polarity == "expect", false},
				{"saved event", models.ToolCall{ID: "1", Name: "search"}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "auth"}}}, polarity == "expect", false},
				{"saved nonmatching event", models.ToolCall{ID: "1", Name: "search"}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "other"}}}, polarity == "reject", false},
				{"legacy without event", models.ToolCall{ID: "1", Name: "search"}, nil, false, true},
				{"non-object event", models.ToolCall{ID: "1", Name: "search"}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: []any{"auth"}}}, polarity == "reject", false},
				{"free-form event", models.ToolCall{ID: "1", Name: "search"}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: "auth"}}, polarity == "reject", false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					result, err := grader.Grade(context.Background(), &Context{Session: &models.SessionDigest{ToolCalls: []models.ToolCall{tc.call}}, ToolEvents: tc.events})
					if tc.wantError {
						require.Nil(t, result)
						require.ErrorContains(t, err, "insufficient")
						return
					}
					require.NoError(t, err)
					require.Equal(t, tc.want, result.Passed)
				})
			}
		})
	}
}

func TestToolConstraintConsumedAliasesAndConflictingEvidence(t *testing.T) {
	call := models.ToolCall{ID: "x", Name: "view", Arguments: models.ToolCallArgs{Path: "report.txt"}}
	for _, tc := range []struct {
		name      string
		args      map[string]any
		wantError string
	}{
		{"case insensitive consumed key", map[string]any{"PATH": "report.txt"}, ""},
		{"competing aliases", map[string]any{"PATH": "report.txt", "path": "other.txt"}, "competing aliases"},
		{"typed contradiction", map[string]any{"path": "other.txt"}, "conflict"},
		{"unprojectable typed value", map[string]any{"path": []any{"report.txt"}}, "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := resolveConstraintToolCalls([]models.ToolCall{call}, []models.ToolEvent{{ToolCallID: "x", ToolName: "view", Args: tc.args}})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "report.txt", resolved[0].Arguments.Path)
			require.NotContains(t, resolved[0].Arguments.Extra, "PATH")
		})
	}
}

func TestToolConstraintSavedNumberKeepsOriginalToken(t *testing.T) {
	var run models.RunResult
	require.NoError(t, json.Unmarshal([]byte(`{"tool_events":[{"tool_call_id":"x","tool_name":"search","args":{"limit":9007199254740993}}]}`), &run))
	require.Len(t, run.ToolEvents, 1)
	_, err := resolveConstraintToolCalls([]models.ToolCall{{ID: "x", Name: "search"}}, run.ToolEvents)
	require.ErrorContains(t, err, "insufficient original argument representation")
	resolved, err := resolveConstraintToolCalls([]models.ToolCall{{ID: "x", Name: "search", ArgumentProjection: json.RawMessage(`{"limit":9007199254740993}`)}}, run.ToolEvents)
	require.NoError(t, err)
	require.Equal(t, json.Number("9007199254740993"), resolved[0].Arguments.Extra["limit"])
}

func TestToolConstraintKeepsLegacyNumberComparisonWithoutVerifiedSavedSource(t *testing.T) {
	const count = "9007199254740992"
	grader, err := NewToolConstraintGrader("count", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: map[string]argmatcher.Matcher{
			"count": {Kind: argmatcher.KindEquals, Equals: int64(9007199254740993)},
		}}},
	})
	require.NoError(t, err)
	call := models.ToolCall{ID: "x", Name: "search", ArgumentProjection: json.RawMessage(`{"count":` + count + `}`),
		Arguments: models.ToolCallArgs{Extra: map[string]any{"count": json.Number(count)}}}
	ctx := &Context{Session: &models.SessionDigest{ToolCalls: []models.ToolCall{call}},
		ToolEvents: []models.ToolEvent{{ToolCallID: "x", ToolName: "search", Args: call.Arguments.Extra}}}
	result, err := grader.Grade(t.Context(), ctx)
	require.NoError(t, err)
	require.True(t, result.Passed, "live evidence with json.Number")
	ctx.SavedToolArguments, ctx.ToolEvents = true, nil
	result, err = grader.Grade(t.Context(), ctx)
	require.NoError(t, err)
	require.True(t, result.Passed, "digest-only fallback with no verified canonical event")
}

func TestToolConstraintExactErrorsDoNotOverrideDefinitiveMatches(t *testing.T) {
	one := map[string]argmatcher.Matcher{"count": {Kind: argmatcher.KindEquals, Equals: int64(1)}}
	call := func(id, count string) models.ToolCall {
		return models.ToolCall{ID: id, Name: "search", Arguments: models.ToolCallArgs{Extra: map[string]any{"count": json.Number(count)}}}
	}
	undecidable, matching := call("u", "1e5000"), call("m", "1")
	exact := func() *constraintArgumentMatcher { return &constraintArgumentMatcher{exact: []bool{true, true}} }

	grader, err := NewToolConstraintGrader("order", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: one}},
		RejectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: one}},
		AllowOnly:   &[]models.ToolSpecParameters{{Tool: "search", Args: one}, {Tool: "search"}},
	})
	require.NoError(t, err)
	session := &models.SessionDigest{ToolCalls: []models.ToolCall{undecidable, matching}}

	m := exact()
	require.Empty(t, grader.checkExpectTools(session, m))
	require.NoError(t, m.err, "expect found a later definitive match")
	m = exact()
	require.Len(t, grader.checkRejectTools(session, m), 1)
	require.NoError(t, m.err, "reject found a later definitive match")
	m = exact()
	require.True(t, m.allowOnlyMatches(*grader.compiledAllowOnly, undecidable, 0))
	require.NoError(t, m.err, "a later allow_only entry matched")

	m = exact()
	require.Len(t, grader.checkExpectTools(&models.SessionDigest{ToolCalls: []models.ToolCall{undecidable}}, m), 1)
	require.ErrorContains(t, m.err, `call "u" argument "count"`, "no definitive match leaves the error")

	both := models.ToolSpecParameters{Args: map[string]argmatcher.Matcher{
		"a": {Kind: argmatcher.KindEquals, Equals: int64(1)}, "b": {Kind: argmatcher.KindEquals, Equals: int64(2)},
	}}
	m = exact()
	mixed := models.ToolCall{ID: "x", Arguments: models.ToolCallArgs{Extra: map[string]any{"a": json.Number("1e5000"), "b": json.Number("3")}}}
	require.False(t, m.matchesArgs(compiledToolSpec{raw: both}, mixed, 0))
	require.NoError(t, m.err, "another argument definitively rejects the call")
}

func TestToolConstraintTypedPatternIgnoresUnverifiedNumericExtra(t *testing.T) {
	grader, err := NewToolConstraintGrader("command", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^bash$", CommandPattern: "^safe$"}},
	})
	require.NoError(t, err)
	ctx := &Context{
		Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{ID: "x", Name: "bash", Arguments: models.ToolCallArgs{Command: "safe"}}}},
		ToolEvents: []models.ToolEvent{{ToolCallID: "x", ToolName: "bash",
			Args: map[string]any{"command": "safe", "timeout": json.Number("1000")}}},
	}
	result, err := grader.Grade(t.Context(), ctx)
	require.NoError(t, err)
	require.True(t, result.Passed)

	grader, err = NewToolConstraintGrader("timeout", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^bash$", Args: map[string]argmatcher.Matcher{
			"timeout": {Kind: argmatcher.KindRegex, Regex: "^1000$"},
		}}},
	})
	require.NoError(t, err)
	result, err = grader.Grade(t.Context(), ctx)
	require.ErrorContains(t, err, "insufficient original argument representation")
	require.Nil(t, result)
}

func TestToolConstraintRejectsContradictoryLiveExtra(t *testing.T) {
	calls := []models.ToolCall{{ID: "x", Name: "search", Arguments: models.ToolCallArgs{Extra: map[string]any{"query": "auth"}}}}
	events := []models.ToolEvent{{ToolCallID: "x", ToolName: "search", Args: map[string]any{"query": "other"}}}
	_, err := resolveConstraintToolCalls(calls, events)
	require.ErrorContains(t, err, "extra arguments conflict")
}

func TestToolConstraintRejectsContradictorySavedProjection(t *testing.T) {
	calls := []models.ToolCall{{ID: "x", Name: "search", ArgumentProjection: json.RawMessage(`{"query":"auth"}`)}}
	events := []models.ToolEvent{{ToolCallID: "x", ToolName: "search", Args: map[string]any{"query": "other"}}}
	_, err := resolveConstraintToolCalls(calls, events)
	require.ErrorContains(t, err, "saved argument projection conflicts")
}

func TestToolConstraintUnrelatedCallNeedsNoArgumentEvidence(t *testing.T) {
	grader, err := NewToolConstraintGrader("query", models.ToolConstraintGraderParameters{
		RejectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: map[string]argmatcher.Matcher{
			"query": {Kind: argmatcher.KindEquals, Equals: "auth"},
		}}},
	})
	require.NoError(t, err)
	for _, args := range []any{nil, map[string]any{"command": "contradicts digest"}} {
		ctx := &Context{Session: &models.SessionDigest{
			ToolCalls: []models.ToolCall{{ID: "x", Name: "bash"}}, ToolsUsed: []string{"bash"},
		}}
		if args != nil {
			ctx.ToolEvents = []models.ToolEvent{{ToolCallID: "x", ToolName: "bash", Args: args}}
		}
		result, err := grader.Grade(t.Context(), ctx)
		require.NoError(t, err)
		require.True(t, result.Passed)
	}
}

func TestToolConstraintMissingAliasEvidenceDoesNotScore(t *testing.T) {
	grader, err := NewToolConstraintGrader("alias", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^view$", Args: map[string]argmatcher.Matcher{
			"PATH": {Kind: argmatcher.KindEquals, Equals: "report.txt"},
		}}},
	})
	require.NoError(t, err)
	result, err := grader.Grade(context.Background(), &Context{Session: &models.SessionDigest{
		ToolCalls: []models.ToolCall{{Name: "view", Arguments: models.ToolCallArgs{Path: "report.txt"}}},
	}})
	require.Nil(t, result)
	require.ErrorContains(t, err, "insufficient argument evidence")
}

func TestToolConstraintCanonicalCorrelation(t *testing.T) {
	base := []models.ToolCall{{ID: "1", Name: "search"}, {ID: "2", Name: "search"}}
	for _, tc := range []struct {
		name   string
		calls  []models.ToolCall
		events []models.ToolEvent
		want   string
	}{
		{"reordered IDs", base, []models.ToolEvent{{ToolCallID: "2", ToolName: "search", Args: map[string]any{"query": "other"}}, {ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "auth"}}}, "auth"},
		{"missing event ID uses sequence", []models.ToolCall{{ID: "1", Name: "search"}}, []models.ToolEvent{{Sequence: 1, ToolName: "search", Args: map[string]any{"query": "auth"}}}, "auth"},
		{"source-qualified alias", []models.ToolCall{{ID: "1", Name: "view", Arguments: models.ToolCallArgs{Path: "a.go"}}}, []models.ToolEvent{{ToolCallID: "1", ToolName: "builtin:fileRead", Args: map[string]any{"path": "a.go"}}}, "a.go"},
		{"duplicate digest ID", []models.ToolCall{{ID: "1", Name: "search"}, {ID: "1", Name: "search"}}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "auth"}}}, "duplicate"},
		{"duplicate event ID", base, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "auth"}}, {ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "other"}}}, "ambiguous"},
		{"conflicting tool name", base, []models.ToolEvent{{ToolCallID: "1", ToolName: "delete", Args: map[string]any{"query": "auth"}}}, "conflicting"},
		{"source conflict", []models.ToolCall{{ID: "1", Name: "mcp:search"}}, []models.ToolEvent{{ToolCallID: "1", ToolName: "custom:search", Args: map[string]any{"query": "auth"}}}, "conflicting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, err := resolveConstraintToolCalls(tc.calls, tc.events)
			if tc.want == "duplicate" || tc.want == "ambiguous" || tc.want == "conflicting" {
				require.ErrorContains(t, err, tc.want)
				return
			}
			require.NoError(t, err)
			if tc.want == "a.go" {
				require.Equal(t, tc.want, calls[0].Arguments.Path)
			} else {
				require.Equal(t, tc.want, calls[0].Arguments.Extra["query"])
			}
		})
	}
}

func TestToolConstraintSequenceDoesNotStealIDMatchedEvent(t *testing.T) {
	calls := []models.ToolCall{
		{Name: "search", Arguments: models.ToolCallArgs{Extra: map[string]any{"query": "first"}}},
		{ID: "x", Name: "search"},
	}
	events := []models.ToolEvent{{ToolCallID: "x", Sequence: 1, ToolName: "search", Args: map[string]any{"query": "second"}}}

	resolved, err := resolveConstraintToolCalls(calls, events)
	require.NoError(t, err)
	require.Equal(t, "first", resolved[0].Arguments.Extra["query"])
	require.Equal(t, "second", resolved[1].Arguments.Extra["query"])
}

func TestToolConstraintSequenceRejectsDuplicateCanonicalIDs(t *testing.T) {
	events := []models.ToolEvent{
		{ToolCallID: "x", Sequence: 1, ToolName: "search", Args: map[string]any{"query": "first"}},
		{ToolCallID: "x", Sequence: 2, ToolName: "search", Args: map[string]any{"query": "second"}},
	}
	calls := []models.ToolCall{{Name: "search"}, {Name: "search"}}
	for _, count := range []int{1, 2} {
		_, err := resolveConstraintToolCalls(calls[:count], events)
		require.ErrorContains(t, err, "duplicate canonical tool event ID")
	}
}

func TestToolConstraintGradeRejectsAmbiguousCanonicalArguments(t *testing.T) {
	gradingContext := &Context{
		Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{Name: "search"}}},
		ToolEvents: []models.ToolEvent{
			{ToolCallID: "x", Sequence: 1, ToolName: "search", Args: map[string]any{"query": "auth"}},
			{ToolCallID: "x", Sequence: 2, ToolName: "search", Args: map[string]any{"query": "other"}},
		},
	}
	withArgs, err := NewToolConstraintGrader("with_args", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^search$", Args: map[string]argmatcher.Matcher{
			"query": {Kind: argmatcher.KindEquals, Equals: "auth"},
		}}},
	})
	require.NoError(t, err)

	result, err := withArgs.Grade(context.Background(), gradingContext)
	require.Nil(t, result)
	require.ErrorContains(t, err, `tool_constraint grader "with_args": duplicate canonical tool event ID "x"`)

	nameOnly, err := NewToolConstraintGrader("name_only", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^search$"}},
	})
	require.NoError(t, err)

	result, err = nameOnly.Grade(context.Background(), gradingContext)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.True(t, result.Passed)
}

func TestToolConstraintKnownArgumentUsesCanonicalEvidence(t *testing.T) {
	grader, err := NewToolConstraintGrader("command", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{Tool: "^bash$", CommandPattern: "^safe$"}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name    string
		event   *models.ToolEvent
		passing bool
	}{
		{"sequence with canonical argument", &models.ToolEvent{Sequence: 1, ToolName: "bash", Args: map[string]any{"command": "safe"}}, true},
		{"canonical contradicts typed argument", &models.ToolEvent{Sequence: 1, ToolName: "bash", Args: map[string]any{"command": "unsafe"}}, false},
		{"legacy event without argument evidence", &models.ToolEvent{Sequence: 1, ToolName: "bash"}, true},
		{"legacy without event", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []models.ToolEvent
			if tc.event != nil {
				events = []models.ToolEvent{*tc.event}
			}
			result, err := grader.Grade(context.Background(), &Context{
				Session:    &models.SessionDigest{ToolCalls: []models.ToolCall{{Name: "bash", Arguments: models.ToolCallArgs{Command: "safe"}}}},
				ToolEvents: events,
			})
			if tc.name == "canonical contradicts typed argument" {
				require.Nil(t, result)
				require.ErrorContains(t, err, "conflict")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.passing, result.Passed)
		})
	}
}
