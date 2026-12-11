package orchestration

import (
	"fmt"
	"path/filepath"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/utils"
)

// taskAgentPaths resolves the task override against the eval directory so
// isolated workspaces cannot reinterpret configured custom-agent roots.
func (r *EvalRunner) taskAgentPaths(tc *models.TestCase) ([]string, error) {
	specDir, err := filepath.Abs(r.cfg.SpecDir())
	if err != nil {
		return nil, fmt.Errorf("resolving eval spec directory: %w", err)
	}
	return utils.ResolvePaths(r.cfg.Spec().EffectiveAgentPaths(tc.AgentPaths), specDir), nil
}
