package orchestration

import (
	"fmt"

	"github.com/microsoft/waza/internal/execution"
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

// targetDefinitionDirs lists the roots searched for the selected skill or
// agent definition, ending with the eval directory (#1466).
func (r *EvalRunner) targetDefinitionDirs(tc *models.TestCase, cwd string) []string {
	return execution.TargetDefinitionDirs(cwd, r.taskSkillPaths(tc), r.cfg.SpecDir())
}
