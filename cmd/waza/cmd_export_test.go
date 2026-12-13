package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/microsoft/waza/internal/harbor"
	"github.com/microsoft/waza/internal/usagetelemetry"
	"github.com/stretchr/testify/require"
)

func TestHarborVerifierCLI(t *testing.T) {
	dir := t.TempDir()
	data, err := json.Marshal(harbor.Metadata{
		SchemaVersion: 1, TaskID: "report",
		Graders: []map[string]any{{
			"name": "exists", "type": "file",
			"config": map[string]any{"must_exist": []string{"report.json"}},
		}},
	})
	require.NoError(t, err)
	path, reward := filepath.Join(dir, harbor.MetadataFile), filepath.Join(dir, "reward.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "report.json"), []byte("{}"), 0o600))
	cmd := newRootCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--no-update-check", "grade", "harbor", path, "--workspace", dir, "--reward", reward})
	require.NoError(t, cmd.Execute())
	data, err = os.ReadFile(reward)
	require.NoError(t, err)
	require.JSONEq(t, `{"exists":1,"aggregate":1}`, string(data))
}

func TestHarborCommandTelemetry(t *testing.T) {
	for _, path := range [][]string{{"export", "harbor"}, {"grade", "harbor"}} {
		cmd, _, err := newRootCommand().Find(path)
		require.NoError(t, err)
		require.True(t, collectableCommand(cmd))
		require.Equal(t, path[0]+" "+path[1], commandName(cmd))
		require.Contains(t, usagetelemetry.CommandNames(), commandName(cmd))
	}
}

func TestHarborExportCLIRequiresOut(t *testing.T) {
	cmd := newRootCommand()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--no-update-check", "export", "harbor", "eval.yaml"})
	require.ErrorContains(t, cmd.Execute(), `required flag(s) "out"`)
}
