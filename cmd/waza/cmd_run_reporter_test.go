package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunCommandE_RejectsBadReporterBeforeRunning(t *testing.T) {
	tests := []struct {
		name     string
		reporter string
		want     string
	}{
		{"junit without path", "junit:", "requires a file path"},
		{"unknown reporter", "xml", "unknown reporter: xml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := reporters
			t.Cleanup(func() { reporters = old })

			cmd := newRunCommand()
			reporters = []string{tt.reporter} // after newRunCommand: flag registration resets the var
			cmd.SetContext(t.Context())
			err := runCommandE(cmd, []string{"nonexistent-spec.yaml"})
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestRunCommandE_AcceptsValidReporterBeforeRunning(t *testing.T) {
	tests := []struct {
		name     string
		reporter string
	}{
		{"json reporter", "json"},
		{"junit with path", "junit:results.xml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// validateReporters reads the package reporters slice (main, #1271).
			old := reporters
			reporters = []string{tt.reporter}
			t.Cleanup(func() { reporters = old })
			require.NoError(t, validateReporters())

			cmd := newRunCommand()
			reporters = []string{tt.reporter} // after newRunCommand: flag registration resets the var
			cmd.SetContext(t.Context())
			err := runCommandE(cmd, []string{"nonexistent-spec.yaml"})
			require.Error(t, err)
			require.NotContains(t, err.Error(), "reporter")
			require.Contains(t, err.Error(), "nonexistent-spec.yaml")
		})
	}
}
