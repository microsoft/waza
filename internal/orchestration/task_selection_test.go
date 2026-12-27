package orchestration

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestLoadSelectedTestCases_BasePathWithGlobMetacharacters(t *testing.T) {
	for _, relDir := range []string{filepath.Join("routes", "[id]"), "eval[1"} {
		t.Run(relDir, func(t *testing.T) {
			specDir := filepath.Join(t.TempDir(), relDir)
			tasksDir := filepath.Join(specDir, "tasks")
			require.NoError(t, os.MkdirAll(tasksDir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(tasksDir, "t1.yaml"), []byte("id: t1\nname: Task 1\ninputs: {prompt: hi}\n"), 0o600))

			spec := &models.EvalSpec{
				SchemaVersion: models.CurrentSchemaVersion,
				Config:        models.Config{EngineType: "mock"},
				Tasks:         []string{"tasks/*.yaml"},
			}
			for _, load := range []func(*models.EvalSpec, string, time.Time) ([]*models.TestCase, error){
				LoadSelectedTestCases,
				LoadSelectedTestCasesOffline,
			} {
				cases, err := load(spec, specDir, time.Unix(0, 0).UTC())
				require.NoError(t, err)
				require.Len(t, cases, 1)
				require.Equal(t, "t1", cases[0].TestID)
			}
		})
	}
}
