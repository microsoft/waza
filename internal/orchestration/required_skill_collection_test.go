package orchestration

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

type requiredDefinitionFixture struct {
	path    string
	content string
}

func writeRequiredDefinition(t *testing.T, root, path, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	return full
}

func symlinkRequiredDefinition(t *testing.T, target, path string) {
	t.Helper()
	const windowsPrivilegeNotHeld = syscall.Errno(1314)
	err := os.Symlink(target, path)
	if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, windowsPrivilegeNotHeld)) {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, err)
}

func TestRequiredSkillCollectionPrecedence(t *testing.T) {
	const skill = "---\nname: wanted\ndescription: Valid\n---\nBody\n"
	const other = "---\nname: other\ndescription: Valid\n---\nBody\n"
	for _, tc := range []struct {
		name        string
		required    string
		files       []requiredDefinitionFixture
		selected    string
		missing     bool
		runtimeFail bool
	}{
		{"child skill", "wanted", []requiredDefinitionFixture{{"collection/child/SKILL.md", skill}}, "collection/child/SKILL.md", false, false},
		{"child agent", "wanted", []requiredDefinitionFixture{{"collection/child/review.agent.md", skill}}, "collection/child/review.agent.md", false, false},
		{"direct agent", "wanted", []requiredDefinitionFixture{{"collection/first.agent.md", skill}, {"collection/child/SKILL.md", other}}, "collection/first.agent.md", false, false},
		{"nonmatching agent permits child", "wanted", []requiredDefinitionFixture{{"collection/first.agent.md", other}, {"collection/child/SKILL.md", skill}}, "collection/child/SKILL.md", false, false},
		{"matching among agents", "wanted", []requiredDefinitionFixture{{"collection/a.agent.md", other}, {"collection/b.agent.md", skill}}, "collection/b.agent.md", false, false},
		{"direct skill wins", "wanted", []requiredDefinitionFixture{{"collection/SKILL.md", skill}, {"collection/first.agent.md", skill}, {"collection/child/SKILL.md", skill}}, "collection/SKILL.md", false, false},
		{"direct skill blocks child", "wanted", []requiredDefinitionFixture{{"collection/SKILL.md", other}, {"collection/child/SKILL.md", skill}}, "", true, false},
		{"skill basename fallback", "child", []requiredDefinitionFixture{{"collection/child/SKILL.md", "Body without frontmatter\n"}}, "collection/child/SKILL.md", false, false},
		{"agent basename fallback", "review", []requiredDefinitionFixture{{"collection/child/review.agent.md", "---\ndescription: Valid\n---\nBody\n"}}, "collection/child/review.agent.md", false, false},
		{"case insensitive", "WaNtEd", []requiredDefinitionFixture{{"collection/child/SKILL.md", skill}}, "collection/child/SKILL.md", false, false},
		{"case insensitive agent", "WaNtEd", []requiredDefinitionFixture{{"collection/review.agent.md", skill}}, "collection/review.agent.md", false, false},
		{"empty skill has no fallback", "child", []requiredDefinitionFixture{{"collection/child/SKILL.md", ""}}, "", true, false},
		{"malformed agent blocks child", "wanted", []requiredDefinitionFixture{{"collection/a.agent.md", "---\nname: [private-payload\n---\n"}, {"collection/child/SKILL.md", skill}}, "", true, true},
		{"malformed agent blocks later agent", "wanted", []requiredDefinitionFixture{{"collection/a.agent.md", "---\nname: [private-payload\n---\n"}, {"collection/b.agent.md", skill}}, "", true, true},
		{"matched agent precedes later malformed agent", "wanted", []requiredDefinitionFixture{{"collection/a.agent.md", skill}, {"collection/b.agent.md", "---\nname: [private-payload\n---\n"}}, "collection/a.agent.md", false, false},
		{"malformed skill has no fallback", "child", []requiredDefinitionFixture{{"collection/child/SKILL.md", "---\nname: [private-payload\n---\n"}}, "", true, false},
		{"missing", "wanted", []requiredDefinitionFixture{{"collection/child/SKILL.md", other}}, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, file := range tc.files {
				writeRequiredDefinition(t, root, file.path, file.content)
			}
			spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
				SkillPaths: []string{"collection"}, RequiredSkills: []string{tc.required},
			}}
			runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(root)), nil)
			runErr := runner.validateRequiredSkills()
			offlineErr := ValidateRequiredSkillConfiguration(spec, root)
			if tc.missing {
				require.ErrorContains(t, runErr, "required skills not found")
				require.ErrorContains(t, offlineErr, "required skills not found")
			} else {
				require.NoError(t, runErr)
				require.NoError(t, offlineErr)
			}
			selected, err := execution.ResolveSkillDefinitionPath([]string{filepath.Join(root, "collection")}, tc.required)
			if tc.runtimeFail {
				var parseErr *execution.AgentDefinitionParseError
				require.ErrorAs(t, err, &parseErr)
			} else {
				require.NoError(t, err)
			}
			if tc.selected != "" && !tc.runtimeFail {
				require.Equal(t, filepath.Join(root, filepath.FromSlash(tc.selected)), selected)
			} else if !tc.runtimeFail && tc.name != "malformed skill has no fallback" && tc.name != "empty skill has no fallback" {
				require.Empty(t, selected)
			}
		})
	}
}

func TestRequiredSkillAgentWhitespacePreservesAdmissionRuntimeAsymmetry(t *testing.T) {
	for _, tc := range []struct {
		name, frontmatter, admitted, raw string
	}{
		{"padded name", " Wanted ", "wAnTeD", " Wanted "},
		{"whitespace-only name", " ", "review", " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := writeRequiredDefinition(t, root, "collection/review.agent.md", "---\nname: '"+tc.frontmatter+"'\n---\nBody\n")
			spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
				SkillPaths: []string{"collection"}, RequiredSkills: []string{tc.admitted},
			}}
			require.NoError(t, ValidateRequiredSkillConfiguration(spec, root))
			require.NoError(t, NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(root)), nil).validateRequiredSkills())
			dirs := []string{filepath.Join(root, "collection")}
			selected, err := execution.ResolveSkillDefinitionPath(dirs, tc.admitted)
			require.NoError(t, err)
			require.Empty(t, selected, "runtime preserves the raw name rather than the admission name")
			for _, raw := range []string{tc.raw, strings.ToLower(tc.raw)} {
				selected, err = execution.ResolveSkillDefinitionPath(dirs, raw)
				require.NoError(t, err)
				require.Equal(t, path, selected, "runtime retains case-insensitive matching against the raw frontmatter name")
			}
		})
	}
}

func TestRequiredSkillCollectionExcludesNestedAndReservedDirectories(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct{ path, name string }{
		{"collection/.hidden/SKILL.md", "hidden"},
		{"collection/node_modules/SKILL.md", "node"},
		{"collection/vendor/SKILL.md", "vendor"},
		{"collection/outer/grandchild/SKILL.md", "grandchild"},
	} {
		writeRequiredDefinition(t, root, tc.path, "---\nname: "+tc.name+"\n---\nBody\n")
		spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
			SkillPaths: []string{"collection"}, RequiredSkills: []string{tc.name},
		}}
		require.ErrorContains(t, ValidateRequiredSkillConfiguration(spec, root), "required skills not found")
		path, err := execution.ResolveSkillDefinitionPath([]string{filepath.Join(root, "collection")}, tc.name)
		require.NoError(t, err)
		require.Empty(t, path)
	}
}

func TestRequiredSkillMetacharacterDirectoryPreservesHarborScope(t *testing.T) {
	root := t.TempDir()
	const definitionPath = "collection[1]/wanted/SKILL.md"
	const definition = "---\nname: wanted\n---\nBody\n"
	writeRequiredDefinition(t, root, definitionPath, definition)
	spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
		SkillPaths: []string{"collection[1]"}, RequiredSkills: []string{"wanted"},
	}}

	require.NoError(t, ValidateRequiredSkillConfiguration(spec, root))
	require.NoError(t, NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(root)), nil).validateRequiredSkills())
	selected, err := execution.ResolveSkillDefinitionPath([]string{filepath.Join(root, "collection[1]")}, "wanted")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, filepath.FromSlash(definitionPath)), selected)
	require.NoError(t, ValidateRequiredSkillConfigurationForSkillFiles(spec, root))

	siblingOnly := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(siblingOnly, "collection[1]"), 0o700))
	writeRequiredDefinition(t, siblingOnly, "collection1/wanted/SKILL.md", definition)
	require.ErrorContains(t, ValidateRequiredSkillConfiguration(spec, siblingOnly), "required skills not found")
	require.ErrorContains(t, ValidateRequiredSkillConfigurationForSkillFiles(spec, siblingOnly), "required skills not found")
}

func TestRequiredSkillWarningsDoNotExposeMalformedContent(t *testing.T) {
	for _, name := range []string{"SKILL.md", "child.agent.md"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeRequiredDefinition(t, root, "collection/child/"+name, "---\nname: [private-payload\n---\n")
			spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
				SkillPaths: []string{"collection"}, RequiredSkills: []string{"child"},
			}}

			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			require.ErrorContains(t, ValidateRequiredSkillConfiguration(spec, root), "required skills not found")
			require.Contains(t, output.String(), "skipping malformed definition")
			require.NotContains(t, output.String(), "private-payload")

			warnings, err := os.CreateTemp(root, "runtime-warnings")
			require.NoError(t, err)
			runner := NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(root)), nil)
			runErr := func() error {
				stderr := os.Stderr
				os.Stderr = warnings
				defer func() { os.Stderr = stderr }()
				return runner.validateRequiredSkills()
			}()
			require.NoError(t, warnings.Close())
			require.ErrorContains(t, runErr, "required skills not found")
			warningBytes, err := os.ReadFile(warnings.Name())
			require.NoError(t, err)
			require.Contains(t, string(warningBytes), "skipping malformed skill definition")
			require.NotContains(t, string(warningBytes), "private-payload")
			require.NotContains(t, runErr.Error(), "private-payload")
		})
	}
}

func TestRequiredSkillNonRegularDefinitionIsNotRead(t *testing.T) {
	for _, name := range []string{"SKILL.md", "broken.agent.md"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "collection", "child", name)
			if name == "SKILL.md" {
				require.NoError(t, os.MkdirAll(path, 0o700))
			} else {
				target := filepath.Join(root, "directory")
				require.NoError(t, os.MkdirAll(target, 0o700))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				symlinkRequiredDefinition(t, target, path)
			}
			var reports []error
			_, err := discoverSkillsWithReporter([]string{filepath.Join(root, "collection")}, nil, func(candidate string) ([]byte, error) {
				require.NotEqual(t, path, candidate, "non-regular definitions must not be opened")
				return readSkillDefinition(candidate)
			}, func(_ string, err error) {
				reports = append(reports, err)
			})
			require.NoError(t, err)
			require.Len(t, reports, 1)
			var readErr *definitionReadError
			require.ErrorAs(t, reports[0], &readErr)
			require.Equal(t, path, readErr.path)
			require.ErrorContains(t, readErr, "not a regular file")
			spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
				SkillPaths: []string{"collection"}, RequiredSkills: []string{"child"},
			}}
			require.ErrorAs(t, ValidateRequiredSkillConfiguration(spec, root), &readErr)
		})
	}
}

func TestRequiredSkillAgentDirectoryIsTraversed(t *testing.T) {
	root := t.TempDir()
	path := writeRequiredDefinition(t, root, "collection/folder.agent.md/SKILL.md", "---\nname: wanted\n---\nBody\n")
	spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
		SkillPaths: []string{"collection"}, RequiredSkills: []string{"wanted"},
	}}
	require.NoError(t, ValidateRequiredSkillConfiguration(spec, root))
	require.NoError(t, NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(root)), nil).validateRequiredSkills())
	selected, err := execution.ResolveSkillDefinitionPath([]string{filepath.Join(root, "collection")}, "wanted")
	require.NoError(t, err)
	require.Equal(t, path, selected)
}

func TestRequiredSkillAgentDiagnosticsStopAtFirstMalformed(t *testing.T) {
	root := t.TempDir()
	writeRequiredDefinition(t, root, "collection/a.agent.md", "---\nname: [private-payload\n---\n")
	unreadable := writeRequiredDefinition(t, root, "collection/b.agent.md", "Body\n")
	writeRequiredDefinition(t, root, "collection/c.agent.md", "---\nname: [another-private-payload\n---\n")
	wanted := writeRequiredDefinition(t, root, "collection/d.agent.md", "---\nname: wanted\n---\nBody\n")
	writeRequiredDefinition(t, root, "collection/child/SKILL.md", "---\nname: child-only\n---\nBody\n")
	var paths []string
	var reports []error
	discovered, err := discoverSkillsWithReporter([]string{filepath.Join(root, "collection")}, nil, func(path string) ([]byte, error) {
		if path == unreadable {
			return nil, &definitionReadError{path: path, err: os.ErrPermission}
		}
		return readSkillDefinition(path)
	}, func(path string, err error) {
		paths = append(paths, path)
		reports = append(reports, err)
	})
	require.NoError(t, err)
	require.Empty(t, discovered)
	require.NotContains(t, discovered, "child-only")
	require.Len(t, reports, 1)
	require.Equal(t, filepath.Join(root, "collection", "a.agent.md"), paths[0])
	require.NotContains(t, paths, unreadable)
	require.NotContains(t, paths, wanted)
}

func TestRequiredSkillAgentReadErrorsDoNotMaskWarnings(t *testing.T) {
	root := t.TempDir()
	writeRequiredDefinition(t, root, "malformed/a.agent.md", "---\nname: [private-payload\n---\n")
	target := filepath.Join(root, "directory")
	require.NoError(t, os.Mkdir(target, 0o700))
	link := filepath.Join(root, "unreadable", "b.agent.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
	symlinkRequiredDefinition(t, target, link)
	writeRequiredDefinition(t, root, "good/wanted.agent.md", "---\nname: wanted\n---\nBody\n")
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
		SkillPaths: []string{"malformed", "unreadable", "good"}, RequiredSkills: []string{"wanted"},
	}}
	err := ValidateRequiredSkillConfiguration(spec, root)
	var readErr *definitionReadError
	require.ErrorAs(t, err, &readErr)
	require.Equal(t, link, readErr.path)
	require.ErrorContains(t, err, "not a regular file")
	require.Equal(t, 1, strings.Count(output.String(), "skipping malformed definition"))
	require.NotContains(t, output.String()+err.Error(), "private-payload")
}

func TestRequiredSkillUnreadableDefinitionIsReported(t *testing.T) {
	root := t.TempDir()
	path := writeRequiredDefinition(t, root, "collection/child/SKILL.md", "---\nname: wanted\n---\nBody\n")
	var reports []error
	reads := 0
	discovered, err := discoverSkillsWithReporter([]string{filepath.Join(root, "collection")}, nil, func(candidate string) ([]byte, error) {
		require.Equal(t, path, candidate)
		reads++
		return nil, &definitionReadError{path: candidate, err: os.ErrPermission}
	}, func(_ string, err error) {
		reports = append(reports, err)
	})
	require.NoError(t, err)
	require.Equal(t, 1, reads)
	require.Empty(t, discovered)
	require.Len(t, reports, 1)
	require.ErrorIs(t, reports[0], os.ErrPermission)

	discovered, err = discoverSkillsWithReporter([]string{filepath.Join(root, "collection")}, nil, readSkillDefinition, nil)
	require.NoError(t, err)
	require.Equal(t, path, discovered["wanted"])
}

func TestRequiredSkillDefinitionSymlink(t *testing.T) {
	for _, name := range []string{"SKILL.md", "wanted.agent.md"} {
		for _, child := range []bool{false, true} {
			t.Run(name+"/child="+map[bool]string{true: "yes", false: "no"}[child], func(t *testing.T) {
				root := t.TempDir()
				target := writeRequiredDefinition(t, root, "source/definition.md", "---\nname: wanted\ndescription: Valid\n---\nBody\n")
				dir := filepath.Join(root, "collection")
				if child {
					dir = filepath.Join(dir, "wanted")
				}
				require.NoError(t, os.MkdirAll(dir, 0o700))
				path := filepath.Join(dir, name)
				symlinkRequiredDefinition(t, target, path)
				spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
					SkillPaths: []string{"collection"}, RequiredSkills: []string{"wanted"},
				}}
				require.NoError(t, ValidateRequiredSkillConfiguration(spec, root))
				require.NoError(t, NewEvalRunner(config.NewEvalConfig(spec, config.WithSpecDir(root)), nil).validateRequiredSkills())
				selected, err := execution.ResolveSkillDefinitionPath([]string{filepath.Join(root, "collection")}, "wanted")
				require.NoError(t, err)
				require.Equal(t, path, selected)
			})
		}
	}
}

func TestRequiredSkillDanglingDefinitionSymlinkIsDiagnosed(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "collection", "child")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "SKILL.md")
	symlinkRequiredDefinition(t, filepath.Join(root, "missing"), path)
	spec := &models.EvalSpec{Scenario: "inventory", Config: models.Config{
		SkillPaths: []string{"collection"}, RequiredSkills: []string{"child"},
	}}
	err := ValidateRequiredSkillConfiguration(spec, root)
	var readErr *definitionReadError
	require.ErrorAs(t, err, &readErr)
	require.Equal(t, path, readErr.path)
	require.True(t, errors.Is(err, os.ErrNotExist))
}
