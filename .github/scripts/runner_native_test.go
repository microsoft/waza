package scripts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/microsoft/waza/internal/runnercontract"
	"github.com/microsoft/waza/internal/runneridentity"
	"github.com/microsoft/waza/internal/runnerterminal"
	"github.com/stretchr/testify/require"
)

// This uses a real built CLI and SDK with a synthetic subprocess, not a native
// Copilot runtime or a provider. The child gets no inherited credentials/config.
func TestRunnerNativeProductionProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("these process controls currently execute on Unix")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	buildDir := t.TempDir()
	binary := filepath.Join(buildDir, "waza")
	fixture := filepath.Join(buildDir, "synthetic-runtime")
	for _, build := range []struct{ output, source string }{
		{binary, "./cmd/waza"},
		{fixture, "./.github/scripts/testdata/runner-runtime"},
	} {
		cmd := exec.CommandContext(t.Context(), "go", "build", "-o", build.output, build.source)
		cmd.Dir = root
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "build %s: %s", build.source, output)
	}
	data, err := os.ReadFile(filepath.Join(root, "examples", "runner", "copilot-unit.json"))
	require.NoError(t, err)
	t.Setenv("GITHUB_TOKEN", "synthetic-ambient-credential-must-not-reach-child")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", "http://synthetic-provider-must-not-reach-child.invalid")
	for _, control := range []struct {
		mode    string
		outcome runnerterminal.Outcome
		calls   int
	}{
		{"success", runnerterminal.Success, 1},
		{"failed-check", runnerterminal.EvaluationFailure, 1},
		{"session-error", runnerterminal.InfrastructureFailure, 1},
		{"timeout", runnerterminal.Timeout, 1},
		{"startup-failure", runnerterminal.InfrastructureFailure, 0},
		{"bad-protocol", runnerterminal.InfrastructureFailure, 0},
		{"options-failure", runnerterminal.InfrastructureFailure, 1},
		{"unsupported", runnerterminal.UnsupportedCapability, 0},
	} {
		t.Run(control.mode, func(t *testing.T) {
			request, err := runnercontract.Parse(data)
			require.NoError(t, err)
			request.Input.Eval = strings.ReplaceAll(request.Input.Eval, "gpt-4.1", "synthetic-no-provider")
			if control.mode == "timeout" {
				request.TimeoutMS = 5000
			}
			if control.mode == "unsupported" {
				request.RequiredCapabilities = append(request.RequiredCapabilities, "synthetic.unsupported")
			}
			input, err := json.Marshal(request)
			require.NoError(t, err)
			scratch := t.TempDir()
			logPath := filepath.Join(scratch, "rpc.ndjson")
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "runner", "run")
			cmd.WaitDelay = 2 * time.Second
			cmd.Dir = scratch
			cmd.Env = []string{
				"HOME=" + scratch, "COPILOT_HOME=" + scratch, "TMPDIR=" + scratch,
				"PATH=" + buildDir, "NO_COLOR=1", "COPILOT_CLI_PATH=" + fixture,
				"WAZA_SYNTHETIC_MODE=" + control.mode, "WAZA_SYNTHETIC_LOG=" + logPath,
			}
			cmd.Stdin = bytes.NewReader(input)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			runErr := cmd.Run()
			log, logErr := os.ReadFile(logPath)
			if runErr != nil && control.outcome == runnerterminal.Success {
				t.Logf("stdout=%s stderr=%s RPC=%s", stdout.String(), stderr.String(), log)
			}
			require.NoError(t, ctx.Err(), "outer process timeout: %s", stderr.String())
			wantExit, ok := control.outcome.ExitCode()
			require.True(t, ok)
			if wantExit == 0 {
				require.NoError(t, runErr, "%s", stderr.String())
			} else {
				exit, ok := errors.AsType[*exec.ExitError](runErr)
				require.True(t, ok, "%v: %s", runErr, stderr.String())
				require.Equal(t, wantExit, exit.ExitCode(), "%s", stdout.String())
			}
			var binding *runnerterminal.Binding
			if control.mode != "unsupported" {
				identity, err := runneridentity.Derive(request)
				require.NoError(t, err)
				binding = &runnerterminal.Binding{
					Selection: request.Selection, Identity: identity,
					GraderIDs: []string{"_output_contains"}, ExecutionMode: "copilot",
				}
			}
			terminal, err := runnerterminal.Validate(stdout.Bytes(), binding)
			require.NoError(t, err, "%s\nstderr: %s", stdout.String(), stderr.String())
			require.Equal(t, control.outcome, terminal.Outcome)
			require.Equal(t, control.calls, terminal.EngineCalls)
			if control.mode == "unsupported" {
				_, err := os.Stat(logPath)
				require.ErrorIs(t, err, os.ErrNotExist, "rejected request must not launch the runtime")
				return
			}
			require.Equal(t, &request.Selection, terminal.Selection)
			require.NoError(t, logErr)
			for name, body := range map[string][]byte{"stdout": stdout.Bytes(), "stderr": stderr.Bytes(), "RPC log": log} {
				require.NotContains(t, string(body), "WAZA_RUNTIME_OWNER=", "%s must not expose the runtime ownership token", name)
			}
			decoder := json.NewDecoder(bytes.NewReader(log))
			counts := make(map[string]int)
			for {
				var entry struct {
					Method          string         `json:"method"`
					Args            []string       `json:"args"`
					EnvironmentKeys []string       `json:"environment_keys"`
					Params          map[string]any `json:"params"`
				}
				err := decoder.Decode(&entry)
				if err == io.EOF {
					break
				}
				require.NoError(t, err)
				counts[entry.Method]++
				switch entry.Method {
				case "fixture.start":
					require.True(t, slices.Contains(entry.Args, "--stdio"))
					// WAZA_RUNTIME_OWNER is waza's per-client ownership marker,
					// used to confirm the SDK reaped the runtime it spawned.
					require.ElementsMatch(t, []string{
						"HOME", "COPILOT_HOME", "TMPDIR", "PATH", "NO_COLOR",
						"COPILOT_CLI_PATH", "WAZA_SYNTHETIC_MODE", "WAZA_SYNTHETIC_LOG",
						"COPILOT_RUNTIME_PROCESS_FILE_LOGGING", "WAZA_RUNTIME_OWNER",
					}, entry.EnvironmentKeys, "only the explicit child environment, SDK logging flag, and runtime ownership marker may reach the fixture")
				case "session.create":
					require.Equal(t, "synthetic-no-provider", entry.Params["model"])
					// SDK v2 nests session options into wire groups.
					group := func(name string) map[string]any {
						value, ok := entry.Params[name].(map[string]any)
						require.True(t, ok, "session.create must carry the %q group", name)
						return value
					}
					require.Equal(t, false, group("skills")["enabled"])
					tools := group("tools")
					require.Contains(t, tools, "availableTools")
					require.Equal(t, []any{}, tools["availableTools"])
					require.Empty(t, tools["definitions"])
					if mcp, ok := entry.Params["mcp"].(map[string]any); ok {
						require.Empty(t, mcp["servers"])
					}
					require.Equal(t, false, entry.Params["enableConfigDiscovery"], "enableConfigDiscovery must explicitly disable runtime defaults")
					for _, field := range []struct{ group, key string }{
						{"hooks", "enableRepositoryHooks"},
						{"instructions", "onDemandDiscovery"},
						{"state", "enableCrossSessionStore"},
						{"git", "enableHostGitOperations"},
					} {
						require.Equal(t, false, group(field.group)[field.key], "%s.%s must explicitly disable runtime defaults", field.group, field.key)
					}
					require.Equal(t, true, group("instructions")["skipCustomInstructions"])
					require.Equal(t, true, group("state")["skipEmbeddingRetrieval"])
					require.Equal(t, map[string]any{"enabled": false}, group("state")["memory"])
					for _, legacy := range []string{
						"enableSkills", "availableTools", "mcpServers", "enableFileHooks",
						"enableOnDemandInstructionDiscovery", "enableSessionStore", "enableHostGitOperations",
						"skipCustomInstructions", "skipEmbeddingRetrieval", "memory",
					} {
						require.NotContains(t, entry.Params, legacy, "v1 flat field %s must not reach the v2 runtime", legacy)
					}
				case "session.options.update":
					instructions, ok := entry.Params["instructions"].(map[string]any)
					require.True(t, ok, "session.options.update must carry the instructions group")
					require.Equal(t, true, instructions["skipCustomInstructions"])
					require.NotContains(t, entry.Params, "skipCustomInstructions", "v1 flat field must not reach the v2 runtime")
				case "session.send":
					require.Equal(t, "hello", entry.Params["prompt"])
				}
			}
			require.NoError(t, checkRunnerRPCCounts(control.mode, control.calls, counts), "no adjacent session, retry, resume or other RPC is permitted")
			if control.mode == "options-failure" {
				require.Contains(t, terminal.Diagnostics[0].Message, "execute/create_failed")
				require.NotContains(t, terminal.Diagnostics[0].Message, "synthetic options update rejection")
			}
			if control.outcome == runnerterminal.Success || control.outcome == runnerterminal.EvaluationFailure {
				require.NotNil(t, terminal.Observation)
				require.Equal(t, []runnerterminal.Verdict{{
					Identifier: "_output_contains", Passed: control.outcome == runnerterminal.Success,
				}}, terminal.Observation.Validations)
			}
			if terminal.Observation != nil {
				require.Equal(t, request.Selection, terminal.Observation.Selection)
				require.Equal(t, 2, terminal.Observation.RunNumber)
				require.Equal(t, request.Selection.Attempt, terminal.Observation.Attempts)
			}
			t.Logf("synthetic subprocess only: outcome=%s selection=%+v calls=%d RPC=%v", terminal.Outcome, request.Selection, terminal.EngineCalls, counts)
		})
	}
}

// timeoutFinalMetricsMethod is the runner's bounded final usage capture. After a
// timeout the runner may exit before that request reaches the synthetic runtime,
// so the log holds zero or one call (run 49929880078); nothing else may follow.
const timeoutFinalMetricsMethod = "session.usage.getMetrics"

func expectedRunnerRPCCounts(mode string, calls int) map[string]int {
	expected := map[string]int{"fixture.start": 1}
	if mode != "startup-failure" {
		expected["connect"] = 1
	}
	if calls != 1 {
		return expected
	}
	expected["auth.getStatus"] = 1
	expected["session.create"] = 1
	expected["session.options.update"] = 1
	switch mode {
	case "options-failure":
		expected["session.detach"] = 1
		expected["runtime.shutdown"] = 1
	case "timeout":
		expected["session.send"] = 1
		expected["session.sendAndWait"] = 1
	default:
		expected["session.send"] = 1
		expected["session.sendAndWait"] = 1
		expected[timeoutFinalMetricsMethod] = 1
		expected["session.detach"] = 1
		expected["session.delete"] = 1
		expected["runtime.shutdown"] = 1
	}
	return expected
}

// checkRunnerRPCCounts requires exact RPC counts, except that a timeout permits
// at most one final usage-metrics request.
func checkRunnerRPCCounts(mode string, calls int, counts map[string]int) error {
	expected := expectedRunnerRPCCounts(mode, calls)
	observed := maps.Clone(counts)
	if mode == "timeout" && calls == 1 {
		switch metrics := observed[timeoutFinalMetricsMethod]; metrics {
		case 0:
		case 1:
			delete(observed, timeoutFinalMetricsMethod)
		default:
			return fmt.Errorf("timeout permits at most one final %s, observed %d", timeoutFinalMetricsMethod, metrics)
		}
	}
	if !maps.Equal(expected, observed) {
		return fmt.Errorf("RPC counts: expected %v, observed %v", expected, counts)
	}
	return nil
}

func TestCheckRunnerRPCCountsControls(t *testing.T) {
	timeout := expectedRunnerRPCCounts("timeout", 1)
	require.NotContains(t, timeout, timeoutFinalMetricsMethod)
	require.Contains(t, timeout, "session.sendAndWait", "timeout control must inspect a started session")
	with := func(base map[string]int, method string, count int) map[string]int {
		counts := maps.Clone(base)
		counts[method] = count
		return counts
	}
	for _, tc := range []struct {
		name   string
		mode   string
		counts map[string]int
		ok     bool
	}{
		{"timeout-no-final-metrics", "timeout", timeout, true},
		{"timeout-one-final-metrics", "timeout", with(timeout, timeoutFinalMetricsMethod, 1), true},
		{"timeout-two-final-metrics", "timeout", with(timeout, timeoutFinalMetricsMethod, 2), false},
		{"timeout-detach", "timeout", with(timeout, "session.detach", 1), false},
		{"timeout-delete", "timeout", with(with(timeout, timeoutFinalMetricsMethod, 1), "session.delete", 1), false},
		{"timeout-retried-send", "timeout", with(timeout, "session.send", 2), false},
		{"timeout-missing-send", "timeout", with(timeout, "session.send", 0), false},
		{"success-exact", "success", expectedRunnerRPCCounts("success", 1), true},
		{"success-missing-metrics", "success", with(expectedRunnerRPCCounts("success", 1), timeoutFinalMetricsMethod, 0), false},
		{"success-extra-metrics", "success", with(expectedRunnerRPCCounts("success", 1), timeoutFinalMetricsMethod, 2), false},
		{"options-failure-metrics", "options-failure", with(expectedRunnerRPCCounts("options-failure", 1), timeoutFinalMetricsMethod, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRunnerRPCCounts(tc.mode, 1, tc.counts)
			if tc.ok {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
