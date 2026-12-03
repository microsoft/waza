package graders

import (
	"context"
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
				name   string
				call   models.ToolCall
				events []models.ToolEvent
				want   bool
			}{
				{"live extra", models.ToolCall{ID: "1", Name: "search", Arguments: models.ToolCallArgs{Extra: map[string]any{"query": "auth"}}}, nil, polarity == "expect"},
				{"saved event", models.ToolCall{ID: "1", Name: "search"}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "auth"}}}, polarity == "expect"},
				{"saved nonmatching event", models.ToolCall{ID: "1", Name: "search"}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: map[string]any{"query": "other"}}}, polarity == "reject"},
				{"legacy without event", models.ToolCall{ID: "1", Name: "search"}, nil, polarity == "reject"},
				{"non-object event", models.ToolCall{ID: "1", Name: "search"}, []models.ToolEvent{{ToolCallID: "1", ToolName: "search", Args: []any{"auth"}}}, polarity == "reject"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					result, err := grader.Grade(context.Background(), &Context{Session: &models.SessionDigest{ToolCalls: []models.ToolCall{tc.call}}, ToolEvents: tc.events})
					require.NoError(t, err)
					require.Equal(t, tc.want, result.Passed)
				})
			}
		})
	}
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
		{"source-qualified alias", []models.ToolCall{{ID: "1", Name: "view"}}, []models.ToolEvent{{ToolCallID: "1", ToolName: "builtin:fileRead", Args: map[string]any{"path": "a.go"}}}, "a.go"},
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
		{"canonical overrides typed argument", &models.ToolEvent{Sequence: 1, ToolName: "bash", Args: map[string]any{"command": "unsafe"}}, false},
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
			require.NoError(t, err)
			require.Equal(t, tc.passing, result.Passed)
		})
	}
}
