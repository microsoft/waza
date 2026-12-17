package scripts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Docker Hub rate-limited the default floating moby/buildkit:buildx-stable-1 pull
// (HTTP 429 and "too many failed login attempts") and failed unrelated PRs, so every
// Buildx setup must use a digest-pinned BuildKit image from a non-Docker-Hub registry
// and route docker.io base-image pulls through that mirror.
var (
	buildxSetupAction  = regexp.MustCompile(`^docker/setup-buildx-action@[0-9a-f]{40}$`)
	buildkitDriverOpt  = regexp.MustCompile(`^image=mirror\.gcr\.io/moby/buildkit:v[0-9]+\.[0-9]+\.[0-9]+@sha256:[0-9a-f]{64}$`)
	dockerHubMirrorCfg = regexp.MustCompile(`(?m)^\s*\[registry\."docker\.io"\]\s*\n\s*mirrors\s*=\s*\["mirror\.gcr\.io"\]\s*$`)
)

func checkBuildxPins(source []byte) (int, string, error) {
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string            `yaml:"name"`
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return 0, "", fmt.Errorf("parse workflow: %w", err)
	}
	jobs := make([]string, 0, len(workflow.Jobs))
	for name := range workflow.Jobs {
		jobs = append(jobs, name)
	}
	sort.Strings(jobs)
	var errs []error
	count, image := 0, ""
	for _, job := range jobs {
		for _, step := range workflow.Jobs[job].Steps {
			if !strings.HasPrefix(strings.ToLower(step.Uses), "docker/setup-buildx-action") {
				continue
			}
			count++
			where := fmt.Sprintf("job %q step %q", job, step.Name)
			if !buildxSetupAction.MatchString(step.Uses) {
				errs = append(errs, fmt.Errorf("%s must pin docker/setup-buildx-action to a full commit SHA", where))
			}
			opt := strings.TrimSpace(step.With["driver-opts"])
			if !buildkitDriverOpt.MatchString(opt) {
				errs = append(errs, fmt.Errorf("%s must set driver-opts to a digest-pinned mirror.gcr.io/moby/buildkit image, got %q", where, opt))
			} else if image == "" {
				image = opt
			} else if opt != image {
				errs = append(errs, fmt.Errorf("%s uses BuildKit %q; all Buildx setups must share %q", where, opt, image))
			}
			if !dockerHubMirrorCfg.MatchString(step.With["buildkitd-config-inline"]) {
				errs = append(errs, fmt.Errorf("%s must mirror docker.io through mirror.gcr.io in buildkitd-config-inline", where))
			}
		}
	}
	return count, image, errors.Join(errs...)
}

func TestBuildxBuilderImagesPinned(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "workflows", "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	total, image := 0, ""
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		count, got, err := checkBuildxPins(source)
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(file), err)
		}
		if got != "" && image != "" && got != image {
			t.Errorf("%s uses BuildKit %q; other workflows use %q", filepath.Base(file), got, image)
		}
		if image == "" {
			image = got
		}
		total += count
	}
	if total < 4 {
		t.Fatalf("expected at least 4 docker/setup-buildx-action steps, inspected %d", total)
	}
}

func TestBuildxBuilderImagesPinnedControls(t *testing.T) {
	const good = `jobs:
  build:
    steps:
      - name: Set up Docker Buildx
        uses: docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069 # v4.4.1
        with:
          driver-opts: image=mirror.gcr.io/moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c
          buildkitd-config-inline: |
            [registry."docker.io"]
              mirrors = ["mirror.gcr.io"]
`
	if count, _, err := checkBuildxPins([]byte(good)); err != nil || count != 1 {
		t.Fatalf("known-good Buildx setup rejected: count=%d err=%v", count, err)
	}
	if count, _, err := checkBuildxPins([]byte(strings.ReplaceAll(good, "\n", "\r\n"))); err != nil || count != 1 {
		t.Fatalf("CRLF Buildx setup rejected: count=%d err=%v", count, err)
	}
	for _, tc := range []struct{ name, old, new string }{
		{"floating-action", "@f87e5991a6d7451dcb8d9637bfbc97413f497069", "@v4"},
		{"case-variant-floating-action", "docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069", "Docker/Setup-Buildx-Action@v4"},
		{"default-builder", "          driver-opts: image=mirror.gcr.io/moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c\n", ""},
		{"docker-hub-builder", "mirror.gcr.io/moby/buildkit:v0.35.2@", "moby/buildkit:v0.35.2@"},
		{"floating-tag", "v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c", "buildx-stable-1"},
		{"missing-mirror", `mirrors = ["mirror.gcr.io"]`, `mirrors = []`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := strings.Replace(good, tc.old, tc.new, 1)
			if mutated == good {
				t.Fatal("mutation did not change the workflow")
			}
			if _, _, err := checkBuildxPins([]byte(mutated)); err == nil {
				t.Fatal("mutated Buildx setup must be rejected")
			}
		})
	}
	t.Run("mixed-images", func(t *testing.T) {
		second := strings.Replace(good, "jobs:\n  build:\n", "  other:\n", 1)
		second = strings.Replace(second, "v0.35.2@sha256:806a", "v0.35.1@sha256:806a", 1)
		if _, _, err := checkBuildxPins([]byte(good + second)); err == nil {
			t.Fatal("Buildx setups with different BuildKit images must be rejected")
		}
	})
}
