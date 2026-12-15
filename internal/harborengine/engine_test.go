package harborengine

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/harbor"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func verifier(t *testing.T) string {
	t.Helper()
	header := make([]byte, 64)
	copy(header, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(header[16:], 2)
	binary.LittleEndian.PutUint16(header[18:], 62)
	binary.LittleEndian.PutUint32(header[20:], 1)
	binary.LittleEndian.PutUint16(header[52:], 64)
	path := filepath.Join(t.TempDir(), "waza")
	require.NoError(t, os.WriteFile(path, header, 0o700))
	return path
}

func fakeEngine(t *testing.T) *Engine {
	t.Helper()
	t.Setenv("WAZA_HARBOR_HELPER", "1")
	e := New(Options{
		EvalPath: filepath.Join("..", "..", "examples", "harbor-run", "eval.yaml"),
		Agent:    "oracle", Sandbox: "docker", Concurrent: 2, Trials: 1, Timeout: time.Minute,
		Export: harbor.Options{VerifierBinary: verifier(t)},
	})
	e.lookPath = func(string) (string, error) { return os.Executable() }
	e.command = func(ctx context.Context, binary string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, binary, append([]string{"-test.run=^TestHarborProcess$", "--"}, args...)...)
	}
	t.Cleanup(func() { require.NoError(t, e.Shutdown(context.Background())) })
	return e
}

func helperCmd(mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHarborProcess$", "--")
	cmd.Env = append(os.Environ(), "WAZA_HARBOR_MODE="+mode)
	return cmd
}

// TestHarborProcess is a cross-platform fake executable, not a shell script.
func TestHarborProcess(t *testing.T) {
	if os.Getenv("WAZA_HARBOR_HELPER") != "1" {
		return
	}
	args := os.Args[slices.Index(os.Args, "--")+1:]
	arg := func(name string) string {
		i := slices.Index(args, name)
		if i < 0 || i+1 == len(args) {
			os.Exit(90)
		}
		return args[i+1]
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "child" {
		for {
			if err := os.WriteFile(os.Getenv("WAZA_HARBOR_HEARTBEAT"), []byte(time.Now().String()), 0o600); err != nil {
				os.Exit(95)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "tree" {
		child := helperCmd("child")
		if err := child.Start(); err != nil {
			os.Exit(96)
		}
		if err := child.Wait(); err != nil {
			os.Exit(97)
		}
		os.Exit(0)
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "escape" {
		if err := startEscapedChild(); err != nil {
			os.Exit(98)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "middle" {
		if err := helperCmd("child").Start(); err != nil {
			os.Exit(99)
		}
		os.Exit(0)
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "timeout" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "no-job" {
		fmt.Fprintln(os.Stderr, "secret-child-output")
		os.Exit(3)
	}
	job := filepath.Join(arg("--jobs-dir"), arg("--job-name"))
	write := func(name string, value any) {
		data, err := json.Marshal(value)
		if err != nil {
			os.Exit(91)
		}
		path := filepath.Join(job, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			os.Exit(92)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			os.Exit(93)
		}
	}
	write("lock.json", map[string]any{"harbor": map[string]string{"version": "0.27.0"}})
	write("result.json", map[string]any{"id": "test", "n_total_trials": 1})
	if os.Getenv("WAZA_HARBOR_MODE") != "incomplete" {
		write(filepath.Join("write-report__trial", "result.json"), map[string]any{
			"task_name": "write-report", "trial_name": "write-report__trial",
			"config": map[string]any{
				"agent":       map[string]string{"name": arg("--agent"), "model_name": "test-model"},
				"environment": map[string]string{"type": arg("--env")},
			},
			"verifier_result": map[string]any{"rewards": map[string]float64{"report_exists": 1}},
		})
	}
	write("args.json", args)
	if _, err := os.Stat(filepath.Join(arg("--path"), "write-report", harbor.MetadataFile)); err != nil {
		os.Exit(94)
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "partial" {
		os.Exit(4)
	}
	if os.Getenv("WAZA_HARBOR_MODE") == "timeout-partial" {
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func TestBatchExportRunImportAndCleanup(t *testing.T) {
	e := fakeEngine(t)
	t.Setenv("WAZA_TEST_CREDENTIAL", "secret-value-never-in-argv")
	e.opts.AgentEnv = []string{"WAZA_TEST_CREDENTIAL"}
	e.opts.Model = "test-model"
	require.NoError(t, e.Initialize(t.Context()))
	result, err := e.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Equal(t, "harbor", result.Outcome.Setup.EngineType)
	require.Equal(t, 1, result.Outcome.Digest.Succeeded)
	require.Equal(t, "test-model", result.Outcome.Setup.ModelID)
	args, err := os.ReadFile(filepath.Join(e.Workspace(), "jobs", "waza", "args.json"))
	require.NoError(t, err)
	require.Contains(t, string(args), "WAZA_TEST_CREDENTIAL=${WAZA_TEST_CREDENTIAL}")
	require.NotContains(t, string(args), "secret-value")
	require.Contains(t, string(args), `"--n-concurrent","2"`)
	require.Contains(t, string(args), `"--n-attempts","1"`)
	require.Contains(t, string(args), `"--model","test-model"`)
	_, err = e.Execute(t.Context(), nil)
	require.ErrorContains(t, err, "batch-oriented")
	workspace := e.Workspace()
	require.NoError(t, e.Shutdown(t.Context()))
	require.NoDirExists(t, workspace)
	require.NoError(t, e.Shutdown(t.Context()))
}

func TestBatchFailures(t *testing.T) {
	for _, mode := range []string{"partial", "incomplete", "no-job", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			e := fakeEngine(t)
			t.Setenv("WAZA_HARBOR_MODE", mode)
			if mode == "timeout" {
				e.opts.Timeout = 50 * time.Millisecond
			}
			require.NoError(t, e.Initialize(t.Context()))
			result, err := e.RunBenchmark(t.Context())
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret-child-output")
			switch mode {
			case "partial":
				require.NotNil(t, result, "failed jobs must preserve importable results")
				require.Equal(t, 1, result.Outcome.Digest.Errors)
				require.Zero(t, result.Outcome.Digest.Succeeded)
				require.NotEmpty(t, result.Outcome.TestOutcomes[0].Runs[0].PartialValidations)
			case "timeout":
				require.ErrorIs(t, err, context.DeadlineExceeded)
			default:
				require.Nil(t, result)
			}
		})
	}
}

func TestBatchRejectsWrongTrialCount(t *testing.T) {
	e := fakeEngine(t)
	e.opts.Trials = 2
	require.NoError(t, e.Initialize(t.Context()))
	result, err := e.RunBenchmark(t.Context())
	require.NotNil(t, result)
	require.ErrorContains(t, err, "trial counts")
	require.Equal(t, 1, result.Outcome.Digest.Errors)
}

func TestTimeoutPreservesCompletedTrialEvidence(t *testing.T) {
	e := fakeEngine(t)
	t.Setenv("WAZA_HARBOR_MODE", "timeout-partial")
	e.opts.Timeout = 3 * time.Second
	require.NoError(t, e.Initialize(t.Context()))
	result, err := e.RunBenchmark(t.Context())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotNil(t, result)
	require.Equal(t, 1, result.Outcome.Digest.Errors)
	require.NotEmpty(t, result.Outcome.TestOutcomes[0].Runs[0].PartialValidations)
}

func TestBatchUsesEffectiveConfiguration(t *testing.T) {
	e := fakeEngine(t)
	original, err := models.LoadEvalSpecOffline(e.opts.EvalPath)
	require.NoError(t, err)
	dir := t.TempDir()
	source := `schemaVersion: "2.0"
name: effective-eval
scenario: write-report
config:
  executor: harbor
  model: test-model
  trials_per_task: 1
  timeout_seconds: 60
graders:
  - ref: example.com/acme/graders#report@v1.0.0
    name: report_exists
tasks: [report.yaml]
`
	e.opts.EvalPath = filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(e.opts.EvalPath, []byte(source), 0o600))
	task, err := os.ReadFile(filepath.Join("..", "..", "examples", "harbor-run", "tasks", "report.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "report.yaml"), task, 0o600))
	effective, err := models.LoadEvalSpecOffline(e.opts.EvalPath)
	require.NoError(t, err)
	effective.Graders = original.Graders
	skill := filepath.Join(dir, "skills", "test-skill")
	require.NoError(t, os.MkdirAll(skill, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: test-skill\ndescription: A test skill\n---\nTest\n"), 0o600))
	effective.Config.SkillPaths = []string{skill}
	effective.Config.RequiredSkills = []string{"test-skill"}
	e.opts.Export.EvalSpec = effective
	require.NoError(t, e.Initialize(t.Context()))
	result, err := e.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, result.Outcome.Digest.Succeeded, "resolved grader must be preserved through export and import")
	require.FileExists(t, filepath.Join(e.Workspace(), "dataset", "write-report", "environment", "skills", "test-skill", "SKILL.md"))
	require.Equal(t, source, string(effective.SourceBytes()), "effective overrides must not rewrite provenance")
}

func TestBatchRejectsTaskWatchdog(t *testing.T) {
	e := fakeEngine(t)
	dir := t.TempDir()
	e.opts.EvalPath = filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(e.opts.EvalPath, []byte("name: watchdog\nskill: test\nconfig:\n  executor: harbor\n  timeout_seconds: 10\n  trials_per_task: 1\ntasks: [task.yaml]\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte("id: task\nname: Task\nfirst_event_timeout_seconds: 5\ninputs:\n  prompt: Test\n"), 0o600))
	require.NoError(t, e.Initialize(t.Context()))
	_, err := e.RunBenchmark(t.Context())
	require.ErrorContains(t, err, "first_event_timeout_seconds is not supported")
	require.NoDirExists(t, filepath.Join(e.Workspace(), "jobs"))
}

func TestVerifierBuildProducesStaticLinux(t *testing.T) {
	if testing.Short() {
		t.Skip("cross-compiles the verifier")
	}
	binary := filepath.Join(t.TempDir(), "waza-linux")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-tags", "copilot_no_inprocess", "-buildmode=exe", "-o", binary, "./cmd/waza")
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	file, err := elf.Open(binary)
	require.NoError(t, err)
	defer func() { require.NoError(t, file.Close()) }()
	require.Equal(t, elf.EM_X86_64, file.Machine)
	for _, program := range file.Progs {
		require.NotEqual(t, elf.PT_INTERP, program.Type)
		require.NotEqual(t, elf.PT_DYNAMIC, program.Type)
	}
}

func TestInitializationAndPreservation(t *testing.T) {
	e := fakeEngine(t)
	e.lookPath = func(string) (string, error) { return "", errors.New("missing") }
	require.ErrorContains(t, e.Initialize(t.Context()), "uv tool install harbor")
	e.lookPath = func(string) (string, error) { return os.Executable() }
	e.opts.AgentEnv = []string{"TOKEN=secret"}
	require.ErrorContains(t, e.Initialize(t.Context()), "names only")
	e.opts.AgentEnv = []string{"WAZA_TEST_MISSING_CREDENTIAL"}
	t.Setenv("WAZA_TEST_MISSING_CREDENTIAL", "")
	require.NoError(t, os.Unsetenv("WAZA_TEST_MISSING_CREDENTIAL"))
	require.ErrorContains(t, e.Initialize(t.Context()), "not set")
	e.opts.AgentEnv = nil
	e.opts.KeepWorkspace = true
	require.NoError(t, e.Initialize(t.Context()))
	_, err := e.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.NoError(t, e.Shutdown(t.Context()))
	require.DirExists(t, e.Workspace())
	e.opts.KeepWorkspace = false
}

func TestCancellationStopsDescendants(t *testing.T) {
	// "escape" detaches a descendant from Harbor's process group/console
	// group (setsid on Unix, an orphaned grandchild on Windows).
	for _, mode := range []string{"tree", "escape"} {
		t.Run(mode, func(t *testing.T) { testCancellationStopsDescendants(t, mode) })
	}
}

func testCancellationStopsDescendants(t *testing.T, mode string) {
	e := fakeEngine(t)
	t.Setenv("WAZA_HARBOR_MODE", mode)
	heartbeat := filepath.Join(t.TempDir(), "heartbeat")
	t.Setenv("WAZA_HARBOR_HEARTBEAT", heartbeat)
	require.NoError(t, e.Initialize(t.Context()))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.RunBenchmark(ctx)
		done <- err
	}()
	require.Eventually(t, func() bool {
		info, err := os.Stat(heartbeat)
		return err == nil && info.Size() > 0
	}, 5*time.Second, 20*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("Harbor did not stop after cancellation")
	}
	time.Sleep(100 * time.Millisecond)
	before, err := os.ReadFile(heartbeat)
	require.NoError(t, err)
	time.Sleep(150 * time.Millisecond)
	after, err := os.ReadFile(heartbeat)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "Harbor descendant survived cancellation")
}
