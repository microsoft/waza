package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/orchestration"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression test for microsoft/waza#1482: a task restored from the cache must
// be shown with the same progress marker as the same outcome on a fresh run.
func TestSimpleProgressListenerCachedStatusSymbol(t *testing.T) {
	cases := []struct {
		name   string
		status models.Status
		want   string
	}{
		{"passed", models.StatusPassed, "✓"},
		{"failed", models.StatusFailed, "✗"},
		{"error", models.StatusError, "✗"},
		{"skipped", models.StatusSkipped, "✗"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cached := captureStdout(t, func() {
				simpleProgressListener(orchestration.ProgressEvent{
					EventType:  orchestration.EventTestCached,
					TestName:   "Always fails",
					TestNum:    1,
					TotalTests: 1,
					Status:     tc.status,
				})
			})
			assert.Equal(t, fmt.Sprintf("%s [1/1] Always fails [cached]\n", tc.want), cached)

			fresh := captureStdout(t, func() {
				simpleProgressListener(orchestration.ProgressEvent{
					EventType:  orchestration.EventTestComplete,
					TestName:   "Always fails",
					TestNum:    1,
					TotalTests: 1,
					Status:     tc.status,
				})
			})
			assert.Equal(t, fmt.Sprintf("%s [1/1] Always fails\n", tc.want), fresh)
		})
	}
}

func writeCachedSymbolEval(t *testing.T, contains string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "tasks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tasks", "t.yaml"), []byte(fmt.Sprintf(`id: only-task
name: Only task
inputs:
  prompt: "hello"
graders:
  - type: text
    name: token
    config:
      contains: [%q]
`, contains)), 0o644))
	specPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(specPath, []byte(`name: cache-min
skill: cache-min
version: "1.0"
config:
  executor: mock
  model: mock
  trials_per_task: 1
  timeout_seconds: 30
metrics:
  - name: completion
    weight: 1
    threshold: 0.5
tasks:
  - tasks/*.yaml
`), 0o644))
	return specPath
}

// progressLine returns the single per-task progress line ("<symbol> [1/1] ...").
func progressLine(t *testing.T, out string) string {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "[1/1] ") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	require.Len(t, lines, 1, "expected one progress line in output:\n%s", out)
	return lines[0]
}

func TestRunCacheHitProgressShowsCachedOutcome(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contains string
		symbol   string
		status   string
	}{
		{"failed task", "NEVER_PRESENT_TOKEN", "✗", "failed"},
		{"passed task", "hello", "✓", "passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specPath := writeCachedSymbolEval(t, tc.contains)
			cacheDir := filepath.Join(t.TempDir(), "cache")
			outDir := t.TempDir()
			resetRunGlobals()
			t.Cleanup(resetRunGlobals)
			first := newRunCommand()
			first.SetArgs([]string{specPath, "--cache", "--cache-dir", cacheDir, "-o", filepath.Join(outDir, "c1.json")})
			first.SetOut(io.Discard)
			first.SetErr(io.Discard)
			firstOut := captureStdout(t, func() { _ = first.Execute() })
			require.Positive(t, countCacheEntries(t, cacheDir), "first run should populate the cache")
			firstLine := progressLine(t, firstOut)
			require.NotContains(t, firstLine, "[cached]", "first run must not be cached:\n%s", firstOut)
			assert.True(t, strings.HasPrefix(firstLine, tc.symbol+" "), "fresh run line: %q", firstLine)

			resetRunGlobals()
			second := newRunCommand()
			secondOutPath := filepath.Join(outDir, "c2.json")
			second.SetArgs([]string{specPath, "--cache", "--cache-dir", cacheDir, "-o", secondOutPath})
			second.SetOut(io.Discard)
			second.SetErr(io.Discard)
			secondOut := captureStdout(t, func() { _ = second.Execute() })
			secondLine := progressLine(t, secondOut)
			require.Contains(t, secondLine, "[cached]", "second run must be served from the cache:\n%s", secondOut)
			assert.Equal(t, tc.symbol+" [1/1] Only task [cached]", secondLine)

			data, err := os.ReadFile(secondOutPath)
			require.NoError(t, err)
			var result struct {
				Tasks []struct {
					Cached bool   `json:"cached"`
					Status string `json:"status"`
				} `json:"tasks"`
			}
			require.NoError(t, json.Unmarshal(data, &result))
			require.Len(t, result.Tasks, 1)
			assert.True(t, result.Tasks[0].Cached)
			assert.Equal(t, tc.status, result.Tasks[0].Status)
		})
	}
}
