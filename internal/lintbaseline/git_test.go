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

func TestExplicitBootstrap(t *testing.T) {
	if err := checkBootstrap(BootstrapBase); err != nil {
		t.Fatalf("explicit reviewed bootstrap: %v", err)
	}
	if err := checkBootstrap("1111111111111111111111111111111111111111"); err == nil {
		t.Fatal("a later missing baseline reactivated bootstrap")
	}
}
