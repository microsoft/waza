package execution

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/waza/internal/commandmock"
	"github.com/microsoft/waza/internal/embedded"
	"github.com/stretchr/testify/require"
)

// stubClient is a no-op CopilotClient used only to verify SharedClient
// returns the same instance and Shutdown is idempotent.
type stubClient struct{ stops int }

func (s *stubClient) CreateSession(context.Context, *copilot.CreateSessionOptions) (CopilotSession, error) {
	return nil, nil
}
func (s *stubClient) GetAuthStatus(context.Context) (*copilot.GetAuthStatusResponse, error) {
	return nil, nil
}
func (s *stubClient) Start(context.Context) error { return nil }
func (s *stubClient) Stop() error                 { s.stops++; return nil }
func (s *stubClient) ResumeSessionWithOptions(context.Context, string, *copilot.ResumeSessionOptions) (CopilotSession, error) {
	return nil, nil
}
func (s *stubClient) DeleteSession(context.Context, string) error { return nil }
func (s *stubClient) ListModels(context.Context) ([]copilot.Model, error) {
	return nil, nil
}

type blockingStopClient struct {
	stubClient
	started chan struct{}
	forced  chan struct{}
	once    sync.Once
}

func (c *blockingStopClient) Stop() error {
	c.stops++
	close(c.started)
	<-c.forced
	return nil
}

func (c *blockingStopClient) ForceStop() {
	c.once.Do(func() { close(c.forced) })
}

func TestSharedClient_ReturnsSameInstance(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	stub := &stubClient{}
	embeddedCLIPath = func() (string, error) { return "/tmp/embedded-copilot", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return stub }
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	a := SharedClient(SharedClientOptions{})
	b := SharedClient(SharedClientOptions{LogLevel: "debug"}) // ignored after first call
	if a != b {
		t.Fatalf("expected SharedClient to return the same instance")
	}
	if a == nil {
		t.Fatalf("SharedClient returned nil")
	}
}

func TestShutdownSharedClient_Idempotent(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	stub := &stubClient{}
	embeddedCLIPath = func() (string, error) { return "/tmp/embedded-copilot", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return stub }
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	_ = SharedClient(SharedClientOptions{})
	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("first shutdown: %v", err)
	}
	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("second shutdown should be no-op: %v", err)
	}
	if stub.stops != 1 {
		t.Fatalf("expected client Stop to be called once, got %d", stub.stops)
	}
}

func TestShutdownSharedClient_StopsAllCLIArgClients(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	embeddedCLIPath = func() (string, error) { return "/tmp/embedded-copilot", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })

	var clients []*stubClient
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient {
		stub := &stubClient{}
		clients = append(clients, stub)
		return stub
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	_ = SharedClient(SharedClientOptions{CLIArgs: []string{"--model", "claude-sonnet-4.5"}})
	_ = SharedClient(SharedClientOptions{CLIArgs: []string{"--model", "gpt-5.4"}})

	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if len(clients) != 2 {
		t.Fatalf("expected two shared clients, got %d", len(clients))
	}
	for i, client := range clients {
		if client.stops != 1 {
			t.Fatalf("expected client %d Stop to be called once, got %d", i, client.stops)
		}
	}
}

func TestShutdownSharedClientBoundsRetiredClientCleanup(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	oldTimeout := sharedClientShutdownTimeout
	sharedClientShutdownTimeout = 10 * time.Millisecond
	t.Cleanup(func() { sharedClientShutdownTimeout = oldTimeout })
	embeddedCLIPath = func() (string, error) { return "/tmp/embedded-copilot", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })
	client := &blockingStopClient{started: make(chan struct{}), forced: make(chan struct{})}
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return client }
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	retired := SharedClient(SharedClientOptions{})
	retireSharedClient(retired)
	// Earlier tests may leave the process-wide command-mock runtime behind; its
	// removal is not part of the client bound measured here.
	require.NoError(t, commandmock.CloseRuntime())
	start := time.Now()
	err := ShutdownSharedClient(context.Background())

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 250*time.Millisecond)
	require.Equal(t, 1, client.stops)
	select {
	case <-client.started:
	default:
		t.Fatal("retired client cleanup was not attempted")
	}
	select {
	case <-client.forced:
	default:
		t.Fatal("timed-out retired client was not force-stopped")
	}
}

func TestShutdownSharedClient_PreventsNewClientsAfterShutdown(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	embeddedCLIPath = func() (string, error) { return "/tmp/embedded-copilot", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })

	stub := &stubClient{}
	constructs := 0
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient {
		constructs++
		return stub
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	_ = SharedClient(SharedClientOptions{CLIArgs: []string{"--model", "claude-sonnet-4.5"}})
	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	client := SharedClient(SharedClientOptions{CLIArgs: []string{"--model", "gpt-5.4"}})
	if err := client.Start(context.Background()); !errors.Is(err, errSharedClientClosed) {
		t.Fatalf("expected shared client closed error, got %v", err)
	}
	if constructs != 1 {
		t.Fatalf("expected no new client construction after shutdown, got %d", constructs)
	}
}

func TestShutdownSharedClient_NoClientNeverConstructed(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)

	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("expected no error when client never built, got %v", err)
	}
}

func TestShutdownSharedClient_BeforeConstructDoesNotPoisonShutdown(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	stub := &stubClient{}
	embeddedCLIPath = func() (string, error) { return "/tmp/embedded-copilot", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return stub }
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("shutdown before construction: %v", err)
	}
	_ = SharedClient(SharedClientOptions{})
	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("shutdown after construction: %v", err)
	}
	if stub.stops != 1 {
		t.Fatalf("expected client Stop to be called once, got %d", stub.stops)
	}
}

func TestSharedClient_UsesEmbeddedCLIPath(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	embeddedCLIPath = func() (string, error) { return "/cache/copilot-sdk/copilot_1.0.49", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })

	stub := &stubClient{}
	var gotOptions *copilot.ClientOptions
	sharedConstruct = func(opts *copilot.ClientOptions) CopilotClient {
		gotOptions = opts
		return stub
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	_ = SharedClient(SharedClientOptions{})
	if gotOptions == nil {
		t.Fatalf("expected shared client to be constructed")
	}
	conn, ok := gotOptions.Runtime.(copilot.SpawnedStdioConnection)
	if !ok {
		t.Fatalf("expected Runtime to be a copilot.SpawnedStdioConnection, got %T", gotOptions.Runtime)
	}
	if conn.Path != "/cache/copilot-sdk/copilot_1.0.49" {
		t.Fatalf("expected embedded CLI path, got %q", conn.Path)
	}
	if gotOptions.Mode != copilot.ModeCodingAgent {
		t.Fatalf("Mode = %q, want %q", gotOptions.Mode, copilot.ModeCodingAgent)
	}
}

func TestSharedClient_PassesCLIArgs(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	embeddedCLIPath = func() (string, error) { return "/cache/copilot-sdk/copilot_1.0.49", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })

	stub := &stubClient{}
	var gotOptions *copilot.ClientOptions
	sharedConstruct = func(opts *copilot.ClientOptions) CopilotClient {
		gotOptions = opts
		return stub
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	cliArgs := []string{"--model", "claude-sonnet-4.5"}
	_ = SharedClient(SharedClientOptions{CLIArgs: cliArgs})
	if gotOptions == nil {
		t.Fatalf("expected shared client to be constructed")
	}
	conn, ok := gotOptions.Runtime.(copilot.SpawnedStdioConnection)
	if !ok {
		t.Fatalf("expected Runtime to be a copilot.SpawnedStdioConnection, got %T", gotOptions.Runtime)
	}
	if !reflect.DeepEqual(conn.Args, cliArgs) {
		t.Fatalf("expected CLIArgs %v, got %v", cliArgs, conn.Args)
	}
}

func TestSharedClientPrependsCommandMocksWithoutDroppingPATH(t *testing.T) {
	resetSharedClientForTest()
	_ = commandmock.CloseRuntime()
	t.Cleanup(func() {
		_ = commandmock.CloseRuntime()
		resetSharedClientForTest()
	})
	t.Setenv("COPILOT_CLI_PATH", "")
	t.Setenv("PATH", "host-bin")
	embeddedCLIPath = func() (string, error) { return "/cache/copilot-sdk/copilot", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient { return &stubClient{} }
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	opts, err := sharedClientOptions("error", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn, ok := opts.Runtime.(copilot.SpawnedStdioConnection)
	if !ok {
		t.Fatalf("Runtime type = %T, want SpawnedStdioConnection", opts.Runtime)
	}
	var pathValue, mockRoot string
	for _, value := range conn.Env {
		key, value, found := strings.Cut(value, "=")
		if found && strings.EqualFold(key, "PATH") {
			pathValue = value
		}
		if key == "WAZA_COMMAND_MOCK_ROOT" {
			mockRoot = value
		}
	}
	paths := filepath.SplitList(pathValue)
	if len(paths) < 2 || paths[0] != filepath.Join(mockRoot, "bin") || paths[1] != "host-bin" {
		t.Fatalf("runtime PATH = %q, want shim dir followed by host PATH", pathValue)
	}
}

func TestSharedClient_SeparatesDifferentCLIArgs(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	embeddedCLIPath = func() (string, error) { return "/cache/copilot-sdk/copilot_1.0.49", nil }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })

	var gotArgs [][]string
	sharedConstruct = func(opts *copilot.ClientOptions) CopilotClient {
		conn, ok := opts.Runtime.(copilot.SpawnedStdioConnection)
		if !ok {
			gotArgs = append(gotArgs, nil)
		} else {
			gotArgs = append(gotArgs, append([]string{}, conn.Args...))
		}
		return &stubClient{}
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	sonnetArgs := []string{"--model", "claude-sonnet-4.5"}
	gptArgs := []string{"--model", "gpt-5.4"}
	sonnetA := SharedClient(SharedClientOptions{CLIArgs: sonnetArgs})
	gpt := SharedClient(SharedClientOptions{CLIArgs: gptArgs})
	sonnetB := SharedClient(SharedClientOptions{CLIArgs: sonnetArgs, LogLevel: "debug"})

	if sonnetA == gpt {
		t.Fatalf("different CLIArgs must get distinct shared clients")
	}
	if sonnetA != sonnetB {
		t.Fatalf("same CLIArgs must reuse the shared client")
	}
	if len(gotArgs) != 2 {
		t.Fatalf("expected two client constructions, got %d", len(gotArgs))
	}
	if !reflect.DeepEqual(gotArgs[0], sonnetArgs) {
		t.Fatalf("expected first CLIArgs %v, got %v", sonnetArgs, gotArgs[0])
	}
	if !reflect.DeepEqual(gotArgs[1], gptArgs) {
		t.Fatalf("expected second CLIArgs %v, got %v", gptArgs, gotArgs[1])
	}
}

func TestSharedClient_UsesCOPILOTCLIPathOverride(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)

	cliPath := filepath.Join(t.TempDir(), "copilot")
	if err := os.WriteFile(cliPath, []byte("fake"), 0755); err != nil {
		t.Fatalf("write fake cli: %v", err)
	}
	t.Setenv("COPILOT_CLI_PATH", cliPath)

	embeddedCLIPath = func() (string, error) {
		t.Fatalf("embedded CLI should not be installed when COPILOT_CLI_PATH is set")
		return "", nil
	}
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })

	stub := &stubClient{}
	var gotOptions *copilot.ClientOptions
	sharedConstruct = func(opts *copilot.ClientOptions) CopilotClient {
		gotOptions = opts
		return stub
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	_ = SharedClient(SharedClientOptions{})
	if gotOptions == nil {
		t.Fatalf("expected shared client to be constructed")
	}
	conn, ok := gotOptions.Runtime.(copilot.SpawnedStdioConnection)
	if !ok {
		t.Fatalf("expected Runtime to be a copilot.SpawnedStdioConnection, got %T", gotOptions.Runtime)
	}
	if conn.Path != cliPath {
		t.Fatalf("expected COPILOT_CLI_PATH override, got %q", conn.Path)
	}
}

func TestSharedClient_InvalidCOPILOTCLIPathReturnsStartupError(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)

	cliPath := filepath.Join(t.TempDir(), "missing-copilot")
	t.Setenv("COPILOT_CLI_PATH", cliPath)

	embeddedCLIPath = func() (string, error) {
		t.Fatalf("embedded CLI should not be installed when COPILOT_CLI_PATH is invalid")
		return "", nil
	}
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient {
		t.Fatalf("SDK client should not be constructed with an invalid COPILOT_CLI_PATH")
		return nil
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	client := SharedClient(SharedClientOptions{})
	err := client.Start(context.Background())
	if err == nil {
		t.Fatalf("expected startup error")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing file error, got %v", err)
	}
}

func TestSharedClient_EmbeddedInstallFailureReturnsStartupError(t *testing.T) {
	resetSharedClientForTest()
	t.Cleanup(resetSharedClientForTest)
	t.Setenv("COPILOT_CLI_PATH", "")

	embeddedCLIPath = func() (string, error) { return "", errors.New("install failed") }
	t.Cleanup(func() { embeddedCLIPath = embedded.Path })
	sharedConstruct = func(*copilot.ClientOptions) CopilotClient {
		t.Fatalf("SDK client should not be constructed when embedded install fails")
		return nil
	}
	t.Cleanup(func() { sharedConstruct = newCopilotClient })

	client := SharedClient(SharedClientOptions{})
	err := client.Start(context.Background())
	if err == nil {
		t.Fatalf("expected startup error")
	}
	if got := err.Error(); !strings.Contains(got, "refusing to fall back to PATH") || !strings.Contains(got, "install failed") {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := ShutdownSharedClient(context.Background()); err != nil {
		t.Fatalf("startup error client shutdown should be a no-op, got %v", err)
	}
}
