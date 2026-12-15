package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/microsoft/waza/web"
	"github.com/stretchr/testify/require"
)

type serveProcessOutput struct {
	mu   sync.Mutex
	data bytes.Buffer
}

type serveProcess struct {
	command *exec.Cmd
	output  serveProcessOutput
	done    chan struct{}
	waitErr error
}

func (o *serveProcessOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.data.Write(p)
}

func (o *serveProcessOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.data.String()
}

func requireServeDashboardAssets(t *testing.T) {
	t.Helper()
	dist := filepath.Join("..", "..", "web", "dist")
	index, err := os.ReadFile(filepath.Join(dist, "index.html"))
	require.NoError(t, err)
	embeddedIndex, err := fs.ReadFile(web.Assets, "dist/index.html")
	require.NoError(t, err)
	require.Equal(t, index, embeddedIndex, "embedded dashboard index differs from the current build")

	refs := regexp.MustCompile(`(?:src|href)="(/assets/[^"]+)"`).FindAllSubmatch(index, -1)
	require.NotEmpty(t, refs, "dashboard index must reference real built assets")
	var hasJS, hasCSS bool
	for _, ref := range refs {
		asset := strings.TrimPrefix(string(ref[1]), "/")
		disk, err := os.ReadFile(filepath.Join(dist, filepath.FromSlash(asset)))
		require.NoError(t, err, "missing dashboard asset %s", asset)
		require.NotEmpty(t, disk, "empty dashboard asset %s", asset)
		embedded, err := fs.ReadFile(web.Assets, "dist/"+asset)
		require.NoError(t, err, "missing embedded dashboard asset %s", asset)
		require.Equal(t, sha256.Sum256(disk), sha256.Sum256(embedded), "dashboard asset differs from the embedded build: %s", asset)
		switch filepath.Ext(asset) {
		case ".js":
			hasJS = true
		case ".css":
			hasCSS = true
		}
	}
	require.True(t, hasJS && hasCSS, "dashboard must include its JavaScript and CSS bundles")
}

func TestServeHealthMatchesExecutableVersion(t *testing.T) {
	requireServeDashboardAssets(t)

	stampedVersion := fmt.Sprintf("87.6.1210-health.1+test.%d", os.Getpid())
	binary := filepath.Join(t.TempDir(), "waza")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	buildCtx, cancelBuild := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancelBuild()
	build := exec.CommandContext(buildCtx, "go", "build", "-mod=readonly",
		"-ldflags", "-X main.version="+stampedVersion, "-o", binary, ".")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off")
	started := time.Now()
	buildOutput, err := build.CombinedOutput()
	require.NoError(t, buildCtx.Err(), "CLI build timed out after %s: %v; output=%s", time.Since(started), err, buildOutput)
	require.NoError(t, err, "CLI build failed after %s: %s", time.Since(started), buildOutput)
	t.Logf("production CLI build completed in %s", time.Since(started))

	root := t.TempDir()
	home := filepath.Join(root, "home")
	appdata := filepath.Join(root, "appdata")
	localappdata := filepath.Join(root, "localappdata")
	data := filepath.Join(root, "data")
	state := filepath.Join(root, "state")
	results := filepath.Join(root, "results")
	for _, dir := range []string{home, appdata, localappdata, data, state, results} {
		require.NoError(t, os.Mkdir(dir, 0o700))
	}
	env := append(os.Environ(),
		"HOME="+home, "USERPROFILE="+home,
		"APPDATA="+appdata, "LOCALAPPDATA="+localappdata,
		"XDG_CONFIG_HOME="+appdata, "XDG_CACHE_HOME="+localappdata,
		"XDG_DATA_HOME="+data, "XDG_STATE_HOME="+state,
		"WAZA_TELEMETRY_OPTOUT=1", "DO_NOT_TRACK=1", "WAZA_NO_UPDATE_CHECK=1", "NO_COLOR=1")

	versionCtx, cancelVersion := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancelVersion()
	versionCommand := exec.CommandContext(versionCtx, binary, "--no-telemetry", "--no-update-check", "--version")
	versionCommand.Dir, versionCommand.Env = root, env
	versionOutput, err := versionCommand.CombinedOutput()
	require.NoError(t, versionCtx.Err(), "version command timed out: %v; output=%s", err, versionOutput)
	require.NoError(t, err, "version command failed: %s", versionOutput)
	cliVersion := strings.TrimSpace(string(versionOutput))
	require.Equal(t, "waza version "+stampedVersion, cliVersion)
	cliVersion = strings.TrimPrefix(cliVersion, "waza version ")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	listenerAddress := listener.Addr()
	address, ok := listenerAddress.(*net.TCPAddr)
	require.NoError(t, listener.Close())
	require.True(t, ok, "listener address is not TCP: %v", listenerAddress)
	port := address.Port

	process := startServeProcess(t, binary, root, results, env, port)
	observeProcess := observeServeProcess(t, process.command.Process, &process.output)
	observeProcess(true)
	response, body := waitForServeHealth(t, process, port) //nolint:bodyclose // waitForServeHealth reads and closes the body
	observeProcess(true)
	require.Equal(t, http.StatusOK, response.StatusCode, "health body=%s; output=%s", body, process.output.String())
	require.Equal(t, "application/json", response.Header.Get("Content-Type"))
	var health map[string]string
	require.NoError(t, json.Unmarshal(body, &health), "health body=%s", body)
	require.Equal(t, map[string]string{"status": "ok", "version": cliVersion}, health)

	process.stop(t)
	observeProcess(false)
}

func startServeProcess(t *testing.T, binary, root, results string, env []string, port int) *serveProcess {
	t.Helper()
	command := exec.CommandContext(t.Context(), binary, "serve", "--no-browser",
		"--port", strconv.Itoa(port), "--results-dir", results, "--no-telemetry", "--no-update-check")
	command.Dir, command.Env = root, env
	command.WaitDelay = 3 * time.Second
	process := &serveProcess{command: command, done: make(chan struct{})}
	command.Stdout, command.Stderr = &process.output, &process.output
	started := time.Now()
	require.NoError(t, command.Start(), "starting native serve process: %s", process.output.String())
	t.Logf("serve process started: os=%s pid=%d process_start_elapsed=%s", runtime.GOOS, command.Process.Pid, time.Since(started))
	go func() {
		process.waitErr = command.Wait()
		close(process.done)
	}()
	t.Cleanup(func() { process.cleanup(t) })
	return process
}

func (p *serveProcess) cleanup(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
		return
	default:
	}
	if err := p.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("killing serve process %d: %v; output=%s", p.command.Process.Pid, err, p.output.String())
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Errorf("serve process %d did not exit after cleanup; output=%s", p.command.Process.Pid, p.output.String())
	}
}

func waitForServeHealth(t *testing.T, process *serveProcess, port int) (*http.Response, []byte) {
	t.Helper()
	url := fmt.Sprintf("http://127.0.0.1:%d/api/health", port)
	readyCtx, cancelReady := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancelReady()
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
		Timeout:   500 * time.Millisecond,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var lastErr error
	for {
		select {
		case <-process.done:
			t.Fatalf("serve process %d exited before readiness: %v; output=%s",
				process.command.Process.Pid, process.waitErr, process.output.String())
		case <-readyCtx.Done():
			t.Fatalf("serve process %d not ready at %s: %v; last error=%v; output=%s",
				process.command.Process.Pid, url, readyCtx.Err(), lastErr, process.output.String())
		default:
		}
		request, err := http.NewRequestWithContext(readyCtx, http.MethodGet, url, nil)
		require.NoError(t, err)
		response, err := client.Do(request)
		lastErr = err
		if lastErr == nil {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
			closeErr := response.Body.Close()
			require.NoError(t, readErr, "reading health response; output=%s", process.output.String())
			require.NoError(t, closeErr, "closing health response; output=%s", process.output.String())
			return response, body
		}
		select {
		case <-process.done:
			t.Fatalf("serve process %d exited before readiness: %v; last error=%v; output=%s",
				process.command.Process.Pid, process.waitErr, lastErr, process.output.String())
		case <-readyCtx.Done():
			t.Fatalf("serve process %d not ready at %s: %v; last error=%v; output=%s",
				process.command.Process.Pid, url, readyCtx.Err(), lastErr, process.output.String())
		case <-ticker.C:
		}
	}
}

func (p *serveProcess) stop(t *testing.T) {
	t.Helper()
	require.NoError(t, p.command.Process.Kill(), "stopping serve process %d; output=%s", p.command.Process.Pid, p.output.String())
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatalf("serve process %d did not exit after termination; output=%s", p.command.Process.Pid, p.output.String())
	}
	var exitErr *exec.ExitError
	require.ErrorAs(t, p.waitErr, &exitErr, "expected terminated process; output=%s", p.output.String())
	require.NotNil(t, p.command.ProcessState)
	require.False(t, p.command.ProcessState.Success())
}
