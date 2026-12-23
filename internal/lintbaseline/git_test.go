package lintbaseline

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitBaseGuard(t *testing.T) {
	root := fixtureDirectory(t)
	git := func(args ...string) string {
		t.Helper()
		output, err := gitOutput(root, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(output)
	}
	git("init", "--initial-branch=main")
	git("config", "user.name", "Shayne Boyer")
	git("config", "user.email", "7681382+spboyer@users.noreply.github.com")
	base := Snapshot([]Entry{{"example.go", "Existing", 18}})
	data, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, filepath.FromSlash(BaselinePath), string(data))
	git("add", "--", BaselinePath)
	git("-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "test: baseline")
	sha := git("rev-parse", "HEAD")
	t.Setenv("WAZA_COMPLEXITY_BASE", sha)
	if err := CheckBase(root, Snapshot([]Entry{{"example.go", "Existing", 16}})); err != nil {
		t.Fatalf("legitimate shrink: %v", err)
	}
	if err := CheckBase(root, Snapshot([]Entry{{"example.go", "New", 16}})); err == nil {
		t.Fatal("baseline additions admitted")
	}
	if err := CheckBase(root, Snapshot([]Entry{{"example.go", "Existing", 19}})); err == nil {
		t.Fatal("baseline increase admitted")
	}
	git("rm", "--", BaselinePath)
	git("-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "test: deleted baseline")
	t.Setenv("WAZA_COMPLEXITY_BASE", git("rev-parse", "HEAD"))
	if err := CheckBase(root, base); err == nil {
		t.Fatal("deleted baseline silently rebootstrapped")
	}
	t.Setenv("WAZA_COMPLEXITY_BASE", "missing-ref")
	if err := CheckBase(root, base); err == nil {
		t.Fatal("unresolved base admitted")
	}
	t.Setenv("WAZA_COMPLEXITY_BASE", "")
	t.Setenv("CI", "true")
	if err := CheckBase(root, base); err == nil {
		t.Fatal("missing expected CI base admitted")
	}
}

func TestLocalBaseUsesMergeBase(t *testing.T) {
	existing := Entry{"example.go", "Existing", 18}
	for _, tc := range []struct {
		name      string
		mainLater []Entry
	}{
		{"main-lowered-entry", []Entry{{"example.go", "Existing", 16}}},
		{"main-removed-entry", []Entry{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := branchBehindMain(t, []Entry{existing}, tc.mainLater)
			if err := CheckBase(root, Snapshot([]Entry{existing})); err != nil {
				t.Fatalf("untouched branch charged for main's later baseline change: %v", err)
			}
			if err := CheckBase(root, Snapshot([]Entry{{"example.go", "Existing", 19}})); err == nil {
				t.Fatal("local baseline increase admitted")
			}
			if err := CheckBase(root, Snapshot([]Entry{existing, {"example.go", "New", 16}})); err == nil {
				t.Fatal("local baseline addition admitted")
			}
			if _, err := gitOutput(root, "update-ref", "-d", "refs/remotes/origin/main"); err != nil {
				t.Fatal(err)
			}
			if err := CheckBase(root, Snapshot([]Entry{existing})); err == nil {
				t.Fatal("missing local origin/main admitted")
			}
		})
	}
}

// branchBehindMain checks out a branch cut from a commit recording branchPoint,
// while origin/main has a later commit recording mainLater. A nil branchPoint
// forks the branch before any baseline file existed.
func branchBehindMain(t *testing.T, branchPoint, mainLater []Entry) string {
	t.Helper()
	root := fixtureDirectory(t)
	git := func(args ...string) {
		t.Helper()
		if _, err := gitOutput(root, args...); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(name, content, message string) {
		t.Helper()
		writeFixture(t, root, filepath.FromSlash(name), content)
		git("add", "--", name)
		git("-c", "commit.gpgsign=false", "commit", "--quiet", "-m", message)
	}
	baselineJSON := func(entries []Entry) string {
		t.Helper()
		data, err := json.Marshal(Snapshot(entries))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	git("init", "--quiet", "--initial-branch=main")
	git("config", "user.name", "Shayne Boyer")
	git("config", "user.email", "7681382+spboyer@users.noreply.github.com")
	git("config", "core.autocrlf", "false")
	if branchPoint == nil {
		commit("README.md", "history before the complexity baseline\n", "test: history before baseline")
	} else {
		commit(BaselinePath, baselineJSON(branchPoint), "test: baseline at branch point")
	}
	git("branch", "feature")
	commit(BaselinePath, baselineJSON(mainLater), "test: main changes baseline after branch point")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("checkout", "--quiet", "feature")
	t.Setenv("WAZA_COMPLEXITY_BASE", "")
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	return root
}

func TestLocalBaseNeverBootstraps(t *testing.T) {
	existing := Entry{"example.go", "Existing", 18}
	root := branchBehindMain(t, nil, []Entry{existing})
	output, err := gitOutput(root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	mergeBase := strings.TrimSpace(output)
	additions := Snapshot([]Entry{existing, {"example.go", "New", 16}})
	err = checkBase(root, additions, mergeBase)
	if err == nil || !strings.Contains(err.Error(), "merge "+localComplexityBase) {
		t.Fatalf("pre-baseline merge base reactivated bootstrap locally: %v", err)
	}
	t.Setenv("WAZA_COMPLEXITY_BASE", mergeBase)
	if err := checkBase(root, additions, mergeBase); err != nil {
		t.Fatalf("explicit reviewed bootstrap base rejected: %v", err)
	}
}

func TestExplicitBootstrap(t *testing.T) {
	if err := checkBootstrap(BootstrapBase, BootstrapBase); err != nil {
		t.Fatalf("explicit reviewed bootstrap: %v", err)
	}
	if err := checkBootstrap("1111111111111111111111111111111111111111", BootstrapBase); err == nil {
		t.Fatal("a later missing baseline reactivated bootstrap")
	}
}
