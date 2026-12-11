package orchestration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestValidateTaskWorkspacePlacementRejectsMissingFixtureOverlap(t *testing.T) {
	specDir := t.TempDir()
	fixture := filepath.Join("fixtures", "created-by-hook")
	workspaceRoot := filepath.Join(specDir, fixture)
	task := &models.TestCase{
		Stimulus: models.TaskStimulus{
			Metadata: map[string]any{"fixture": fixture},
		},
	}

	err := validateTaskWorkspacePlacement(workspaceRoot, specDir, task)
	require.ErrorContains(t, err, "cannot be inside fixture directory")
}

func TestValidateTaskWorkspacePlacementAllowsExistingRegularFileFixture(t *testing.T) {
	specDir := t.TempDir()
	fixture := filepath.Join("fixtures", "input.txt")
	path := filepath.Join(specDir, fixture)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("fixture"), 0o600))
	task := &models.TestCase{
		Stimulus: models.TaskStimulus{
			Metadata: map[string]any{"fixture": fixture},
		},
	}

	require.NoError(t, validateTaskWorkspacePlacement(path, specDir, task))
}

func TestValidateTaskWorkspacePlacementUsesFixturePathValidation(t *testing.T) {
	specDir := t.TempDir()
	for _, fixture := range []string{
		"",
		filepath.Join(specDir, "absolute.txt"),
		"../outside",
		"fixtures/../outside",
	} {
		t.Run(fixture, func(t *testing.T) {
			task := &models.TestCase{
				Stimulus: models.TaskStimulus{
					Metadata: map[string]any{"fixture": fixture},
				},
			}

			require.Error(t, validateTaskWorkspacePlacement(t.TempDir(), specDir, task))
		})
	}
}
