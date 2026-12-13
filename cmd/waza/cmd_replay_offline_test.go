package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReplayRegisteredRootIsOfflineWithoutUpdateOptOut(t *testing.T) {
	snapshotPath := filepath.Join(t.TempDir(), "snapshot.json")
	require.NoError(t, os.WriteFile(snapshotPath,
		[]byte(`{"schemaVersion":"1.1","kind":"task-snapshot","result":{"status":"passed"}}`), 0o600))

	for _, tt := range []struct {
		name string
		args []string
	}{
		{name: "model replay", args: []string{"replay", snapshotPath}},
		{name: "bisect", args: []string{"replay", snapshotPath, "--bisect", snapshotPath}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("WAZA_NO_UPDATE_CHECK", "")
			oldVersion := version
			version = "0.1.0"
			t.Cleanup(func() { version = oldVersion })
			guard := &aggregateNetworkGuard{contacted: make(chan struct{}, 1)}
			transport := http.DefaultTransport
			http.DefaultTransport = guard
			t.Cleanup(func() { http.DefaultTransport = transport })

			root := newRootCommand()
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(tt.args)
			require.NoError(t, root.Execute())
			require.Zero(t, guard.calls.Load(), "replay must not start the update checker")
			require.NoDirExists(t, filepath.Join(home, ".waza"))

			models, _, err := root.Find([]string{"models"})
			require.NoError(t, err)
			require.True(t, shouldRunUpdateCheck(models, false))
		})
	}
}
