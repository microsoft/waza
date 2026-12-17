package scripts

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var releaseWriter = regexp.MustCompile(`(?i)\b(?:gh(?:\.exe)?|hub)\s+[^;&|\n]*\brelease\s+(?:create|edit)\b|--latest\b|\bmake[_-]?latest\b|\b(?:createRelease|updateRelease|create_release|update_release)\b|\brepos/.*/releases\b.*(?:\b(?:post|patch|put)\b|--(?:raw-field|field|input)\b|\s-[fF]\s)|(?:\b(?:post|patch|put)\b|--(?:raw-field|field|input)\b|\s-[fF]\s).*\brepos/.*/releases\b`)
var releaseAction = regexp.MustCompile(`(?i)/(?:action-gh-release|release-action|create-release|github-release|release-please-action|goreleaser-action|action-semantic-release|semantic-release)(?:/[^@]+)?@`)
var releaseContinuations = strings.NewReplacer("\\\n", "", "`\n", "")

var insiderCommand = regexp.MustCompile(`(?m)^  gh release create "\$VERSION" \./waza \./waza\.sha256 \./source-sha\.txt \\
    --repo "\$\{\{ github\.repository \}\}" \\
    --target "\$GITHUB_SHA" \\
    --title "Insider Release \$VERSION" \\
    --notes "Pre-release build of waza CLI for insider testing" \\
    --prerelease$`)

func checkStableReleaseWorkflow(name string, source []byte) error {
	if name == "release.yml" {
		return nil
	}
	var workflow struct {
		Jobs map[string]struct {
			Uses  string
			Steps []releaseStep
		}
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	for id, job := range workflow.Jobs {
		for _, step := range append(job.Steps, releaseStep{Uses: job.Uses}) {
			run := step.Run
			if name == "squad-insider-release.yml" && id == "release" && step.Name == "Create Insider Pre-Release" {
				run = insiderCommand.ReplaceAllString(run, "")
			}
			if releaseAction.MatchString(step.Uses) || releaseWriter.MatchString(releaseContinuations.Replace(run+"\n"+step.With["script"])) {
				return fmt.Errorf("%s/%s: only release.yml may publish a stable release or set Latest", id, step.Name)
			}
		}
	}
	return nil
}

func TestStableReleaseWorkflowOwner(t *testing.T) {
	dir := filepath.Join("..", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if ext := filepath.Ext(name); !entry.IsDir() && (ext == ".yml" || ext == ".yaml") {
			if err := checkStableReleaseWorkflow(name, readReleaseWorkflow(t, name)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

func TestStableReleaseWorkflowControls(t *testing.T) {
	const incident = "run: |\n          gh release create \"$VERSION\" ./waza ./waza.sha256 ./source-sha.txt \\\n            --verify-tag --target \"$GITHUB_SHA\""
	for _, step := range []string{
		incident + " \\\n            --latest", incident,
		`run: gh release edit "$TAG" --prerelease=false`,
		`run: gh api repos/{owner}/{repo}/releases -f tag_name=v1.2.3`,
		`uses: softprops/action-gh-release@v2`,
	} {
		source := []byte("jobs:\n  release:\n    steps:\n      - " + step)
		if err := checkStableReleaseWorkflow("squad-release.yml", source); err == nil || !strings.Contains(err.Error(), "only release.yml") {
			t.Errorf("expected publication rejection, got %v for %s", err, step)
		}
	}
}
