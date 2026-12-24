package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// extensionPrepareCommand is the one extension-prep entry point that release.yml
// and Release Qualification share. release.yml runs it from the workflow commit's
// release logic; Release Qualification sets RELEASE_LOGIC to its own checkout.
const extensionPrepareCommand = `bash "$RELEASE_LOGIC/extension_prepare.sh" "$VERSION" "$SOURCE_SHA" "` + extensionReleaseNotes + `"`

// extensionTagCommand creates the extension tag, or reuses an unreleased one at the same source.
const extensionTagCommand = `bash "$RELEASE_LOGIC/extension_tag.sh" "$VERSION" "$SOURCE_SHA"`

// extractReleaseLogic copies the workflow commit's release scripts beside, not into, the source checkout.
const extractReleaseLogic = `logic="$RUNNER_TEMP/release-logic"
mkdir "$logic"
git archive "$GITHUB_SHA" .github/scripts | tar -x -f - -C "$logic"
echo "RELEASE_LOGIC=$logic/.github/scripts" >> "$GITHUB_ENV"
`

var extensionKitCommand = regexp.MustCompile(`azd (config set alpha\.extensions|extension install|x (build|pack|version))\b`)

func validateExtensionPrepare(job releaseJob, steps map[string]releaseStep) error {
	if steps["Prepare extension packages"].Run != extensionPrepareCommand {
		return fmt.Errorf("extension packages must come from the shared entry point %s", extensionPrepareCommand)
	}
	for _, step := range job.Steps {
		if step.Name != "Prepare extension packages" && extensionKitCommand.MatchString(step.Run) {
			return fmt.Errorf("%s must not bypass the shared extension prep entry point", step.Name)
		}
	}
	return nil
}

func TestCLIReleaseHasOnePublisher(t *testing.T) {
	var trigger struct {
		On map[string]map[string][]string `yaml:"on"`
	}
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &trigger); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(trigger.On, map[string]map[string][]string{
		"push": {"tags": {"v*.*.*"}},
	}) {
		t.Fatalf("Release must run only on version tag pushes, got %v", trigger.On)
	}

	workflows := filepath.Join("..", "workflows")
	entries, err := os.ReadDir(workflows)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		switch filepath.Ext(name) {
		case ".yml", ".yaml":
			if name != "release.yml" && publishesGitHubRelease(readReleaseWorkflow(t, name)) {
				t.Errorf("%s writes GitHub releases outside release.yml", name)
			}
		}
	}
}

// shellWordPart matches one quoted span or unquoted character of a shell word, so
// quoted values such as "${{ github.repository }}" stay a single token.
const shellWordPart = `(?:"[^"\n]*"|'[^'\n]*'|[^\s"'])`

// ghFlags matches flags with optional separate values, as in --repo "o/r" or -R=o/r.
const ghFlags = `(?:[ \t]+-` + shellWordPart + `+(?:[ \t]+(?:"[^"\n]*"|'[^'\n]*'|[^\s"'-])` + shellWordPart + `*)?)*`

// ghCommand matches gh, quoted or with .exe, followed by global flags.
const ghCommand = `\bgh(?:\.exe)?["']?` + ghFlags + `[ \t]+`

// apiWrite matches an explicit write method or a body flag, which makes gh api default to POST.
// Short options may carry attached values, as in -XDELETE or -ftag_name=v1.
const apiWrite = `(?:(?:--method[= \t]+|-X[= \t]*)["']?(?i:POST|PATCH|DELETE)\b|-[fF]|(?:--field|--raw-field|--input)[= \t])`

var releasePublishCommand = regexp.MustCompile(
	ghCommand + `release` + ghFlags + `[ \t]+(create|new|upload|edit|delete|delete-asset)\b|` +
		`(?m)^[ \t]*(?:-[ \t]+)?uses:[ \t]*["']?(softprops/action-gh-release|ncipollo/release-action|actions/(create-release|upload-release-asset))@|` +
		ghCommand + `api\b[^\n]*(/releases[^\n]*[ \t]` + apiWrite + `|[ \t]` + apiWrite + `[^\n]*/releases)|` +
		`\b(?:repos|releases)\.(createRelease|uploadReleaseAsset|updateRelease|deleteRelease|deleteReleaseAsset)\(`)

func publishesGitHubRelease(source []byte) bool {
	return releasePublishCommand.MatchString(strings.ReplaceAll(string(source), "\\\n", " "))
}

func TestReleasePublisherGuardDetectsWrites(t *testing.T) {
	for _, tt := range []struct {
		run   string
		write bool
	}{
		{`gh release create "$VERSION" ./waza ./waza.sha256 ./source-sha.txt`, true},
		{`gh release upload "$TAG" artifacts/*`, true},
		{`"gh" release create "$VERSION" ./waza`, true},
		{`'gh' release create "$VERSION" ./waza`, true},
		{`gh release new "$VERSION" ./waza`, true},
		{`gh release edit "$TAG" --latest`, true},
		{`gh release edit "$TAG" --notes-file notes.md`, true},
		{`gh release delete "$TAG" --yes`, true},
		{`gh release delete-asset "$TAG" waza`, true},
		{`gh --repo owner/name release create "$TAG"`, true},
		{`gh release --repo owner/name edit "$TAG" --latest`, true},
		{`gh.exe release create "$TAG"`, true},
		{`gh api -X DELETE repos/owner/name/releases/10`, true},
		{`github.rest.repos.deleteRelease({release_id: id})`, true},
		{`"gh" api -X DELETE repos/owner/name/releases/10`, true},
		{`gh.exe api --method PATCH repos/owner/name/releases/10`, true},
		{`gh api repos/owner/name/releases -f tag_name=v1.2.3`, true},
		{`gh api repos/owner/name/releases --input release.json`, true},
		{`gh api repos/owner/name/releases --jq '.[].tag_name'`, false},
		{`gh --repo "${{ github.repository }}" release create "$TAG"`, true},
		{`gh --repo="${{ github.repository }}" release create "$TAG"`, true},
		{`gh release --repo "${{ github.repository }}" edit "$TAG" --latest`, true},
		{`gh release --repo '${{ github.repository }}' delete "$TAG" --yes`, true},
		{`gh release --repo "${{ github.repository }}" view "$TAG"`, false},
		{`gh release view "$TAG" --repo "${{ github.repository }}" --json assets`, false},
		{`gh api repos/owner/name/releases -ftag_name=v1.2.3`, true},
		{`gh api -Ftag_name=v1.2.3 repos/owner/name/releases`, true},
		{`gh api -XDELETE repos/owner/name/releases/10`, true},
		{`gh api -X "PATCH" repos/owner/name/releases/10`, true},
		{`gh --repo "${{ github.repository }}" api -XPOST repos/owner/name/releases`, true},
		{`gh api -XGET repos/owner/name/releases`, false},
		{`gh release --repo owner/name view "$TAG"`, false},
		{`gh release download "$TAG" --repo owner/name --dir out`, false},
		{`gh release deleted`, false},
		{`"gh" release view "$TAG"`, false},
		{`gh release list --limit 5`, false},
		{`gh release newest`, false},
		{`gh release editor`, false},
		{"gh api -X POST \\\n  repos/owner/name/releases", true},
		{`gh api "repos/owner/name/releases/10" --method PATCH`, true},
		{`github.rest.repos.uploadReleaseAsset({release_id: id})`, true},
		{`  uses: softprops/action-gh-release@version`, true},
		{`- uses: softprops/action-gh-release@version`, true},
		{`gh api "repos/owner/name/releases/tags/v1.2.3"`, false},
		{`gh release view "$TAG" --json assets`, false},
	} {
		if got := publishesGitHubRelease([]byte(tt.run)); got != tt.write {
			t.Errorf("%q: detected release write = %t, want %t", tt.run, got, tt.write)
		}
	}
}

func validateExtensionTail(job releaseJob) error {
	steps := releaseSteps(job)
	if err := validateExtensionPrepare(job, steps); err != nil {
		return err
	}
	if steps["Create or reuse exact extension tag"].Run != extensionTagCommand {
		return fmt.Errorf("the extension tag must come from %s", extensionTagCommand)
	}
	if extract := steps["Extract release logic"]; extract.Run != extractReleaseLogic || extract.Shell != "bash" {
		return fmt.Errorf("release logic must come from the workflow commit with Bash pipeline failures")
	}
	contracts := map[string][]string{
		"Require package-only extension release": {
			`asset_names="$(gh release view "azd-ext-microsoft-azd-waza_${VERSION}"`,
			`--repo "${{ github.repository }}" --json assets --jq '.assets[].name')"`,
			`test -n "$asset_names"`,
			`*.zip|*.tar.gz) ;;`,
			`exit 1`,
		},
		"Update registry guidance": {
			`node "$RELEASE_LOGIC/registry-guidance.cjs"`,
		},
		"Prepare registry-sync handoff": {
			`git add registry.json version.txt extension.yaml README.md`,
			`site/src/content/docs/getting-started.mdx`,
			`site/src/content/docs/reference/releases.mdx`,
			`push_receipt="$(git push --porcelain --force-with-lease="refs/heads/$BRANCH:" origin "HEAD:refs/heads/$BRANCH")" || {`,
			`$1 == "*" && $2 == ref && $3 == "[new branch]"`,
			`Co-authored-by: Copilot App <223556219+Copilot@users.noreply.github.com>`,
			`.github/PULL_REQUEST_TEMPLATE.md > "$PR_BODY"`,
			`matching README and site registry guidance`,
			`RELEASE_SOURCE_SHA="$SOURCE_SHA" node "$RELEASE_LOGIC/release-registry-pr.cjs" prepare "$sync_sha" "$PR_BODY"`,
			`sync_sha="${existing_sha:-$(git rev-parse HEAD)}"`,
		},
	}
	for name, fragments := range contracts {
		for _, fragment := range fragments {
			if !strings.Contains(steps[name].Run, fragment) {
				return fmt.Errorf("extension boundary %s must retain %q", name, fragment)
			}
		}
		if strings.Contains(steps[name].Run, "|| true") {
			return fmt.Errorf("extension boundary %s must propagate failures", name)
		}
	}
	if strings.Contains(steps["Prepare registry-sync handoff"].Run, "--delete") ||
		strings.Contains(steps["Publish Extension Provenance"].Run, "--clobber") {
		return fmt.Errorf("publication must not repair source or replace existing refs/provenance")
	}
	if steps["Prepare registry-sync handoff"].Shell != "bash" {
		return fmt.Errorf("registry-sync preparation must retain Bash failure semantics")
	}
	if err := validateExtensionReleaseNotes(job); err != nil {
		return err
	}
	if steps["Update registry guidance"].Shell != "bash" {
		return fmt.Errorf("registry guidance generation must retain Bash failure semantics")
	}
	return validateRegistryArtifact(steps["Upload registry-sync handoff"],
		"registry-sync-${{ github.run_id }}-${{ github.run_attempt }}", "${{ runner.temp }}/registry-sync-handoff")
}

func validateRegistryArtifact(step releaseStep, name, path string) error {
	if step.Uses != "actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9" ||
		step.With["name"] != name || step.With["path"] != path ||
		step.With["if-no-files-found"] != "error" || step.Run != "" || step.Shell != "" {
		return fmt.Errorf("%s must retain an exact run/attempt artifact", step.Name)
	}
	return nil
}

func validateRegistrySync(workflow releaseWorkflow) error {
	job := workflow.Jobs["registry-sync"]
	if job.TimeoutMinutes != 40 || strings.Join(job.Needs, ",") != "setup-version,release-extension" ||
		!reflect.DeepEqual(job.Env, map[string]string{
			"REGISTRY_HANDOFF_RUN_ATTEMPT": "${{ needs.release-extension.outputs.extension_package_run_attempt }}",
			"VERSION":                      "${{ needs.setup-version.outputs.version }}",
			"RELEASE_SOURCE_SHA":           "${{ needs.setup-version.outputs.source_sha }}",
			"GH_TOKEN":                     "${{ secrets.GITHUB_TOKEN }}",
		}) ||
		job.Permissions["contents"] != "read" || job.Permissions["actions"] != "read" ||
		job.Permissions["pull-requests"] != "write" || len(job.Permissions) != 3 {
		return fmt.Errorf("registry-sync must retain its independent deadline and exact producer binding")
	}
	if err := orderedReleaseSteps(job, []string{"Checkout exact registry verifier", "Download registry-sync handoff",
		"Create Release PR", "Upload verified registry-sync receipt"}); err != nil {
		return err
	}
	steps := releaseSteps(job)
	if checkout := steps["Checkout exact registry verifier"]; checkout.With["ref"] != "${{ github.sha }}" ||
		checkout.With["persist-credentials"] != "false" || checkout.Uses != "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1" {
		return fmt.Errorf("registry-sync verifier must use exact source without persisted credentials")
	}
	if download := steps["Download registry-sync handoff"]; download.Uses != "actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333" ||
		download.With["name"] != "registry-sync-${{ github.run_id }}-${{ needs.release-extension.outputs.extension_package_run_attempt }}" ||
		download.With["path"] != "${{ runner.temp }}/registry-sync-handoff" {
		return fmt.Errorf("registry-sync download must bind the producing run attempt")
	}
	wait := steps["Create Release PR"]
	if wait.Run != "node .github/scripts/release-registry-pr.cjs wait" ||
		wait.Shell != "bash" || wait.TimeoutMinutes != 35 {
		return fmt.Errorf("registry-sync handoff must retain bounded fail-closed PR verification")
	}
	return validateRegistryArtifact(steps["Upload verified registry-sync receipt"],
		"registry-sync-receipt-${{ github.run_id }}-${{ github.run_attempt }}", "${{ runner.temp }}/registry-sync-handoff/receipt.json")
}

func publicationGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func publicationRepository(t *testing.T) (dir, remote, source, other string) {
	t.Helper()
	dir, remote = t.TempDir(), t.TempDir()
	publicationGit(t, dir, "init", "-q", "--initial-branch=main")
	publicationGit(t, remote, "init", "-q", "--bare")
	publicationGit(t, dir, "config", "user.name", "release fixture")
	publicationGit(t, dir, "config", "user.email", "release@example.invalid")
	publicationGit(t, dir, "config", "core.autocrlf", "false")
	publicationGit(t, dir, "config", "core.safecrlf", "false")
	writeReleaseFile(t, filepath.Join(dir, "registry.json"), []byte("{}\n"))
	writeReleaseFile(t, filepath.Join(dir, "version.txt"), []byte("1.2.3\n"))
	writeReleaseFile(t, filepath.Join(dir, "extension.yaml"), []byte("version: 1.2.3\n"))
	writeReleaseFile(t, filepath.Join(dir, "README.md"), []byte("registry guidance\n"))
	if err := os.MkdirAll(filepath.Join(dir, "site", "src", "content", "docs", "reference"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeReleaseFile(t, filepath.Join(dir, "site", "src", "content", "docs", "getting-started.mdx"), []byte("getting-started guidance\n"))
	writeReleaseFile(t, filepath.Join(dir, "site", "src", "content", "docs", "reference", "releases.mdx"), []byte("release guidance\n"))
	publicationGit(t, dir, "add", ".")
	publicationGit(t, dir, "commit", "-qm", "validated source")
	source = publicationGit(t, dir, "rev-parse", "HEAD")
	writeReleaseFile(t, filepath.Join(dir, "registry.json"), []byte("{\"later\":true}\n"))
	publicationGit(t, dir, "commit", "-qam", "moving default branch")
	other = publicationGit(t, dir, "rev-parse", "HEAD")
	publicationGit(t, dir, "remote", "add", "origin", remote)
	publicationGit(t, dir, "push", "-q", "origin", "main")
	return
}

func TestReleaseRemoteTagAdmission(t *testing.T) {
	script, err := os.ReadFile("release_tag_check.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"lightweight", "annotated", "missing", "wrong-source", "lookup-output-error"} {
		t.Run(state, func(t *testing.T) {
			dir, _, source, other := publicationRepository(t)
			if state != "missing" {
				args := []string{"tag", "v1.2.3", source}
				switch state {
				case "annotated":
					args = []string{"tag", "-a", "-m", "validated release", "v1.2.3", source}
				case "wrong-source":
					args = []string{"tag", "v1.2.3", other}
				}
				publicationGit(t, dir, args...)
				publicationGit(t, dir, "push", "-q", "origin", "refs/tags/v1.2.3")
			}
			before := publicationGit(t, dir, "ls-remote", "origin", "refs/tags/v1.2.3", "refs/tags/v1.2.3^{}")
			wrapper := `
git() {
  command git "$@" || return
  if [ "$1" = ls-remote ] && [ "$STATE" = lookup-output-error ]; then return 73; fi
}
`
			cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", wrapper+string(script), "--", "v1.2.3")
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "GITHUB_SHA="+source, "STATE="+state)
			output, err := cmd.CombinedOutput()
			valid := state == "lightweight" || state == "annotated"
			if (err == nil) != valid {
				t.Fatalf("actual remote tag admission %s: %v\n%s", state, err, output)
			}
			if after := publicationGit(t, dir, "ls-remote", "origin", "refs/tags/v1.2.3", "refs/tags/v1.2.3^{}"); before != after {
				t.Fatal("remote tag admission changed existing/absent tag")
			}
		})
	}
}

func TestReleaseRegistryBranchExclusive(t *testing.T) {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}

	script := releaseSteps(workflow.Jobs["release-extension"])["Prepare registry-sync handoff"].Run
	script = strings.NewReplacer("${{ github.repository }}", "microsoft/waza",
		"${{ github.server_url }}", "https://github.com", "${{ github.run_id }}", "fixture-run").Replace(script)
	template, err := os.ReadFile("../PULL_REQUEST_TEMPLATE.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"valid", "existing", "existing-same", "existing-same-pr", "existing-diverged",
		"existing-wrong-parent", "existing-merge", "lookup-error", "concurrent", "concurrent-same", "push-output-error"} {
		t.Run(state, func(t *testing.T) {
			dir, remote, source, current := publicationRepository(t)
			ref := "refs/heads/release/v1.2.3"
			prior := ""
			switch state {
			case "existing":
				publicationGit(t, dir, "--git-dir="+remote, "update-ref", ref, source)
			case "existing-same", "existing-same-pr", "existing-diverged":
				// A previous dispatch's sync commit on the same validated source.
				content := "{\"published\":true}\n"
				if state == "existing-diverged" {
					content = "{\"published\":\"elsewhere\"}\n"
				}
				writeReleaseFile(t, filepath.Join(dir, "registry.json"), []byte(content))
				publicationGit(t, dir, "checkout", "-q", "-b", "prior-dispatch")
				publicationGit(t, dir, "commit", "-qam", "prior dispatch")
				prior = publicationGit(t, dir, "rev-parse", "HEAD")
				publicationGit(t, dir, "push", "-q", "origin", "HEAD:"+ref)
				publicationGit(t, dir, "checkout", "-q", "main")
				publicationGit(t, dir, "branch", "-q", "-D", "prior-dispatch")
			case "existing-wrong-parent", "existing-merge":
				// Identical sync tree, but not a single-parent child of the validated source.
				writeReleaseFile(t, filepath.Join(dir, "registry.json"), []byte("{\"published\":true}\n"))
				publicationGit(t, dir, "add", "registry.json")
				tree := publicationGit(t, dir, "write-tree")
				publicationGit(t, dir, "reset", "-q")
				parents := []string{"-p", source}
				if state == "existing-merge" {
					parents = []string{"-p", current, "-p", source}
				}
				prior = publicationGit(t, dir, append([]string{"commit-tree", tree, "-m", "prior dispatch"}, parents...)...)
				publicationGit(t, dir, "push", "-q", "origin", prior+":"+ref)
			}
			if err := os.Mkdir(filepath.Join(dir, ".github"), 0o700); err != nil {
				t.Fatal(err)
			}
			writeReleaseFile(t, filepath.Join(dir, ".github", "PULL_REQUEST_TEMPLATE.md"), template)
			// The handoff script runs from release logic outside the source checkout.
			logic := t.TempDir()
			content, err := os.ReadFile("release-registry-pr.cjs")
			if err != nil {
				t.Fatal(err)
			}
			writeReleaseFile(t, filepath.Join(logic, "release-registry-pr.cjs"), content)
			writeReleaseFile(t, filepath.Join(dir, "registry.json"), []byte("{\"published\":true}\n"))
			wrappers := `
	git() {
	  if [ "$1" = ls-remote ] && [ "$STATE" = lookup-error ]; then return 73; fi
	  if [ "$1" = push ]; then
	    printf called > push-called
	    if [ "$STATE" = concurrent ]; then command git --git-dir="$REMOTE" update-ref refs/heads/release/v1.2.3 "$SOURCE"; fi
	    if [ "$STATE" = concurrent-same ]; then
	      command git push -q origin HEAD:refs/heads/release/v1.2.3 || return
	      printf peer > competitor-created
	    fi
	    command git "$@" || return
	    if [ "$STATE" = push-output-error ]; then return 73; fi
	    return
	  fi
	  command git -c commit.gpgsign=false "$@"
	}
	`
			cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", wrappers+script)
			// A recovery dispatch runs from a workflow commit other than the checked-out source.
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "VERSION=1.2.3", "GITHUB_SHA="+source, "SOURCE_SHA="+current,
				"RELEASE_LOGIC="+filepath.ToSlash(logic),
				"REMOTE="+remote, "SOURCE="+source, "STATE="+state, "RUNNER_TEMP="+dir,
				"GITHUB_REPOSITORY=microsoft/waza", "GITHUB_SERVER_URL=https://github.com",
				"GITHUB_RUN_ID=123", "GITHUB_RUN_ATTEMPT=1", "GITHUB_STEP_SUMMARY="+filepath.Join(dir, "summary"))
			output, err := cmd.CombinedOutput()
			if state == "concurrent-same" {
				if _, setupErr := os.Stat(filepath.Join(dir, "competitor-created")); setupErr != nil {
					t.Fatalf("identical competing ref was not created: %v\n%s", setupErr, output)
				}
			}
			reused := state == "existing-same" || state == "existing-same-pr"
			if (err == nil) != (state == "valid" || reused) {
				t.Fatalf("exclusive generated branch %s: %v\n%s", state, err, output)
			}
			_, markerErr := os.Stat(filepath.Join(dir, "registry-sync-handoff", "request.json"))
			wantHandoff := state == "valid" || reused
			if wantHandoff && markerErr != nil || !wantHandoff && !os.IsNotExist(markerErr) {
				t.Fatalf("handoff created without exclusive branch admission: %s, %v", state, markerErr)
			}
			_, pushErr := os.Stat(filepath.Join(dir, "push-called"))
			wantPush := state == "valid" || state == "concurrent" || state == "concurrent-same" ||
				state == "push-output-error"
			if wantPush && pushErr != nil || !wantPush && !os.IsNotExist(pushErr) {
				t.Fatalf("push attempted incorrectly for existing release branch %s: %v", state, pushErr)
			}
			if (state == "existing-diverged" || state == "existing-wrong-parent" || state == "existing-merge") &&
				!strings.Contains(string(output), "was not replaced") {
				t.Fatalf("divergent release branch must fail with a clear message:\n%s", output)
			}
			head := publicationGit(t, dir, "rev-parse", "HEAD")
			want := head
			switch {
			case state == "existing" || state == "concurrent":
				want = source
			case prior != "":
				want = prior
			}
			if state == "lookup-error" {
				if out := publicationGit(t, dir, "ls-remote", "origin", ref); out != "" {
					t.Fatalf("lookup failure created release branch: %s", out)
				}
				return
			}
			if got := publicationGit(t, dir, "--git-dir="+remote, "rev-parse", ref); got != want {
				t.Fatalf("existing/generated ref changed incorrectly: %s != %s", got, want)
			}
			if wantHandoff {
				body, err := os.ReadFile(filepath.Join(dir, "registry-sync-handoff", "pr-body.md"))
				if err != nil {
					t.Fatal(err)
				}
				normalizedTemplate := strings.ReplaceAll(string(template), "\r\n", "\n")
				for _, line := range strings.Split(normalizedTemplate, "\n") {
					if strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "<!--") {
						if !strings.Contains(string(body), line) {
							t.Fatalf("generated PR lost template heading/comment %q", line)
						}
					}
				}
				if !strings.Contains(string(body), current) || !strings.Contains(string(body), "current-head CI remain required") {
					t.Fatal("generated PR omitted source or claimed completed future CI")
				}
				if request, err := os.ReadFile(filepath.Join(dir, "registry-sync-handoff", "request.json")); err != nil ||
					!strings.Contains(string(request), `"source_sha": "`+current+`"`) {
					t.Fatalf("handoff must record the checked-out release source, not the workflow commit: %s, %v", request, err)
				}
				if !strings.Contains(publicationGit(t, dir, "log", "-1", "--format=%B"), "Co-authored-by: Copilot App") {
					t.Fatal("generated commit lost required trailer")
				}
			}
		})
	}
}
func TestReleaseRegistryPRHandoff(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "node", "--test", "release-registry-pr.test.cjs")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("registry PR handoff tests: %v\n%s", err, output)
	}
}

func TestRegistryGuidance(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "node", "--test", "registry-guidance.test.cjs")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("registry guidance tests: %v\n%s", err, output)
	}
}

func TestReleaseExtensionPublicationBoundary(t *testing.T) {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["release-extension"]
	steps := releaseSteps(job)
	names := []string{"Create or reuse exact extension tag", "Release Extension",
		"Require package-only extension release", "Publish Extension", "Publish Extension Provenance"}
	logic, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	local := strings.NewReplacer("${{ github.repository }}", "microsoft/waza")
	var script strings.Builder
	for _, name := range names {
		script.WriteString(local.Replace(steps[name].Run))
		script.WriteByte('\n')
	}
	for _, state := range []string{"valid", "existing", "existing-same", "existing-same-released", "concurrent", "tag-error", "tag-output-error",
		"sidecar-before-publish", "empty-inventory", "inventory-output-error", "registry-error", "sidecar-error"} {
		t.Run(state, func(t *testing.T) {
			dir, remote, source, other := publicationRepository(t)
			ref := "refs/tags/azd-ext-microsoft-azd-waza_1.2.3"
			published := state == "valid" || state == "existing-same" || state == "tag-output-error"
			tagTarget := map[string]string{"valid": source, "existing": other, "existing-same": source,
				"existing-same-released": source, "concurrent": other, "tag-output-error": source}[state]
			if strings.HasPrefix(state, "existing") {
				publicationGit(t, dir, "--git-dir="+remote, "update-ref", ref, tagTarget)
			}
			wrappers := `
gh() {
  case "$1 $2" in
    "api repos/microsoft/waza/git/ref/tags/azd-ext-microsoft-azd-waza_1.2.3")
      local target
      target="$(git --git-dir="$REMOTE" rev-parse -q --verify refs/tags/azd-ext-microsoft-azd-waza_1.2.3)" ||
        { echo 'gh: Not Found (HTTP 404)' >&2; return 1; }
      printf 'commit %s\n' "$target"
      return
      ;;
    "api repos/microsoft/waza/releases/tags/azd-ext-microsoft-azd-waza_1.2.3")
      if [ "$STATE" = existing-same-released ]; then printf '{}\n'; return; fi
      echo 'gh: Not Found (HTTP 404)' >&2
      return 1
      ;;
  esac
  if [ "$1" = api ]; then
    local ref='' sha=''
    for arg in "$@"; do
      case "$arg" in ref=*) ref="${arg#ref=}";; sha=*) sha="${arg#sha=}";; esac
    done
    test "$ref" = refs/tags/azd-ext-microsoft-azd-waza_1.2.3
    test "$sha" = "$SOURCE_SHA"
    if [ "$STATE" = tag-error ]; then return 73; fi
    if [ "$STATE" = concurrent ]; then git --git-dir="$REMOTE" update-ref "$ref" "$OTHER"; fi
    git --git-dir="$REMOTE" update-ref "$ref" "$sha" 0000000000000000000000000000000000000000 || return
    printf '%s\n' "$sha"
    if [ "$STATE" = tag-output-error ]; then return 73; fi
    return
  fi
  test "$1" = release
  if [ "$2" = view ]; then
    if [ "$STATE" = empty-inventory ]; then return; fi
    printf 'microsoft-azd-waza-linux-amd64.tar.gz\n'
    if [ "$STATE" = sidecar-before-publish ]; then printf 'release-provenance.txt\n'; fi
    if [ "$STATE" = inventory-output-error ]; then return 73; fi
    return
  fi
  test "$2" = upload
  test -f registry-published
  if [ "$STATE" = sidecar-error ]; then return 73; fi
  printf sidecar > sidecar-published
}
export -f gh
azd() {
  test "$1" = x
  case "$2" in
    release)
      test "$(git --git-dir="$REMOTE" rev-parse refs/tags/azd-ext-microsoft-azd-waza_1.2.3)" = "$SOURCE_SHA"
      local previous='' notes=''
      for arg in "$@"; do
        if [ "$previous" = --notes-file ]; then notes="$arg"; fi
        previous="$arg"
      done
      test "$notes" = "$RUNNER_TEMP/extension-release-notes.md"
      printf package > package-released
      ;;
    publish)
      test -f package-released
      test ! -f sidecar-published
      if [ "$STATE" = registry-error ]; then return 73; fi
      printf registry > registry-published
      ;;
    *) return 73;;
  esac
}
`
			cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", wrappers+script.String())
			// The workflow commit (GITHUB_SHA) differs from the release source, as on a recovery dispatch.
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "VERSION=1.2.3", "GITHUB_SHA="+other, "RUNNER_TEMP="+t.TempDir(),
				"REMOTE="+remote, "OTHER="+other, "STATE="+state, "SOURCE_SHA="+source, "GITHUB_REPOSITORY=microsoft/waza",
				"RELEASE_LOGIC="+filepath.ToSlash(logic))
			output, err := cmd.CombinedOutput()
			if (err == nil) != published {
				t.Fatalf("actual publication tail %s: %v\n%s", state, err, output)
			}
			for _, marker := range []string{"package-released", "registry-published", "sidecar-published"} {
				want := published
				switch marker {
				case "package-released":
					want = published || state == "sidecar-before-publish" || state == "empty-inventory" ||
						state == "inventory-output-error" || state == "registry-error" || state == "sidecar-error"
				case "registry-published":
					want = published || state == "sidecar-error"
				}
				_, statErr := os.Stat(filepath.Join(dir, marker))
				if want && statErr != nil || !want && !os.IsNotExist(statErr) {
					t.Fatalf("%s reached incorrectly for %s: %v", marker, state, statErr)
				}
			}
			if tagTarget == "" {
				return
			}
			if got := publicationGit(t, dir, "--git-dir="+remote, "rev-parse", ref); got != tagTarget {
				t.Fatalf("extension tag for %s is %s, want %s; tags are created only at the validated source and never replaced", state, got, tagTarget)
			}
		})
	}
}

func TestReleaseLogicComesFromWorkflowCommit(t *testing.T) {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	extract := releaseSteps(workflow.Jobs["release-extension"])["Extract release logic"].Run
	dir, _, source, _ := publicationRepository(t)
	if err := os.MkdirAll(filepath.Join(dir, ".github", "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeReleaseFile(t, filepath.Join(dir, ".github", "scripts", "extension_tag.sh"), []byte("workflow logic\n"))
	publicationGit(t, dir, "add", ".github")
	publicationGit(t, dir, "commit", "-qm", "newer release logic")
	workflowSHA := publicationGit(t, dir, "rev-parse", "HEAD")
	publicationGit(t, dir, "checkout", "-q", source)
	for _, tc := range []struct{ name, sha string }{{"workflow-commit", workflowSHA}, {"missing-commit", strings.Repeat("0", 40)}} {
		t.Run(tc.name, func(t *testing.T) {
			temp := filepath.ToSlash(t.TempDir())
			env := filepath.Join(t.TempDir(), "github-env")
			cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", extract)
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "GITHUB_SHA="+tc.sha, "RUNNER_TEMP="+temp, "GITHUB_ENV="+env)
			output, err := cmd.CombinedOutput()
			if (err == nil) != (tc.name == "workflow-commit") {
				t.Fatalf("release logic extraction %s: %v\n%s", tc.name, err, output)
			}
			if head := publicationGit(t, dir, "rev-parse", "HEAD"); head != source || publicationGit(t, dir, "status", "--porcelain") != "" {
				t.Fatal("release logic extraction changed the release source checkout")
			}
			if err != nil {
				if _, statErr := os.Stat(env); !os.IsNotExist(statErr) {
					t.Fatalf("failed extraction exported release logic: %v", statErr)
				}
				return
			}
			if got, err := os.ReadFile(env); err != nil || string(got) != "RELEASE_LOGIC="+temp+"/release-logic/.github/scripts\n" {
				t.Fatalf("exported release logic = %q, %v", got, err)
			}
			got, err := os.ReadFile(filepath.Join(temp, "release-logic", ".github", "scripts", "extension_tag.sh"))
			if err != nil || string(got) != "workflow logic\n" {
				t.Fatalf("release logic must come from the workflow commit: %q, %v", got, err)
			}
		})
	}
}
