package graders

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/waza/internal/graders/argmatcher"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestToolConstraintSavedRegradePreservesTypedProjection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		spec   models.ToolSpecParameters
		legacy models.ToolCallArgs
		args   map[string]any
	}{
		{
			name:   "empty command",
			spec:   models.ToolSpecParameters{Tool: "^search$", CommandPattern: "^$"},
			legacy: models.ToolCallArgs{},
			args:   map[string]any{},
		},
		{
			name:   "empty path",
			spec:   models.ToolSpecParameters{Tool: "^write$", PathPattern: "^$"},
			legacy: models.ToolCallArgs{},
			args:   map[string]any{"path": ""},
		},
		{
			name:   "typed command is authoritative",
			spec:   models.ToolSpecParameters{Tool: "^search$", CommandPattern: "^typed$"},
			legacy: models.ToolCallArgs{Command: "typed"},
			args:   map[string]any{"command": "canonical"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grader, err := NewToolConstraintGrader("constraint", models.ToolConstraintGraderParameters{
				ExpectTools: []models.ToolSpecParameters{tc.spec},
			})
			require.NoError(t, err)
			call := models.ToolCall{
				ID: "call", Name: mustToolName(tc.spec.Tool), Success: true, Arguments: tc.legacy,
			}
			session := &models.SessionDigest{ToolCalls: []models.ToolCall{call}}
			event := models.ToolEvent{
				Sequence: 1, ToolCallID: "call", ToolName: call.Name, Args: tc.args,
			}

			live, err := grader.Grade(t.Context(), &Context{
				Session: session, ToolEvents: []models.ToolEvent{event},
			})
			require.NoError(t, err)
			saved, err := grader.Grade(t.Context(), &Context{
				Session: session, ToolEvents: []models.ToolEvent{event}, SavedResultRegrade: true,
			})
			require.NoError(t, err)
			require.Equal(t, live.Passed, saved.Passed)
			require.True(t, saved.Passed)
		})
	}
}

func TestToolConstraintSavedRegradeRecoversUnknownCanonicalArgs(t *testing.T) {
	grader, err := NewToolConstraintGrader("constraint", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{
			Tool: "^search$",
			Args: map[string]argmatcher.Matcher{
				"vendor_options": {Kind: argmatcher.KindEquals, Equals: map[string]any{"count": 1}},
			},
		}},
	})
	require.NoError(t, err)
	result, err := grader.Grade(t.Context(), &Context{
		Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{
			ID: "call", Name: "search", Arguments: models.ToolCallArgs{Extra: map[string]any{
				"vendor_options": "digest-value",
			}},
		}}},
		ToolEvents: []models.ToolEvent{{
			Sequence: 1, ToolCallID: "call", ToolName: "search",
			Args: map[string]any{"vendor_options": map[string]any{"count": json.Number("1.0")}},
		}},
		SavedResultRegrade: true,
	})
	require.NoError(t, err)
	require.True(t, result.Passed)
}

func TestToolConstraintSavedRegradeRejectsExplicitNullArgs(t *testing.T) {
	grader, err := NewToolConstraintGrader("constraint", models.ToolConstraintGraderParameters{
		ExpectTools: []models.ToolSpecParameters{{
			Tool: "^search$", CommandPattern: "^legacy$",
		}},
	})
	require.NoError(t, err)
	var event models.ToolEvent
	require.NoError(t, json.Unmarshal([]byte(
		`{"sequence":1,"tool_call_id":"call","tool_name":"search","args":null}`,
	), &event))

	result, err := grader.Grade(t.Context(), &Context{
		Session: &models.SessionDigest{ToolCalls: []models.ToolCall{{
			ID: "call", Name: "search", Arguments: models.ToolCallArgs{Command: "legacy"},
		}}},
		ToolEvents:         []models.ToolEvent{event},
		SavedResultRegrade: true,
	})
	require.ErrorContains(t, err, "canonical tool arguments")
	require.Nil(t, result)
}

func mustToolName(pattern string) string {
	switch pattern {
	case "^write$":
		return "write"
	default:
		return "search"
	}
}
