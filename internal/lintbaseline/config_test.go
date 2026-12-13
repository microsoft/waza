package lintbaseline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFullTreeCoverageConfig(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".golangci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	current := strings.ReplaceAll(string(data), "\r\n", "\n")
	root := fixtureDirectory(t)
	check := func(config string) error {
		t.Helper()
		writeFixture(t, root, ".golangci.yml", config)
		return CheckConfig(root)
	}
	if err := check(current); err != nil {
		t.Fatalf("current production config: %v", err)
	}
	for _, name := range []string{
		"errcheck", "govet", "ineffassign", "misspell", "unconvert", "unused",
		"staticcheck", "nolintlint", "godox", "gocyclo", "errorlint", "gofmt", "goimports",
	} {
		t.Run("remove-"+name, func(t *testing.T) {
			mutated := strings.Replace(current, "    - "+name+"\n", "", 1)
			if mutated == current {
				t.Fatal("removal did not change production configuration")
			}
			if err := check(mutated); err == nil {
				t.Fatalf("admitted missing %s", name)
			}
		})
	}
	for _, section := range []string{"linters", "formatters"} {
		for _, field := range []string{
			"default: none", "disable: [govet]", "presets: []",
			"exclusions: {}", "exclusions:\n    presets: [comments]",
			"exclusions:\n    rules:\n      - path: .*",
			"exclusions:\n    paths: [.*]", "exclusions:\n    paths-except: [never]",
			"exclusions:\n    generated: strict", "exclusions:\n    warn-unused: false",
			"exclude: [.*]", "exclude-rules: []", "exclude-dirs: [internal]",
			"exclude-files: [.*]", "exclude-generated: strict", "disable-all: true",
		} {
			t.Run(section+"/"+strings.ReplaceAll(field, "\n", "-"), func(t *testing.T) {
				mutated := strings.Replace(current, section+":\n", section+":\n  "+field+"\n", 1)
				if err := check(mutated); err == nil {
					t.Fatalf("admitted alternate coverage field %s", field)
				}
			})
		}
	}
	testCoverageConfigMutations(t, current, check)
	if err := check(current); err != nil {
		t.Fatalf("restored production config: %v", err)
	}
}

func testCoverageConfigMutations(t *testing.T, current string, check func(string) error) {
	t.Helper()
	for _, tc := range []struct{ name, old, replacement string }{
		{"duplicate-linter", "    - errcheck\n", "    - errcheck\n    - errcheck\n"},
		{"extra-linter", "    - errcheck\n", "    - errcheck\n    - revive\n"},
		{"duplicate-formatter", "    - gofmt\n", "    - gofmt\n    - gofmt\n"},
		{"extra-formatter", "    - gofmt\n", "    - gofmt\n    - gofumpt\n"},
		{"duplicate-key", "version: \"2\"", "version: \"2\"\nversion: \"2\""},
		{"unknown-root", "version: \"2\"", "version: \"2\"\nunknown: true"},
		{"legacy-issues", "issues:\n", "issues:\n  exclude: [.*]\n"},
		{"revision-scope", "issues:\n", "issues:\n  new-from-rev: HEAD\n"},
		{"tests-off", "tests: true", "tests: false"},
		{"tests-string", "tests: true", "tests: \"true\""},
		{"tests-null", "tests: true", "tests: null"},
		{"threshold", "min-complexity: 15", "min-complexity: 16"},
		{"errcheck-assertions", "check-type-assertions: true", "check-type-assertions: false"},
		{"errcheck-excludes", "errcheck:\n", "errcheck:\n      exclude-functions: [os.Close]\n"},
		{"errcheck-default-excludes", "errcheck:\n", "errcheck:\n      disable-default-exclusions: false\n"},
		{"misspell-ignore", "locale: US", "locale: US\n      ignore-rules: [.*]"},
		{"staticcheck-disable", "settings:\n", "settings:\n    staticcheck:\n      checks: [-all]\n"},
		{"godox-keywords", "settings:\n", "settings:\n    godox:\n      keywords: []\n"},
		{"unused-generated", "settings:\n", "settings:\n    unused:\n      generated-is-used: true\n"},
		{"govet-off", "enable-all: true", "enable-all: false"},
		{"govet-disable-all", "enable-all: true", "enable-all: true\n      disable-all: true"},
		{"govet-disable", "        - shadow", "        - shadow\n        - printf"},
		{"nolint-unused", "allow-unused: false", "allow-unused: true"},
		{"nolint-specific", "require-specific: true", "require-specific: false"},
		{"nolint-explanation", "require-explanation: true", "require-explanation: false"},
		{"run-path", "run:\n", "run:\n  skip-dirs: [internal]\n"},
		{"run-file", "run:\n", "run:\n  skip-files: [.*]\n"},
		{"run-build-tags", "run:\n", "run:\n  build-tags: [ignore]\n"},
		{"run-go-version", "run:\n", "run:\n  go: '1.26'\n"},
		{"run-exit-code", "run:\n", "run:\n  issues-exit-code: 0\n"},
		{"severity", "version: \"2\"", "version: \"2\"\nseverity:\n  default: info"},
		{"output", "version: \"2\"", "version: \"2\"\noutput:\n  formats: {}"},
		{"issue-limit", "max-same-issues: 0", "max-same-issues: 1"},
		{"deduplicate", "uniq-by-line: false", "uniq-by-line: true"},
		{"legacy-linters-settings", "version: \"2\"", "version: \"2\"\nlinters-settings: {}"},
		{"formatter-settings", "formatters:\n", "formatters:\n  settings:\n    goimports:\n      local-prefixes: []\n"},
		{"anchor", "issues:\n", "issues: &reporting\n"},
		{"merge", "issues:\n", "issues:\n  <<: {max-same-issues: 0}\n"},
		{"alias", "tests: true", "tests: *missing"},
		{"custom-tag", "version: \"2\"", "version: !ignored \"2\""},
		{"second-document", "version: \"2\"", "---\n{}\n---\nversion: \"2\""},
		{"malformed", "version: \"2\"", "version: ["},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := strings.Replace(current, tc.old, tc.replacement, 1)
			if mutated == current {
				t.Fatal("mutation did not change production configuration")
			}
			if err := check(mutated); err == nil {
				t.Fatal("admitted weakened or malformed coverage configuration")
			}
		})
	}
	reordered := strings.Replace(current, "    - errcheck\n    - govet", "    - govet\n    - errcheck", 1)
	reordered = strings.Replace(reordered, "    - gofmt\n    - goimports", "    - goimports\n    - gofmt", 1)
	if err := check(reordered); err != nil {
		t.Fatalf("equivalent enabled sets: %v", err)
	}
}
