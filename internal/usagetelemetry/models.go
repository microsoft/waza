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
	c.modelMu.Lock()
	defer c.modelMu.Unlock()
	if c.modelsClosed || c.models[key] || c.modelsPending[key] {
		return
	}
	// SDK callbacks must never wait for installation-ID file locks; the
	// bounded worker does that and drops pairs when its buffer is full.
	select {
	case c.modelReq <- key:
		c.modelsPending[key] = true
	default:
	}
}

// modelWorker serializes model events off the SDK callback path. A pair that
// fails to enqueue is released so a later observation can retry it.
func (c *client) modelWorker() {
	defer close(c.modelDone)
	for key := range c.modelReq {
		ok := c.prepareInstallID()
		c.mu.Lock()
		ok = ok && c.enqueueLocked(map[string]any{
			"schema_version": "1.1", "event": "model_used",
			"model": key.model, "model_role": key.role, "model_source": "sdk_assistant_usage",
		})
		c.mu.Unlock()
		c.modelMu.Lock()
		delete(c.modelsPending, key)
		if ok {
			c.models[key] = true
		}
		c.modelMu.Unlock()
	}
}

// prepareInstallID initializes the installation ID without holding c.mu, so
// a contended settings lock delays only this worker, never Shutdown or other
// recorders waiting for the client.
func (c *client) prepareInstallID() bool {
	c.mu.Lock()
	ready := c.policy.CI || c.idReady
	c.mu.Unlock()
	if ready {
		return true
	}
	id, err := loadInstallID(c.policy.settingsPath)
	if err != nil {
		return false
	}
	c.mu.Lock()
	if !c.idReady {
		c.installID, c.idReady = id, true
	}
	c.mu.Unlock()
	return true
}

// closeModels stops accepting model observations; the worker finishes
// observations already handed off.
func (c *client) closeModels() {
	c.modelMu.Lock()
	defer c.modelMu.Unlock()
	if !c.modelsClosed {
		c.modelsClosed = true
		close(c.modelReq)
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
