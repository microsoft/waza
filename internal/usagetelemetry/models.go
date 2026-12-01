package usagetelemetry

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/microsoft/waza/schemas"
)

const (
	ModelRoleActor     = "actor"
	ModelRoleJudge     = "judge"
	ModelRoleResponder = "responder"
)

type modelRoleKey struct{}
type modelKey struct{ model, role string }

// WithModelRole labels a call without changing its execution configuration.
func WithModelRole(ctx context.Context, role string) context.Context {
	return context.WithValue(ctx, modelRoleKey{}, enumOr(role, "other",
		ModelRoleActor, ModelRoleJudge, ModelRoleResponder))
}

// RecordModel records live SDK-observed model presence, not a call count.
// Callers must never pass a configured model or a historical usage snapshot.
func RecordModel(ctx context.Context, observed string) {
	c := current()
	if c == nil {
		return
	}
	model := "other"
	switch strings.ToLower(strings.TrimSpace(observed)) {
	case "", "auto", "unknown":
		model = "unknown"
	default:
		if approvedModels()[observed] {
			model = observed
		}
	}
	role, _ := ctx.Value(modelRoleKey{}).(string)
	role = enumOr(role, "other", ModelRoleActor, ModelRoleJudge, ModelRoleResponder)
	key := modelKey{model, role}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.models[key] {
		return
	}
	if c.enqueueLocked(map[string]any{
		"schema_version": "1.1", "event": "model_used",
		"model": model, "model_role": role, "model_source": "sdk_assistant_usage",
	}) {
		if c.models == nil {
			c.models = make(map[modelKey]bool)
		}
		c.models[key] = true
	}
}

var approvedModels = sync.OnceValue(func() map[string]bool {
	var doc struct {
		Properties struct {
			Model struct {
				Enum []string `json:"enum"`
			} `json:"model"`
		} `json:"properties"`
	}
	allowed := map[string]bool{}
	if json.Unmarshal([]byte(schemas.UsageModelTelemetrySchemaJSON), &doc) == nil {
		for _, model := range doc.Properties.Model.Enum {
			allowed[model] = true
		}
	}
	return allowed
})
