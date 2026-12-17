package scripts

import (
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRequiredJobTimeoutBudgets(t *testing.T) {
	// Review changes against Actions timings per docs/CI-CD-GUIDE.md.
	for workflow, budgets := range map[string]map[string]int{
		"go-ci.yml": {
			"lint-platform": 10, "lint": 10, "linux-gate": 10, "windows-gate": 10,
			"metadata-validation-wait": 110, "metadata-carry-forward": 10,
		},
		"pr-completeness-admission.yml": {"admission": 10},
	} {
		var parsed releaseWorkflow
		if err := yaml.Unmarshal(readReleaseWorkflow(t, workflow), &parsed); err != nil {
			t.Fatal(err)
		}
		for job, want := range budgets {
			if got := parsed.Jobs[job].TimeoutMinutes; got != want {
				t.Errorf("%s/%s timeout-minutes = %d, want documented budget %d", workflow, job, got, want)
			}
		}
	}
}

func TestGoLintPlatformAggregation(t *testing.T) {
	var workflow struct {
		Jobs map[string]struct {
			releaseJob `yaml:",inline"`
			Strategy   struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct {
					Target []string
				}
			}
		}
	}
	if err := yaml.Unmarshal(readReleaseWorkflow(t, "go-ci.yml"), &workflow); err != nil {
		t.Fatal(err)
	}
	workers := workflow.Jobs["lint-platform"]
	if workers.Name != "Lint (${{ matrix.target }}/amd64)" || workers.RunsOn != "ubuntu-latest" ||
		workers.ContinueOnError || workers.Strategy.FailFast == nil || *workers.Strategy.FailFast ||
		!slices.Equal(workers.Strategy.Matrix.Target, []string{"linux", "windows"}) {
		t.Fatal("lint requires independent, non-optional Linux and Windows workers")
	}
	if !reflect.DeepEqual(workers.Outputs, map[string]string{
		"linux-attempt":   "${{ steps.lint.outputs.linux }}",
		"windows-attempt": "${{ steps.lint.outputs.windows }}",
	}) {
		t.Fatal("lint workers must emit distinct per-target attempt outputs")
	}
	gate := workflow.Jobs["lint"]
	if gate.If != goLintAggregateIf || gate.ContinueOnError || !slices.Equal(gate.Needs, []string{"lint-platform"}) {
		t.Fatal("Lint must always evaluate the combined platform result on validation events")
	}
	for _, step := range gate.Steps {
		if step.ID == "lint" {
			testLintPlatformResult(t, step)
			return
		}
	}
	t.Fatal("required platform result step is missing")
}

func testLintPlatformResult(t *testing.T, step releaseStep) {
	t.Helper()
	if step.If != "" || step.ContinueOnError || !reflect.DeepEqual(step.Env, map[string]string{
		"PLATFORM_RESULT": "${{ needs.lint-platform.result }}",
		"LINUX_ATTEMPT":   "${{ needs.lint-platform.outputs.linux-attempt }}",
		"WINDOWS_ATTEMPT": "${{ needs.lint-platform.outputs.windows-attempt }}",
	}) {
		t.Fatal("Lint must check the actual matrix result without skipping or tolerating failure")
	}
	for _, control := range []struct {
		result, linux, windows string
		pass                   bool
	}{
		{"success", "2", "2", true},
		{"failure", "2", "2", false},
		{"cancelled", "2", "2", false}, //nolint:misspell // GitHub's exact job result.
		{"skipped", "2", "2", false},
		{"", "2", "2", false},
		{"success", "", "2", false},
		{"success", "2", "1", false},
	} {
		cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", step.Run)
		cmd.Env = append(os.Environ(), "BASH_ENV=", "GITHUB_RUN_ATTEMPT=2", "PLATFORM_RESULT="+control.result,
			"LINUX_ATTEMPT="+control.linux, "WINDOWS_ATTEMPT="+control.windows)
		output, err := cmd.CombinedOutput()
		if control.pass && err == nil {
			continue
		}
		var exit *exec.ExitError
		if !control.pass && errors.As(err, &exit) && exit.ExitCode() == 1 {
			continue
		}
		t.Errorf("platform result %+v: %v: %s", control, err, output)
	}
}
