package scripts

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const goModDownloadCommand = "sh .github/scripts/go_mod_download.sh"

var (
	rawGoModDownload  = regexp.MustCompile(`(?i)\bgo(?:\.exe)?(?:["']?\s+["']?|"\s*,\s*")mod(?:["']?\s+["']?|"\s*,\s*")download\b`)
	shellContinuation = regexp.MustCompile(`\\\r?\n[ \t]*`)
	commentLine       = regexp.MustCompile(`(?m)^[ \t]*#[^\n]*`)
)

func hasRawGoModDownload(command string) bool {
	command = shellContinuation.ReplaceAllString(command, " ")
	return rawGoModDownload.MatchString(commentLine.ReplaceAllString(command, ""))
}

func checkWorkflowDownloads(t *testing.T, path string, node *yaml.Node) {
	t.Helper()
	if node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Value == "run" && value.Kind == yaml.AliasNode {
				value = value.Alias
			}
			if key.Value == "run" && value.Kind == yaml.ScalarNode && hasRawGoModDownload(value.Value) {
				t.Errorf("%s:%d: use %s instead of a raw Go module download", path, key.Line, goModDownloadCommand)
			}
		}
	}
	for _, child := range node.Content {
		checkWorkflowDownloads(t, path, child)
	}
}

func TestGoModDownloadCallSites(t *testing.T) {
	err := filepath.WalkDir("../workflows", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || (!strings.HasSuffix(path, ".yml") && !strings.HasSuffix(path, ".yaml")) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var document yaml.Node
		if err := yaml.Unmarshal(data, &document); err != nil {
			t.Errorf("%s: %v", path, err)
			return nil
		}
		checkWorkflowDownloads(t, path, &document)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../../Dockerfile", "../../examples/runner/container/Dockerfile"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if hasRawGoModDownload(string(data)) {
			t.Errorf("%s: use %s instead of a raw Go module download", path, goModDownloadCommand)
		}
	}
}

func TestGoModDownloadCommandDetection(t *testing.T) {
	for _, command := range []string{
		"go mod download",
		"GOFLAGS=-mod=mod go.exe  mod download golang.org/x/net",
		"set -e\n go mod \\\r\n  download",
		`RUN --mount=type=cache,target=/go/pkg/mod sh -c 'go mod download'`,
		`RUN ["go","mod","download"]`,
	} {
		if !hasRawGoModDownload(command) {
			t.Errorf("raw download not detected: %q", command)
		}
	}
	for _, command := range []string{
		goModDownloadCommand + " golang.org/x/net golang.org/x/sys",
		"# Do not run go mod download here\ngo mod verify",
	} {
		if hasRawGoModDownload(command) {
			t.Errorf("unexpected raw download: %q", command)
		}
	}
}
