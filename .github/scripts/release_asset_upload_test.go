package scripts

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type remoteReleaseAsset struct {
	Name   string  `json:"name"`
	Digest *string `json:"digest"`
}

func TestReleaseAssetUploadReconcilesRemoteDigests(t *testing.T) {
	dir, assets := releaseUploadFixture(t)
	matching := releaseUploadDigest(assets["matching.txt"])
	mismatched := fmt.Sprintf("sha256:%064x", 1)
	remote := []remoteReleaseAsset{
		{Name: "matching.txt", Digest: &matching},
		{Name: "mismatched.txt", Digest: &mismatched},
		{Name: "undigested.txt"},
	}
	output, uploads, err := runReleaseUploadStep(t, dir, remote, 0)
	if err != nil {
		t.Fatalf("release upload reconciliation: %v\n%s", err, output)
	}
	want := []string{"release", "upload", "v1.2.3", "artifacts/mismatched.txt", "artifacts/missing.txt",
		"artifacts/undigested.txt", "--repo", "microsoft/waza", "--clobber"}
	if !slices.Equal(uploads, want) {
		t.Fatalf("uploaded arguments = %q, want %q", uploads, want)
	}
}

func TestReleaseAssetUploadSkipsMatchingAssets(t *testing.T) {
	dir, assets := releaseUploadFixture(t)
	remote := make([]remoteReleaseAsset, 0, len(assets))
	for name, content := range assets {
		digest := releaseUploadDigest(content)
		remote = append(remote, remoteReleaseAsset{Name: name, Digest: &digest})
	}
	output, uploads, err := runReleaseUploadStep(t, dir, remote, 0)
	if err != nil {
		t.Fatalf("matching release assets: %v\n%s", err, output)
	}
	if uploads != nil {
		t.Fatalf("unexpected upload arguments: %q", uploads)
	}
	if !strings.Contains(string(output), "All release assets already match; skipping upload.") {
		t.Fatalf("missing skip diagnostic:\n%s", output)
	}
}

func TestReleaseAssetUploadFailsOnViewError(t *testing.T) {
	dir, _ := releaseUploadFixture(t)
	output, uploads, err := runReleaseUploadStep(t, dir, nil, 73)
	if err == nil {
		t.Fatalf("release view failure was swallowed:\n%s", output)
	}
	if uploads != nil {
		t.Fatalf("upload ran after release view failure: %q", uploads)
	}
}

func TestReleaseAssetUploadFailsOnHashError(t *testing.T) {
	dir, _ := releaseUploadFixture(t)
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	hash := filepath.Join(bin, "sha256sum")
	writeReleaseFile(t, hash, []byte("#!/usr/bin/env bash\nprintf 'invalid-digest  %s\\n' \"$1\"\nexit 73\n"))
	if err := os.Chmod(hash, 0o700); err != nil {
		t.Fatal(err)
	}
	output, uploads, err := runReleaseUploadStep(t, dir, []remoteReleaseAsset{}, 0)
	if err == nil {
		t.Fatalf("hash failure was swallowed:\n%s", output)
	}
	if uploads != nil {
		t.Fatalf("upload ran after hash failure: %q", uploads)
	}
}

func releaseUploadFixture(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	artifacts := filepath.Join(dir, "artifacts")
	if err := os.MkdirAll(artifacts, 0o700); err != nil {
		t.Fatal(err)
	}
	assets := map[string][]byte{
		"matching.txt":   []byte("matching\n"),
		"mismatched.txt": []byte("mismatched\n"),
		"missing.txt":    []byte("missing\n"),
		"undigested.txt": []byte("undigested\n"),
	}
	for name, content := range assets {
		writeReleaseFile(t, filepath.Join(artifacts, name), content)
	}
	return dir, assets
}

// runReleaseUploadStep runs the workflow's upload path against a mocked gh that
// applies the workflow's own --jq filter with jq, so the filter itself is exercised.
func runReleaseUploadStep(t *testing.T, dir string, remote []remoteReleaseAsset, viewStatus int) ([]byte, []string, error) {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		if runtime.GOOS == "linux" {
			t.Fatalf("jq is required to evaluate the release asset filter: %v", err)
		}
		t.Skipf("jq unavailable on %s: %v", runtime.GOOS, err)
	}
	var workflow releaseWorkflow
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "release.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	if releaseSteps(workflow.Jobs["release-cli"])["Create or Update GitHub Release"].Shell != "bash" {
		t.Fatal("release publication must explicitly select bash for pipefail")
	}
	run := releaseSteps(workflow.Jobs["release-cli"])["Create or Update GitHub Release"].Run
	run = strings.NewReplacer(
		"${{ needs.setup-version.outputs.tag }}", "v1.2.3",
		"${{ github.repository }}", "microsoft/waza",
		`bash .github/scripts/release_tag_check.sh "$TAG"`, ":",
	).Replace(run)

	remoteJSON, err := json.Marshal(map[string][]remoteReleaseAsset{"assets": remote})
	if err != nil {
		t.Fatal(err)
	}
	remotePath := filepath.Join(dir, "remote.json")
	writeReleaseFile(t, remotePath, remoteJSON)

	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	gh := `#!/usr/bin/env bash
set -euo pipefail
if [ "$1" = release ] && [ "$2" = view ]; then
  filter=""
  json=false
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --json) json=true ;;
      --jq) shift; filter="$1" ;;
    esac
    shift
  done
  if [ "$json" = false ]; then
    exit 0
  fi
  if [ "$GH_VIEW_STATUS" -ne 0 ]; then
    exit "$GH_VIEW_STATUS"
  fi
  jq -r "$filter" "$GH_REMOTE_JSON" | tr -d '\r'
  exit 0
fi
if [ "$1" = release ] && [ "$2" = upload ]; then
  printf '%s\n' "$@" > "$GH_UPLOAD_FILE"
  exit 0
fi
echo "unexpected gh invocation: $*" >&2
exit 64
`
	ghPath := filepath.Join(bin, "gh")
	writeReleaseFile(t, ghPath, []byte(gh))
	if err := os.Chmod(ghPath, 0o700); err != nil {
		t.Fatal(err)
	}
	uploadPath := filepath.Join(dir, "uploads")
	run = "export PATH=\"$(cd \"$GH_FIXTURE_BIN\" && pwd):$PATH\"\n" + run
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", run)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GITHUB_SHA=validated-source",
		"GH_FIXTURE_BIN="+filepath.ToSlash(bin),
		"GH_REMOTE_JSON="+filepath.ToSlash(remotePath),
		fmt.Sprintf("GH_VIEW_STATUS=%d", viewStatus),
		"GH_UPLOAD_FILE="+filepath.ToSlash(uploadPath),
	)
	output, err := cmd.CombinedOutput()
	uploads, readErr := os.ReadFile(uploadPath)
	if readErr == nil {
		return output, strings.Split(strings.TrimSuffix(string(uploads), "\n"), "\n"), err
	}
	if !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	return output, nil, err
}

func releaseUploadDigest(content []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(content))
}
