package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/spf13/cobra"
)

const workspaceRootEnv = "WAZA_WORKSPACE_ROOT"

// resolveWorkspaceRoot applies CLI-over-environment precedence and validates
// the selected parent without creating it.
func resolveWorkspaceRoot(cmd *cobra.Command) (string, error) {
	root := ""
	if cmd != nil && cmd.Flags().Lookup("workspace-root") != nil && cmd.Flags().Changed("workspace-root") {
		value, err := cmd.Flags().GetString("workspace-root")
		if err != nil {
			return "", err
		}
		root = value
	} else if value := os.Getenv(workspaceRootEnv); value != "" {
		root = value
	}
	resolved, err := execution.ValidateWorkspaceRoot(root)
	if err != nil {
		return "", fmt.Errorf("invalid workspace root: %w", err)
	}
	return resolved, nil
}

// configureEngineWorkspaceRoot passes the effective parent to engines that
// allocate task workspaces.
func configureEngineWorkspaceRoot(engine execution.AgentEngine, root string) {
	if setter, ok := engine.(execution.WorkspaceRootSetter); ok {
		setter.SetWorkspaceRoot(root)
	}
}

func workspaceRootOverlapsFixture(root, fixtureDir string) error {
	return orchestration.ValidateWorkspaceRootOverlap(root, fixtureDir)
}

// validateRunWorkspacePlacements rejects workspace parents that the selected
// tasks could treat as source fixtures. This admission is read-only and runs
// before isolation probing or engine workspace allocation.
func validateRunWorkspacePlacements(cmd *cobra.Command, specPaths []string) error {
	// With neither a custom root nor isolation inputs, the gate allocates
	// nothing, so preserve the existing per-spec execution and reporting order.
	if resolvedWorkspaceRoot == "" && isolationRequestPath == "" && isolationHostPath == "" {
		return nil
	}
	for _, specPath := range specPaths {
		spec, err := inspectRunSpecForCommand(cmd, specPath)
		if err != nil {
			return recordPreModelRunAbort(err, skillSpecPath{evalSpecPath: specPath}, spec)
		}
		if resolvedWorkspaceRoot == "" {
			continue
		}
		specDir := filepath.Dir(specPath)
		if abs, err := filepath.Abs(specDir); err == nil {
			specDir = abs
		}
		fixtureDir := resolveRunFixtureDir(specDir)
		if err := workspaceRootOverlapsFixture(resolvedWorkspaceRoot, fixtureDir); err != nil {
			return recordPreModelRunAbort(err, skillSpecPath{evalSpecPath: specPath}, spec)
		}
	}
	return nil
}

// loadRunSpecForCommand loads a spec and applies command-level engine
// selection before any validation that depends on the effective engine.
func loadRunSpecForCommand(cmd *cobra.Command, specPath string) (*models.EvalSpec, error) {
	return loadRunSpecForCommandWith(cmd, specPath, loadRunSpec)
}

// inspectRunSpecForCommand prepares command-level placement admission without
// decoding resource-bearing graders. Runtime loading remains the complete
// validation path after isolation admission and setup.
func inspectRunSpecForCommand(cmd *cobra.Command, specPath string) (*models.EvalSpec, error) {
	spec, err := loadRunSpecForCommandWith(cmd, specPath, models.InspectEvalSpecForAdmission)
	if err != nil {
		return spec, err
	}
	return spec, nil
}

func loadRunSpecForCommandWith(cmd *cobra.Command, specPath string, load func(string) (*models.EvalSpec, error)) (*models.EvalSpec, error) {
	spec, err := load(specPath)
	if err != nil {
		return nil, &runSpecLoadError{path: specPath, err: err}
	}
	if cmd == nil {
		return spec, nil
	}
	engine, err := cmd.Flags().GetString("engine")
	if err != nil {
		return spec, err
	}
	if engine != "" {
		spec.Config.EngineType = engine
		if err := spec.Validate(); err != nil {
			return spec, fmt.Errorf("invalid configuration for --engine %s: %w", engine, err)
		}
	}
	if err := validateHarborRunFlags(cmd, spec.Config.EngineType); err != nil {
		return spec, err
	}
	return spec, nil
}

// resolveRunFixtureDir mirrors the runner's command-level fixture selection.
func resolveRunFixtureDir(specDir string) string {
	fixtureDir := contextDir
	if fixtureDir == "" {
		return filepath.Join(specDir, "fixtures")
	}
	if filepath.IsAbs(fixtureDir) {
		return fixtureDir
	}
	abs, err := filepath.Abs(fixtureDir)
	if err != nil {
		return fixtureDir
	}
	return abs
}
