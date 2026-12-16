package preflight

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestInspectDirectoryFixtureAndSymlinkContainment(t *testing.T) {
	path, dir := writeSuite(t, validEval, strings.ReplaceAll(validTask, "  prompt:", "  context: {fixture: fixtures}\n  prompt:"))
	fixtures := filepath.Join(dir, "fixtures")
	require.NoError(t, os.Mkdir(fixtures, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(fixtures, "record.json"), []byte("{}"), 0600))
	require.False(t, Inspect(path, Options{}).Failed(false))
	if runtime.GOOS == "windows" {
		return
	}
	outside := filepath.Join(t.TempDir(), "record.json")
	require.NoError(t, os.WriteFile(outside, []byte("{}"), 0600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "escaping.json")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"),
		[]byte(strings.ReplaceAll(validTask, "  prompt:", "  context: {fixture: escaping.json}\n  prompt:")), 0600))
	require.True(t, hasDiagnostic(Inspect(path, Options{}), "context.fixture", Invalid))
}

func TestInspectRepositorySourceRetainsRuntimeCwdBase(t *testing.T) {
	path, dir := writeSuite(t, validEval, strings.ReplaceAll(validTask, "  prompt:",
		"  repos: [{type: worktree, source: local-repo, dest: repo}]\n  prompt:"))
	cwd := t.TempDir()
	t.Chdir(cwd)
	require.NoError(t, os.Mkdir(filepath.Join(cwd, "local-repo"), 0700))
	r := Inspect(path, Options{})
	require.False(t, r.Failed(false), "%+v", r.Diagnostics)
	require.True(t, hasDiagnostic(r, "repository.revision", Unresolved))
	require.NoError(t, os.Remove(filepath.Join(cwd, "local-repo")))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "local-repo"), 0700))
	require.True(t, hasDiagnostic(Inspect(path, Options{}), "repository.source", Invalid))
}

func TestInspectContextDirectoryResolutionAndTaskPrecedence(t *testing.T) {
	for _, mode := range []string{"default eval fixtures", "CLI relative to cwd", "task overrides CLI"} {
		t.Run(mode, func(t *testing.T) {
			task := strings.ReplaceAll(validTask, "  prompt:",
				"  files: [{path: record.json}]\n  prompt:")
			if mode == "task overrides CLI" {
				task += "\ncontext_dir: task-context\n"
			}
			path, dir := writeSuite(t, validEval, task)
			cwd := t.TempDir()
			t.Chdir(cwd)
			opts := Options{}
			expected := filepath.Join(dir, "fixtures")
			if mode != "default eval fixtures" {
				opts.ContextDir = "cli-context"
				expected = filepath.Join(cwd, opts.ContextDir)
			}
			if mode == "task overrides CLI" {
				expected = filepath.Join(cwd, "task-context")
			}
			require.NoError(t, os.Mkdir(expected, 0700))
			fixture := filepath.Join(expected, "record.json")
			require.NoError(t, os.WriteFile(fixture, []byte("{}"), 0600))
			r := Inspect(path, opts)
			require.False(t, r.Failed(true), "%+v", r.Diagnostics)
			require.Len(t, r.Tasks, 1)
			require.Equal(t, expected, r.Tasks[0].ContextDir)
			require.NoError(t, os.Remove(fixture))
			r = Inspect(path, opts)
			require.True(t, hasDiagnostic(r, "resource.file", Invalid), "%+v", r.Diagnostics)
			require.True(t, r.Failed(false))
		})
	}
}

func TestInspectRequiredSkillsUseEvalDeclarationDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name, config, definition string
		wantInvalid              bool
	}{
		{"missing", "  required_skills: [example]\n  skill_directories: [skills]", "", true},
		{"present", "  required_skills: [example]\n  skill_directories: [skills]", "---\nname: example\ndescription: local\n---\nBody\n", false},
		{"no paths", "  required_skills: [example]", "", true},
		{"globally disabled", "  required_skills: [example]\n  skill_directories: [skills]\n  disabled_skills: ['*']", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, dir := writeSuite(t, strings.ReplaceAll(validEval, "  model: harness", "  model: harness\n"+tc.config), validTask)
			require.NoError(t, os.Mkdir(filepath.Join(dir, "skills"), 0700))
			if tc.definition != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "SKILL.md"), []byte(tc.definition), 0600))
			}

			r := Inspect(path, Options{})
			require.Equal(t, tc.wantInvalid, hasDiagnostic(r, "skill.required", Invalid), "%+v", r.Diagnostics)
			require.Equal(t, tc.wantInvalid, r.Failed(false), "%+v", r.Diagnostics)
		})
	}
}

func TestInspectHarborRequiredSkillsUseSkillFileProfile(t *testing.T) {
	const agentOnly = "---\nname: example\ndescription: agent\n---\nBody\n"
	const skill = "---\nname: example\ndescription: local\n---\nBody\n"
	for _, tc := range []struct {
		name, executor string
		files          map[string]string
		wantInvalid    bool
	}{
		{"agent-only child mock", "mock", map[string]string{"child/example.agent.md": agentOnly}, false},
		{"agent-only child harbor", "harbor", map[string]string{"child/example.agent.md": agentOnly}, true},
		{"malformed direct agent mock", "mock", map[string]string{"bad.agent.md": "---\nname: [\n---\n", "child/SKILL.md": skill}, true},
		{"malformed direct agent harbor", "harbor", map[string]string{"bad.agent.md": "---\nname: [\n---\n", "child/SKILL.md": skill}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eval := strings.ReplaceAll(validEval, "  executor: mock", "  executor: "+tc.executor)
			eval = strings.ReplaceAll(eval, "  model: harness", "  model: harness\n  required_skills: [example]\n  skill_directories: [skills]")
			path, dir := writeSuite(t, eval, validTask)
			for name, content := range tc.files {
				file := filepath.Join(dir, "skills", filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
				require.NoError(t, os.WriteFile(file, []byte(content), 0600))
			}

			r := Inspect(path, Options{})
			require.Equal(t, tc.executor, r.Executor)
			require.Equal(t, tc.wantInvalid, hasDiagnostic(r, "skill.required", Invalid), "%+v", r.Diagnostics)
		})
	}
}

func TestInspectSnapshotUsesRuntimeContainment(t *testing.T) {
	path, dir := writeSuite(t, validEval, "id: task\nname: Task\ninputs: {prompt: Inspect}\ngraders:\n  - name: snapshot\n    type: diff\n    config:\n      context_dir: snapshots\n      expected_files: [{path: record.json, snapshot: '../outside.json'}]\n")
	t.Chdir(dir)
	require.NoError(t, os.Mkdir("snapshots", 0700))
	require.NoError(t, os.WriteFile("outside.json", []byte("{}"), 0600))
	require.True(t, hasDiagnostic(Inspect(path, Options{}), "grader.snapshot", Invalid))
}

func TestInspectFileResourceRuntimePathParity(t *testing.T) {
	for _, tc := range []struct {
		name, path, content string
		invalid             bool
	}{
		{"ordinary file", "record.json", "", false},
		{"double dot filename", "record..json", "", true},
		{"double dot directory", "records..archive/record.json", "", true},
		{"parent segment remains rejected", "unused/../record.json", "", true},
		{"inline double dot filename", "record..json", "{}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			declaration := "  files: [{path: '" + tc.path + "'"
			if tc.content != "" {
				declaration += ", content: '" + tc.content + "'"
			}
			declaration += "}]\n  prompt:"
			path, dir := writeSuite(t, validEval, strings.ReplaceAll(validTask, "  prompt:", declaration))
			fixture := filepath.Join(dir, "fixtures", filepath.Clean(tc.path))
			require.NoError(t, os.MkdirAll(filepath.Dir(fixture), 0700))
			require.NoError(t, os.WriteFile(fixture, []byte("{}"), 0600))
			report := Inspect(path, Options{})
			require.Equal(t, tc.invalid, hasDiagnostic(report, "resource.path", Invalid), "%+v", report.Diagnostics)
			require.Equal(t, tc.invalid, report.Failed(false), "%+v", report.Diagnostics)
		})
	}
}

func TestInspectRejectsCleanedWorkspaceRoot(t *testing.T) {
	for _, location := range []string{".", "./", "././"} {
		t.Run(location, func(t *testing.T) {
			require.False(t, safeWorkspacePath(location))
			task := strings.ReplaceAll(validTask, "  prompt:", "  files: [{path: '"+location+"', content: '{}'}]\n  prompt:")
			path, _ := writeSuite(t, validEval, task)
			report := Inspect(path, Options{})
			require.True(t, hasDiagnostic(report, "resource.path", Invalid))
			require.True(t, report.Failed(false))
			gradersReport := &Report{Complete: true}
			inspectGraders(gradersReport, []models.GraderConfig{
				{Identifier: "file-root", Kind: models.GraderKindFile, Parameters: models.FileGraderParameters{MustExist: []string{location}}},
				{Identifier: "diff-root", Kind: models.GraderKindDiff, Parameters: models.DiffGraderParameters{ExpectedFiles: []models.DiffExpectedFileParameters{{Path: location, Contains: []string{"+{}"}}}}},
			}, path, "task", "")
			require.True(t, hasDiagnostic(gradersReport, "grader.file_path", Invalid))
			require.True(t, hasDiagnostic(gradersReport, "grader.diff_path", Invalid))
		})
	}
	for _, location := range []string{"record.json", "./record.json", "records..archive/record.json"} {
		require.True(t, safeWorkspacePath(location))
	}
}

func TestSafeWorkspacePathUsesHostVolumeRules(t *testing.T) {
	for _, path := range []string{
		"reports/run:1.json",
		"record:version.json",
		"C:record.json",
		"C:/reports/record.json",
		`C:\reports\record.json`,
	} {
		t.Run(path, func(t *testing.T) {
			require.Equal(t, filepath.VolumeName(path) == "", safeWorkspacePath(path))
		})
	}
	for _, path := range []string{"../run:1.json", `reports\..\run:1.json`, "/run:1.json", "/record.json", "//server/share/record.json", `\run:1.json`} {
		t.Run(path, func(t *testing.T) {
			require.False(t, safeWorkspacePath(path))
		})
	}
}

func TestInspectRejectsNormalizedVolumeQualifiedInlineResource(t *testing.T) {
	// Windows Clean keeps a leading ".\" before a drive-qualified element, which
	// staging rejects; elsewhere these are ordinary relative names.
	for _, location := range []string{`.\D:fixture.txt`, "./D:fixture.txt"} {
		t.Run(location, func(t *testing.T) {
			task := strings.ReplaceAll(validTask, "  prompt:", "  files: [{path: '"+location+"', content: '{}'}]\n  prompt:")
			path, _ := writeSuite(t, validEval, task)
			report := Inspect(path, Options{})
			windows := runtime.GOOS == "windows"
			require.Len(t, report.Tasks, 1, "%+v", report.Diagnostics)
			require.Equal(t, windows, hasDiagnostic(report, "resource.path", Invalid), "%+v", report.Diagnostics)
			require.Equal(t, windows, report.Failed(false), "%+v", report.Diagnostics)
		})
	}
}

func TestInspectHostNativeResourceInstructionAndGraderPaths(t *testing.T) {
	location := "reports/run:1.json"
	if runtime.GOOS == "windows" {
		// The filesystem fixture uses a portable name; drive rules are tested above.
		location = "reports/run.json"
	}
	task := strings.ReplaceAll(validTask, "  prompt:", "  files: [{path: '"+location+"'}]\n  prompt:")
	task += "\ninstruction_files: ['" + location + "']\n"
	path, dir := writeSuite(t, validEval, task)
	fixtures := filepath.Join(dir, "fixtures")
	file := filepath.Join(fixtures, filepath.FromSlash(location))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
	require.NoError(t, os.WriteFile(file, []byte("{}"), 0600))
	report := Inspect(path, Options{})
	require.False(t, report.Failed(true), "%+v", report.Diagnostics)

	gradersReport := &Report{Complete: true}
	inspectGraders(gradersReport, []models.GraderConfig{
		{Identifier: "file-native", Kind: models.GraderKindFile, Parameters: models.FileGraderParameters{MustExist: []string{location}}},
		{Identifier: "diff-native", Kind: models.GraderKindDiff, Parameters: models.DiffGraderParameters{ExpectedFiles: []models.DiffExpectedFileParameters{{Path: location, Contains: []string{"+{}"}}}}},
	}, path, "task", fixtures)
	require.False(t, gradersReport.Failed(true), "%+v", gradersReport.Diagnostics)
}

func TestInspectExactScenarioVersionAndNoAmbientDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name, version, context string
		valid, policy          bool
	}{
		{"scenario only", "2.0", "", true, false},
		{"scenario with explicit target", "2.0", "skill: example\n", true, true},
		{"v1 cannot select new semantics", "1.4", "", false, false},
		{"future minor unsupported", "2.1", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eval := strings.ReplaceAll(validEval, "skill: example\n", "scenario: local-workflow\n"+tc.context)
			eval = strings.ReplaceAll(eval, `schemaVersion: "1.4"`, `schemaVersion: "`+tc.version+`"`)
			path, _ := writeSuite(t, eval, validTask)
			cwd := t.TempDir()
			t.Chdir(cwd)
			require.NoError(t, os.WriteFile("example.agent.md", []byte("---\nname: example\ndescription: Ambient\ntools: []\n---\nBody\n"), 0600))
			r := Inspect(path, Options{})
			require.Equal(t, !tc.valid, r.Failed(false), "%+v", r.Diagnostics)
			require.Equal(t, tc.policy, hasDiagnostic(r, "boundary.requested_policy", Unresolved))
			if !tc.valid {
				require.False(t, r.Complete)
			}
		})
	}
}
