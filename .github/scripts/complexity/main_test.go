package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/lintbaseline"
)

func TestProductionComplexityMutations(t *testing.T) {
	config := productionCoverageConfig(t)
	root, err := os.MkdirTemp(".", ".complexity-command-controls-")
	if err != nil {
		t.Fatal(err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove owned command fixture: %v", err)
		}
	})
	t.Chdir(root)
	write := func(name, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })
	os.Args = []string{"complexity", "check"}
	write("go.mod", "module example\n\ngo 1.26.4\n")
	write(".golangci.yml", config)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	high := lintbaseline.Entry{File: "example.go", Function: "Existing", Complexity: 18}
	saveBaseline := func(entries []lintbaseline.Entry) {
		t.Helper()
		data, err := json.Marshal(lintbaseline.Snapshot(entries))
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.FromSlash(lintbaseline.BaselinePath), string(data))
	}
	saveBaseline([]lintbaseline.Entry{high})
	write("example.go", source("Existing", 18))
	write(filepath.FromSlash(".github/scripts/workflow_test.go"), source("WorkflowControl", 15))
	git("init", "--initial-branch=main")
	git("config", "user.name", "Shayne Boyer")
	git("config", "user.email", "7681382+spboyer@users.noreply.github.com")
	git("config", "core.autocrlf", "false")
	git("add", "--", "go.mod", "example.go", ".github/scripts/workflow_test.go", lintbaseline.BaselinePath)
	git("-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "test: initial complexity baseline")
	t.Setenv("WAZA_COMPLEXITY_BASE", git("rev-parse", "HEAD"))
	for _, tc := range []struct {
		name       string
		complexity int
		extra      string
		entries    []lintbaseline.Entry
		wantErr    bool
	}{
		{"unchanged", 18, "", []lintbaseline.Entry{high}, false},
		{"new", 18, function("New", 16), []lintbaseline.Entry{high}, true},
		{"increase", 19, "", []lintbaseline.Entry{high}, true},
		{"stale-decrease", 16, "", []lintbaseline.Entry{high}, true},
		{"stale-below-threshold", 15, "", []lintbaseline.Entry{high}, true},
		{"legitimate-shrink", 16, "", []lintbaseline.Entry{{File: high.File, Function: high.Function, Complexity: 16}}, false},
		{"legitimate-removal", 15, "", []lintbaseline.Entry{}, false},
		{"code-and-baseline-growth", 19, "", []lintbaseline.Entry{{File: high.File, Function: high.Function, Complexity: 19}}, true},
		{"code-and-baseline-addition", 18, function("New", 16), []lintbaseline.Entry{high, {File: high.File, Function: "New", Complexity: 16}}, true},
		{"duplicate", 18, "", []lintbaseline.Entry{high, high}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write("example.go", source("Existing", tc.complexity)+tc.extra)
			saveBaseline(tc.entries)
			err := run()
			if (err != nil) != tc.wantErr {
				t.Fatalf("production check: %v, want error %t", err, tc.wantErr)
			}
			t.Logf("production check error: %v", err)
		})
	}
	write("example.go", source("Existing", 18))
	saveBaseline([]lintbaseline.Entry{high})
	testHiddenPackageMutations(t, write, saveBaseline, high)
	if err := run(); err != nil {
		t.Fatalf("restored unchanged fixture: %v", err)
	}
	write(".golangci.yml", strings.Replace(config, "issues:\n", "issues:\n  new-from-rev: HEAD\n", 1))
	if err := run(); err == nil {
		t.Fatal("production check admitted revision-scoped configuration")
	}
	write(".golangci.yml", config)
	testProductionCoverageMutations(t, config, write)
	if err := os.Remove(filepath.FromSlash(lintbaseline.BaselinePath)); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil {
		t.Fatal("production check admitted a missing current baseline")
	}
	saveBaseline([]lintbaseline.Entry{high})
	git("rm", "--", lintbaseline.BaselinePath)
	git("-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "test: deleted complexity baseline")
	t.Setenv("WAZA_COMPLEXITY_BASE", git("rev-parse", "HEAD"))
	saveBaseline([]lintbaseline.Entry{high})
	if err := run(); err == nil {
		t.Fatal("production check silently rebootstrapped after deletion")
	}
}

func productionCoverageConfig(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", ".golangci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func testProductionCoverageMutations(t *testing.T, config string, write func(string, string)) {
	t.Helper()
	for _, mutation := range []string{
		strings.Replace(config, "    - govet\n", "", 1),
		strings.Replace(config, "    - gofmt\n", "", 1),
		strings.Replace(config, "linters:\n", "linters:\n  exclusions:\n    paths: [.*]\n", 1),
	} {
		write(".golangci.yml", mutation)
		if err := run(); err == nil || !strings.Contains(err.Error(), "lint configuration") {
			t.Fatalf("production check did not reject coverage before measurement: %v", err)
		}
	}
	write(".golangci.yml", config)
}

func testHiddenPackageMutations(t *testing.T, write func(string, string), saveBaseline func([]lintbaseline.Entry), high lintbaseline.Entry) {
	t.Helper()
	write(filepath.FromSlash(".github/scripts/workflow_test.go"), source("WorkflowControl", 16))
	if err := run(); err == nil {
		t.Fatal("production check omitted the hidden workflow test package")
	}
	saveBaseline([]lintbaseline.Entry{high, {File: ".github/scripts/workflow_test.go", Function: "WorkflowControl", Complexity: 16}})
	if err := run(); err == nil {
		t.Fatal("production check admitted hidden-package baseline growth")
	}
	write(filepath.FromSlash(".github/scripts/workflow_test.go"), source("WorkflowControl", 15))
	saveBaseline([]lintbaseline.Entry{high})
}

func source(name string, complexity int) string {
	return "package example\n\n" + function(name, complexity)
}

func function(name string, complexity int) string {
	return "func " + name + "() {\n" + strings.Repeat("if true {}\n", complexity-1) + "}\n"
}
