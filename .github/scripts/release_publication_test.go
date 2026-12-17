package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const extensionsKitVersionEnv = "AZD_EXTENSIONS_KIT_VERSION"

var extensionsKitVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func validateExtensionsKitPin(job releaseJob, steps map[string]releaseStep) error {
	const install = "Install azd Extensions Developer Kit"
	const verify = "Verify selected Extensions Kit contract"
	if err := orderedReleaseSteps(job, []string{install, verify, "Sync Version Files"}); err != nil {
		return err
	}
	if !extensionsKitVersionPattern.MatchString(job.Env[extensionsKitVersionEnv]) {
		return fmt.Errorf("Extensions Kit must have an exact job-level version pin")
	}
	for _, name := range []string{install, verify} {
		if _, override := steps[name].Env[extensionsKitVersionEnv]; override {
			return fmt.Errorf("%s must not override the job-level Extensions Kit version pin", name)
		}
	}
	if steps[install].Run != `azd extension install microsoft.azd.extensions --source azd --version "$AZD_EXTENSIONS_KIT_VERSION"` {
		return fmt.Errorf("Extensions Kit install must use the job-level version pin")
	}
	return nil
}

func validateExtensionTail(job releaseJob) error {
	steps := releaseSteps(job)
	if err := validateExtensionsKitPin(job, steps); err != nil {
		return err
	}
	if steps["Sync Version Files"].Shell != "bash" {
		return fmt.Errorf("manifest admission must use explicit Bash pipefail semantics")
	}
	contracts := map[string][]string{
		"Verify selected Extensions Kit contract": {
			`kit_info="$(azd x version)" || {`,
			`kit_version="$(printf '%s\n' "$kit_info" | sed -n 's/^Version: //p')"`,
			"\n" + `if [ "$kit_version" != "$AZD_EXTENSIONS_KIT_VERSION" ]; then` + "\n",
		},
		"Sync Version Files": {
			`file_version="$(cat version.txt)"`,
			`extension_version="$(sed -n -e 's/^version:[[:space:]]*//p' extension.yaml | sed -e 's/[[:space:]]\{1,\}#.*$//' -e 's/[[:space:]]*$//')"`,
			`if [ "$file_version" != "$VERSION" ] || [ "$extension_version" != "$VERSION" ]; then`,
		},
		"Create exact extension tag exclusively": {
			`extension_tag="azd-ext-microsoft-azd-waza_${VERSION}"`,
			`created_sha="$(gh api --method POST "repos/${{ github.repository }}/git/refs"`,
			`-f "ref=refs/tags/$extension_tag" -f "sha=$GITHUB_SHA" --jq '.object.sha')" || {`,
			`test "$created_sha" = "$GITHUB_SHA"`,
		},
		"Require package-only extension release": {
			`asset_names="$(gh release view "azd-ext-microsoft-azd-waza_${VERSION}"`,
			`--repo "${{ github.repository }}" --json assets --jq '.assets[].name')"`,
			`test -n "$asset_names"`,
			`*.zip|*.tar.gz) ;;`,
			`exit 1`,
		},
		"Update registry guidance": {
			`node .github/scripts/registry-guidance.cjs`,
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
			`node .github/scripts/release-registry-pr.cjs prepare "$sync_sha" "$PR_BODY"`,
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
	if strings.Contains(steps["Sync Version Files"].Run, "> version.txt") ||
		strings.Contains(steps["Sync Version Files"].Run, "sed -i") ||
		strings.Contains(steps["Prepare registry-sync handoff"].Run, "--delete") ||
		strings.Contains(steps["Publish Extension Provenance"].Run, "--clobber") {
		return fmt.Errorf("publication must not repair source or replace existing refs/provenance")
	}
	if steps["Prepare registry-sync handoff"].Shell != "bash" {
		return fmt.Errorf("registry-sync preparation must retain Bash failure semantics")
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
		job.Env["REGISTRY_HANDOFF_RUN_ATTEMPT"] != "${{ needs.release-extension.outputs.extension_package_run_attempt }}" ||
		job.Env["VERSION"] != "${{ needs.setup-version.outputs.version }}" ||
		job.Env["GH_TOKEN"] != "${{ secrets.GITHUB_TOKEN }}" ||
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

func installReleaseTagCheck(t *testing.T, dir string) {
	t.Helper()
	content, err := os.ReadFile("release_tag_check.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".github", "scripts", "release_tag_check.sh")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeReleaseFile(t, path, content)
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

func TestReleaseStableCandidateTagAdmission(t *testing.T) {
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "squad-release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(releaseSteps(workflow.Jobs["release"])["Create Release"].Run, "${{ github.repository }}", "microsoft/waza")
	for _, state := range []string{"unchanged", "annotated", "moved", "removed", "lookup-output-error"} {
		t.Run(state, func(t *testing.T) {
			dir, remote, source, other := publicationRepository(t)
			publicationGit(t, dir, "tag", "v1.2.3", source)
			publicationGit(t, dir, "push", "-q", "origin", "refs/tags/v1.2.3")
			if got := publicationGit(t, dir, "--git-dir="+remote, "rev-parse", "refs/tags/v1.2.3"); got != source {
				t.Fatal("remote candidate must initially identify the validated source")
			}
			switch state {
			case "annotated":
				publicationGit(t, dir, "tag", "-a", "-m", "candidate", "annotated-candidate", source)
				publicationGit(t, dir, "push", "-q", "origin", "refs/tags/annotated-candidate")
				tagObject := publicationGit(t, dir, "rev-parse", "annotated-candidate")
				publicationGit(t, dir, "--git-dir="+remote, "update-ref", "refs/tags/v1.2.3", tagObject, source)
			case "moved":
				publicationGit(t, dir, "--git-dir="+remote, "update-ref", "refs/tags/v1.2.3", other, source)
			case "removed":
				publicationGit(t, dir, "--git-dir="+remote, "update-ref", "-d", "refs/tags/v1.2.3", source)
			}
			if got := publicationGit(t, dir, "rev-parse", "v1.2.3"); got != source {
				t.Fatal("local candidate must remain at validated source despite remote mutation")
			}
			before := publicationGit(t, dir, "ls-remote", "origin", "refs/tags/v1.2.3", "refs/tags/v1.2.3^{}")
			installReleaseTagCheck(t, dir)
			wrappers := `
gh() {
  if [ "$2" = view ]; then return 1; fi
  test "$1" = release
  test "$2" = create
  printf '%s\n' "$@" > published-arguments
}
git() {
  command git "$@" || return
  if [ "$1" = ls-remote ] && [ "$STATE" = lookup-output-error ]; then return 73; fi
}
export -f git
`
			cmd := exec.CommandContext(t.Context(), "bash", "-euo", "pipefail", "-c", wrappers+script)
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "VERSION=v1.2.3", "GITHUB_SHA="+source, "STATE="+state)
			output, err := cmd.CombinedOutput()
			valid := state == "unchanged" || state == "annotated"
			if (err == nil) != valid {
				t.Fatalf("actual stable candidate admission %s: %v\n%s", state, err, output)
			}
			args, readErr := os.ReadFile(filepath.Join(dir, "published-arguments"))
			if valid && readErr != nil || !valid && !os.IsNotExist(readErr) {
				t.Fatalf("stable publication did not honor mutated remote tag: %q, %v", args, readErr)
			}
			if valid && !strings.Contains(string(args), "--verify-tag\n--target\n"+source+"\n") {
				t.Fatalf("stable publication must consume existing exact-source tag: %q", args)
			}
			if after := publicationGit(t, dir, "ls-remote", "origin", "refs/tags/v1.2.3", "refs/tags/v1.2.3^{}"); before != after {
				t.Fatal("admission changed the moved/removed/valid remote tag")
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
			for _, name := range []string{"release-registry-pr.cjs"} {
				content, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(dir, ".github", "scripts", name)
				if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
					t.Fatal(err)
				}
				writeReleaseFile(t, target, content)
			}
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
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "VERSION=1.2.3", "GITHUB_SHA="+current,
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
	names := []string{"Verify selected Extensions Kit contract", "Create exact extension tag exclusively", "Release Extension",
		"Require package-only extension release", "Publish Extension", "Publish Extension Provenance"}
	var script strings.Builder
	for _, name := range names {
		script.WriteString(strings.ReplaceAll(steps[name].Run, "${{ github.repository }}", "microsoft/waza"))
		script.WriteByte('\n')
	}
	for _, state := range []string{"valid", "existing", "existing-same", "concurrent", "tag-error", "tag-output-error",
		"kit-unknown", "kit-output-error", "sidecar-before-publish", "empty-inventory", "inventory-output-error", "registry-error", "sidecar-error"} {
		t.Run(state, func(t *testing.T) {
			dir, remote, source, other := publicationRepository(t)
			ref := "refs/tags/azd-ext-microsoft-azd-waza_1.2.3"
			if state == "existing" || state == "existing-same" {
				target := other
				if state == "existing-same" {
					target = source
				}
				publicationGit(t, dir, "--git-dir="+remote, "update-ref", ref, target)
			}
			wrappers := `
gh() {
  if [ "$1" = api ]; then
    local ref='' sha=''
    for arg in "$@"; do
      case "$arg" in ref=*) ref="${arg#ref=}";; sha=*) sha="${arg#sha=}";; esac
    done
    test "$ref" = refs/tags/azd-ext-microsoft-azd-waza_1.2.3
    test "$sha" = "$GITHUB_SHA"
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
azd() {
  test "$1" = x
  case "$2" in
    version)
      if [ "$STATE" = kit-unknown ]; then printf 'Version: unknown\n'; else printf 'Version: %s\nCommit: recorded\nBuild Date: recorded\n' "$AZD_EXTENSIONS_KIT_VERSION"; fi
      if [ "$STATE" = kit-output-error ]; then return 73; fi
      ;;
    release)
      test "$(git --git-dir="$REMOTE" rev-parse refs/tags/azd-ext-microsoft-azd-waza_1.2.3)" = "$GITHUB_SHA"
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
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "VERSION=1.2.3", "GITHUB_SHA="+source,
				"REMOTE="+remote, "OTHER="+other, "STATE="+state, extensionsKitVersionEnv+"="+job.Env[extensionsKitVersionEnv])
			output, err := cmd.CombinedOutput()
			if (err == nil) != (state == "valid") {
				t.Fatalf("actual publication tail %s: %v\n%s", state, err, output)
			}
			for _, marker := range []string{"package-released", "registry-published", "sidecar-published"} {
				want := state == "valid"
				switch marker {
				case "package-released":
					want = state == "valid" || state == "sidecar-before-publish" || state == "empty-inventory" ||
						state == "inventory-output-error" || state == "registry-error" || state == "sidecar-error"
				case "registry-published":
					want = state == "valid" || state == "sidecar-error"
				}
				_, statErr := os.Stat(filepath.Join(dir, marker))
				if want && statErr != nil || !want && !os.IsNotExist(statErr) {
					t.Fatalf("%s reached incorrectly for %s: %v", marker, state, statErr)
				}
			}
			if state == "existing" || state == "concurrent" || state == "existing-same" {
				want := other
				if state == "existing-same" {
					want = source
				}
				if got := publicationGit(t, dir, "--git-dir="+remote, "rev-parse", ref); got != want {
					t.Fatalf("competing tag changed: %s != %s", got, want)
				}
			}
			if state == "valid" && publicationGit(t, dir, "--git-dir="+remote, "rev-parse", ref) != source {
				t.Fatal("extension tag followed moving default instead of validated source")
			}
		})
	}
}
