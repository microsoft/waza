package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestRunHook(t *testing.T) {
	// Determine a portable true/false command
	trueCmd := "true"
	falseCmd := "false"
	if runtime.GOOS == "windows" {
		trueCmd = "cmd /c exit 0"
		falseCmd = "cmd /c exit 1"
	}

	tests := []struct {
		name      string
		hook      HookConfig
		wantErr   bool
		errSubstr string
	}{
		{
			name:    "happy path - command succeeds",
			hook:    HookConfig{Command: trueCmd},
			wantErr: false,
		},
		{
			name:      "empty command returns error",
			hook:      HookConfig{Command: ""},
			wantErr:   true,
			errSubstr: "empty command",
		},
		{
			name:      "whitespace-only command returns error",
			hook:      HookConfig{Command: "   "},
			wantErr:   true,
			errSubstr: "empty command",
		},
		{
			name:      "rendered empty command returns error",
			hook:      HookConfig{Command: "{{.Vars.command}}"},
			wantErr:   true,
			errSubstr: "rendered command is empty",
		},
		{
			name:    "non-zero exit with error_on_fail true returns error",
			hook:    HookConfig{Command: falseCmd, ErrorOnFail: true},
			wantErr: true,
		},
		{
			name:    "non-zero exit with error_on_fail false continues",
			hook:    HookConfig{Command: falseCmd, ErrorOnFail: false},
			wantErr: false,
		},
		{
			name:    "custom acceptable exit codes",
			hook:    HookConfig{Command: falseCmd, ExitCodes: []int{1}, ErrorOnFail: true},
			wantErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &Runner{Verbose: false, Vars: map[string]string{"command": ""}}
			err := r.runHook(context.Background(), "test", 0, tc.hook)

			if tc.wantErr && err == nil {
				t.Fatalf("expected error but got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.errSubstr != "" && err != nil {
				if got := err.Error(); !contains(got, tc.errSubstr) {
					t.Errorf("error %q does not contain %q", got, tc.errSubstr)
				}
			}
		})
	}
}

func TestExecute_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	r := &Runner{Verbose: false}
	hooks := []HookConfig{
		{Command: "echo hello"},
	}

	err := r.Execute(ctx, "test", hooks)
	if err == nil {
		t.Fatal("expected context cancellation error but got nil")
	}

	if got := err.Error(); !contains(got, "context canceled") {
		t.Errorf("error %q does not mention context cancellation", got)
	}
}

func TestExecute_ContextTimeout(t *testing.T) {
	// Use a deadline already in the past so the context is canceled
	// synchronously by WithDeadline (dur <= 0), avoiding a race against the
	// deadline timer goroutine that could otherwise let Execute observe a
	// not-yet-expired context on a loaded runner (flaky on Windows CI).
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Hour))
	defer cancel()

	r := &Runner{Verbose: false}
	hooks := []HookConfig{
		{Command: "echo hello"},
	}

	err := r.Execute(ctx, "test", hooks)
	if err == nil {
		t.Fatal("expected context timeout error but got nil")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestHookArgvHelperProcess is invoked by TestRunHook_QuotedArguments to record
// the exact argv received by the hook process into a JSON file.
func TestHookArgvHelperProcess(t *testing.T) {
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) == 0 || args[0] != "dump-argv" {
		return
	}
	outPath := args[1]
	data, err := json.Marshal(args[2:])
	if err != nil {
		t.Fatalf("marshal argv: %v", err)
	}
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		t.Fatalf("write argv: %v", err)
	}
}

func TestSplitTemplateCommand(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    []string
		wantErr bool
	}{
		{
			name:    "double quoted argument with spaces",
			command: `python dump.py "quoted arg" plain`,
			want:    []string{"python", "dump.py", "quoted arg", "plain"},
		},
		{
			name:    "explicit interpreter command with nested single quotes",
			command: `python -c "open('shell.txt','w').write('ok')"`,
			want:    []string{"python", "-c", "open('shell.txt','w').write('ok')"},
		},
		{
			name:    "quoted argument alongside template placeholder",
			command: `python dump.py "quoted arg" plain {{.Vars.spaced}}`,
			want:    []string{"python", "dump.py", "quoted arg", "plain", "{{.Vars.spaced}}"},
		},
		{
			name:    "single quoted argument with nested double quotes",
			command: `bash -c 'echo "hello world"'`,
			want:    []string{"bash", "-c", `echo "hello world"`},
		},
		{
			name:    "double quotes with escaped quote and backslash",
			command: `echo "say \"hi\" \\"`,
			want:    []string{"echo", `say "hi" \`},
		},
		{
			name:    "windows paths preserved unquoted and double quoted",
			command: `python C:\Users\me\dump.py "C:\Program Files\app"`,
			want:    []string{"python", `C:\Users\me\dump.py`, `C:\Program Files\app`},
		},
		{
			name:    "adjacent unquoted and quoted segments",
			command: `--flag="a b" 'hello '"world"`,
			want:    []string{"--flag=a b", "hello world"},
		},
		{
			name:    "empty quoted arguments preserved",
			command: `cmd "" '' arg`,
			want:    []string{"cmd", "", "", "arg"},
		},
		{
			name:    "template with quotes inside unquoted and quoted args",
			command: `echo {{printf "%s %s" "a" "b"}} "prefix {{index .Vars "my key"}}"`,
			want:    []string{"echo", `{{printf "%s %s" "a" "b"}}`, `prefix {{index .Vars "my key"}}`},
		},
		{
			name:    "unterminated double quote returns error",
			command: `echo "unterminated`,
			wantErr: true,
		},
		{
			name:    "unterminated single quote returns error",
			command: `echo 'unterminated`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitTemplateCommand(tc.command)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (parts=%q)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("splitTemplateCommand(%q) = %q, want %q", tc.command, got, tc.want)
			}
		})
	}
}

func TestRunHook_QuotedArguments(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "argv.json")
	cmd := fmt.Sprintf(`"%s" -test.run=^TestHookArgvHelperProcess$ -- dump-argv "%s" "quoted arg" plain {{.Vars.spaced}}`, os.Args[0], outPath)

	r := &Runner{Vars: map[string]string{"spaced": "two words"}}
	if err := r.runHook(context.Background(), "before_run", 0, HookConfig{
		Command:     cmd,
		ErrorOnFail: true,
	}); err != nil {
		t.Fatalf("runHook failed: %v", err)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read argv output: %v", err)
	}
	var got []string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal argv output: %v", err)
	}
	want := []string{"quoted arg", "plain", "two words"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hook received argv %q, want %q", got, want)
	}
}
