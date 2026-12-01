package execution

import (
	"bufio"
	"encoding/json"
	"os"
	"strconv"
	"time"
)

const (
	fakeStdioRuntimeEnv     = "WAZA_TEST_STDIO_RUNTIME"
	fakeStdioRuntimePIDFile = "WAZA_TEST_STDIO_RUNTIME_PID_FILE"
	fakeStdioRuntimeHang    = "WAZA_TEST_STDIO_RUNTIME_HANG"
	fakeStdioRuntimeSilent  = "WAZA_TEST_STDIO_RUNTIME_SILENT"
	fakeStdioRuntimeSend    = "WAZA_TEST_STDIO_RUNTIME_PENDING_SEND"
)

// runFakeStdioRuntime lets the test binary act as a spawned stdio runtime:
// it completes the SDK handshake and, in hang mode, ignores stdin closure so
// only a kill ends it. In silent mode it never answers the handshake, so
// Start waits until its context ends.
func runFakeStdioRuntime() int {
	if path := os.Getenv(fakeStdioRuntimePIDFile); path != "" {
		if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return 3
		}
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		body, err := readTestRPCFrame(reader)
		if err != nil {
			if os.Getenv(fakeStdioRuntimeHang) == "1" {
				for {
					time.Sleep(time.Hour)
				}
			}
			return 0
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(body, &req) != nil {
			return 2
		}
		if len(req.ID) == 0 {
			continue
		}
		if req.Method == "connect" && os.Getenv(fakeStdioRuntimeSilent) == "1" {
			continue
		}
		if req.Method == "session.sendAndWait" {
			if path := os.Getenv(fakeStdioRuntimeSend); path != "" {
				if err := os.WriteFile(path, []byte(req.Method), 0o600); err != nil {
					return 3
				}
				continue
			}
		}
		result := map[string]any{}
		switch req.Method {
		case "connect":
			result = map[string]any{"ok": true, "protocolVersion": 4, "version": "offline-stdio"}
		case "auth.getStatus":
			result = map[string]any{"isAuthenticated": true}
		case "session.create", "session.resume":
			result = map[string]any{"sessionId": "runtime-session"}
		case "session.detach":
			result = map[string]any{"success": true}
		}
		if writeTestRPCFrame(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
			return 2
		}
	}
}
