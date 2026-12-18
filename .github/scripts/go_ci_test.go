package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func workflowNode(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	return node
}

func checkWorkflowSafetyDeclarations(source []byte) error {
	var workflow struct {
		Permissions yaml.Node `yaml:"permissions"`
		Jobs        map[string]struct {
			Uses    yaml.Node `yaml:"uses"`
			RunsOn  yaml.Node `yaml:"runs-on"`
			Timeout yaml.Node `yaml:"timeout-minutes"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return fmt.Errorf("parse workflow: %w", err)
	}

	var errs []error
	permissions := workflowNode(&workflow.Permissions)
	if permissions.Kind != yaml.MappingNode &&
		(permissions.Kind != yaml.ScalarNode || permissions.Tag != "!!str" ||
			(permissions.Value != "read-all" && permissions.Value != "write-all")) {
		errs = append(errs, errors.New("workflow must declare top-level permissions"))
	}
	if len(workflow.Jobs) == 0 {
		errs = append(errs, errors.New("workflow must declare jobs"))
	}
	names := make([]string, 0, len(workflow.Jobs))
	for name := range workflow.Jobs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		job := workflow.Jobs[name]
		uses := workflowNode(&job.Uses)
		if uses.Kind != 0 {
			if uses.Kind != yaml.ScalarNode || uses.Tag != "!!str" || strings.TrimSpace(uses.Value) == "" || job.RunsOn.Kind != 0 {
				errs = append(errs, fmt.Errorf("job %q has an invalid reusable-workflow declaration", name))
			}
			continue
		}
		if job.RunsOn.Kind == 0 {
			errs = append(errs, fmt.Errorf("job %q must declare runs-on or call a reusable workflow", name))
		}
		timeout := workflowNode(&job.Timeout)
		valid := false
		if timeout.Kind == yaml.ScalarNode {
			switch timeout.Tag {
			case "!!int":
				var minutes int
				valid = timeout.Decode(&minutes) == nil && minutes > 0
			case "!!str":
				value := strings.TrimSpace(timeout.Value)
				valid = strings.HasPrefix(value, "${{") && strings.HasSuffix(value, "}}") &&
					strings.TrimSpace(value[3:len(value)-2]) != ""
			}
		}
		if !valid {
			errs = append(errs, fmt.Errorf("job %q must declare a positive timeout-minutes or expression", name))
		}
	}
	return errors.Join(errs...)
}

func TestWorkflowSafetyDeclarations(t *testing.T) {
	var files []string
	for _, pattern := range []string{"*.yml", "*.yaml"} {
		matches, err := filepath.Glob(filepath.Join("..", "workflows", pattern))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matches...)
	}
	if len(files) == 0 {
		t.Fatal("no workflow files found")
	}
	for _, file := range files {
		// gh-aw compiles *.lock.yml from *.md; its generated jobs are not hand-editable.
		if strings.HasSuffix(file, ".lock.yml") {
			continue
		}
		t.Run(filepath.Base(file), func(t *testing.T) {
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkWorkflowSafetyDeclarations(source); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestWorkflowSafetyDeclarationsControls(t *testing.T) {
	const base = "permissions:\n  contents: read\njobs:\n  build:\n    runs-on: ubuntu-latest\n    timeout-minutes: 10\n  call:\n    uses: ./.github/workflows/reusable.yml\n"
	for _, tc := range []struct {
		name, source, want string
	}{
		{"valid", base, ""},
		{"empty permissions", strings.Replace(base, "permissions:\n  contents: read", "permissions: {}", 1), ""},
		{"read-all permissions", strings.Replace(base, "permissions:\n  contents: read", "permissions: read-all", 1), ""},
		{"expression timeout", strings.Replace(base, "timeout-minutes: 10", "timeout-minutes: ${{ inputs.timeout }}", 1), ""},
		{"missing permissions", strings.Replace(base, "permissions:\n  contents: read\n", "", 1), "permissions"},
		{"null permissions", strings.Replace(base, "permissions:\n  contents: read", "permissions: null", 1), "permissions"},
		{"missing timeout", strings.Replace(base, "    timeout-minutes: 10\n", "", 1), "build"},
		{"zero timeout", strings.Replace(base, "timeout-minutes: 10", "timeout-minutes: 0", 1), "build"},
		{"negative timeout", strings.Replace(base, "timeout-minutes: 10", "timeout-minutes: -1", 1), "build"},
		{"null timeout", strings.Replace(base, "timeout-minutes: 10", "timeout-minutes: null", 1), "build"},
		{"empty expression", strings.Replace(base, "timeout-minutes: 10", "timeout-minutes: ${{ }}", 1), "build"},
		{"bad caller", strings.Replace(base, "uses: ./.github/workflows/reusable.yml", "uses: ''", 1), "call"},
		{"multiple failures", strings.Replace(strings.Replace(base, "permissions:\n  contents: read\n", "", 1), "    timeout-minutes: 10\n", "", 1), "permissions\njob \"build\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkWorkflowSafetyDeclarations([]byte(tc.source))
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}

	source, err := os.ReadFile(filepath.Join("..", "workflows", "waza.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)
	for _, mutation := range []struct{ old, replacement, want string }{
		{"permissions:\n  contents: read\n", "", "permissions"},
		{"    timeout-minutes: 60\n", "", "eval"},
	} {
		mutated := strings.Replace(string(source), mutation.old, mutation.replacement, 1)
		if mutated == string(source) {
			t.Fatalf("mutation did not change the real workflow: %q", mutation.old)
		}
		err := checkWorkflowSafetyDeclarations([]byte(mutated))
		if err == nil || !strings.Contains(err.Error(), mutation.want) {
			t.Fatalf("real-workflow mutation %q: got %v, want %q", mutation.old, err, mutation.want)
		}
	}
}

func trackedFiles(ctx context.Context, root string, pathspecs ...string) ([]string, error) {
	args := append([]string{"-C", root, "ls-files", "-z", "--"}, pathspecs...)
	cmd := exec.CommandContext(ctx, "git", args...)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list tracked files in %q: %w", root, err)
	}
	if len(output) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00"), nil
}

func trackedGeneratedArtifacts(ctx context.Context, root string) ([]string, error) {
	return trackedFiles(ctx, root,
		":(glob)**/results.json",
		":(glob)**/coverage.txt",
		":(top,literal)waza",
		":(top,literal)waza-bin",
		":(top,literal)waza.exe",
		":(top,literal)waza_debug",
		":(top,literal)cmd/waza/waza",
	)
}

func trackedEnvironmentFiles(ctx context.Context, root string) ([]string, error) {
	files, err := trackedFiles(ctx, root, ":(glob)**/.env", ":(glob)**/.env.*")
	if err != nil {
		return nil, err
	}
	var forbidden []string
	for _, file := range files {
		switch path.Base(file) {
		case ".env.example", ".env.sample", ".env.template":
			continue
		default:
			forbidden = append(forbidden, file)
		}
	}
	return forbidden, nil
}

func testGitIndex(t *testing.T) (string, func(...string)) {
	t.Helper()
	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", root}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, output)
		}
	}
	runGit("init", "--quiet")
	runGit("config", "core.excludesfile", filepath.Join(root, ".git", "info", "exclude"))
	return root, runGit
}

func writeGitIndexFixture(t *testing.T, root, name, content string) {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNoTrackedGeneratedArtifacts(t *testing.T) {
	files, err := trackedGeneratedArtifacts(t.Context(), filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("generated artifacts must not be tracked: %q", files)
	}
}

func TestNoTrackedGeneratedArtifactsControls(t *testing.T) {
	root, runGit := testGitIndex(t)
	if _, err := trackedGeneratedArtifacts(t.Context(), filepath.Join(root, "missing")); err == nil {
		t.Fatal("expected an error for an inaccessible repository")
	}
	for path, content := range map[string]string{
		".gitignore":             "results.json\ncoverage.txt\n/waza\n/waza-bin\n/waza_debug\n/cmd/waza/waza\n*.exe\n",
		"cmd/waza/main.go":       "package main\n",
		"fixtures/results.json":  "{}\n",
		"fixtures/coverage.txt":  "coverage\n",
		"fixtures/expected.json": "{}\n",
		"coverage.txt":           "coverage\n",
		"results.json":           "{}\n",
		"waza":                   "binary\n",
		"waza-bin":               "binary\n",
		"waza.exe":               "binary\n",
		"waza_debug":             "binary\n",
		"cmd/waza/waza":          "binary\n",
	} {
		writeGitIndexFixture(t, root, path, content)
	}
	for _, name := range []string{"waza", "waza-bin", "waza.exe", "waza_debug", "cmd/waza/waza"} {
		runGit("check-ignore", "--quiet", "--", name)
	}
	runGit("add", "--", ".gitignore", "cmd/waza/main.go", "fixtures/expected.json")
	files, err := trackedGeneratedArtifacts(t.Context(), root)
	if err != nil || len(files) != 0 {
		t.Fatalf("untracked generated files and ordinary fixtures: %q, %v", files, err)
	}
	runGit("add", "--force", "--", "fixtures/results.json", "fixtures/coverage.txt", "coverage.txt", "results.json", "waza", "waza-bin", "waza.exe", "waza_debug", "cmd/waza/waza")
	files, err = trackedGeneratedArtifacts(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"cmd/waza/waza", "coverage.txt", "fixtures/coverage.txt", "fixtures/results.json", "results.json", "waza", "waza-bin", "waza.exe", "waza_debug"}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("tracked generated files = %q, want %q", files, want)
	}
}

func TestNoTrackedEnvironmentFiles(t *testing.T) {
	files, err := trackedEnvironmentFiles(t.Context(), filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("environment files must not be tracked: %q", files)
	}
}

func TestNoTrackedEnvironmentFilesControls(t *testing.T) {
	root, runGit := testGitIndex(t)
	if _, err := trackedEnvironmentFiles(t.Context(), filepath.Join(root, "missing")); err == nil {
		t.Fatal("expected an error for an inaccessible repository")
	}
	ignore, err := os.ReadFile(filepath.Join("..", "..", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	writeGitIndexFixture(t, root, ".gitignore", string(ignore))
	for _, name := range []string{
		".env", ".env.local", ".env.production", "fixtures/.env.test",
		".env.example", ".env.sample", "fixtures/.env.template",
	} {
		writeGitIndexFixture(t, root, name, "placeholder\n")
	}
	runGit("check-ignore", "--quiet", "--", ".env.production")
	runGit("check-ignore", "--quiet", "--", "fixtures/.env.test")
	runGit("add", "--", ".gitignore", ".env.example", ".env.sample", "fixtures/.env.template")
	files, err := trackedEnvironmentFiles(t.Context(), root)
	if err != nil || len(files) != 0 {
		t.Fatalf("untracked environment files and tracked templates: %q, %v", files, err)
	}
	runGit("add", "--force", "--", ".env", ".env.local", ".env.production", "fixtures/.env.test")
	files, err = trackedEnvironmentFiles(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".env", ".env.local", ".env.production", "fixtures/.env.test"}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("tracked environment files = %q, want %q", files, want)
	}
}

func TestGoLintExecutesReleaseAssetHelper(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)
	check := func(source []byte) error {
		var workflow struct {
			Env  map[string]yaml.Node `yaml:"env"`
			Jobs map[string]struct {
				Name  string               `yaml:"name"`
				Env   map[string]yaml.Node `yaml:"env"`
				Steps []struct {
					ordinaryValidationStep `yaml:",inline"`
					Env                    map[string]yaml.Node `yaml:"env"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(source, &workflow); err != nil {
			return err
		}
		job := workflow.Jobs["lint"]
		if job.Name != goRequiredName("Lint", "'Lint'") {
			return fmt.Errorf("helper tests require the required Lint job")
		}
		for _, step := range job.Steps {
			if step.Name != "Test Go workflow trigger selection" {
				continue
			}
			if step.If != "" || (step.ContinueOnError.Kind != 0 &&
				(step.ContinueOnError.Tag != "!!bool" || step.ContinueOnError.Value != "false")) {
				return fmt.Errorf("helper test selection must run without conditional or tolerated failures")
			}
			var goflags *yaml.Node
			for _, env := range []map[string]yaml.Node{workflow.Env, job.Env, step.Env} {
				if value, present := env["GOFLAGS"]; present {
					goflags = &value
				}
			}
			if goflags != nil && (goflags.Kind != yaml.ScalarNode || goflags.Tag != "!!str" || goflags.Value != "") {
				return fmt.Errorf("effective declared GOFLAGS must be omitted or a literal empty string")
			}
			literal := strings.Fields(step.Run)
			if len(literal) < 4 || !slices.Equal(literal[:3], []string{"go", "test", "-count=1"}) {
				return fmt.Errorf("expected literal uncached Go test command")
			}
			packages := literal[3:]
			if len(packages) > 0 && packages[0] == "-v" {
				packages = packages[1:]
			}
			for _, arg := range packages {
				if !strings.HasPrefix(arg, "./") {
					return fmt.Errorf("expected only literal package arguments after -count=1, got %q", arg)
				}
				for _, char := range arg {
					if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-", char) {
						return fmt.Errorf("nonliteral package argument %q", arg)
					}
				}
			}
			scratch := t.TempDir()
			captured := filepath.Join(scratch, "arguments")
			capturedEnv := filepath.Join(scratch, "environment")
			probe := "#!/usr/bin/env bash\nset -euo pipefail\ntest ! -e \"$WAZA_HELPER_TEST_ARGUMENTS\"\nprintf '%s\\n' \"$@\" > \"$WAZA_HELPER_TEST_ARGUMENTS\"\nprintf 'GOFLAGS=%s\\n' \"$GOFLAGS\" > \"$WAZA_HELPER_TEST_ENVIRONMENT\"\n"
			if err := os.WriteFile(filepath.Join(scratch, "go"), []byte(probe), 0o700); err != nil {
				return err
			}
			cmd := exec.CommandContext(t.Context(), "bash", "-e", "-o", "pipefail", "-c", step.Run)
			cmd.Env = append(os.Environ(),
				"PATH="+scratch+string(os.PathListSeparator)+os.Getenv("PATH"),
				"WAZA_HELPER_TEST_ARGUMENTS="+captured,
				"WAZA_HELPER_TEST_ENVIRONMENT="+capturedEnv,
				"GOFLAGS=",
			)
			if output, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("execute actual Lint test-selection command: %w\n%s", err, output)
			}
			// This guards declarative workflow configuration, not ambient go env -w or runner tool state.
			envData, err := os.ReadFile(capturedEnv)
			if err != nil {
				return fmt.Errorf("record effective GOFLAGS: %w", err)
			}
			if string(envData) != "GOFLAGS=\n" {
				return fmt.Errorf("actual Go environment differs from the admitted empty GOFLAGS")
			}
			data, err := os.ReadFile(captured)
			if err != nil {
				return fmt.Errorf("Lint must invoke Go, not merely mention the package: %w", err)
			}
			args := strings.Split(strings.TrimSpace(string(data)), "\n")
			if !slices.Equal(args, literal[1:]) {
				return fmt.Errorf("actual Go arguments differ from literal unfiltered command: %q", args)
			}
			count := 0
			for _, arg := range args {
				if arg == "./.github/scripts/release-assets-helper" {
					count++
				}
			}
			if count != 1 {
				return fmt.Errorf("actual Lint Go invocation selects helper %d times; want exactly once", count)
			}
			return nil
		}
		return fmt.Errorf("required Lint helper test-selection step is missing")
	}
	if err := check(source); err != nil {
		t.Fatal(err)
	}
	if err := check([]byte(strings.Replace(string(source), "go test -count=1 -v", "go test -count=1", 1))); err != nil {
		t.Fatalf("helper selection must also admit an unfiltered nonverbose command: %v", err)
	}
	for _, tc := range []struct{ name, before, after string }{
		{"missing-package", " ./.github/scripts/release-assets-helper", ""},
		{"echo-only", "run: go test -count=1 -v ./.github/scripts", "run: echo go test -count=1 -v ./.github/scripts"},
		{"skipped-step", "- name: Test Go workflow trigger selection\n        id: workflow_controls\n        run:", "- name: Test Go workflow trigger selection\n        id: workflow_controls\n        if: false\n        run:"},
		{"run-value", "-count=1 -v ./.github/scripts", "-count=1 -v -run '^$' ./.github/scripts"},
		{"run-equals", "-count=1 -v ./.github/scripts", "-count=1 -v -run=^$ ./.github/scripts"},
		{"list-value", "-count=1 -v ./.github/scripts", "-count=1 -v -list '.' ./.github/scripts"},
		{"list-equals", "-count=1 -v ./.github/scripts", "-count=1 -v -list=. ./.github/scripts"},
		{"skip-value", "-count=1 -v ./.github/scripts", "-count=1 -v -skip '.' ./.github/scripts"},
		{"skip-equals", "-count=1 -v ./.github/scripts", "-count=1 -v -skip=. ./.github/scripts"},
		{"args-value", "-count=1 -v ./.github/scripts", "-count=1 -v -args -test.run '^$' ./.github/scripts"},
		{"args-equals", "-count=1 -v ./.github/scripts", "-count=1 -v -args=-test.run=^$ ./.github/scripts"},
		{"exec-value", "-count=1 -v ./.github/scripts", "-count=1 -v -exec echo ./.github/scripts"},
		{"exec-equals", "-count=1 -v ./.github/scripts", "-count=1 -v -exec=echo ./.github/scripts"},
		{"late-run", "./.github/scripts/release-assets-helper", "./.github/scripts/release-assets-helper -run=^$"},
		{"count-override", "-count=1 -v ./.github/scripts", "-count=1 -v -count=0 ./.github/scripts"},
		{"failure-mask", "./.github/scripts/release-assets-helper", "./.github/scripts/release-assets-helper || true"},
		{"pipeline-mask", "./.github/scripts/release-assets-helper", "./.github/scripts/release-assets-helper | true"},
		{"duplicate-helper", "./.github/scripts/release-assets-helper", "./.github/scripts/release-assets-helper ./.github/scripts/release-assets-helper"},
		{"workflow-goflags", "jobs:\n", "env:\n  GOFLAGS: '-run=^$'\njobs:\n"},
		{"job-goflags", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: '-list=.'\n"},
		{"step-goflags", "- name: Test Go workflow trigger selection\n", "- name: Test Go workflow trigger selection\n        env:\n          GOFLAGS: '-skip=.'\n"},
		{"dynamic-goflags", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: '${{ vars.GOFLAGS }}'\n"},
		{"null-goflags", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: null\n"},
		{"boolean-goflags", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: false\n"},
		{"numeric-goflags", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: 0\n"},
		{"sequence-goflags", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: []\n"},
		{"mapping-goflags", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: {}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := strings.Replace(string(source), tc.before, tc.after, 1)
			if mutated == string(source) || check([]byte(mutated)) == nil {
				t.Fatalf("actual helper selection mutation %q was not rejected", tc.name)
			}
		})
	}
	for _, tc := range []struct{ name, before, after string }{
		{"package-order", "./.github/scripts ./.github/scripts/publish-runner-reference-guard", "./.github/scripts/publish-runner-reference-guard ./.github/scripts"},
		{"additional-package", "-count=1 -v ./.github/scripts", "-count=1 -v ./internal/models ./.github/scripts"},
		{"workflow-empty-goflags", "jobs:\n", "env:\n  GOFLAGS: ''\njobs:\n"},
		{"job-empty-overrides-workflow", "  lint:\n", "  lint:\n    env:\n      GOFLAGS: ''\n"},
		{"step-empty-overrides-job", "- name: Test Go workflow trigger selection\n", "- name: Test Go workflow trigger selection\n        env:\n          GOFLAGS: ''\n"},
		{"step-empty-overrides-workflow", "- name: Test Go workflow trigger selection\n", "- name: Test Go workflow trigger selection\n        env:\n          GOFLAGS: ''\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := strings.Replace(string(source), tc.before, tc.after, 1)
			switch tc.name {
			case "job-empty-overrides-workflow":
				mutated = strings.Replace(mutated, "jobs:\n", "env:\n  GOFLAGS: '-run=^$'\njobs:\n", 1)
			case "step-empty-overrides-job":
				mutated = strings.Replace(mutated, "  lint:\n", "  lint:\n    env:\n      GOFLAGS: '-list=.'\n", 1)
			case "step-empty-overrides-workflow":
				mutated = strings.Replace(mutated, "jobs:\n", "env:\n  GOFLAGS: '${{ vars.GOFLAGS }}'\njobs:\n", 1)
			}
			if mutated == string(source) {
				t.Fatal("alternative-valid command was not changed")
			}
			if err := check([]byte(mutated)); err != nil {
				t.Fatalf("alternative-valid command rejected: %v", err)
			}
		})
	}
}

type workflowTriggers map[string]workflowTrigger

type workflowLiteral struct {
	Present bool
	Tag     string
	Value   string
}

type workflowInput struct {
	Type        string
	Default     workflowLiteral
	Required    workflowLiteral
	Description string
}

type workflowTrigger struct {
	Mapping bool
	Filters map[string][]string
	Inputs  map[string]workflowInput
	Other   map[string]yaml.Node
}

func (trigger *workflowTrigger) UnmarshalYAML(node *yaml.Node) error {
	if node.Tag == "!!null" {
		return nil
	}
	trigger.Mapping = true
	var fields map[string]yaml.Node
	if err := node.Decode(&fields); err != nil {
		return err
	}
	for key, value := range fields {
		switch key {
		case "inputs":
			if value.Kind != yaml.MappingNode {
				return fmt.Errorf("workflow inputs must be a mapping")
			}
			var definitions map[string]map[string]yaml.Node
			if err := value.Decode(&definitions); err != nil {
				return err
			}
			trigger.Inputs = make(map[string]workflowInput, len(definitions))
			for name, definition := range definitions {
				var input workflowInput
				for field, raw := range definition {
					if raw.Kind != yaml.ScalarNode {
						return fmt.Errorf("input %s: %s must be scalar", name, field)
					}
					switch field {
					case "type", "description":
						if raw.Tag != "!!str" {
							return fmt.Errorf("input %s: %s must be a string", name, field)
						}
						if field == "type" {
							input.Type = raw.Value
						} else {
							input.Description = raw.Value
						}
					case "default":
						input.Default = workflowLiteral{Present: true, Tag: raw.Tag, Value: raw.Value}
					case "required":
						if raw.Tag != "!!bool" {
							return fmt.Errorf("input %s: required must be boolean", name)
						}
						input.Required = workflowLiteral{Present: true, Tag: raw.Tag, Value: strings.ToLower(raw.Value)}
					default:
						return fmt.Errorf("input %s: unsupported field %s", name, field)
					}
				}
				defaultTag := map[string][]string{
					"boolean": {"!!bool"}, "string": {"!!str"}, "number": {"!!int", "!!float"},
				}[input.Type]
				if defaultTag == nil || (input.Default.Present && !slices.Contains(defaultTag, input.Default.Tag)) {
					return fmt.Errorf("input %s: invalid type or default", name)
				}
				if input.Default.Tag == "!!bool" {
					input.Default.Value = strings.ToLower(input.Default.Value)
				}
				trigger.Inputs[name] = input
			}
		case "branches", "branches-ignore", "paths", "paths-ignore", "types":
			var filter []string
			var entries []yaml.Node
			if err := value.Decode(&entries); err != nil {
				return err
			}
			if entries != nil {
				filter = make([]string, 0, len(entries))
			}
			for _, entry := range entries {
				if entry.Kind == yaml.AliasNode && entry.Alias != nil {
					entry = *entry.Alias
				}
				if entry.Kind != yaml.ScalarNode || entry.Tag != "!!str" {
					return fmt.Errorf("workflow %s entries must be strings", key)
				}
				filter = append(filter, entry.Value)
			}
			if trigger.Filters == nil {
				trigger.Filters = make(map[string][]string)
			}
			trigger.Filters[key] = filter
		default:
			if trigger.Other == nil {
				trigger.Other = make(map[string]yaml.Node)
			}
			trigger.Other[key] = value
		}
	}
	return nil
}

func checkOfflineAssertionOracleRuntime(source []byte) error {
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string            `yaml:"name"`
				Uses string            `yaml:"uses"`
				If   string            `yaml:"if"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	for _, name := range []string{"build-and-test", "build-and-test-windows"} {
		found := false
		for _, step := range workflow.Jobs[name].Steps {
			if strings.HasPrefix(step.Uses, "actions/setup-node@") {
				if step.If != "" || step.With["node-version"] != "22" {
					return fmt.Errorf("%s: offline TypeScript oracle requires unconditional Node 22 setup", name)
				}
				found = true
			}
			if step.Name == "Execute Tests" && !found {
				return fmt.Errorf("%s: tests precede offline oracle runtime setup", name)
			}
		}
		if !found {
			return fmt.Errorf("%s: missing offline oracle Node setup", name)
		}
	}
	return nil
}

func TestGoWorkflowsInstallOfflineAssertionOracleRuntimeOnEveryPlatform(t *testing.T) {
	for _, name := range []string{"go-ci.yml"} {
		t.Run(name, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("..", "workflows", name))
			if err != nil {
				t.Fatal(err)
			}
			if err := checkOfflineAssertionOracleRuntime(source); err != nil {
				t.Fatal(err)
			}
			for _, replacement := range []string{
				"      - name: Setup Node.js (web build and offline assertion oracle)\n        if: matrix.os == 'ubuntu-latest'",
				"      - name: Setup Node.js (web build and offline assertion oracle)\n        if: false",
			} {
				mutated := strings.Replace(string(source), "      - name: Setup Node.js (web build and offline assertion oracle)", replacement, 1)
				if mutated == string(source) || checkOfflineAssertionOracleRuntime([]byte(mutated)) == nil {
					t.Fatal("mutation failed to reject conditional/skipped Node setup")
				}
			}
			mutated := strings.Replace(string(source), "node-version: '22'", "node-version: '20'", 1)
			if mutated == string(source) || checkOfflineAssertionOracleRuntime([]byte(mutated)) == nil {
				t.Fatal("mutation failed to reject unsupported TypeScript runtime")
			}
		})
	}
}

type ordinaryValidationStep struct {
	Name            string    `yaml:"name"`
	If              string    `yaml:"if"`
	Run             string    `yaml:"run"`
	ContinueOnError yaml.Node `yaml:"continue-on-error"`
}

type ordinaryExecutionStep struct {
	ordinaryValidationStep `yaml:",inline"`
	Shell                  yaml.Node `yaml:"shell"`
}

type ordinaryRunDefaults struct {
	Run struct {
		Shell yaml.Node `yaml:"shell"`
	} `yaml:"run"`
}

func normalizeWorkflowLineEndings(source []byte) []byte {
	return []byte(strings.ReplaceAll(string(source), "\r\n", "\n"))
}

func ordinaryShellArguments(platform string, declarations ...yaml.Node) ([]string, error) {
	var effective yaml.Node
	for _, declaration := range declarations {
		if declaration.Kind != 0 {
			effective = declaration
		}
	}
	if effective.Kind == 0 {
		if platform == "Windows" {
			return nil, fmt.Errorf("Windows validation requires explicit Bash for this Bash-script contract; the implicit shell is PowerShell")
		}
		return []string{"-e"}, nil
	}
	if effective.Kind != yaml.ScalarNode || effective.Tag != "!!str" {
		return nil, fmt.Errorf("effective validation shell must be a literal supported Bash string")
	}
	switch effective.Value {
	case "bash", "bash --noprofile --norc -e -o pipefail {0}":
		return []string{"--noprofile", "--norc", "-e", "-o", "pipefail"}, nil
	case "bash -e {0}":
		return []string{"-e"}, nil
	case "bash -e -o pipefail {0}":
		return []string{"-e", "-o", "pipefail"}, nil
	default:
		return nil, fmt.Errorf("unsupported validation shell %q: require a canonical failure-propagating Bash shell", effective.Value)
	}
}

func ordinaryGoArguments(t *testing.T, command, platform string, packages, shellArguments []string) ([]string, error) {
	args, _, err := ordinaryGoProbe(t, command, platform, packages, shellArguments)
	return args, err
}

func ordinaryGoProbe(t *testing.T, command, platform string, packages, shellArguments []string, captureSource ...[]byte) ([]string, string, error) {
	t.Helper()
	scratch := t.TempDir()
	inventory := filepath.Join(scratch, "packages")
	arguments := filepath.Join(scratch, "arguments")
	discovery := filepath.Join(scratch, "discovery")
	listed := filepath.Join(scratch, "listed")
	scripts := filepath.Join(scratch, ".github", "scripts")
	copyCICaptureScripts(t, scripts)
	if len(captureSource) > 0 {
		if err := os.WriteFile(filepath.Join(scripts, "ci_go_test_capture.sh"), captureSource[0], 0o600); err != nil {
			return nil, "", err
		}
	}
	if err := os.WriteFile(inventory, []byte(strings.Join(packages, "\n")+"\n"), 0o600); err != nil {
		return nil, "", err
	}
	// Execute the workflow shell, but record Go invocations instead of rerunning tests.
	probe := `#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  version)
    test "$#" -eq 1
    echo 'go version go1.26.4 linux/amd64'
    ;;
  list)
    test "$#" -eq 2
    test "$2" = ./...
    test ! -e "$WAZA_PACKAGE_LISTED"
    : > "$WAZA_PACKAGE_LISTED"
    cat "$WAZA_PACKAGE_INVENTORY"
    ;;
  test)
    shift
    phase=execution
    for arg in "$@"; do
      if [ "$arg" = -list ]; then phase=discovery; fi
    done
    captured="$WAZA_TEST_ARGUMENTS"
    if [ "$phase" = discovery ]; then captured="$WAZA_DISCOVERY_ARGUMENTS"; fi
    test ! -e "$captured"
    printf '%s\n' "$@" > "$captured"
    while [ "$#" -gt 0 ] && [[ "$1" = -* ]]; do
      if [ "$1" = -list ]; then shift 2; else shift; fi
    done
    if [ "$*" = ./... ]; then
      selected=()
      while IFS= read -r package; do selected+=("$package"); done < "$WAZA_PACKAGE_INVENTORY"
    else
      selected=("$@")
    fi
    for package in "${selected[@]}"; do
      printf '{"Action":"start","Package":"%s"}\n' "$package"
      if [ "$phase" = discovery ]; then
        printf '{"Action":"output","Package":"%s","Output":"TestObserved\\n"}\n' "$package"
      else
        printf '{"Action":"run","Package":"%s","Test":"TestObserved"}\n' "$package"
        printf '{"Action":"pass","Package":"%s","Test":"TestObserved","Elapsed":1}\n' "$package"
      fi
      printf '{"Action":"pass","Package":"%s","Elapsed":2}\n' "$package"
    done
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(scratch, "go"), []byte(probe), 0o700); err != nil {
		return nil, "", err
	}
	script := filepath.Join(scratch, "selection script.sh")
	if err := os.WriteFile(script, []byte(command), 0o600); err != nil {
		return nil, "", fmt.Errorf("write test-selection script: %w", err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", append(slices.Clone(shellArguments), script)...)
	cmd.Dir = scratch
	cmd.Env = append(os.Environ(),
		"PATH="+scratch+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RUNNER_OS="+platform,
		"CI_EVIDENCE_COLD_REQUESTED=false",
		"WAZA_PACKAGE_INVENTORY="+inventory,
		"WAZA_TEST_ARGUMENTS="+arguments,
		"WAZA_DISCOVERY_ARGUMENTS="+discovery,
		"WAZA_PACKAGE_LISTED="+listed,
	)
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, "", fmt.Errorf("%s: executing workflow test-selection probe: %w\n%s", platform, err, output)
	}
	captured, err := os.ReadFile(arguments)
	if err != nil {
		return nil, "", fmt.Errorf("%s: workflow must execute Go tests: %w", platform, err)
	}
	return strings.Split(strings.TrimSuffix(string(captured), "\n"), "\n"), scratch, nil
}

func checkOrdinaryTestSelection(t *testing.T, command, platform string, packages []string, sharded bool, shellArguments []string, captureSource ...[]byte) error {
	t.Helper()
	args, scratch, err := ordinaryGoProbe(t, command, platform, packages, shellArguments, captureSource...)
	if err != nil {
		return err
	}
	requiredFlags := []string{"-count=1", "-json", "-v=test2json", "-race", "-timeout=30m", "-coverprofile=coverage.txt", "-covermode=atomic"}
	if sharded {
		requiredFlags = append(requiredFlags, "-p=4")
	}
	var flags, selected []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			flags = append(flags, arg)
		} else if arg == "./..." {
			selected = append(selected, packages...)
		} else {
			selected = append(selected, arg)
		}
	}
	slices.Sort(flags)
	slices.Sort(requiredFlags)
	if !slices.Equal(flags, requiredFlags) {
		return fmt.Errorf("%s: Go test flags = %q; want %q without narrowing selectors", platform, flags, requiredFlags)
	}
	expected := slices.Clone(packages)
	if sharded {
		expected = slices.DeleteFunc(expected, func(name string) bool {
			return name == "github.com/microsoft/waza/internal/controlledcomparison"
		})
	}
	slices.Sort(selected)
	slices.Sort(expected)
	if !slices.Equal(selected, expected) {
		return fmt.Errorf("%s: Go test packages = %q; want exhaustive ordinary inventory %q", platform, selected, expected)
	}
	discovered, err := os.ReadFile(filepath.Join(scratch, "discovery"))
	if err != nil {
		return fmt.Errorf("%s: missing separate discovery invocation: %w", platform, err)
	}
	discoveryArgs := strings.Split(strings.TrimSuffix(string(discovered), "\n"), "\n")
	prefix := []string{"-race", "-covermode=atomic", "-json", "-list", "."}
	if sharded {
		prefix = append([]string{"-p=4"}, prefix...)
	}
	if len(discoveryArgs) < len(prefix) || !slices.Equal(discoveryArgs[:len(prefix)], prefix) {
		return fmt.Errorf("%s: discovery flags = %q; want nonexecuting %q", platform, discoveryArgs, prefix)
	}
	discoveryPackages := discoveryArgs[len(prefix):]
	if slices.Equal(discoveryPackages, []string{"./..."}) {
		discoveryPackages = slices.Clone(packages)
	}
	slices.Sort(discoveryPackages)
	if !slices.Equal(discoveryPackages, expected) {
		return fmt.Errorf("%s: discovery packages = %q; want %q", platform, discoveryPackages, expected)
	}
	_, listErr := os.Stat(filepath.Join(scratch, "listed"))
	if sharded && listErr != nil {
		return fmt.Errorf("%s: remaining selection must use authoritative go list ./...: %w", platform, listErr)
	}
	if !sharded && !os.IsNotExist(listErr) {
		return fmt.Errorf("%s: full execution must preserve root ./... without separate package selection", platform)
	}
	reportData, err := os.ReadFile(filepath.Join(scratch, "coverage.txt.evidence.json"))
	if err != nil {
		return err
	}
	var report struct {
		Complete      bool
		DiscoveryExit *int `json:"discovery_exit"`
		ExecutionExit *int `json:"execution_exit"`
	}
	if err := json.Unmarshal(reportData, &report); err != nil {
		return err
	}
	if !report.Complete || report.DiscoveryExit == nil || *report.DiscoveryExit != 0 || report.ExecutionExit == nil || *report.ExecutionExit != 0 {
		return fmt.Errorf("%s: workflow capture must finalize actual discovery and execution evidence", platform)
	}
	return nil
}

func checkOrdinaryRuntimeMarker(t *testing.T, command string, shellArguments []string) error {
	t.Helper()
	guard := filepath.Join(t.TempDir(), "offline runtime")
	script := guard + ".sh"
	if err := os.WriteFile(script, []byte(command), 0o600); err != nil {
		return fmt.Errorf("write runtime-marker script: %w", err)
	}
	for _, present := range []bool{false, true} {
		if present {
			if err := os.WriteFile(guard+".invoked", nil, 0o600); err != nil {
				return err
			}
		}
		cmd := exec.CommandContext(t.Context(), "bash", append(slices.Clone(shellArguments), script)...)
		cmd.Env = append(os.Environ(), "COPILOT_CLI_PATH="+filepath.ToSlash(guard))
		output, err := cmd.CombinedOutput()
		status := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				return fmt.Errorf("execute runtime marker check: %w", err)
			}
			status = exit.ExitCode()
		}
		expected := 0
		if present {
			expected = 1
		}
		if status != expected {
			return fmt.Errorf("runtime marker present=%t: exit %d; want %d\n%s", present, status, expected, output)
		}
	}
	return nil
}

// duplicatesShardedExecution reports broad Go execution in a go-ci build job:
// the capture caller, the old step, or any whole-module `go test ./...`.
func duplicatesShardedExecution(steps []ordinaryExecutionStep) bool {
	return slices.ContainsFunc(steps, func(step ordinaryExecutionStep) bool {
		return step.Name == "Execute Tests" || strings.Contains(step.Run, "ci_go_test_capture.sh") ||
			(strings.Contains(step.Run, "go test") && strings.Contains(step.Run, " ./..."))
	})
}
func checkOrdinaryOfflineValidation(t *testing.T, source []byte, workflowName string, packages []string) error {
	t.Helper()
	var workflow struct {
		Defaults ordinaryRunDefaults `yaml:"defaults"`
		Jobs     map[string]struct {
			Defaults ordinaryRunDefaults     `yaml:"defaults"`
			Steps    []ordinaryExecutionStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	jobs := []string{"validate"}
	if workflowName == "go-ci.yml" {
		jobs = []string{"build-and-test", "build-and-test-windows", "affected-tests"}
	}
	for _, jobName := range jobs {
		job := workflow.Jobs[jobName]
		steps := job.Steps
		platform := "Linux"
		if jobName == "build-and-test-windows" {
			platform = "Windows"
		}
		positions := make(map[string]int, len(steps))
		commands := make(map[string]string, len(steps))
		conditions := make(map[string]string, len(steps))
		shells := make(map[string][]string, len(steps))
		for i, step := range steps {
			positions[step.Name] = i
			commands[step.Name] = step.Run
			conditions[step.Name] = step.If
		}
		const (
			guardStep       = "Install and prove rejecting runtime guard"
			inventoryStep   = "Verify uncached compatibility inventory"
			executeStep     = "Execute Tests"
			rejectStep      = "Reject tolerated runtime launches"
			integrationStep = "Integration Test"
		)
		if jobName == "affected-tests" {
			if err := checkAffectedTestsOfflineValidation(t, steps, job.Defaults.Run.Shell, workflow.Defaults.Run.Shell); err != nil {
				return fmt.Errorf("%s: %w", jobName, err)
			}
			continue
		}
		required := []string{guardStep, inventoryStep, executeStep, rejectStep, integrationStep}
		if workflowName == "go-ci.yml" {
			// Broad Go execution moved to the native, remaining and Windows shard
			// workflows, whose own contracts verify selection and offline guards.
			required = []string{guardStep, inventoryStep, rejectStep, integrationStep}
			if duplicatesShardedExecution(steps) {
				return fmt.Errorf("%s: build jobs must not duplicate sharded Go test execution", jobName)
			}
		}
		for _, name := range required {
			if _, ok := positions[name]; !ok {
				return fmt.Errorf("%s: missing %s", jobName, name)
			}
			if ordinaryToleratesFailure(steps[positions[name]].ContinueOnError) {
				return fmt.Errorf("%s: %s must not tolerate failure", jobName, name)
			}
			expectedCondition := ordinaryExpectedCondition(workflowName, name)
			if conditions[name] != expectedCondition {
				return fmt.Errorf("%s: %s condition = %q; want %q", jobName, name, conditions[name], expectedCondition)
			}
			if platform == "Windows" && name == inventoryStep {
				continue
			}
			shellArguments, err := ordinaryShellArguments(platform, workflow.Defaults.Run.Shell, job.Defaults.Run.Shell, steps[positions[name]].Shell)
			if err != nil {
				return fmt.Errorf("%s: %s: %w", jobName, name, err)
			}
			shells[name] = shellArguments
		}
		for i := 1; i < len(required); i++ {
			if positions[required[i-1]] >= positions[required[i]] {
				return fmt.Errorf("%s: %s must precede %s", jobName, required[i-1], required[i])
			}
		}
		if commands[guardStep] != `bash .github/scripts/go_offline_env.sh >> "$GITHUB_ENV"` {
			return fmt.Errorf("%s: rejecting runtime guard must use the proven installer", jobName)
		}
		if commands[inventoryStep] != "make test-compat-inventory" {
			return fmt.Errorf("%s: compatibility inventory must use the canonical Make target", jobName)
		}
		if workflowName != "go-ci.yml" {
			testCommand := commands[executeStep]
			if !strings.Contains(testCommand, "bash .github/scripts/ci_go_test_capture.sh ") {
				return fmt.Errorf("%s: broad Go tests must use the verified uncached capture caller", jobName)
			}
			if err := checkOrdinaryTestSelection(t, testCommand, platform, packages, false, shells[executeStep]); err != nil {
				return fmt.Errorf("%s: %w", jobName, err)
			}
		}
		if !strings.Contains(commands[rejectStep], `"$COPILOT_CLI_PATH.invoked"`) {
			return fmt.Errorf("%s: tolerated runtime launches must fail validation", jobName)
		}
		if err := checkOrdinaryRuntimeMarker(t, commands[rejectStep], shells[rejectStep]); err != nil {
			return fmt.Errorf("%s: %w", jobName, err)
		}
		integration := commands[integrationStep]
		if !strings.Contains(integration, "bash .github/scripts/release_integration_test.sh") {
			return fmt.Errorf("%s: integration must use the production artifact gate", jobName)
		}
		if conditions[integrationStep] != "" {
			return fmt.Errorf("%s: integration must execute on every job platform", jobName)
		}
		if workflowName == "go-ci.yml" {
			if conditions[inventoryStep] != "matrix.os == 'ubuntu-latest'" {
				return fmt.Errorf("%s: compatibility inventory should execute once without duplicating Windows", jobName)
			}
			if !strings.Contains(integration, `if [ "$RUNNER_OS" = Windows ]`) ||
				!strings.Contains(integration, "BINARY_NAME=waza.exe") {
				return fmt.Errorf("%s: Windows integration must invoke the native executable", jobName)
			}
		} else if conditions[inventoryStep] != "" {
			return fmt.Errorf("%s: preview compatibility inventory must execute", jobName)
		}
	}
	return nil
}

func ordinaryExpectedCondition(workflowName, stepName string) string {
	if workflowName == "go-ci.yml" && stepName == "Verify uncached compatibility inventory" {
		return "matrix.os == 'ubuntu-latest'"
	}
	return ""
}

// checkAffectedTestsOfflineValidation requires the fast tier's affected-package
// tests to install the rejecting runtime guard first and fail on any launch.
func checkAffectedTestsOfflineValidation(t *testing.T, steps []ordinaryExecutionStep, jobShell, workflowShell yaml.Node) error {
	t.Helper()
	previous := -1
	for _, required := range []struct {
		name string
		run  []string
	}{
		{"Install and prove rejecting runtime guard", []string{`bash .github/scripts/go_offline_env.sh >> "$GITHUB_ENV"`}},
		{"Select affected packages", []string{".github/scripts/go_affected_packages.py"}},
		{"Test affected packages", []string{`mapfile -t packages < "$RUNNER_TEMP/affected/packages.txt"`, `go test -count=1 `, `"${packages[@]}"`}},
		{"Reject tolerated runtime launches", []string{`"$COPILOT_CLI_PATH.invoked"`}},
	} {
		position := slices.IndexFunc(steps, func(step ordinaryExecutionStep) bool { return step.Name == required.name })
		if position <= previous {
			return fmt.Errorf("%s must follow every preceding guarded step", required.name)
		}
		previous = position
		step := steps[position]
		if step.If != "" || ordinaryToleratesFailure(step.ContinueOnError) {
			return fmt.Errorf("%s must be unconditional and must not tolerate failure", required.name)
		}
		shell, err := ordinaryShellArguments("Windows", workflowShell, jobShell, step.Shell)
		if err != nil {
			return fmt.Errorf("%s: %w", required.name, err)
		}
		if required.name == "Reject tolerated runtime launches" {
			if err := checkOrdinaryRuntimeMarker(t, step.Run, shell); err != nil {
				return fmt.Errorf("%s: %w", required.name, err)
			}
		}
		for _, fragment := range required.run {
			if !strings.Contains(step.Run, fragment) {
				return fmt.Errorf("%s must run %s", required.name, fragment)
			}
		}
	}
	return nil
}

func TestAffectedOfflineValidationControls(t *testing.T) {
	var steps []ordinaryExecutionStep
	if err := yaml.Unmarshal([]byte(`
- name: Install and prove rejecting runtime guard
  run: bash .github/scripts/go_offline_env.sh >> "$GITHUB_ENV"
- name: Select affected packages
  run: .github/scripts/go_affected_packages.py
- name: Test affected packages
  run: |
    mapfile -t packages < "$RUNNER_TEMP/affected/packages.txt"
    go test -count=1 "${packages[@]}"
- name: Reject tolerated runtime launches
  run: if [ -e "$COPILOT_CLI_PATH.invoked" ]; then exit 1; fi
`), &steps); err != nil {
		t.Fatal(err)
	}
	bash := yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "bash"}
	if err := checkAffectedTestsOfflineValidation(t, steps, bash, yaml.Node{}); err != nil {
		t.Fatal(err)
	}
	weakened := slices.Clone(steps)
	weakened[3].Run = strings.Replace(weakened[3].Run, "exit 1", ":", 1)
	if checkAffectedTestsOfflineValidation(t, weakened, bash, yaml.Node{}) == nil {
		t.Fatal("accepted a runtime marker check that succeeds on invocation")
	}
	if checkAffectedTestsOfflineValidation(t, steps, yaml.Node{}, yaml.Node{}) == nil {
		t.Fatal("accepted the implicit Windows shell")
	}
}

func checkGoJobConditions(jobs []string, condition func(string) string, expected, skipped string) error {
	for _, job := range jobs {
		if condition(job) != expected {
			return fmt.Errorf("%s must skip only %s", job, skipped)
		}
	}
	return nil
}

func TestGoJobConditionControls(t *testing.T) {
	conditions := map[string]string{"first": "expected", "second": "expected"}
	lookup := func(job string) string { return conditions[job] }
	if err := checkGoJobConditions([]string{"first", "second"}, lookup, "expected", "the inactive tier"); err != nil {
		t.Fatal(err)
	}
	conditions["second"] = "wrong"
	if checkGoJobConditions([]string{"first", "second"}, lookup, "expected", "the inactive tier") == nil {
		t.Fatal("accepted an unexpected job condition")
	}
}

// ordinarySelectedSteps lists the guarded steps each ordinary workflow must
// retain; go-ci build jobs leave broad test execution to the shard workflows.
func ordinarySelectedSteps(workflowName string) []string {
	steps := []string{
		"Install and prove rejecting runtime guard", "Verify uncached compatibility inventory",
		"Execute Tests", "Reject tolerated runtime launches", "Integration Test",
	}
	if workflowName == "go-ci.yml" {
		return slices.DeleteFunc(steps, func(step string) bool { return step == "Execute Tests" })
	}
	return steps
}
func checkAffectedOfflineMutations(t *testing.T, source []byte, name string, packages []string) {
	t.Helper()
	if name != "go-ci.yml" {
		return
	}
	for _, mutation := range [][2]string{
		{"        shell: bash\n", ""},
		{`mapfile -t packages < "$RUNNER_TEMP/affected/packages.txt"`, `mapfile -t packages < <(cat "$RUNNER_TEMP/affected/packages.txt")`},
		{"echo \"Affected Go tests attempted to launch the Copilot runtime.\" >&2\n            exit 1", "echo \"Affected Go tests attempted to launch the Copilot runtime.\" >&2\n            :"},
	} {
		mutated := mutateGoJob(t, string(source), "affected-tests", "fast-gate", mutation[0], mutation[1])
		if checkOrdinaryOfflineValidation(t, []byte(mutated), name, packages) == nil {
			t.Fatalf("unsafe affected-job mutation admitted: %q", mutation[0])
		}
	}
}

func TestOrdinaryWorkflowsUseFailClosedOfflineValidation(t *testing.T) {
	list := exec.Command("go", "list", "./...")
	list.Dir = filepath.Join("..", "..")
	output, err := list.Output()
	if err != nil {
		t.Fatalf("discover ordinary package inventory: %v", err)
	}
	packages := strings.Fields(string(output))
	if !slices.Contains(packages, "github.com/microsoft/waza/cmd/waza") ||
		!slices.Contains(packages, "github.com/microsoft/waza/internal/controlledcomparison") {
		t.Fatalf("package discovery omitted required CLI/native packages: %v", packages)
	}
	for _, name := range []string{"go-ci.yml", "squad-preview.yml"} {
		t.Run(name, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("..", "workflows", name))
			if err != nil {
				t.Fatal(err)
			}
			source = normalizeWorkflowLineEndings(source)
			if err := checkOrdinaryOfflineValidation(t, source, name, packages); err != nil {
				t.Fatal(err)
			}
			checkAffectedOfflineMutations(t, source, name, packages)
			selectedSteps := ordinarySelectedSteps(name)

			for _, step := range selectedSteps {
				anchor := "      - name: " + step + "\n"
				mutated := strings.Replace(string(source), anchor, anchor+"        shell: bash -c true {0}\n", 1)
				if mutated == string(source) {
					t.Fatalf("selected-step shell mutation did not change %s", step)
				}
				if err := checkOrdinaryOfflineValidation(t, []byte(mutated), name, packages); err == nil {
					t.Fatalf("%s shell bypass was admitted", step)
				}
			}
			for _, step := range selectedSteps {
				anchor := "      - name: " + step + "\n"
				if !strings.Contains(string(source), anchor) {
					t.Fatalf("required step mutation anchor missing: %s", step)
				}
				for offset := 0; ; {
					position := strings.Index(string(source)[offset:], anchor)
					if position < 0 {
						break
					}
					offset += position + len(anchor)
					for _, value := range []string{"false", "FALSE", "true", "null", "''", "\"false\"", "[]", "{}", "${{ always() }}"} {
						mutated := string(source[:offset]) + "        continue-on-error: " + value + "\n" + string(source[offset:])
						err := checkOrdinaryOfflineValidation(t, []byte(mutated), name, packages)
						if (err == nil) != strings.EqualFold(value, "false") {
							t.Fatalf("%s at offset %d: continue-on-error=%s: validation error = %v", step, offset, value, err)
						}
					}
				}
			}
			mutations := [][2]string{
				{`bash .github/scripts/go_offline_env.sh >> "$GITHUB_ENV"`, ":"},
				{"make test-compat-inventory", ":"},
				{`"$COPILOT_CLI_PATH.invoked"`, `"$COPILOT_CLI_PATH.unchecked"`},
				{"bash .github/scripts/release_integration_test.sh", "./waza run"},
			}
			if name != "go-ci.yml" {
				mutations = append(mutations,
					[2]string{"bash .github/scripts/ci_go_test_capture.sh", ":"},
					[2]string{"      - name: Execute Tests\n", "      - name: Execute Tests\n        if: false\n"},
					[2]string{"ci_go_test_capture.sh all coverage.txt", "ci_go_test_capture.sh all unexpected.txt"},
				)
			} else {
				mutations = append(mutations,
					[2]string{"      - name: Integration Test\n        id: integration\n        run:", "      - name: Execute Tests\n        run: bash .github/scripts/ci_go_test_capture.sh all coverage.txt\n      - name: Integration Test\n        id: integration\n        run:"},
					[2]string{"      - name: Integration Test\n        id: integration\n        run:", "      - name: Run everything\n        run: go test -race -count=1 ./...\n      - name: Integration Test\n        id: integration\n        run:"},
					[2]string{"      - name: Integration Test\n        id: integration\n        run:", "      - name: Integration Test\n        id: integration\n        if: matrix.os == 'ubuntu-latest'\n        run:"},
					[2]string{"BINARY_NAME=waza.exe", "BINARY_NAME=waza"},
				)
			}
			mutations = append(mutations,
				[2]string{`if [ -e "$COPILOT_CLI_PATH.invoked" ]; then`, "if true; then"},
			)
			message := "Preview Go tests attempted to launch the Copilot runtime."
			if name == "go-ci.yml" {
				message = "Ordinary Go tests attempted to launch the Copilot runtime."
			}
			mutations = append(mutations, [2]string{
				`echo "` + message + "\" >&2\n            exit 1",
				`echo "` + message + "\" >&2\n            :",
			})
			for _, mutation := range mutations {
				mutated := strings.Replace(string(source), mutation[0], mutation[1], 1)
				if mutated == string(source) {
					t.Fatalf("mutation did not change workflow: %s", mutation[0])
				}
				if err := checkOrdinaryOfflineValidation(t, []byte(mutated), name, packages); err == nil {
					t.Fatalf("mutation was accepted: %s", mutation[0])
				}
			}
		})
	}
}

func TestOrdinaryCICaptureRejectsWeakenedDiscoveryExecutionAndInventory(t *testing.T) {
	packages := []string{
		"github.com/microsoft/waza/cmd/waza",
		"github.com/microsoft/waza/internal/controlledcomparison",
		"github.com/microsoft/waza/internal/models",
	}
	source, err := os.ReadFile("ci_go_test_capture.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, mutation := range [][2]string{
		{"-v=test2json", "-v"},
		{"-count=1 -json", "-json"},
		{"-count=1 -json", "-count=2 -json"},
		{"-count=1 -json", "-count=1"},
		{"-count=1 -json", "-count=1 -run '^$' -json"},
		{"-count=1 -json", "-count=1 -skip '.' -json"},
		{"-count=1 -json", "-count=1 -list '.' -json"},
		{"-race -covermode=atomic -json -list .", "-json -list ."},
		{"go list ./...", "go list ./internal/models"},
		{"github.com/microsoft/waza/internal/controlledcomparison", "github.com/microsoft/waza/cmd/waza"},
		{`"${selected[@]}"`, "./internal/models"},
	} {
		t.Run(mutation[0], func(t *testing.T) {
			changed := strings.Replace(string(source), mutation[0], mutation[1], 1)
			if changed == string(source) {
				t.Fatalf("capture mutation did not change source: %s", mutation[0])
			}
			command := "bash .github/scripts/ci_go_test_capture.sh remaining coverage.txt"
			if err := checkOrdinaryTestSelection(t, command, "Linux", packages, true, []string{"-e"}, []byte(changed)); err == nil {
				t.Fatalf("weakened capture mutation admitted: %s", mutation[0])
			}
		})
	}
}

func TestOrdinaryShellOverridesAndDisabledPaths(t *testing.T) {
	packages := []string{"github.com/microsoft/waza/cmd/waza", "github.com/microsoft/waza/internal/controlledcomparison"}
	for _, name := range []string{"go-ci.yml", "squad-preview.yml"} {
		t.Run(name, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("..", "workflows", name))
			if err != nil {
				t.Fatal(err)
			}
			source = normalizeWorkflowLineEndings(source)
			rootUnsafe := strings.Replace(string(source), "permissions:\n",
				"defaults:\n  run:\n    shell: bash -c true {0}\n\npermissions:\n", 1)
			if rootUnsafe == string(source) {
				t.Fatal("workflow-default mutation did not change actual source")
			}
			err = checkOrdinaryOfflineValidation(t, []byte(rootUnsafe), name, packages)
			if (err == nil) != (name == "go-ci.yml") {
				t.Fatalf("explicit Go job Bash must override root shell; implicit preview must not: %v", err)
			}
			var document map[string]yaml.Node
			if err := yaml.Unmarshal(source, &document); err != nil {
				t.Fatal(err)
			}
			var jobs map[string]yaml.Node
			jobsNode := document["jobs"]
			if err := jobsNode.Decode(&jobs); err != nil {
				t.Fatal(err)
			}
			jobName := "validate"
			if name == "go-ci.yml" {
				jobName = "build-and-test-windows"
			}
			var job map[string]yaml.Node
			jobNode := jobs[jobName]
			if err := jobNode.Decode(&job); err != nil {
				t.Fatal(err)
			}
			var steps []yaml.Node
			stepNode := job["steps"]
			if err := stepNode.Decode(&steps); err != nil {
				t.Fatal(err)
			}
			selected := 0
			for i := range steps {
				var step ordinaryValidationStep
				if err := steps[i].Decode(&step); err != nil {
					t.Fatal(err)
				}
				if step.Name != "Verify uncached compatibility inventory" {
					continue
				}
				selected++
				steps[i].Content = append(steps[i].Content,
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "shell"},
					&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "pwsh"})
			}
			if selected != 1 {
				t.Fatalf("actual inventory-step count=%d; want one", selected)
			}
			sequence := yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
			for i := range steps {
				sequence.Content = append(sequence.Content, &steps[i])
			}
			job["steps"] = sequence
			if err := jobNode.Encode(job); err != nil {
				t.Fatal(err)
			}
			jobs[jobName] = jobNode
			jobsNode = document["jobs"]
			if err := jobsNode.Encode(jobs); err != nil {
				t.Fatal(err)
			}
			document["jobs"] = jobsNode
			mutated, err := yaml.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			if string(mutated) == string(source) {
				t.Fatal("inventory shell control did not change actual source")
			}
			err = checkOrdinaryOfflineValidation(t, mutated, name, packages)
			if (err == nil) != (name == "go-ci.yml") {
				t.Fatalf("disabled Windows inventory must stay outside Bash policy; selected preview inventory must reject: %v", err)
			}
		})
	}
}

func readTriggers(source []byte) (workflowTriggers, error) {
	var workflow struct {
		On workflowTriggers `yaml:"on"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return nil, err
	}
	return workflow.On, nil
}

func checkTriggers(source []byte, want workflowTriggers) error {
	got, err := readTriggers(source)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(got, want) {
		return fmt.Errorf("workflow triggers = %#v; want %#v", got, want)
	}
	return nil
}

// Evaluate only the literal expressions admitted by checkCanonicalGoWorkflow,
// rather than approximating arbitrary GitHub Actions expression semantics.
// goValidationIf is the only admitted condition for always-required Go
// validation jobs: pushes, new commits, and base retargets validate, while
// metadata-only PR edits skip.
const goValidationIf = "(github.event.action != 'edited' || github.event.changes.base != null)"

// goNotCancelled lets gates run after a dependency fails but not after the run is superseded.
const goNotCancelled = "!cancelled()" //nolint:misspell // GitHub's exact status function.

const goLintAggregateIf = "${{ " + goNotCancelled + " && " + goValidationIf + " }}"

// goMetadataIf selects only body and title edits, which re-report validation.
const goMetadataIf = "github.event_name == 'pull_request' && github.event.action == 'edited' && github.event.changes.base == null"

const goFastTier = "(github.event_name == 'pull_request' && !contains(github.event.pull_request.labels.*.name, 'ci:full-suite'))"

// goCompletenessEvent selects the events that produce completeness evidence:
// pull requests and merge-queue groups, which always run the full tier.
const goCompletenessEvent = "(github.event_name == 'pull_request' || github.event_name == 'merge_group')"

// goCarryName re-reports a fast-tier source only under suffixed names.
const goCarryName = "${{ needs.metadata-validation-wait.outputs.tier == 'fast' && matrix.check != 'Lint' && format('{0} (fast)', matrix.check) || matrix.check }}"

// goFullSuiteIf runs the sharded suite everywhere except fast-tier PR runs.
const goFullSuiteIf = goValidationIf + " && !" + goFastTier

// goRequiredChecks are the main ruleset's GitHub Actions required checks.
var goRequiredChecks = []string{"Lint", "ubuntu-latest", "windows-latest", "completeness / PR completeness"}

const goValidationScope = "${{ github.event_name == 'pull_request' && " + goValidationIf + " && github.ref || github.run_id }}"

const goValidationCancel = "${{ github.event_name == 'pull_request' && " + goValidationIf + " }}"

// goRequiredName matches the declared conditional name, not the observed name
// of a skipped job; GitHub records the unevaluated expression for metadata edits.
func goRequiredName(check, value string) string {
	return "${{ github.event.action == 'edited' && github.event.changes.base == null && 'PR metadata (" + check + " not selected)' || " + value + " }}"
}

func goConcurrencyGroup(group, workflow, event, ref, runID string, metadata bool) string {
	scope := runID
	if event == "pull_request" && !metadata {
		scope = ref
	}
	return strings.NewReplacer(
		"${{ github.workflow }}", workflow,
		"${{ github.event_name }}", event,
		goValidationScope, scope,
	).Replace(group)
}

func TestGoWorkflowConcurrency(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkCanonicalGoWorkflow(source); err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Name        string `yaml:"name"`
		Concurrency struct {
			Group  string `yaml:"group"`
			Cancel string `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	if workflow.Name != "Go Build and Test" {
		t.Fatalf("unexpected workflow identity %q", workflow.Name)
	}
	if workflow.Concurrency.Cancel != goValidationCancel {
		t.Fatalf("cancel-in-progress = %q; only PR validation runs may cancel", workflow.Concurrency.Cancel)
	}
	runs := []struct {
		name, workflow, event, ref, runID, wantGroup string
		metadata                                     bool
		supersedes                                   string
	}{
		{"PR old commit", workflow.Name, "pull_request", "refs/pull/829/merge", "100", "Go Build and Test-pull_request-refs/pull/829/merge", false, "829"},
		{"PR new commit", workflow.Name, "pull_request", "refs/pull/829/merge", "101", "Go Build and Test-pull_request-refs/pull/829/merge", false, "829"},
		{"different PR", workflow.Name, "pull_request", "refs/pull/830/merge", "102", "Go Build and Test-pull_request-refs/pull/830/merge", false, ""},
		{"other PR workflow", "Web CI", "pull_request", "refs/pull/829/merge", "103", "Web CI-pull_request-refs/pull/829/merge", false, ""},
		{"push old run", workflow.Name, "push", "refs/heads/main", "104", "Go Build and Test-push-104", false, ""},
		{"push same commit again", workflow.Name, "push", "refs/heads/main", "105", "Go Build and Test-push-105", false, ""},
		{"push same ref as PR", workflow.Name, "push", "refs/pull/829/merge", "106", "Go Build and Test-push-106", false, ""},
		{"release publication", "Release", "push", "refs/heads/main", "107", "Release-push-107", false, ""},
		{"manual publication", "Publish Runner Reference Image", "workflow_dispatch", "refs/heads/main", "108", "Publish Runner Reference Image-workflow_dispatch-108", false, ""},
		{"PR base retarget", workflow.Name, "pull_request", "refs/pull/829/merge", "109", "Go Build and Test-pull_request-refs/pull/829/merge", false, "829"},
		{"PR body edit", workflow.Name, "pull_request", "refs/pull/829/merge", "110", "Go Build and Test-pull_request-110", true, ""},
		{"PR title edit", workflow.Name, "pull_request", "refs/pull/829/merge", "111", "Go Build and Test-pull_request-111", true, ""},
		{"merge group", workflow.Name, "merge_group", "refs/heads/gh-readonly-queue/main/pr-829-" + strings.Repeat("a", 40), "112", "Go Build and Test-merge_group-112", false, ""},
		{"next merge group", workflow.Name, "merge_group", "refs/heads/gh-readonly-queue/main/pr-830-" + strings.Repeat("b", 40), "113", "Go Build and Test-merge_group-113", false, ""},
	}
	for i, older := range runs {
		t.Run(older.name, func(t *testing.T) {
			group := goConcurrencyGroup(workflow.Concurrency.Group, older.workflow, older.event, older.ref, older.runID, older.metadata)
			if group != older.wantGroup {
				t.Fatalf("group = %q; want %q", group, older.wantGroup)
			}
			for j, newer := range runs {
				if i == j {
					continue
				}
				incomingGroup := goConcurrencyGroup(workflow.Concurrency.Group, newer.workflow, newer.event, newer.ref, newer.runID, newer.metadata)
				cancel := newer.event == "pull_request" && !newer.metadata
				wantCancel := older.supersedes != "" && older.supersedes == newer.supersedes
				if got := cancel && group == incomingGroup; got != wantCancel {
					t.Errorf("%s supersedes %s = %v; want %v", newer.name, older.name, got, wantCancel)
				}
			}
		})
	}
}

// Selection is deliberately limited to the exact, literal branch/type filters
// admitted by checkTriggers, not a general GitHub Actions glob interpreter.
func selects(triggers workflowTriggers, event, branch, action string) bool {
	trigger, ok := triggers[event]
	if !ok {
		return false
	}
	if branches, ok := trigger.Filters["branches"]; ok && !slices.Contains(branches, branch) {
		return false
	}
	if event == "pull_request" {
		types, ok := trigger.Filters["types"]
		if !ok {
			types = []string{"opened", "synchronize", "reopened"}
		}
		return slices.Contains(types, action)
	}
	if event == "merge_group" {
		return slices.Equal(trigger.Filters["types"], []string{"checks_requested"}) && action == "checks_requested"
	}
	return event == "push" || event == "workflow_dispatch"
}

// checkWindowsGate requires the windows-latest check to inspect the support
// job and every Windows shard and to verify exhaustive Windows selection.
func checkWindowsGate(source []byte) error {
	var workflow struct {
		Jobs map[string]struct {
			Name  string   `yaml:"name"`
			Needs []string `yaml:"needs"`
			If    string   `yaml:"if"`
			Uses  string   `yaml:"uses"`
			Steps []struct {
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	if workflow.Jobs["windows-test-shards"].Uses != "./.github/workflows/go-windows-shards.yml" {
		return fmt.Errorf("required Windows test shards must be retained")
	}
	windowsGate := workflow.Jobs["windows-gate"]
	if windowsGate.Name != goRequiredName("windows-latest", goFastTier+" && 'windows-latest (full suite at merge-lane admission)' || 'windows-latest'") ||
		windowsGate.If != "${{ "+goNotCancelled+" && "+goFullSuiteIf+" }}" ||
		!reflect.DeepEqual(windowsGate.Needs, []string{"build-and-test-windows", "windows-test-shards"}) {
		return fmt.Errorf("required Windows gate must inspect support checks and every Windows shard even after failure")
	}
	commands := ""
	for _, step := range windowsGate.Steps {
		commands += step.Run
	}
	for _, required := range []string{
		`test "$SUPPORT_RESULT" = success`,
		`test "$SHARDS_RESULT" = success`,
		"go_remaining_shard_verify.py --platform windows",
	} {
		if !strings.Contains(commands, required) {
			return fmt.Errorf("Windows gate missing %s", required)
		}
	}
	return checkFastGate(source)
}

// checkFastGate keeps fast results separate from required platform contexts.
func checkFastGate(source []byte) error {
	var workflow struct {
		Jobs map[string]struct {
			releaseJob `yaml:",inline"`
			Strategy   struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct{ OS []string }
			}
		}
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	gate := workflow.Jobs["fast-gate"]
	affected := workflow.Jobs["affected-tests"]
	if affected.If != goFastTier+" && "+goValidationIf || affected.RunsOn != "${{ matrix.os }}" ||
		!reflect.DeepEqual(affected.Needs, []string{"pr-scope"}) ||
		!reflect.DeepEqual(affected.Strategy.Matrix.OS, []string{"ubuntu-latest", "windows-latest"}) ||
		affected.Strategy.FailFast == nil || *affected.Strategy.FailFast {
		return fmt.Errorf("affected tests must run only on the fast tier on both platforms after the PR plan")
	}
	if gate.Name != "${{ "+goFastTier+" && format('{0} (fast)', matrix.os) || format('{0} (fast tier not selected)', matrix.os) }}" ||
		gate.If != "${{ "+goNotCancelled+" && "+goFastTier+" && "+goValidationIf+" }}" ||
		!reflect.DeepEqual(gate.Needs, []string{"build-and-test", "build-and-test-windows", "affected-tests"}) ||
		!reflect.DeepEqual(gate.Strategy.Matrix.OS, []string{"ubuntu-latest", "windows-latest"}) ||
		gate.Strategy.FailFast == nil || *gate.Strategy.FailFast || !fastGateRequiresResults(gate.Steps) {
		return fmt.Errorf("fast gates must report suffixed names for both platforms and require their builds and affected tests even after failure")
	}
	return checkDocsOnlyPilot(source, affected.Steps)
}

const docsOnlyModeExpression = "${{ steps.docs_only.outcome == 'success' && steps.docs_only.outputs.mode || 'full' }}"

// checkDocsOnlyPilot confines the docs-only skip to fast-tier affected tests:
// a classifier failure or any verdict other than docs-only runs the selection.
func checkDocsOnlyPilot(source []byte, steps []releaseStep) error {
	classify := slices.IndexFunc(steps, func(step releaseStep) bool { return step.ID == "docs_only" })
	test := slices.IndexFunc(steps, func(step releaseStep) bool { return step.ID == "affected_tests" })
	if classify < 0 || test < classify {
		return fmt.Errorf("the docs-only classifier must run before the affected tests")
	}
	if step := steps[classify]; step.If != "" || !step.ContinueOnError ||
		!strings.Contains(step.Run, `go_docs_only_classifier.py "$GITHUB_EVENT_NAME" "$(git rev-parse HEAD)"`) {
		return fmt.Errorf("the docs-only classifier must classify the tested merge on every run without failing the job")
	}
	run := steps[test].Run
	skip := strings.Index(run, `if [ "$DOCS_ONLY_MODE" = docs-only ]; then`)
	if steps[test].If != "" || steps[test].Env["DOCS_ONLY_MODE"] != docsOnlyModeExpression ||
		skip < 0 || skip > strings.Index(run, "mapfile -t packages") {
		return fmt.Errorf("affected tests may skip only on a successful docs-only verdict")
	}
	if strings.Count(string(source), "steps.docs_only.") != 2 || strings.Count(string(source), "DOCS_ONLY_MODE") != 2 {
		return fmt.Errorf("only the affected tests may consume the docs-only verdict")
	}
	return nil
}

func TestDocsOnlyPilotControls(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)
	if err := checkFastGate(source); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range [][2]string{
		{docsOnlyModeExpression, "${{ steps.docs_only.outputs.mode }}"},
		{`if [ "$DOCS_ONLY_MODE" = docs-only ]; then`, `if [ "$DOCS_ONLY_MODE" != full ]; then`},
		{"        id: docs_only\n        continue-on-error: true\n", "        id: docs_only\n"},
		{"      - name: Reject tolerated runtime launches\n", "      - name: Reject tolerated runtime launches\n        if: steps.docs_only.outputs.mode != 'docs-only'\n"},
		{"    if: " + goFastTier + " && " + goValidationIf + "\n    runs-on: ${{ matrix.os }}", "    if: " + goValidationIf + "\n    runs-on: ${{ matrix.os }}"},
	} {
		mutated := strings.Replace(string(source), mutation[0], mutation[1], 1)
		if mutated == string(source) {
			t.Fatalf("mutation did not apply: %q", mutation[0])
		}
		if checkFastGate([]byte(mutated)) == nil {
			t.Fatalf("unsafe docs-only mutation admitted: %q", mutation[0])
		}
	}
}
func fastGateRequiresResults(steps []releaseStep) bool {
	return len(steps) != 0 &&
		steps[0].Env["BUILD_RESULT"] == "${{ matrix.os == 'windows-latest' && needs.build-and-test-windows.result || needs.build-and-test.result }}" &&
		steps[0].Env["AFFECTED_RESULT"] == "${{ needs.affected-tests.result }}" &&
		strings.Contains(steps[0].Run, `test "$BUILD_RESULT" = success`) &&
		strings.Contains(steps[0].Run, `test "$AFFECTED_RESULT" = success`)
}
func requiredGoJobsMatch(lint, windows, native, remaining string) bool {
	return lint == goRequiredName("Lint", "'Lint'") &&
		windows == "Windows build and support checks" &&
		native == "./.github/workflows/go-native-shards.yml" &&
		remaining == "./.github/workflows/go-remaining-shards.yml"
}

func checkCanonicalGoWorkflow(source []byte) error {
	var workflow struct {
		Permissions map[string]string `yaml:"permissions"`
		Concurrency struct {
			Group  string `yaml:"group"`
			Cancel string `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
		Jobs map[string]struct {
			Name        string            `yaml:"name"`
			Uses        string            `yaml:"uses"`
			Needs       []string          `yaml:"needs"`
			If          string            `yaml:"if"`
			Permissions map[string]string `yaml:"permissions"`
			Outputs     map[string]string `yaml:"outputs"`
			Strategy    struct {
				FailFast *bool `yaml:"fail-fast"`
				Matrix   struct {
					Check []string `yaml:"check"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
			Steps []struct {
				ID   string            `yaml:"id"`
				If   string            `yaml:"if"`
				Run  string            `yaml:"run"`
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	metadataPermissions := map[string]string{"actions": "read", "contents": "read", "pull-requests": "read"}
	wait := workflow.Jobs["metadata-validation-wait"]
	if wait.If != goMetadataIf || !reflect.DeepEqual(wait.Permissions, metadataPermissions) || len(wait.Steps) < 3 ||
		!reflect.DeepEqual(wait.Outputs, map[string]string{
			"source_run_id": "${{ steps.attest.outputs.run_id }}",
			"base_sha":      "${{ steps.attest.outputs.base_sha }}",
			"tier":          "${{ steps.attest.outputs.tier }}",
		}) {
		return fmt.Errorf("metadata-only edits must export only the attested validation source")
	}
	selectStep, download, attest := wait.Steps[len(wait.Steps)-3], wait.Steps[len(wait.Steps)-2], wait.Steps[len(wait.Steps)-1]
	if selectStep.ID != "select" || selectStep.Run != "node .github/scripts/pr-metadata-carry-forward.cjs select" ||
		selectStep.Env["GH_TOKEN"] != "${{ github.token }}" {
		return fmt.Errorf("metadata-only edits must select the latest current-head validation run")
	}
	if download.Uses != "actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333" || !reflect.DeepEqual(download.With, map[string]string{
		"name":         "${{ steps.select.outputs.plan_artifact }}",
		"run-id":       "${{ steps.select.outputs.source_run_id }}",
		"github-token": "${{ github.token }}",
		"path":         "${{ runner.temp }}/carry-forward-plan",
	}) {
		return fmt.Errorf("metadata-only edits must download the selected run's source-bound plan")
	}
	if attest.ID != "attest" || attest.Run != `node .github/scripts/pr-metadata-carry-forward.cjs attest "$RUNNER_TEMP/carry-forward-plan/plan.json"` ||
		!reflect.DeepEqual(attest.Env, map[string]string{
			"GH_TOKEN":      "${{ github.token }}",
			"SOURCE_RUN_ID": "${{ steps.select.outputs.source_run_id }}",
			"PLAN_ATTEMPT":  "${{ steps.select.outputs.plan_attempt }}",
		}) {
		return fmt.Errorf("metadata-only edits must attest the validated PR, head and base")
	}
	carry := workflow.Jobs["metadata-carry-forward"]
	if carry.Name != goCarryName || carry.If != "${{ "+goNotCancelled+" && "+goMetadataIf+" }}" ||
		!reflect.DeepEqual(carry.Needs, []string{"metadata-validation-wait"}) ||
		!reflect.DeepEqual(carry.Permissions, metadataPermissions) ||
		carry.Strategy.FailFast == nil || *carry.Strategy.FailFast ||
		!reflect.DeepEqual(carry.Strategy.Matrix.Check, goRequiredChecks) || len(carry.Steps) == 0 {
		return fmt.Errorf("metadata-only edits must re-report every required check under its required name")
	}
	verify := carry.Steps[len(carry.Steps)-1]
	if verify.Run != `node .github/scripts/pr-metadata-carry-forward.cjs verify "$REQUIRED_CHECK"` ||
		!reflect.DeepEqual(verify.Env, map[string]string{
			"GH_TOKEN":          "${{ github.token }}",
			"REQUIRED_CHECK":    "${{ matrix.check }}",
			"ATTESTED_RUN_ID":   "${{ needs.metadata-validation-wait.outputs.source_run_id }}",
			"ATTESTED_BASE_SHA": "${{ needs.metadata-validation-wait.outputs.base_sha }}",
			"ATTESTED_TIER":     "${{ needs.metadata-validation-wait.outputs.tier }}",
		}) {
		return fmt.Errorf("carried checks must mirror current-head validation, never report success directly")
	}
	if workflow.Concurrency.Group != "${{ github.workflow }}-${{ github.event_name }}-"+goValidationScope ||
		workflow.Concurrency.Cancel != goValidationCancel {
		return fmt.Errorf("cancel only superseded PR runs, scoped to workflow/event/ref; non-PR runs require independent groups")
	}
	if !reflect.DeepEqual(workflow.Permissions, map[string]string{"contents": "read"}) {
		return fmt.Errorf("validation must remain read-only")
	}
	if !requiredGoJobsMatch(workflow.Jobs["lint"].Name, workflow.Jobs["build-and-test-windows"].Name,
		workflow.Jobs["native-test-shards"].Uses, workflow.Jobs["linux-remaining-shards"].Uses) {
		return fmt.Errorf("required native and lint jobs must be retained")
	}
	condition := func(job string) string { return workflow.Jobs[job].If }
	if err := checkGoJobConditions([]string{"lint-platform", "build-and-test", "build-and-test-windows"},
		condition, goValidationIf, "metadata-only PR edits"); err != nil {
		return err
	}
	if err := checkGoJobConditions([]string{"native-test-shards", "linux-remaining-shards", "windows-test-shards"},
		condition, goFullSuiteIf, "metadata-only PR edits and fast-tier PR runs"); err != nil {
		return err
	}
	merge := workflow.Jobs["linux-coverage-merge"]
	if merge.If != "${{ "+goNotCancelled+" && "+goFullSuiteIf+" }}" ||
		!reflect.DeepEqual(merge.Needs, []string{"linux-remaining-shards"}) {
		return fmt.Errorf("coverage merger must inspect remaining shards even after failure")
	}
	for _, stepID := range []string{"node"} {
		found := false
		for _, step := range merge.Steps {
			if step.ID == stepID {
				found = true
				if step.If != goCompletenessEvent {
					return fmt.Errorf("coverage merger %s setup must not extend main-push critical path", stepID)
				}
			}
		}
		if !found {
			return fmt.Errorf("coverage merger is missing %s setup", stepID)
		}
	}
	sourcesFound := false
	downloadFound := false
	mergeFound := false
	coverSummaryFound := false
	for _, step := range merge.Steps {
		switch step.ID {
		case "sources":
			sourcesFound = true
			if step.If != "" || !strings.HasPrefix(step.Uses, "actions/download-artifact@") ||
				step.With["name"] != "go-remaining-coverage-source-${{ github.run_id }}-${{ steps.merge.outputs.shard0_attempt }}-0" ||
				step.With["path"] != "web/node_modules/flatted/golang/pkg/flatted" {
				return fmt.Errorf("coverage source artifact must match the verified shard 0 attempt")
			}
		case "download":
			downloadFound = true
			if !strings.HasPrefix(step.Uses, "actions/download-artifact@") ||
				step.With["pattern"] != "go-remaining-shard-*-${{ github.run_id }}-*" ||
				step.With["merge-multiple"] != "false" || step.With["path"] != "remaining-artifacts" {
				return fmt.Errorf("coverage merger must keep remaining-shard attempts isolated")
			}
		case "merge":
			mergeFound = true
			if !strings.Contains(step.Run, "go_remaining_shard_verify.py") ||
				!strings.Contains(step.Run, "remaining-artifacts") ||
				!strings.Contains(step.Run, "go-remaining-verification.json") ||
				!strings.Contains(step.Run, "shard0_attempt=") ||
				!strings.Contains(step.Run, `["attempts"]["0"]`) ||
				!strings.Contains(step.Run, "GITHUB_OUTPUT") {
				return fmt.Errorf("coverage merger must expose the verified shard 0 attempt")
			}
		case "cover_summary":
			coverSummaryFound = true
			if !strings.Contains(step.Run, "go tool cover -func=coverage.txt") {
				return fmt.Errorf("coverage merger must validate the merged profile source paths")
			}
		}
	}
	if !sourcesFound || !downloadFound || !mergeFound || !coverSummaryFound {
		return fmt.Errorf("coverage merger is missing attempt-scoped sources, receipts, or verification")
	}
	gate := workflow.Jobs["linux-gate"]
	if gate.Name != goRequiredName("ubuntu-latest", goFastTier+" && 'ubuntu-latest (full suite at merge-lane admission)' || 'ubuntu-latest'") ||
		gate.If != "${{ "+goNotCancelled+" && "+goFullSuiteIf+" }}" ||
		!reflect.DeepEqual(gate.Needs, []string{
			"build-and-test", "native-test-shards", "linux-remaining-shards", "linux-coverage-merge",
		}) {
		return fmt.Errorf("required Linux gate must inspect every validation branch even after failure")
	}
	var commands string
	for _, step := range gate.Steps {
		commands += step.Run
	}
	for _, required := range []string{
		`test "$BUILD_RESULT" = success`,
		`test "$NATIVE_RESULT" = success`,
		`test "$REMAINING_RESULT" = success`,
		`test "$MERGE_RESULT" = success`,
		"bash .github/scripts/go_test_shard_verify.sh coverage-reports",
	} {
		if !strings.Contains(commands, required) {
			return fmt.Errorf("Linux gate missing %s", required)
		}
	}
	return checkWindowsGate(source)
}

func ordinaryToleratesFailure(node yaml.Node) bool {
	return node.Kind != 0 && (node.Tag != "!!bool" || !strings.EqualFold(node.Value, "false"))
}

func TestCanonicalGoWorkflow(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)
	if err := checkCanonicalGoWorkflow(source); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range [][2]string{
		{"${{ github.workflow }}-${{ github.event_name }}-" + goValidationScope, "${{ github.ref }}"},
		{"${{ github.workflow }}-", ""},
		{"${{ github.event_name }}-", ""},
		{"${{ github.workflow }}-${{ github.event_name }}-" + goValidationScope, "go-ci-${{ github.event_name == 'pull_request' && github.event.pull_request.number || github.run_id }}"},
		{goValidationScope, "${{ github.ref }}"},
		{goValidationScope, "${{ github.run_id }}"},
		{goValidationScope, "${{ github.event_name == 'pull_request' && github.ref || github.run_id }}"},
		{goValidationScope, "${{ github.event_name == 'pull_request' && " + goValidationIf + " && github.ref || github.sha }}"},
		{"cancel-in-progress: " + goValidationCancel, "cancel-in-progress: true"},
		{"cancel-in-progress: " + goValidationCancel, "cancel-in-progress: false"},
		{"cancel-in-progress: " + goValidationCancel, "cancel-in-progress: ${{ github.event_name == 'pull_request' }}"},
		{"'Lint' }}", "'Lint renamed' }}"},
		{"'PR metadata (Lint not selected)' || 'Lint' }}", "'Lint' || 'Lint' }}"},
		{"'ubuntu-latest' }}", "'Linux renamed' }}"},
		{"'PR metadata (windows-latest not selected)' || (", "'windows-latest' || ("},
		{"needs: [build-and-test-windows, windows-test-shards]", "needs: [build-and-test-windows]"},
		{`test "$SHARDS_RESULT" = success`, ":"},
		{"    name: Linux build and support checks\n    if: " + goValidationIf, "    name: Linux build and support checks\n    if: github.event_name != 'pull_request'"},
		{"  native-test-shards:\n    if: " + goValidationIf, "  native-test-shards:\n    if: github.event.action != 'edited'"},
		{"needs: [build-and-test, native-test-shards, linux-remaining-shards, linux-coverage-merge]", "needs: [build-and-test]"},
		{"if: ${{ " + goNotCancelled + " && " + goFullSuiteIf + " }}", "if: ${{ " + goNotCancelled + " && " + goValidationIf + " }}"},
		{"  native-test-shards:\n    if: " + goFullSuiteIf, "  native-test-shards:\n    if: " + goValidationIf},
		{"'ubuntu-latest (full suite at merge-lane admission)' || 'ubuntu-latest' }}", "'ubuntu-latest' || 'ubuntu-latest' }}"},
		{"'windows-latest (full suite at merge-lane admission)' || 'windows-latest' }}", "'windows-latest' || 'windows-latest' }}"},
		{"format('{0} (fast)', matrix.os) ||", "matrix.os ||"},
		{"    needs: [build-and-test, build-and-test-windows, affected-tests]\n", "    needs: [build-and-test, build-and-test-windows]\n"},
		{"if: ${{ " + goNotCancelled + " && " + goFastTier + " && " + goValidationIf + " }}", "if: ${{ " + goFastTier + " && " + goValidationIf + " }}"},
		{"timeout-minutes: 10\n    strategy:\n      fail-fast: false\n      matrix:\n        os: [ubuntu-latest, windows-latest]", "timeout-minutes: 10\n    strategy:\n      fail-fast: false\n      matrix:\n        os: [ubuntu-latest]"},
		{"timeout-minutes: 10\n    strategy:\n      fail-fast: false", "timeout-minutes: 10\n    strategy:\n      fail-fast: true"},
		{"matrix.os == 'windows-latest' && needs.build-and-test-windows.result || needs.build-and-test.result", "needs.build-and-test.result"},
		{`test "$AFFECTED_RESULT" = success`, ":"},
		{`test "$NATIVE_RESULT" = success`, ":"},
		{`test "$REMAINING_RESULT" = success`, ":"},
		{`test "$MERGE_RESULT" = success`, ":"},
		{"bash .github/scripts/go_test_shard_verify.sh coverage-reports", ":"},
		{"check: [Lint, ubuntu-latest, windows-latest, completeness / PR completeness]", "check: [Lint, ubuntu-latest, windows-latest]"},
		{"          ATTESTED_TIER: ${{ needs.metadata-validation-wait.outputs.tier }}\n", ""},
		{"tier: ${{ steps.attest.outputs.tier }}", "tier: fast"},
		{"    name: " + goCarryName, "    name: ${{ matrix.check }}"},
		{"&& format('{0} (fast)', matrix.check) ||", "&& matrix.check ||"},
		{"if: ${{ " + goNotCancelled + " && " + goMetadataIf + " }}", "if: ${{ " + goMetadataIf + " }}"},
		{"if: ${{ " + goNotCancelled + " && " + goMetadataIf + " }}", "if: ${{ " + goNotCancelled + " && github.event.action == 'edited' }}"},
		{"    if: " + goMetadataIf, "    if: github.event.action == 'edited'"},
		{`verify "$REQUIRED_CHECK"`, `verify Lint`},
		{`run: node .github/scripts/pr-metadata-carry-forward.cjs verify "$REQUIRED_CHECK"`, "run: true"},
		{"fail-fast: false\n      matrix:\n        check:", "fail-fast: true\n      matrix:\n        check:"},
		{"needs: [metadata-validation-wait]", "needs: []"},
		{"      actions: read\n      contents: read\n      pull-requests: read\n    strategy:", "      actions: write\n      contents: read\n      pull-requests: read\n    strategy:"},
		{"run: node .github/scripts/pr-metadata-carry-forward.cjs select", "run: true"},
		{"name: ${{ steps.select.outputs.plan_artifact }}", "name: pr-completeness-plan"},
		{"run-id: ${{ steps.select.outputs.source_run_id }}", "run-id: ${{ github.run_id }}"},
		{`attest "$RUNNER_TEMP/carry-forward-plan/plan.json"`, "select"},
		{"PLAN_ATTEMPT: ${{ steps.select.outputs.plan_attempt }}", "PLAN_ATTEMPT: '1'"},
		{"source_run_id: ${{ steps.attest.outputs.run_id }}", "source_run_id: ${{ steps.select.outputs.source_run_id }}"},
		{"base_sha: ${{ steps.attest.outputs.base_sha }}", "base_sha: ${{ github.event.pull_request.base.sha }}"},
		{"ATTESTED_RUN_ID: ${{ needs.metadata-validation-wait.outputs.source_run_id }}", "ATTESTED_RUN_ID: ''"},
		{"          ATTESTED_BASE_SHA: ${{ needs.metadata-validation-wait.outputs.base_sha }}\n", ""},
	} {
		mutated := strings.Replace(string(source), mutation[0], mutation[1], 1)
		if mutated == string(source) || checkCanonicalGoWorkflow([]byte(mutated)) == nil {
			t.Fatalf("mutation not rejected: %s", mutation[0])
		}
	}
	files, err := filepath.Glob(filepath.Join("..", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var validators []string
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			Jobs map[string]yaml.Node `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &workflow); err != nil {
			t.Fatal(err)
		}
		if _, ok := workflow.Jobs["build-and-test-windows"]; ok {
			validators = append(validators, filepath.Base(file))
		}
	}
	if !reflect.DeepEqual(validators, []string{"go-ci.yml"}) {
		t.Fatalf("duplicate native validation workflows: %v", validators)
	}
	if _, err := os.Stat(filepath.Join("..", "workflows", "squad-ci.yml")); !os.IsNotExist(err) {
		t.Fatalf("obsolete Squad CI workflow must be removed: %v", err)
	}
}

const embeddedDashboardAssetTestCommand = `output=$(go test -count=1 -v -timeout=5m -run '^(TestEmbeddedAssetsDirectoryContainsBundles|TestIndexHTMLReferencesExistingAssets)$' ./internal/webserver 2>&1) || {
  printf '%s\n' "$output"
  exit 1
}
printf '%s\n' "$output"
if grep -q '^--- SKIP:' <<<"$output"; then
  echo "Embedded dashboard asset tests must not skip." >&2
  exit 1
fi
for test in TestEmbeddedAssetsDirectoryContainsBundles TestIndexHTMLReferencesExistingAssets; do
  grep -Fxq "=== RUN   $test" <<<"$output"
  grep -Eq "^--- PASS: $test \([0-9.]+s\)$" <<<"$output"
done
`

type dashboardWorkflowStep struct {
	ordinaryExecutionStep `yaml:",inline"`
	ID                    string `yaml:"id"`
	WorkingDirectory      string `yaml:"working-directory"`
}

type dashboardWorkflow struct {
	Jobs map[string]struct {
		Steps []dashboardWorkflowStep `yaml:"steps"`
	} `yaml:"jobs"`
}

func dashboardStepContinuesOnError(step dashboardWorkflowStep) bool {
	node := step.ContinueOnError
	return node.Kind != 0 && (node.Tag != "!!bool" || node.Value != "false")
}

func dashboardStepUsesStub(step dashboardWorkflowStep) bool {
	return strings.Contains(step.Name, "stub for go:embed") || strings.Contains(step.Run, "placeholder")
}

func indexDashboardSteps(steps []dashboardWorkflowStep) (map[string]int, map[string]dashboardWorkflowStep, error) {
	positions := make(map[string]int, len(steps))
	byID := make(map[string]dashboardWorkflowStep, len(steps))
	for i, step := range steps {
		positions[step.Name] = i
		if step.ID != "" {
			byID[step.ID] = step
		}
		if dashboardStepUsesStub(step) {
			return nil, nil, fmt.Errorf("dashboard stubs cannot precede Go tests")
		}
	}
	return positions, byID, nil
}

func validateDashboardBuildStep(step dashboardWorkflowStep, found bool, requiredID, requiredName string) error {
	if !found || step.Name != requiredName || step.If != "" ||
		step.WorkingDirectory != "web" || step.Run != "npm ci && npm run build" ||
		dashboardStepContinuesOnError(step) {
		return fmt.Errorf("dashboard build must execute genuinely without skips or tolerated failure")
	}
	if requiredID != "" && step.ID != requiredID {
		return fmt.Errorf("dashboard build must retain %s receipt identity", requiredID)
	}
	return nil
}

func validateDashboardAdmissionStep(step dashboardWorkflowStep, found bool) error {
	if !found || step.If != "" || step.WorkingDirectory != "" || step.Run != embeddedDashboardAssetTestCommand ||
		dashboardStepContinuesOnError(step) {
		return fmt.Errorf("dashboard admission must execute both embedded asset tests without skips")
	}
	return nil
}

func checkRemainingShardDashboardBuild(source []byte) error {
	var workflow dashboardWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	job := workflow.Jobs["remaining"]
	positions, byID, err := indexDashboardSteps(job.Steps)
	if err != nil {
		return err
	}
	build, buildFound := byID["web_dependencies"]
	if err := validateDashboardBuildStep(build, buildFound, "web_dependencies",
		"Install web dependencies and build dashboard for Go tests"); err != nil {
		return err
	}
	verifyName := "Verify embedded dashboard asset tests"
	verifyPosition, verifyFound := positions[verifyName]
	if !verifyFound {
		return fmt.Errorf("remaining shards must verify genuine embedded dashboard assets")
	}
	verify := job.Steps[verifyPosition]
	if err := validateDashboardAdmissionStep(verify, verifyFound); err != nil {
		return err
	}
	executePosition, executeFound := positions["Execute exhaustive remaining-package test shard"]
	if !executeFound || positions[build.Name] >= verifyPosition || verifyPosition >= executePosition {
		return fmt.Errorf("remaining shards must build and verify dashboard assets before discovery and test execution")
	}
	return nil
}

func testRemainingShardDashboardMutations(t *testing.T, source []byte) {
	t.Helper()
	for _, mutation := range [][2]string{
		{"      - name: Install web dependencies and build dashboard for Go tests\n        id: web_dependencies\n", "      - name: Missing dashboard build\n        id: web_dependencies\n"},
		{"        id: web_dependencies\n        working-directory: web\n", "        id: web_dependencies\n        if: false\n        working-directory: web\n"},
		{"        id: web_dependencies\n        working-directory: web\n", "        id: web_dependencies\n        continue-on-error: true\n        working-directory: web\n"},
		{"        run: npm ci && npm run build\n      - name: Verify embedded dashboard asset tests", "        run: ':'\n      - name: Verify embedded dashboard asset tests"},
		{"      - name: Verify embedded dashboard asset tests\n", "      - name: Missing embedded dashboard asset tests\n"},
		{"      - name: Verify embedded dashboard asset tests\n        run:", "      - name: Verify embedded dashboard asset tests\n        if: false\n        run:"},
		{"      - name: Verify embedded dashboard asset tests\n        run:", "      - name: Verify embedded dashboard asset tests\n        continue-on-error: true\n        run:"},
		{"      - name: Verify embedded dashboard asset tests\n        run:", "      - name: Verify embedded dashboard asset tests\n        working-directory: web\n        run:"},
	} {
		changed := strings.Replace(string(source), mutation[0], mutation[1], 1)
		if changed == string(source) {
			t.Fatalf("remaining-shard dashboard mutation did not change workflow: %q", mutation[0])
		}
		if err := checkRemainingShardDashboardBuild([]byte(changed)); err == nil {
			t.Fatalf("remaining-shard dashboard bypass admitted: %q", mutation[1])
		}
	}
}

func testRemainingShardDashboardOrderMutation(t *testing.T, source []byte) {
	t.Helper()
	buildStart := strings.Index(string(source), "      - name: Install web dependencies and build dashboard for Go tests\n")
	buildEndMarker := "      - name: Verify embedded dashboard asset tests\n"
	buildEnd := strings.Index(string(source)[buildStart:], buildEndMarker)
	insertMarker := "      - name: Retain Go coverage sources for merger\n"
	if buildStart < 0 || buildEnd < 0 || !strings.Contains(string(source), insertMarker) {
		t.Fatal("remaining-shard dashboard order mutation anchors are missing")
	}
	buildEnd += buildStart
	step := string(source[buildStart:buildEnd])
	withoutBuild := string(source[:buildStart]) + string(source[buildEnd:])
	insert := strings.Index(withoutBuild, insertMarker)
	moved := withoutBuild[:insert] + step + withoutBuild[insert:]
	if err := checkRemainingShardDashboardBuild([]byte(moved)); err == nil {
		t.Fatal("remaining-shard dashboard build moved after Go test execution was admitted")
	}
}

func testRemainingShardDashboardControls(t *testing.T, source []byte) {
	t.Helper()
	if err := checkRemainingShardDashboardBuild(source); err != nil {
		t.Fatal(err)
	}
	testRemainingShardDashboardMutations(t, source)
	testRemainingShardDashboardOrderMutation(t, source)
}

func TestGoRemainingShardWorkflowContract(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-remaining-shards.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)
	testRemainingShardDashboardControls(t, source)
	var workflow struct {
		Permissions map[string]string `yaml:"permissions"`
		Jobs        map[string]struct {
			RunsOn         string `yaml:"runs-on"`
			TimeoutMinutes int    `yaml:"timeout-minutes"`
			Strategy       struct {
				FailFast bool `yaml:"fail-fast"`
				Matrix   struct {
					Shard []int `yaml:"shard"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
			Steps []struct {
				ID   string            `yaml:"id"`
				If   string            `yaml:"if"`
				Run  string            `yaml:"run"`
				Uses string            `yaml:"uses"`
				Env  map[string]string `yaml:"env"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["remaining"]
	if !reflect.DeepEqual(workflow.Permissions, map[string]string{"contents": "read"}) ||
		job.RunsOn != "ubuntu-latest" || job.TimeoutMinutes != 40 ||
		job.Strategy.FailFast || !reflect.DeepEqual(job.Strategy.Matrix.Shard, []int{0, 1, 2, 3}) {
		t.Fatalf("remaining-shard workflow changes its read-only four-shard contract: %+v", job)
	}
	steps := make(map[string]string, len(job.Steps))
	shardIdentity := ""
	for _, step := range job.Steps {
		if step.ID != "" {
			if _, duplicate := steps[step.ID]; duplicate {
				t.Fatalf("duplicate remaining-shard step id %q", step.ID)
			}
			steps[step.ID] = strings.Join([]string{
				step.If, step.Run, step.Uses, step.With["name"], step.With["path"],
			}, " ")
		}
		if step.ID == "remaining_tests" {
			shardIdentity = step.Env["WAZA_REMAINING_SHARD"]
		}
	}
	if _, ok := steps["discovery_controls"]; ok {
		t.Error("shard harness controls run once in the Linux build job, not in every remaining shard")
	}
	for id, command := range map[string]string{
		"remaining_tests":  "go_remaining_test_shard.sh",
		"coverage":         "go-remaining-shard-",
		"coverage_sources": "go-remaining-coverage-source-",
		"observation":      "ci-evidence-go-remaining-",
	} {
		if !strings.Contains(steps[id], command) {
			t.Errorf("remaining-shard step %q does not retain %q", id, command)
		}
	}
	if shardIdentity != "${{ matrix.shard }}" {
		t.Errorf("remaining-shard execution must bind its shard: %q", shardIdentity)
	}
	nodeCache := ""
	for _, step := range job.Steps {
		if step.ID == "node" {
			nodeCache = step.With["cache"]
		}
	}
	if nodeCache != "${{ !inputs.cold_observation && 'npm' || '' }}" {
		t.Errorf("remaining-shard Node cache must select npm or be disabled: %q", nodeCache)
	}
	shardScript, err := os.ReadFile(filepath.Join("..", "scripts", "go_remaining_test_shard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"go_remaining_package_durations.tsv",
		"go_remaining_shard_plan.py",
		"go test -p=4 -count=1 -json -v=test2json -race -timeout=30m",
		"-covermode=atomic",
		"CI_EVIDENCE_INVENTORY_SCOPE=qualified",
		`--go-args "$profile.all"`,
		`-timeout=30m "${filters[@]}"`,
	} {
		if !strings.Contains(string(shardScript), required) {
			t.Errorf("remaining test shard script missing %q", required)
		}
	}
	if strings.Contains(string(shardScript), "-run ") || strings.Contains(string(shardScript), "-skip ") {
		t.Fatal("remaining shard test filters must come only from the verified split planner")
	}
}

func TestGoCoverageMergeArtifactCanBeReplacedOnRetry(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				With struct {
					Name      string `yaml:"name"`
					Overwrite bool   `yaml:"overwrite"`
				} `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	for _, step := range workflow.Jobs["linux-coverage-merge"].Steps {
		if step.Name == "Retain merged remaining-package coverage" {
			if step.With.Name != "go-coverage-main" || !step.With.Overwrite {
				t.Fatalf("coverage artifact must be replaceable on a same-run retry: %+v", step.With)
			}
			return
		}
	}
	t.Fatal("Linux coverage merge does not retain its main coverage artifact")
}

func TestGoCIRequiresNativeWindowsReleaseDashboardChecker(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)

	const stepName = "Test native Windows release dashboard checker"
	const command = `log="$(mktemp)"
trap 'rm -f "$log"' EXIT
go test -v -race -count=1 -timeout=5m ./.github/scripts/release-dashboard-check | sed 's/\r$//' | tee "$log"
if grep -q -- '--- SKIP:' "$log"; then
  echo "Native Windows release dashboard tests must not skip." >&2
  exit 1
fi
for control in TestReadFileOpensOrdinaryWindowsFile TestReadFileRejectsWindowsLeafReparseReplacement TestReadFileRetainsOpenedWindowsParentDuringReplacement; do
  grep -Fxq "=== RUN   $control" "$log"
  grep -Eq "^--- PASS: $control \([0-9.]+s\)$" "$log"
done
`

	check := func(input []byte) error {
		var workflow struct {
			Defaults ordinaryRunDefaults `yaml:"defaults"`
			Jobs     map[string]struct {
				If       string                  `yaml:"if"`
				RunsOn   string                  `yaml:"runs-on"`
				Defaults ordinaryRunDefaults     `yaml:"defaults"`
				Steps    []ordinaryExecutionStep `yaml:"steps"`
				Strategy struct {
					Matrix struct {
						OS []string `yaml:"os"`
					} `yaml:"matrix"`
				} `yaml:"strategy"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(input, &workflow); err != nil {
			return err
		}
		job := workflow.Jobs["build-and-test-windows"]
		if job.If != goValidationIf || job.RunsOn != "windows-latest" ||
			!reflect.DeepEqual(job.Strategy.Matrix.OS, []string{"windows-latest"}) {
			return fmt.Errorf("dashboard checker requires the native Windows job on every validation event")
		}

		positions := make(map[string]int, len(job.Steps))
		selected := 0
		for i, step := range job.Steps {
			positions[step.Name] = i
			if step.Name != stepName {
				continue
			}
			selected++
			if step.If != "matrix.os == 'windows-latest'" || step.Run != command {
				return fmt.Errorf("dashboard checker must run the uncached native Windows tests and reject skips")
			}
			if step.ContinueOnError.Kind != 0 &&
				(step.ContinueOnError.Tag != "!!bool" || step.ContinueOnError.Value != "false") {
				return fmt.Errorf("dashboard checker must propagate failures")
			}
			arguments, err := ordinaryShellArguments("Windows", workflow.Defaults.Run.Shell, job.Defaults.Run.Shell, step.Shell)
			if err != nil {
				return err
			}
			if len(arguments) < 2 || arguments[len(arguments)-2] != "-o" || arguments[len(arguments)-1] != "pipefail" {
				return fmt.Errorf("dashboard checker output pipeline requires Bash pipefail")
			}
		}
		if selected != 1 {
			return fmt.Errorf("native Windows dashboard checker step count=%d; require one", selected)
		}
		for _, prerequisite := range []string{
			"Install and prove rejecting runtime guard", "Test native Windows shell controls",
		} {
			position, present := positions[prerequisite]
			if !present || position >= positions[stepName] {
				return fmt.Errorf("dashboard checker must follow %s", prerequisite)
			}
		}

		marker, present := positions["Reject tolerated runtime launches"]
		if !present || marker <= positions[stepName] {
			return fmt.Errorf("runtime marker must be checked after dashboard checker tests")
		}
		return nil
	}
	if err := check(source); err != nil {
		t.Fatal(err)
	}

	for _, mutation := range []struct{ old, replacement string }{
		{
			"      - name: Test native Windows release dashboard checker\n",
			"      - name: Missing native Windows release dashboard checker\n",
		},
		{
			"      - name: Test native Windows release dashboard checker\n        if: matrix.os == 'windows-latest'",
			"      - name: Test native Windows release dashboard checker\n        if: false",
		},
		{
			"      - name: Test native Windows release dashboard checker\n        if: matrix.os == 'windows-latest'\n",
			"      - name: Test native Windows release dashboard checker\n        if: matrix.os == 'windows-latest'\n        continue-on-error: true\n",
		},
		{
			"          go test -v -race -count=1 -timeout=5m ./.github/scripts/release-dashboard-check",
			"          go test -v -race -count=1 -timeout=5m -run '^$' ./.github/scripts/release-dashboard-check",
		},
		{
			"          if grep -q -- '--- SKIP:' \"$log\"; then\n            echo \"Native Windows release dashboard tests must not skip.\" >&2",
			"          if false; then\n            echo \"Native Windows release dashboard tests must not skip.\" >&2",
		},
		{
			"          for control in TestReadFileOpensOrdinaryWindowsFile TestReadFileRejectsWindowsLeafReparseReplacement TestReadFileRetainsOpenedWindowsParentDuringReplacement; do\n            grep -Fxq",
			"          for control in TestReadFileOpensOrdinaryWindowsFile; do\n            grep -Fxq",
		},
		{
			"  build-and-test-windows:\n    name: Windows build and support checks\n    if: (github.event.action != 'edited' || github.event.changes.base != null)\n",
			"  build-and-test-windows:\n    name: Windows build and support checks\n    if: ${{ false }}\n",
		},
		{
			"  build-and-test-windows:\n    name: Windows build and support checks\n    if: (github.event.action != 'edited' || github.event.changes.base != null)\n    runs-on: windows-latest",
			"  build-and-test-windows:\n    name: Windows build and support checks\n    if: (github.event.action != 'edited' || github.event.changes.base != null)\n    runs-on: ubuntu-latest",
		},
		{
			"  build-and-test-windows:\n    name: Windows build and support checks\n    if: (github.event.action != 'edited' || github.event.changes.base != null)\n    runs-on: windows-latest\n    timeout-minutes: 60\n    strategy:\n      matrix:\n        os: [windows-latest]",
			"  build-and-test-windows:\n    name: Windows build and support checks\n    if: (github.event.action != 'edited' || github.event.changes.base != null)\n    runs-on: windows-latest\n    timeout-minutes: 60\n    strategy:\n      matrix:\n        os: [ubuntu-latest]",
		},
		{
			"      - name: Test native Windows release dashboard checker\n        if: matrix.os == 'windows-latest'\n",
			"      - name: Test native Windows release dashboard checker\n        if: matrix.os == 'windows-latest'\n        shell: bash -e {0}\n",
		},
	} {
		mutated := strings.Replace(string(source), mutation.old, mutation.replacement, 1)
		if mutated == string(source) || check([]byte(mutated)) == nil {
			t.Fatalf("dashboard checker workflow mutation admitted: %q", mutation.replacement)
		}
	}

	sourceText := string(source)
	stepStart := strings.Index(sourceText, "      - name: "+stepName+"\n")
	if stepStart < 0 {
		t.Fatal("dashboard checker step anchor missing")
	}
	marker := "      - name: Reject tolerated runtime launches\n"
	markerOffset := strings.Index(sourceText[stepStart:], marker)
	if markerOffset < 0 {
		t.Fatal("runtime marker step anchor missing")
	}
	stepBlock := sourceText[stepStart : stepStart+markerOffset]
	moveStepBefore := func(anchor string) string {
		withoutStep := sourceText[:stepStart] + sourceText[stepStart+markerOffset:]
		position := strings.Index(withoutStep, anchor)
		if position < 0 {
			t.Fatalf("step-order mutation anchor missing: %q", anchor)
		}
		return withoutStep[:position] + stepBlock + withoutStep[position:]
	}
	for _, mutation := range []struct {
		name   string
		before string
	}{
		{"prerequisite", "      - name: Test native Windows shell controls\n"},
		{"runtime marker", "      - name: Build Binary\n"},
	} {
		if mutated := moveStepBefore(mutation.before); check([]byte(mutated)) == nil {
			t.Fatalf("dashboard checker step-order mutation admitted: %s", mutation.name)
		}
	}
}

func checkDashboardWorkflow(source []byte, jobNames ...string) error {
	var workflow dashboardWorkflow
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		return err
	}
	for _, jobName := range jobNames {
		job, found := workflow.Jobs[jobName]
		if !found {
			return fmt.Errorf("%s job is missing", jobName)
		}
		positions, byID, err := indexDashboardSteps(job.Steps)
		if err != nil {
			return fmt.Errorf("%s: %w", jobName, err)
		}
		build, buildIDFound := byID["web_build"]
		buildPosition, buildNameFound := positions["Build Web UI"]
		buildFound := buildIDFound
		if jobName == "validate" {
			buildFound = buildNameFound
			if buildFound {
				build = job.Steps[buildPosition]
			}
		}
		requiredID := "web_build"
		if jobName == "validate" {
			requiredID = ""
		}
		if err := validateDashboardBuildStep(build, buildFound, requiredID, "Build Web UI"); err != nil {
			return fmt.Errorf("%s: %w", jobName, err)
		}
		verifyPosition, verifyFound := positions["Verify embedded dashboard asset tests"]
		if !verifyFound {
			return fmt.Errorf("%s: dashboard admission is missing", jobName)
		}
		if err := validateDashboardAdmissionStep(job.Steps[verifyPosition], verifyFound); err != nil {
			return fmt.Errorf("%s: %w", jobName, err)
		}
		// go-ci build jobs leave Go execution to the shard workflows; the
		// preview job still executes tests after dashboard admission.
		execute, executeFound := positions["Execute Tests"]
		if positions["Build Web UI"] >= verifyPosition || executeFound != (jobName == "validate") ||
			(executeFound && verifyPosition >= execute) {
			return fmt.Errorf("%s: genuine dashboard build and admission must precede Go test execution, which only the preview job runs", jobName)
		}
	}
	return nil
}

func testDashboardWorkflowMutations(t *testing.T, source []byte, jobNames ...string) {
	t.Helper()
	for _, mutation := range [][2]string{
		{"      - name: Build Web UI\n", "      - name: Missing Web UI build\n"},
		{"      - name: Build Web UI\n", "      - name: Build Web UI\n        if: false\n"},
		{"      - name: Build Web UI\n", "      - name: Build Web UI\n        continue-on-error: true\n"},
		{"        run: npm ci && npm run build\n", "        run: ':'\n"},
		{"      - name: Verify embedded dashboard asset tests\n", "      - name: Missing embedded dashboard asset tests\n"},
		{"      - name: Verify embedded dashboard asset tests\n", "      - name: Verify embedded dashboard asset tests\n        if: false\n"},
		{"      - name: Verify embedded dashboard asset tests\n", "      - name: Verify embedded dashboard asset tests\n        continue-on-error: true\n"},
		{"      - name: Verify embedded dashboard asset tests\n", "      - name: Verify embedded dashboard asset tests\n        working-directory: web\n"},
	} {
		changed := strings.Replace(string(source), mutation[0], mutation[1], 1)
		if changed == string(source) {
			t.Fatalf("dashboard mutation did not change production workflow: %q", mutation[0])
		}
		if err := checkDashboardWorkflow([]byte(changed), jobNames...); err == nil {
			t.Fatalf("dashboard bypass admitted: %q", mutation[1])
		}
	}
}

func testDashboardBuildOrderMutation(t *testing.T, source []byte, jobNames ...string) {
	t.Helper()
	sourceText := string(source)
	buildStart := strings.Index(sourceText, "      - name: Build Web UI\n")
	buildEndMarker := "      - name: Verify embedded dashboard asset tests\n"
	buildEnd := strings.Index(sourceText[buildStart:], buildEndMarker)
	insertMarker := "      - name: Reject tolerated runtime launches\n"
	if buildStart < 0 || buildEnd < 0 || !strings.Contains(sourceText, insertMarker) {
		t.Fatal("dashboard order mutation anchors are missing")
	}
	buildEnd += buildStart
	step := sourceText[buildStart:buildEnd]
	withoutBuild := sourceText[:buildStart] + sourceText[buildEnd:]
	insert := strings.Index(withoutBuild, insertMarker)
	moved := withoutBuild[:insert] + step + withoutBuild[insert:]
	if err := checkDashboardWorkflow([]byte(moved), jobNames...); err == nil {
		t.Fatal("dashboard build moved after Go test execution was admitted")
	}
}

func testGoCIDashboardControls(t *testing.T, goCI []byte) {
	t.Helper()
	preview, err := os.ReadFile(filepath.Join("..", "workflows", "squad-preview.yml"))
	if err != nil {
		t.Fatal(err)
	}
	preview = normalizeWorkflowLineEndings(preview)
	goJobs := []string{"build-and-test", "build-and-test-windows"}
	if err := checkDashboardWorkflow(goCI, goJobs...); err != nil {
		t.Fatal(err)
	}
	if err := checkDashboardWorkflow(preview, "validate"); err != nil {
		t.Fatal(err)
	}
	testDashboardWorkflowMutations(t, goCI, goJobs...)
	testDashboardWorkflowMutations(t, preview, "validate")
	testDashboardBuildOrderMutation(t, goCI, goJobs...)
	testDashboardBuildOrderMutation(t, preview, "validate")
}

func TestGoCIRequiresEmbeddedDashboardAssetTests(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "workflows", "go-ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	source = normalizeWorkflowLineEndings(source)

	const stepName = "Verify embedded dashboard asset tests"
	const command = embeddedDashboardAssetTestCommand

	var workflow struct {
		Defaults ordinaryRunDefaults `yaml:"defaults"`
		Jobs     map[string]struct {
			If       string                  `yaml:"if"`
			Steps    []ordinaryExecutionStep `yaml:"steps"`
			Defaults ordinaryRunDefaults     `yaml:"defaults"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &workflow); err != nil {
		t.Fatal(err)
	}
	job := workflow.Jobs["build-and-test"]
	if job.If != goValidationIf {
		t.Fatal("embedded asset tests require the Linux build job on every validation event")
	}

	positions := make(map[string]int, len(job.Steps))
	selected := 0
	for i, step := range job.Steps {
		positions[step.Name] = i
		if step.Name != stepName {
			continue
		}
		selected++
		if step.If != "" || step.Run != command {
			t.Fatal("embedded asset checker must run both tests and reject skips")
		}
		if step.ContinueOnError.Kind != 0 &&
			(step.ContinueOnError.Tag != "!!bool" || step.ContinueOnError.Value != "false") {
			t.Fatal("embedded asset checker must propagate failures")
		}
		if _, err := ordinaryShellArguments("Linux", workflow.Defaults.Run.Shell, job.Defaults.Run.Shell, step.Shell); err != nil {
			t.Fatalf("embedded asset checker requires a valid Linux shell: %v", err)
		}
	}
	if selected != 1 {
		t.Fatalf("embedded asset checker step count=%d; require one", selected)
	}
	for _, prerequisite := range []string{"Build Web UI", "Verify Module Dependencies"} {
		position, present := positions[prerequisite]
		if !present || position >= positions[stepName] {
			t.Fatalf("embedded asset checker must follow %s", prerequisite)
		}
	}
	buildPosition, present := positions["Build Web UI"]
	if !present || buildPosition >= positions[stepName] {
		t.Fatal("embedded asset checker must follow the real dashboard build")
	}
	build, present := positions["Build Web UI"]
	if !present || job.Steps[build].If != "" || job.Steps[build].Run != "npm ci && npm run build" {
		t.Fatal("embedded asset checker must require an unconditional Linux dashboard build")
	}
	testGoCIDashboardControls(t, source)
}

func TestGoWorkflowTriggers(t *testing.T) {
	for _, tc := range []struct {
		file         string
		pushBranches []string
		prFilters    map[string][]string
	}{
		{"go-ci.yml", []string{"main", "develop", "dev", "insider"}, map[string][]string{"types": {"opened", "synchronize", "reopened", "edited"}}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("..", "workflows", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			source = normalizeWorkflowLineEndings(source)
			want := workflowTriggers{
				"push":         {Mapping: true, Filters: map[string][]string{"branches": tc.pushBranches}},
				"pull_request": {Mapping: true, Filters: tc.prFilters},
				"merge_group":  {Mapping: true, Filters: map[string][]string{"types": {"checks_requested"}}},
				"workflow_dispatch": {Mapping: true, Inputs: map[string]workflowInput{
					"cold_observation": {
						Type: "boolean", Description: "Observe initially empty isolated Linux dependency stores",
						Default:  workflowLiteral{Present: true, Tag: "!!bool", Value: "false"},
						Required: workflowLiteral{Present: true, Tag: "!!bool", Value: "false"},
					},
				}},
			}
			if err := checkTriggers(source, want); err != nil {
				t.Fatal(err)
			}
			triggers, err := readTriggers(source)
			if err != nil {
				t.Fatal(err)
			}
			for _, branch := range []string{
				"main", "develop", "dev", "preview", "insider",
				"feature/stack-base", "squad/782-release", "spboyer-release-layer",
				"release/0.40.0", "main-near-miss",
			} {
				for _, action := range []string{"opened", "synchronize", "reopened", "closed", "edited", "labeled", "ready_for_review"} {
					want := slices.Contains([]string{"opened", "synchronize", "reopened", "edited"}, action)
					if got := selects(triggers, "pull_request", branch, action); got != want {
						t.Errorf("pull_request base=%q action=%q selected=%v; want %v", branch, action, got, want)
					}
				}
				if got, want := selects(triggers, "push", branch, ""), slices.Contains(tc.pushBranches, branch); got != want {
					t.Errorf("push branch=%q selected=%v; want %v", branch, got, want)
				}
			}
			if !selects(triggers, "workflow_dispatch", "feature/frozen-source", "") {
				t.Fatal("declared feature-only opt-in dispatch missing; default-branch activation is a separate prerequisite")
			}
			for _, event := range []string{"pull_request_target", "release"} {
				if selects(triggers, event, "main", "opened") {
					t.Errorf("unexpected event selected: %s", event)
				}
			}
			for name, replacement := range map[string]string{
				"base allowlist": "  pull_request:\n    branches: [main]",
				"base exclusion": "  pull_request:\n    branches-ignore: ['feature/**']",
				"path filter":    "  pull_request:\n    paths: ['**.go']",
				"path exclusion": "  pull_request:\n    paths-ignore: ['docs/**']",
				"event widening": "  pull_request:\n    types: [opened, synchronize, reopened, closed]",
				"trust boundary": "  pull_request_target:",
			} {
				t.Run("reject "+name, func(t *testing.T) {
					mutated := strings.Replace(string(source), "  pull_request:", replacement, 1)
					if mutated == string(source) {
						t.Fatal("mutation did not change workflow source")
					}
					if name == "event widening" {
						mutated = strings.Replace(mutated, "    types: [opened, synchronize, reopened, edited]\n", "", 1)
					}
					if _, err := readTriggers([]byte(mutated)); err != nil {
						t.Fatalf("mutation must remain valid YAML: %v", err)
					}
					if err := checkTriggers([]byte(mutated), want); err == nil {
						t.Fatal("trigger regression was accepted")
					}
				})
			}
			t.Run("reject broadened pushes", func(t *testing.T) {
				lines := strings.Split(string(source), "\n")
				for i, line := range lines {
					if strings.HasPrefix(line, "    branches:") {
						lines[i] = "    branches: ['**']"
						break
					}
				}
				mutated := strings.Join(lines, "\n")
				if mutated == string(source) {
					t.Fatal("mutation did not change push branches")
				}
				if err := checkTriggers([]byte(mutated), want); err == nil {
					t.Fatal("push trigger regression was accepted")
				}
			})
			checkMergeGroupTrigger(t, triggers, source, want)
		})
	}
}

// checkMergeGroupTrigger requires merge queue groups to request every
// required check, and only on checks_requested.
func checkMergeGroupTrigger(t *testing.T, triggers workflowTriggers, source []byte, want workflowTriggers) {
	t.Helper()
	if !selects(triggers, "merge_group", "", "checks_requested") || selects(triggers, "merge_group", "", "destroyed") {
		t.Fatal("merge queue groups must request every required check, and only on checks_requested")
	}
	normalized := string(normalizeWorkflowLineEndings(source))
	for name, replacement := range map[string]string{
		"dropped merge group": "",
		"widened merge group": "  merge_group:\n    types: [checks_requested, destroyed]\n",
	} {
		mutated := strings.Replace(normalized, "  merge_group:\n    types: [checks_requested]\n", replacement, 1)
		if mutated == normalized {
			t.Fatalf("%s mutation did not change merge_group trigger", name)
		}
		if err := checkTriggers([]byte(mutated), want); err == nil {
			t.Fatalf("%s trigger regression was accepted", name)
		}
	}
}
