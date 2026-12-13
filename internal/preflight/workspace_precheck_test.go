package preflight

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func init() {
	name := filepath.Base(os.Args[0])
	if marker := os.Getenv("WAZA_PREFLIGHT_GIT_SENTINEL"); marker != "" && (name == "git" || strings.EqualFold(name, "git.exe")) {
		if err := os.WriteFile(marker, []byte("invoked"), 0o600); err != nil {
			os.Exit(94)
		}
		os.Exit(93)
	}
}

func TestWorkspaceCapturePrecheckWireAndStaticAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, executor, fields string
		valid, enabled         bool
	}{
		{"omitted", "mock", "", true, false},
		{"false on mock", "mock", "  workspace_capture_precheck: false\n", true, false},
		{"true on sdk", "copilot-sdk", "  workspace_capture_precheck: true\n", true, true},
		{"true on mock", "mock", "  workspace_capture_precheck: true\n", false, false},
		{"true on harbor", "harbor", "  workspace_capture_precheck: true\n", false, false},
		{"none with true", "copilot-sdk", "  workspace_capture: none\n  workspace_capture_precheck: true\n", false, false},
		{"none with false", "mock", "  workspace_capture: none\n  workspace_capture_precheck: false\n", true, false},
		{"string", "copilot-sdk", "  workspace_capture_precheck: 'true'\n", false, false},
		{"numeric", "copilot-sdk", "  workspace_capture_precheck: 0\n", false, false},
		{"null", "copilot-sdk", "  workspace_capture_precheck: null\n", false, false},
		{"sequence", "copilot-sdk", "  workspace_capture_precheck: [true]\n", false, false},
		{"boolean alias", "copilot-sdk", "  parallel: &enabled true\n  workspace_capture_precheck: *enabled\n", true, true},
		{"merged boolean", "copilot-sdk", "  <<: {workspace_capture_precheck: true}\n", true, true},
		{"overridden merge", "copilot-sdk", "  <<: {workspace_capture_precheck: 'true'}\n  workspace_capture_precheck: false\n", true, false},
		{"duplicate key", "copilot-sdk", "  workspace_capture_precheck: true\n  workspace_capture_precheck: false\n", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eval := strings.Replace(validEval, "  executor: mock\n", "  executor: "+tc.executor+"\n"+tc.fields, 1)
			path, _ := writeSuite(t, eval, validTask)
			spec, err := models.LoadEvalSpec(path)
			require.Equal(t, tc.valid, err == nil, "loader: %v", err)
			report := Inspect(path, Options{})
			require.Equal(t, tc.valid, !report.Failed(false), "preflight: %+v", report.Diagnostics)
			if tc.valid {
				require.Equal(t, tc.enabled, spec.Config.WorkspaceCapturePrecheck)
				require.Equal(t, tc.enabled, hasDiagnostic(report, "workspace.capture_precheck", Unresolved))
			}
		})
	}
}

func TestWorkspaceCapturePrecheckStaticInspectionDoesNotLaunchGitOrFetch(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	src, err := os.Open(executable)
	require.NoError(t, err)
	defer func() { require.NoError(t, src.Close()) }()
	binDir := t.TempDir()
	gitName := "git"
	if runtime.GOOS == "windows" {
		gitName += ".exe"
	}
	gitPath := filepath.Join(binDir, gitName)
	dst, err := os.OpenFile(gitPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	require.NoError(t, err)
	_, err = io.Copy(dst, src)
	require.NoError(t, err)
	require.NoError(t, dst.Close())
	marker := filepath.Join(binDir, "git.invoked")
	t.Setenv("WAZA_PREFLIGHT_GIT_SENTINEL", marker)
	t.Setenv("PATH", binDir)
	cmd := exec.Command(gitPath)
	err = cmd.Run()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 93, exit.ExitCode(), "the fake Git process must prove its sentinel works")
	require.FileExists(t, marker)
	require.NoError(t, os.Remove(marker))

	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"type":"object"}`))
	}))
	defer server.Close()
	response, err := server.Client().Get(server.URL)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.EqualValues(t, 1, requests.Load(), "the network sentinel must be reachable")
	requests.Store(0)

	repo := t.TempDir()
	eval := strings.Replace(validEval, "  executor: mock\n", "  executor: copilot-sdk\n  workspace_capture_precheck: true\n", 1) +
		"\nmcp_mocks: [{name: fixture, fixtures: mocks}]\n"
	task := strings.Replace(validTask, "  prompt: Inspect local evidence.\n",
		fmt.Sprintf("  prompt: Inspect local evidence.\n  repos: [{type: worktree, source: %s, commit: selected-revision, dest: checkout}]\n", strconv.Quote(repo)), 1)
	path, dir := writeSuite(t, eval, task)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "mocks"), 0o700))
	fixture := fmt.Sprintf(`{"responses":[{"match_schema":{"$ref":%s},"return":"ready"}]}`, strconv.Quote(server.URL))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mocks", "read.json"), []byte(fixture), 0o600))
	report := Inspect(path, Options{})
	require.False(t, report.Failed(false), "%+v", report.Diagnostics)
	require.True(t, hasDiagnostic(report, "workspace.capture_precheck", Unresolved))
	require.True(t, hasDiagnostic(report, "repository.revision", Unresolved))
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "repository.revision" {
			require.Contains(t, diagnostic.Message, "selected Git revision")
			require.Contains(t, diagnostic.Message, "materialized worktree")
			require.Contains(t, diagnostic.Message, "not checked")
		}
	}
	require.NoFileExists(t, marker)
	require.Zero(t, requests.Load(), "static preflight must not fetch external schema references")
}
