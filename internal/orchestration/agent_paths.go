package orchestration

import (
	"fmt"
	"os"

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

// targetDefinitionDirs lists the roots searched for the target definition (#1466).
func (r *EvalRunner) targetDefinitionDirs(tc *models.TestCase, cwd string) []string {
	return execution.TargetDefinitionDirs(cwd, r.taskSkillPaths(tc), r.cfg.SpecDir())
}

// triggerSkillRouting checks the SDK skill roots: the process cwd and skill
// paths, not the eval directory, which is a definition fallback only (#1674).
func (r *EvalRunner) triggerSkillRouting(tc *models.TestCase, noSkills bool) (bool, error) {
	spec := r.cfg.Spec()
	if noSkills || !spec.Config.ShouldTriggerSkillRouting() {
		return false, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return false, fmt.Errorf("resolving skill routing working directory: %w", err)
	}
	return execution.TriggerSkillRoutingAvailable(true, execution.TargetDefinitionDirs(cwd, r.taskSkillPaths(tc), ""), spec.SkillName), nil
}
