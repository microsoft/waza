package orchestration

import (
	"fmt"

	"github.com/microsoft/waza/internal/models"
)

// taskAgentPaths resolves the task override against the eval directory so
// isolated workspaces cannot reinterpret configured custom-agent roots.
func (r *EvalRunner) taskAgentPaths(tc *models.TestCase) ([]string, error) {
	paths := r.cfg.Spec().EffectiveAgentPaths(tc.AgentPaths)
	resolved, err := models.ResolveAgentPaths(paths, r.cfg.SpecDir())
	if err != nil {
		return nil, fmt.Errorf("resolving task agent directories: %w", err)
	}
	return resolved, nil
}
