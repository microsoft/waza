package preflight

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/registry"
	"github.com/stretchr/testify/require"
)

func TestInspectProcessExecutorOffline(t *testing.T) {
	eval := strings.Replace(validEval, "  executor: mock", "  executor: process\n  process:\n    command: nonexistent-process-sentinel\n    args: ['--stdio']\n    env_allowlist: ['DEMO_*']", 1)
	path, _ := writeSuite(t, eval, validTask)

	report := Inspect(path, Options{})
	require.Equal(t, "process", report.Executor)
	require.False(t, hasDiagnostic(report, "eval.schema", Invalid), "%+v", report.Diagnostics)
	require.False(t, hasDiagnostic(report, "eval.configuration", Invalid), "%+v", report.Diagnostics)
	require.False(t, hasDiagnostic(report, "runtime.executor", Unsupported))
	require.True(t, hasDiagnostic(report, "runtime.availability", Unresolved))
	require.Contains(t, report.Capabilities, Capability{
		Name: "task_execution", State: Verified,
		Meaning: "External out-of-process executor over JSON-RPC stdio; runtime availability is not verified offline.",
	})
	require.Contains(t, report.Capabilities, Capability{
		Name: "mcp_servers", State: Unsupported,
		Meaning: "Static capability only; not proof of configuration enforcement or task success.",
	})
	require.Contains(t, report.Capabilities, Capability{
		Name: "command_mocks", State: Unsupported,
		Meaning: "Static capability only; not proof of configuration enforcement or task success.",
	})
	require.Contains(t, report.Capabilities, Capability{
		Name: "runtime_tool_boundary", State: Unsupported,
		Meaning: "Static capability only; not proof of configuration enforcement or task success.",
	})

	// Unsupported task features fail preflight offline.
	badTask := validTask + "\ncommand_mocks: []\n"
	badPath, _ := writeSuite(t, eval, badTask)
	badReport := Inspect(badPath, Options{})
	require.True(t, hasDiagnostic(badReport, "task.executor", Invalid))

	contTask := strings.Replace(validTask, "requirements:", "  - name: resume\n    type: prompt\n    config:\n      prompt: grade\n      continue_session: true\nrequirements:", 1)
	contPath, _ := writeSuite(t, eval, contTask)
	contReport := Inspect(contPath, Options{})
	require.True(t, hasDiagnostic(contReport, "task.executor", Invalid))

	// Locked grader preset expanding to continue_session: true is rejected offline for executor: process.
	cacheDir := t.TempDir()
	t.Setenv("WAZA_MODULE_CACHE", cacheDir)
	ref := "github.com/example/checks/resume.yaml@v1"
	commit := strings.Repeat("c", 40)
	modDir := filepath.Join(cacheDir, "github.com", "example", "checks", commit)
	require.NoError(t, os.MkdirAll(modDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(modDir, "resume.yaml"), []byte("name: resume_locked\ntype: prompt\nconfig:\n  prompt: grade\n  continue_session: true\n"), 0o600))
	digest, err := registry.DigestDirectory(modDir)
	require.NoError(t, err)

	lockedEval := eval + "\ngraders:\n  - name: resume_locked\n    ref: '" + ref + "'\n"
	lockedPath, lockedDir := writeSuite(t, lockedEval, validTask)
	lock := models.NewLockfile()
	lock.UpsertGrader(models.LockfileGrader{Ref: ref, Commit: commit, Digest: digest, URL: "https://not-fetched.invalid"})
	require.NoError(t, models.WriteLockfile(filepath.Join(lockedDir, models.LockfileName), lock))

	lockedReport := Inspect(lockedPath, Options{})
	require.True(t, hasDiagnostic(lockedReport, "grader.executor", Invalid), "%+v", lockedReport.Diagnostics)
	require.True(t, lockedReport.Failed(false))
}
