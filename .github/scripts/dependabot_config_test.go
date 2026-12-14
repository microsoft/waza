package scripts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	dependabotGroupName         = "waza-dependencies"
	dependabotWorkflowSentinel  = "github-actions:/"
	dependabotWorkflowDirectory = ".github/workflows"
)

type dependabotConfig struct {
	Version              int                        `yaml:"version"`
	MultiEcosystemGroups map[string]dependabotGroup `yaml:"multi-ecosystem-groups"`
	Updates              []dependabotUpdate         `yaml:"updates"`
}

type dependabotGroup struct {
	Schedule dependabotSchedule `yaml:"schedule"`
}

type dependabotSchedule struct {
	Interval string `yaml:"interval"`
	Day      string `yaml:"day"`
}

type dependabotUpdate struct {
	PackageEcosystem    string              `yaml:"package-ecosystem"`
	Directory           string              `yaml:"directory"`
	Labels              []string            `yaml:"labels"`
	Patterns            []string            `yaml:"patterns"`
	MultiEcosystemGroup string              `yaml:"multi-ecosystem-group"`
	Schedule            *dependabotSchedule `yaml:"schedule,omitempty"`
	Cooldown            *dependabotCooldown `yaml:"cooldown,omitempty"`
}

type dependabotCooldown struct {
	DefaultDays int `yaml:"default-days"`
}

type dependabotUpdateKey struct {
	ecosystem string
	directory string
}

func validateDependabotConfig(source []byte, manifests []string) error {
	config, err := decodeDependabotConfig(source)
	if err != nil {
		return err
	}
	if err := validateDependabotGroup(config); err != nil {
		return err
	}
	expected, err := expectedDependabotUpdates(manifests)
	if err != nil {
		return err
	}
	configured := make(map[dependabotUpdateKey]struct{}, len(config.Updates))
	for index, update := range config.Updates {
		key, err := validateDependabotUpdate(update)
		if err != nil {
			return fmt.Errorf("Dependabot update %d: %w", index, err)
		}
		if _, duplicate := configured[key]; duplicate {
			return fmt.Errorf("Dependabot update %d duplicates %s %s", index, key.ecosystem, key.directory)
		}
		configured[key] = struct{}{}
		if _, ok := expected[key]; !ok {
			return fmt.Errorf("Dependabot update %s %s has no matching manifest or workflow source", key.ecosystem, key.directory)
		}
	}
	return validateDependabotCoverage(expected, configured)
}

func decodeDependabotConfig(source []byte) (dependabotConfig, error) {
	var config dependabotConfig
	decoder := yaml.NewDecoder(bytes.NewReader(source))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return config, fmt.Errorf("decode Dependabot config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return config, fmt.Errorf("Dependabot config must contain exactly one YAML document")
		}
		return config, fmt.Errorf("decode Dependabot config: %w", err)
	}
	return config, nil
}

func validateDependabotGroup(config dependabotConfig) error {
	if config.Version != 2 {
		return fmt.Errorf("Dependabot version must be 2")
	}
	if len(config.MultiEcosystemGroups) != 1 {
		return fmt.Errorf("Dependabot config must define exactly one multi-ecosystem group")
	}
	group, ok := config.MultiEcosystemGroups[dependabotGroupName]
	if !ok {
		return fmt.Errorf("Dependabot group %q is required", dependabotGroupName)
	}
	if group.Schedule.Interval != "weekly" || group.Schedule.Day != "monday" {
		return fmt.Errorf("Dependabot group %q must run weekly on monday", dependabotGroupName)
	}
	return nil
}

func validateDependabotUpdate(update dependabotUpdate) (dependabotUpdateKey, error) {
	key := dependabotUpdateKey{ecosystem: update.PackageEcosystem, directory: update.Directory}
	if update.MultiEcosystemGroup != dependabotGroupName {
		return key, fmt.Errorf("%s %s must use group %q", key.ecosystem, key.directory, dependabotGroupName)
	}
	if !reflect.DeepEqual(update.Patterns, []string{"*"}) {
		return key, fmt.Errorf("%s %s patterns must be exactly [\"*\"]", key.ecosystem, key.directory)
	}
	if !slices.Contains(update.Labels, "dependencies") {
		return key, fmt.Errorf("%s %s must retain the dependencies label", key.ecosystem, key.directory)
	}
	if update.Schedule != nil {
		return key, fmt.Errorf("%s %s must not define its own schedule", key.ecosystem, key.directory)
	}
	if key.ecosystem == "github-actions" && key.directory == "/" &&
		(update.Cooldown == nil || update.Cooldown.DefaultDays != 7) {
		return key, fmt.Errorf("github-actions / must retain cooldown default-days 7")
	}
	return key, nil
}

func validateDependabotCoverage(expected, configured map[dependabotUpdateKey]struct{}) error {
	for key := range expected {
		if _, ok := configured[key]; !ok {
			return fmt.Errorf("Dependabot config does not cover %s %s", key.ecosystem, key.directory)
		}
	}
	return nil
}

func expectedDependabotUpdates(manifests []string) (map[dependabotUpdateKey]struct{}, error) {
	expected := make(map[dependabotUpdateKey]struct{}, len(manifests)+1)
	for _, manifest := range manifests {
		if manifest == dependabotWorkflowSentinel {
			expected[dependabotUpdateKey{ecosystem: "github-actions", directory: "/"}] = struct{}{}
			continue
		}
		normalized := filepath.ToSlash(filepath.Clean(manifest))
		if normalized == "." || strings.HasPrefix(normalized, "../") || filepath.IsAbs(manifest) {
			return nil, fmt.Errorf("invalid discovered manifest %q", manifest)
		}
		var ecosystem string
		switch filepath.Base(manifest) {
		case "go.mod":
			ecosystem = "gomod"
		case "package-lock.json":
			ecosystem = "npm"
		default:
			continue
		}
		directory := filepath.ToSlash(filepath.Dir(manifest))
		if directory == "." {
			directory = "/"
		} else {
			directory = "/" + strings.TrimPrefix(directory, "./")
		}
		expected[dependabotUpdateKey{ecosystem: ecosystem, directory: directory}] = struct{}{}
	}
	return expected, nil
}

func discoverDependabotManifests(root string) ([]string, error) {
	var manifests []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.Clean(relative)
		if entry.IsDir() && relative != "." {
			base := entry.Name()
			normalized := filepath.ToSlash(relative)
			if base == ".git" || base == "node_modules" || base == "testdata" ||
				normalized == ".squad/templates" {
				return filepath.SkipDir
			}
			return nil
		}
		// Dockerfiles and .docs/requirements.txt are intentionally unmanaged.
		// Only Go and npm lock manifests participate in this native rollup.
		if !entry.IsDir() && (entry.Name() == "go.mod" || entry.Name() == "package-lock.json") {
			manifests = append(manifests, filepath.ToSlash(relative))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(manifests)
	return manifests, nil
}

func discoverDependabotCoverage(root string) ([]string, error) {
	manifests, err := discoverDependabotManifests(root)
	if err != nil {
		return nil, err
	}
	workflows, err := os.Stat(filepath.Join(root, filepath.FromSlash(dependabotWorkflowDirectory)))
	switch {
	case err == nil && workflows.IsDir():
		manifests = append(manifests, dependabotWorkflowSentinel)
	case err != nil && !os.IsNotExist(err):
		return nil, err
	}
	slices.Sort(manifests)
	return manifests, nil
}

func TestDependabotConfig(t *testing.T) {
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	source, err := os.ReadFile(filepath.Join(repoRoot, ".github", "dependabot.yml"))
	require.NoError(t, err)
	manifests, err := discoverDependabotCoverage(repoRoot)
	require.NoError(t, err)
	require.Equal(t, []string{
		".adc-sdk/go.mod",
		"github-actions:/",
		"go.mod",
		"site/package-lock.json",
		"web/package-lock.json",
	}, manifests)

	for _, variant := range dependabotLineEndings(source) {
		t.Run("line-endings="+variant.name, func(t *testing.T) {
			require.NoError(t, validateDependabotConfig(variant.source, manifests))
			testDependabotMutations(t, variant.source, manifests)
		})
	}
}

func testDependabotMutations(t *testing.T, source []byte, manifests []string) {
	t.Helper()
	firstUpdate := `  - package-ecosystem: "gomod"
    directory: "/"
    labels: ["dependencies"]
    patterns: ["*"]
    multi-ecosystem-group: "waza-dependencies"
`
	for _, mutation := range []struct {
		name   string
		mutate func(*testing.T, []byte, []string) ([]byte, []string)
	}{
		{"remove-group-membership", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "    multi-ecosystem-group: \"waza-dependencies\"\n", ""), manifests
		}},
		{"narrow-patterns", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "    patterns: [\"*\"]", "    patterns: [\"github.com/*\"]"), manifests
		}},
		{"per-entry-schedule", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "    directory: \"/\"\n", "    directory: \"/\"\n    schedule:\n      interval: \"weekly\"\n"), manifests
		}},
		{"add-ignore", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "    multi-ecosystem-group: \"waza-dependencies\"\n", "    multi-ecosystem-group: \"waza-dependencies\"\n    ignore:\n      - dependency-name: \"example\"\n"), manifests
		}},
		{"change-group-day", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "      day: \"monday\"", "      day: \"tuesday\""), manifests
		}},
		{"remove-cooldown", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "    cooldown:\n      default-days: 7\n", ""), manifests
		}},
		{"remove-label", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "    labels: [\"dependencies\"]", "    labels: []"), manifests
		}},
		{"duplicate-entry", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return append(source, dependabotNewlineBytes(source, firstUpdate)...), manifests
		}},
		{"uncovered-manifest", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			changed := append(bytes.Clone(source), dependabotNewlineBytes(source, "# synthetic uncovered manifest\n")...)
			return changed, append(slices.Clone(manifests), "newpkg/package-lock.json")
		}},
		{"stale-directory", func(t *testing.T, source []byte, manifests []string) ([]byte, []string) {
			return replaceDependabotText(t, source, "    directory: \"/site\"", "    directory: \"/missing\""), manifests
		}},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			changed, changedManifests := mutation.mutate(t, source, manifests)
			require.NotEqual(t, source, changed, "mutation must change production Dependabot config text")
			require.Error(t, validateDependabotConfig(changed, changedManifests), "unsafe mutation was admitted")
		})
	}
}

func dependabotLineEndings(source []byte) []struct {
	name   string
	source []byte
} {
	lf := strings.ReplaceAll(string(source), "\r\n", "\n")
	return []struct {
		name   string
		source []byte
	}{
		{name: "LF", source: []byte(lf)},
		{name: "CRLF", source: []byte(strings.ReplaceAll(lf, "\n", "\r\n"))},
	}
}

func replaceDependabotText(t *testing.T, source []byte, old, replacement string) []byte {
	t.Helper()
	changed := bytes.Replace(source, dependabotNewlineBytes(source, old), dependabotNewlineBytes(source, replacement), 1)
	require.NotEqual(t, source, changed, "mutation did not alter production Dependabot config")
	return changed
}

func dependabotNewlineBytes(source []byte, text string) []byte {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	if bytes.Contains(source, []byte("\r\n")) {
		return []byte(strings.ReplaceAll(normalized, "\n", "\r\n"))
	}
	return []byte(normalized)
}

// npmPublicRegistryHost is the only tarball host Dependabot and CI can reach
// without credentials. Lockfiles regenerated through an authenticated mirror
// otherwise record mirror URLs that Dependabot cannot resolve.
const npmPublicRegistryHost = "registry.npmjs.org"

func validateLockfileRegistry(source []byte) error {
	var lockfile struct {
		Packages map[string]struct {
			Resolved string `json:"resolved"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(source, &lockfile); err != nil {
		return fmt.Errorf("decode package-lock.json: %w", err)
	}
	if len(lockfile.Packages) == 0 {
		return fmt.Errorf("package-lock.json has no packages")
	}
	for name, entry := range lockfile.Packages {
		if entry.Resolved == "" {
			continue
		}
		resolved, err := url.Parse(entry.Resolved)
		if err != nil {
			return fmt.Errorf("%s: invalid resolved URL: %w", name, err)
		}
		if resolved.Scheme != "https" || resolved.Host != npmPublicRegistryHost {
			return fmt.Errorf("%s resolves to %s://%s, want https://%s", name, resolved.Scheme, resolved.Host, npmPublicRegistryHost)
		}
	}
	return nil
}

func TestDependabotLockfilesUsePublicRegistry(t *testing.T) {
	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	manifests, err := discoverDependabotManifests(repoRoot)
	require.NoError(t, err)
	checked := 0
	for _, manifest := range manifests {
		if filepath.Base(manifest) != "package-lock.json" {
			continue
		}
		source, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(manifest)))
		require.NoError(t, err)
		require.NoError(t, validateLockfileRegistry(source), manifest)
		checked++
	}
	require.Equal(t, 2, checked, "expected the site and web lockfiles")

	const good = `{"packages":{"":{},"node_modules/a":{"resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz"},"node_modules/b":{"link":true}}}`
	require.NoError(t, validateLockfileRegistry([]byte(good)))
	for name, bad := range map[string]string{
		"private-mirror": strings.Replace(good, "https://registry.npmjs.org/", "https://ms-feed-25.pkgs.visualstudio.com/1es-public/_packaging/npm-public/npm/registry/", 1),
		"insecure":       strings.Replace(good, "https://", "http://", 1),
		"no-packages":    `{"packages":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			require.NotEqual(t, good, bad)
			require.Error(t, validateLockfileRegistry([]byte(bad)))
		})
	}
}
