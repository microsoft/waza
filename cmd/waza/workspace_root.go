package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	if root == "" {
		return nil
	}
	canonicalRoot, err := canonicalPath(root)
	if err != nil {
		return fmt.Errorf("resolving workspace root: %w", err)
	}
	canonicalFixture, err := canonicalPath(fixtureDir)
	if err != nil {
		return fmt.Errorf("resolving fixture directory: %w", err)
	}
	rel, err := filepath.Rel(canonicalFixture, canonicalRoot)
	if err != nil {
		if !strings.EqualFold(filepath.VolumeName(canonicalFixture), filepath.VolumeName(canonicalRoot)) {
			return nil
		}
		return fmt.Errorf("comparing workspace root %q with fixture directory %q: %w", root, fixtureDir, err)
	}
	if rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("workspace root %q cannot be inside fixture directory %q", root, fixtureDir)
	}
	return nil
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
		spec, err := loadRunSpecForCommandOffline(cmd, specPath)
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
		tasks, err := orchestration.LoadSelectedTestCasesOffline(spec, specDir, time.Now())
		if err != nil {
			return recordPreModelRunAbort(fmt.Errorf("loading selected tasks: %w", err), skillSpecPath{evalSpecPath: specPath}, spec)
		}
		tasks, err = orchestration.FilterTestCases(tasks, taskFilters, tagFilters)
		if err != nil {
			return recordPreModelRunAbort(fmt.Errorf("task/tag filter error: %w", err), skillSpecPath{evalSpecPath: specPath}, spec)
		}
		for _, task := range tasks {
			if err := validateTaskWorkspacePlacements(task, specDir); err != nil {
				return recordPreModelRunAbort(err, skillSpecPath{evalSpecPath: specPath}, spec)
			}
		}
	}
	return nil
}

// loadRunSpecForCommand loads a spec and applies command-level engine
// selection before any validation that depends on the effective engine.
func loadRunSpecForCommand(cmd *cobra.Command, specPath string) (*models.EvalSpec, error) {
	return loadRunSpecForCommandWith(cmd, specPath, loadRunSpec)
}

// loadRunSpecForCommandOffline performs command-level spec preparation without
// resolving external schema dependencies before isolation admission.
func loadRunSpecForCommandOffline(cmd *cobra.Command, specPath string) (*models.EvalSpec, error) {
	return loadRunSpecForCommandWith(cmd, specPath, loadRunSpecOffline)
}

func loadRunSpecForCommandWith(cmd *cobra.Command, specPath string, load func(string) (*models.EvalSpec, error)) (*models.EvalSpec, error) {
	spec, err := load(specPath)
	if err != nil {
		return nil, err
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

// validateTaskWorkspacePlacements checks task-level directories that can
// override or supplement the command-level fixture root.
func validateTaskWorkspacePlacements(task *models.TestCase, specDir string) error {
	if task.ContextRoot != "" {
		fixtureDir := task.ContextRoot
		if !filepath.IsAbs(fixtureDir) {
			abs, err := filepath.Abs(fixtureDir)
			if err != nil {
				return fmt.Errorf("resolving task context directory %q: %w", fixtureDir, err)
			}
			fixtureDir = abs
		}
		if err := workspaceRootOverlapsFixture(resolvedWorkspaceRoot, fixtureDir); err != nil {
			return err
		}
	}
	fixture, ok := task.Stimulus.Metadata["fixture"].(string)
	if !ok || fixture == "" {
		return nil
	}
	path := filepath.Join(specDir, fixture)
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return nil
	}
	return workspaceRootOverlapsFixture(resolvedWorkspaceRoot, path)
}
