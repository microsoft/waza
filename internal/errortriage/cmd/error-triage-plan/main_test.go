package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/errortriage"
	"github.com/stretchr/testify/require"
)

func fixture(name string) string {
	return filepath.Join("..", "..", "testdata", name)
}

func TestRunPrintsTheDemoPlanFromFiles(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, run([]string{"-snapshot", fixture("demo-snapshot.json"), "-issues", fixture("demo-issues.json")}, &out))
	want, err := os.ReadFile(fixture("demo-plan.json"))
	require.NoError(t, err)
	require.Equal(t, string(want), out.String())
}

func TestRunFailsClosedWithoutOutput(t *testing.T) {
	dir := t.TempDir()
	snapshot, err := os.ReadFile(fixture("demo-snapshot.json"))
	require.NoError(t, err)
	write := func(name string, size int) string {
		path := filepath.Join(dir, name)
		padding := strings.Repeat(" ", size-len(snapshot))
		require.NoError(t, os.WriteFile(path, append([]byte(padding), snapshot...), 0o600))
		return path
	}
	atLimit, overLimit := write("at-limit.json", errortriage.MaxSnapshotBytes), write("over-limit.json", errortriage.MaxSnapshotBytes+1)
	nullIndex := filepath.Join(dir, "null.json")
	require.NoError(t, os.WriteFile(nullIndex, []byte("null"), 0o600))
	issues := fixture("demo-issues.json")

	var out bytes.Buffer
	require.NoError(t, run([]string{"-snapshot", atLimit, "-issues", issues}, &out), "a snapshot at the bound is read whole")
	for name, tc := range map[string]struct {
		args []string
		err  string
	}{
		"no flags":           {nil, errUsage.Error()},
		"no issue index":     {[]string{"-snapshot", atLimit}, errUsage.Error()},
		"positional":         {[]string{"-snapshot", atLimit, "-issues", issues, "extra"}, errUsage.Error()},
		"unknown flag":       {[]string{"-snapshot", atLimit, "-issues", issues, "-out", "plan.json"}, errUsage.Error()},
		"directory":          {[]string{"-snapshot", dir, "-issues", issues}, "reading snapshot: not a regular file"},
		"oversized":          {[]string{"-snapshot", overLimit, "-issues", issues}, "error groups snapshot exceeds 8192 bytes"},
		"invalid issues":     {[]string{"-snapshot", atLimit, "-issues", nullIndex}, "issue index is not a bounded gh issue list result"},
		"issues as snapshot": {[]string{"-snapshot", issues, "-issues", issues}, "error groups snapshot is not strict JSON"},
	} {
		out.Reset()
		require.EqualError(t, run(tc.args, &out), tc.err, name)
		require.Empty(t, out.String(), name)
	}
	out.Reset()
	err = run([]string{"-snapshot", atLimit, "-issues", filepath.Join(dir, "missing.json")}, &out)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.ErrorContains(t, err, "reading issue index: open: ")
	require.NotContains(t, err.Error(), "missing.json", "a path error must not echo the argument")
	require.Empty(t, out.String())
}
