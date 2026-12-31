package scripts

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const deckGenerator = "print()\n"

// The fake docker keeps the generator copy it ran and writes build-N from DECK_STUB_STATE as the deck. "@dir" and
// "@link" leave a non-regular output instead.
const fakeDeckDocker = `#!/usr/bin/env bash
set -euo pipefail
case " $* " in *" build_deck.py "*) phase=build ;; *" pip install "*) phase=install ;; *) exit 0 ;; esac
echo "$*" >> "$DECK_STUB_STATE/$phase-args"
while [ $# -gt 0 ]; do
  case "$1" in -v) case "$2" in *:/work) work="${2%:/work}" ;; *:/requirements.txt:ro) pins="${2%:/requirements.txt:ro}" ;; esac; shift 2 ;; *) shift ;; esac
done
unix() { if command -v cygpath >/dev/null; then cygpath -u "$1"; else printf '%s' "$1"; fi; }
if [ "$phase" = install ]; then cp -- "$(unix "$pins")" "$DECK_STUB_STATE/requirements"; exit 0; fi
work="$(unix "$work")"
n=$(( $(cat "$DECK_STUB_STATE/count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$DECK_STUB_STATE/count"
cp -- "$work/build_deck.py" "$DECK_STUB_STATE/generator-$n"
out="$work/waza-explained-simply.pptx" build="$(cat "$DECK_STUB_STATE/build-$n")"
case "$build" in
  @dir) mkdir -- "$out" ;;
  @link) ln -s -- "$DECK_STUB_STATE/build-$n" "$out" ;;
  *) printf '%s' "$build" > "$out" ;;
esac
`

func TestLintVerifiesTheDeckBeforeOtherPRCode(t *testing.T) {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "go-ci.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["lint"].Steps
	if len(steps) < 3 || !strings.HasPrefix(steps[0].Uses, "actions/checkout@") || steps[1].ID != "checkout" || steps[2].ID != "deck" ||
		steps[2].Run != "bash .github/scripts/deck_provenance.sh verify" || steps[2].If != "" || steps[2].ContinueOnError {
		t.Fatal("Lint must run the owned deck verification right after checkout, before any other PR code")
	}
}

func TestDeckProvenanceVerify(t *testing.T) {
	for _, test := range []struct{ name, path, mode, first, second, diagnostic string }{
		{"matching", "", "", "deck", "deck", ""},
		{"stale", "", "", "other", "other", "::error::Stale deck"},
		{"nondeterministic", "", "", "deck", "other", "::error::Nondeterministic deck"},
		{"directory-output", "", "", "@dir", "deck", "must write waza-explained-simply.pptx as a regular file"},
		{"symlink-output", "", "", "@link", "deck", "must write waza-explained-simply.pptx as a regular file"},
		{"symlinked-generator", ".docs/build_deck.py", "120000", "deck", "deck",
			"::error::.docs/build_deck.py must be a regular non-executable file in HEAD, not mode '120000'"},
		{"executable-deck", ".docs/waza-explained-simply.pptx", "100755", "deck", "deck",
			"::error::.docs/waza-explained-simply.pptx must be a regular non-executable file in HEAD, not mode '100755'"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.first == "@link" && runtime.GOOS == "windows" {
				t.Skip("Git Bash ln -s copies rather than links; Linux CI runs this case")
			}
			repo, state := deckFixture(t, test.path, test.mode), t.TempDir()
			writeDeckFiles(t, map[string]string{filepath.Join(state, "build-1"): test.first, filepath.Join(state, "build-2"): test.second})
			cmd := exec.CommandContext(t.Context(), "bash", ".github/scripts/deck_provenance.sh", "verify")
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(repo, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
				"DECK_STUB_STATE="+filepath.ToSlash(state), "PIP_INDEX_URL=https://token@example.invalid/simple")
			output, err := cmd.CombinedOutput()
			checkDeckVerify(t, test.diagnostic, state, output, err)
		})
	}
}

func checkDeckVerify(t *testing.T, diagnostic, state string, output []byte, err error) {
	t.Helper()
	if (err == nil) != (diagnostic == "") || !strings.Contains(string(output), diagnostic) {
		t.Fatalf("want diagnostic %q, got %v\n%s", diagnostic, err, output)
	}
	generator, readErr := os.ReadFile(filepath.Join(state, "generator-1"))
	if strings.Contains(diagnostic, "in HEAD") {
		if !errors.Is(readErr, fs.ErrNotExist) {
			t.Fatalf("a non-regular input must fail before any build: %v", readErr)
		}
		return
	}
	// The worktree's generator is forged, so only a build from HEAD's blob sees the committed one.
	if readErr != nil || string(generator) != deckGenerator {
		t.Fatalf("the build must use HEAD's generator, got %q (%v)", generator, readErr)
	}
	if diagnostic == "" {
		checkDeckSandbox(t, state)
	}
}

// checkDeckSandbox asserts both docker phases of both builds: the pinned image, install from HEAD's requirements with
// hashes, the index only by name and only while installing, and an offline, read-only generator run.
func checkDeckSandbox(t *testing.T, state string) {
	t.Helper()
	script, err := os.ReadFile("deck_provenance.sh")
	image := regexp.MustCompile(`(?m)^image='(mcr\.microsoft\.com/[^'@]+@sha256:[0-9a-f]{64})'$`).FindSubmatch(script)
	if err != nil || image == nil {
		t.Fatalf("the build image must be an MCR image pinned by digest (%v)", err)
	}
	for phase, flags := range map[string][]string{
		"install-args": {"--platform linux/amd64 -e PIP_INDEX_URL -v ", ":/requirements.txt:ro -v ", " --require-hashes ", " --only-binary=:all: "},
		"build-args":   {"--platform linux/amd64 --network none --read-only ", "-e TZ=UTC -e LC_ALL=C.UTF-8 ", ":/deps:ro -v ", ":/work -w /work "},
	} {
		args, err := os.ReadFile(filepath.Join(state, phase))
		lines := strings.Split(strings.TrimSpace(string(args)), "\n")
		// Each run mounts exactly its two inputs, so a checkout or .git mount adds one.
		if err != nil || len(lines) != 2 || strings.Count(string(args), " -v ") != 4 || strings.Contains(string(args), ".git") ||
			strings.Contains(string(args), "example.invalid") || (phase == "build-args") == strings.Contains(string(args), "PIP_INDEX_URL") {
			t.Fatalf("%s: want two runs, each mounting only its inputs, with the index only by name and only while installing (%v)\n%s", phase, err, args)
		}
		for _, line := range lines {
			for _, flag := range append(flags, " "+string(image[1])+" ") {
				if !strings.Contains(line, flag) {
					t.Errorf("%s lacks %q: %s", phase, flag, line)
				}
			}
		}
	}
	if pins, err := os.ReadFile(filepath.Join(state, "requirements")); err != nil || string(pins) != "pin\n" {
		t.Fatalf("install must use HEAD's requirements, got %q (%v)", pins, err)
	}
}

// deckFixture commits the deck inputs, with mode for path, and puts the real script, forged worktree inputs and the fake
// docker beside them.
func deckFixture(t *testing.T, path, mode string) string {
	t.Helper()
	repo := t.TempDir()
	fixtureGit(t, repo, "", "init", "-q")
	for _, entry := range [][2]string{{".docs/build_deck.py", deckGenerator}, {".docs/requirements.txt", "pin\n"},
		{".docs/waza-explained-simply.pptx", "deck"}} {
		oid, entryMode := fixtureGit(t, repo, entry[1], "hash-object", "-w", "--stdin"), "100644"
		if entry[0] == path {
			entryMode = mode
		}
		fixtureGit(t, repo, "", "update-index", "--add", "--cacheinfo", entryMode+","+oid+","+entry[0])
	}
	fixtureGit(t, repo, "", "commit", "-q", "-m", "fixture")
	script, err := os.ReadFile("deck_provenance.sh")
	if err != nil {
		t.Fatal(err)
	}
	writeDeckFiles(t, map[string]string{filepath.Join(repo, ".github", "scripts", "deck_provenance.sh"): string(script),
		filepath.Join(repo, ".docs", "build_deck.py"): "forged\n", filepath.Join(repo, ".docs", "requirements.txt"): "forged\n",
		filepath.Join(repo, "bin", "docker"): fakeDeckDocker})
	return repo
}

func fixtureGit(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.autocrlf=false", "-c", "core.safecrlf=false",
		"-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(stdin)
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %q: %v", args, err)
	}
	return strings.TrimSpace(string(output))
}

func writeDeckFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}
