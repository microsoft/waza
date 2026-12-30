package scripts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReleaseCommittedVersionAdmission(t *testing.T) {
	kit := extensionKitVersion(t)
	for _, tc := range []struct {
		name, version, manifest string
		ok                      bool
	}{
		{"canonical", "1.2.3\n", "version: 1.2.3\n", true},
		{"quoted", "1.2.3\n", "version: \"1.2.3\" # release\n", true},
		{"single-quoted-crlf", "1.2.3\n", "version: '1.2.3'\r\n", true},
		{"wrong-file", "9.9.9\n", "version: 1.2.3\n", false},
		{"wrong-manifest", "1.2.3\n", "version: 9.9.9\n", false},
		{"empty-file", "", "version: 1.2.3\n", false},
		{"missing-field", "1.2.3\n", "id: microsoft.azd.waza\n", false},
		{"duplicate-field", "1.2.3\n", "version: 1.2.3\nversion: 9.9.9\n", false},
		{"matching-output-error", "1.2.3\n", "version: 1.2.3\n", false},
		{"matching-manifest-read-error", "1.2.3\n", "version: 1.2.3\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := validExtensionPrepare(kit)
			run.version, run.manifest = tc.version, tc.manifest
			if tc.name == "matching-output-error" {
				run.inject = failingReleaseCommand("cat", "version.txt")
			}
			if tc.name == "matching-manifest-read-error" {
				run.inject = `
sed() {
  command sed "$@" || return
  for arg in "$@"; do
    if [ "$arg" = extension.yaml ]; then
      printf failed > manifest-read-failed
      return 73
    fi
  done
}
`
			}
			result := runExtensionPrepare(t, run)
			if (result.err == nil) != tc.ok {
				t.Fatalf("committed metadata %s: %v\n%s", tc.name, result.err, result.output)
			}
			for path, expected := range map[string]string{"version.txt": tc.version, "extension.yaml": tc.manifest} {
				content, err := os.ReadFile(filepath.Join(result.dir, path))
				if err != nil || string(content) != expected {
					t.Fatalf("publication repaired source %s: %q, %v", path, content, err)
				}
			}
			if !tc.ok && result.calls != "" {
				t.Fatalf("metadata failure reached the Extensions Kit:\n%s", result.calls)
			}
			if tc.name == "matching-output-error" {
				assertReleaseFailureObserved(t, result.dir)
			}
			if tc.name == "matching-manifest-read-error" {
				if _, err := os.Stat(filepath.Join(result.dir, "manifest-read-failed")); err != nil {
					t.Fatalf("production manifest sed failure was not exercised: %v", err)
				}
			}
		})
	}
}
