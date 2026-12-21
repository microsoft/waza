//go:build unix

package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestRunRejectsAFIFOWithoutAWriter(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "input.json")
	require.NoError(t, unix.Mkfifo(fifo, 0o600))
	inputs := []string{"-snapshot", fixture("demo-snapshot.json"), "-issues", fixture("demo-issues.json"), "-decision", fifo}
	for i, want := range []string{"reading snapshot: ", "reading issue index: ", "reading agent output: "} {
		args := slices.Clone(inputs)
		args[2*i+1] = fifo
		var out bytes.Buffer
		done := make(chan error, 1)
		go func() { done <- run(args, &out) }()
		select {
		case err := <-done:
			require.EqualError(t, err, want+"not a regular file")
			require.Empty(t, out.String())
		case <-time.After(10 * time.Second):
			t.Fatalf("%sblocked opening a FIFO with no writer", want)
		}
	}
}
