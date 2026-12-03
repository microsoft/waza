//go:build linux

package harbor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestVerifyRejectsFIFOWithoutBlocking(t *testing.T) {
	workspace, private := t.TempDir(), t.TempDir()
	require.NoError(t, unix.Mkfifo(filepath.Join(workspace, "output"), 0o600))
	path, reward := filepath.Join(private, MetadataFile), filepath.Join(private, "reward.json")
	require.NoError(t, writeMetadata(path, Metadata{SchemaVersion: 1, TaskID: "test", OutputFile: "output"}))
	require.ErrorContains(t, Verify(context.Background(), path, workspace, reward), "regular files")
	require.NoFileExists(t, reward)
}

func TestExportRejectsContextFixtureFIFOWithoutBlocking(t *testing.T) {
	for _, fixture := range []string{"fifo", "data"} {
		t.Run(fixture, func(t *testing.T) {
			dir := t.TempDir()
			fifo := filepath.Join(dir, "fifo")
			if fixture == "data" {
				require.NoError(t, os.Mkdir(filepath.Join(dir, "data"), 0o755))
				fifo = filepath.Join(dir, "data", "fifo")
			}
			require.NoError(t, unix.Mkfifo(fifo, 0o600))
			eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [task.yaml]\n"
			task := "id: report\nname: task\ninputs:\n  prompt: do work\n  context:\n    fixture: " + fixture + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o644))
			out := filepath.Join(t.TempDir(), "tasks")
			_, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
			require.ErrorContains(t, err, "not a regular file")
			require.NoDirExists(t, out)
		})
	}
}
