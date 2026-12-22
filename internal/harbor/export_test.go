package harbor

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/microsoft/waza/internal/graders"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func testBinary(t *testing.T) string {
	t.Helper()
	header := make([]byte, 64)
	copy(header, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(header[16:], 2)
	binary.LittleEndian.PutUint16(header[18:], 62)
	binary.LittleEndian.PutUint32(header[20:], 1)
	binary.LittleEndian.PutUint16(header[52:], 64)
	path := filepath.Join(t.TempDir(), "waza")
	require.NoError(t, os.WriteFile(path, header, 0o755))
	return path
}

func examplePath() string { return filepath.Join("..", "..", "examples", "harbor-export") }

func TestExportExampleGolden(t *testing.T) {
	base := examplePath()
	fixture, err := os.ReadFile(filepath.Join(base, "fixtures", "input.txt"))
	require.NoError(t, err)
	out := filepath.Join(t.TempDir(), "tasks")
	opts := Options{
		OutDir: out, VerifierBinary: testBinary(t), OutputFile: "report.json",
		SolutionsDir: filepath.Join(base, "solutions"), FilesystemPrograms: true,
	}
	meta, err := Export(filepath.Join(base, "eval.yaml"), opts)
	require.NoError(t, err)
	require.Equal(t, []string{"write-report"}, meta.Tasks)
	golden, err := os.ReadFile(filepath.Join("testdata", "report-task.toml"))
	require.NoError(t, err)
	actual, err := os.ReadFile(filepath.Join(out, "write-report", "task.toml"))
	require.NoError(t, err)
	require.Equal(t, string(golden), string(actual))
	data, err := os.ReadFile(filepath.Join(out, "write-report", MetadataFile))
	require.NoError(t, err)
	var task Metadata
	require.NoError(t, json.Unmarshal(data, &task))
	require.Len(t, task.Graders, 6)
	require.Len(t, task.DeferredGraders, 1)
	require.Equal(t, "used_skill", task.DeferredGraders[0].Grader["name"])
	deferred, err := decodeGraders([]map[string]any{task.DeferredGraders[0].Grader})
	require.NoError(t, err)
	_, err = graders.Create(deferred[0].Identifier, deferred[0].Parameters)
	require.NoError(t, err)
	require.Contains(t, task.TaskYAML, "Use the write-report skill")
	require.Equal(t, "tasks/report.yaml", task.SourceTask)
	for _, path := range []string{
		"environment/skills/write-report/SKILL.md", "environment/fixtures/input.txt",
		"tests/assets/grader-3/1-report.json", "tests/assets/grader-4/1-check_report.py",
		"tests/waza", "tests/waza-export.json", "solution/solve.sh", "tests/test.sh",
	} {
		require.FileExists(t, filepath.Join(out, "write-report", filepath.FromSlash(path)))
	}
	for _, path := range []string{"environment/fixtures/report.json", "environment/fixtures/check_report.py", "environment/tests/waza-export.json"} {
		require.NoFileExists(t, filepath.Join(out, "write-report", filepath.FromSlash(path)))
	}
	configs, err := decodeGraders(task.Graders)
	require.NoError(t, err)
	diff, ok := configs[3].Parameters.(models.DiffGraderParameters)
	require.True(t, ok)
	require.Equal(t, "/tests/assets/grader-3", diff.ContextDir)
	require.Equal(t, "1-report.json", diff.ExpectedFiles[0].Snapshot)
	after, err := os.ReadFile(filepath.Join(base, "fixtures", "input.txt"))
	require.NoError(t, err)
	require.Equal(t, fixture, after)
	_, err = Export(filepath.Join(base, "eval.yaml"), opts)
	require.ErrorContains(t, err, "must not exist")
}

func TestExportDefersBehaviorOnlyExpectations(t *testing.T) {
	dir := t.TempDir()
	eval := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(eval, []byte("name: example\nconfig: {executor: mock, trials_per_task: 1, timeout_seconds: 30}\ntasks: [task.yaml]\n"), 0o600))
	task := "id: behavior\nname: behavior\ninputs: {prompt: do work}\nexpected:\n  behavior: {max_iterations: 2}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o600))
	out := filepath.Join(dir, "out")
	_, err := Export(eval, Options{OutDir: out, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(out, "behavior", MetadataFile))
	require.NoError(t, err)
	var meta Metadata
	require.NoError(t, json.Unmarshal(data, &meta))
	require.Len(t, meta.DeferredGraders, 1)
	require.Equal(t, map[string]any{
		"name": "_expectations", "type": "expectations",
		"config": map[string]any{"behavior_rules": map[string]any{"max_rounds": float64(2)}},
	}, meta.DeferredGraders[0].Grader)
}

func TestExportDefersOutputAndRejectsUnsafeInputs(t *testing.T) {
	out := filepath.Join(t.TempDir(), "tasks")
	_, err := Export(filepath.Join(examplePath(), "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(out, "write-report", MetadataFile))
	require.NoError(t, err)
	var meta Metadata
	require.NoError(t, json.Unmarshal(data, &meta))
	require.Len(t, meta.Graders, 2)
	require.Len(t, meta.DeferredGraders, 5)
	require.Contains(t, meta.DeferredGraders[2].Reason, "program graders")
	_, err = Export(filepath.Join(examplePath(), "eval.yaml"), Options{OutDir: filepath.Join(t.TempDir(), "bad"), VerifierBinary: testBinary(t), OutputFile: "../outside"})
	require.ErrorContains(t, err, "workspace-relative")
	_, err = Export(filepath.Join(examplePath(), "eval.yaml"), Options{OutDir: filepath.Join(t.TempDir(), "bad"), VerifierBinary: filepath.Join(examplePath(), "eval.yaml")})
	require.ErrorContains(t, err, "static Linux verifier")
}

func TestExportRejectsUnsupportedAndDuplicateTaskIDs(t *testing.T) {
	for _, test := range []struct {
		name, evalExtra, taskID, taskExtra, message string
	}{
		{name: "baseline", evalExtra: "baseline: true", taskID: "report", message: "baseline"},
		{name: "traversal", taskID: "../outside", message: "unsafe"},
		{name: "multiturn", taskID: "report", taskExtra: "  follow_up_prompts: [again]", message: "multi-turn"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [task.yaml]\n" + test.evalExtra + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o600))
			task := "id: " + test.taskID + "\nname: task\ninputs:\n  prompt: do work\n" + test.taskExtra + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o600))
			out := filepath.Join(t.TempDir(), "tasks")
			_, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
			require.ErrorContains(t, err, test.message)
			require.NoDirExists(t, out)
		})
	}

}

func TestHarborExportRejectsAgentDirectories(t *testing.T) {
	spec := &models.EvalSpec{Config: models.Config{AgentPaths: models.AgentPathList{"agents"}}}
	require.ErrorContains(t, supportedEval(spec), "agent directories")

	paths := models.AgentPathList{"agents"}
	err := exportTask("", "", "", spec, &models.TestCase{AgentPaths: &paths}, nil, Options{}, "")
	require.ErrorContains(t, err, "agent_directories")
}

func TestExportRequiredSkillsMatchStagedSkillDirectories(t *testing.T) {
	for _, tc := range []struct {
		name       string
		topLevel   bool
		agentOnly  bool
		metachar   bool
		sibling    bool
		shouldFail bool
	}{
		{name: "child agent only", agentOnly: true, shouldFail: true},
		{name: "top-level agent only", topLevel: true, agentOnly: true, shouldFail: true},
		{name: "child SKILL.md"},
		{name: "top-level SKILL.md", topLevel: true},
		{name: "child under metacharacter directory", metachar: true},
		{name: "top-level under metacharacter directory", topLevel: true, metachar: true},
		{name: "glob-matching sibling is not searched", metachar: true, sibling: true, shouldFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			skillRoot := filepath.Join(dir, "skills")
			configuredRoot := skillRoot
			if tc.metachar {
				configuredRoot = filepath.Join(dir, "collection[1]")
			}
			configuredPath := "skills"
			if tc.metachar {
				configuredPath = "collection[1]"
			}
			definition := "---\nname: wanted\n---\nBody\n"
			if tc.topLevel {
				configuredPath += "/wanted"
			}
			definitionDir := filepath.Join(configuredRoot, "wanted")
			if tc.sibling {
				require.NoError(t, os.MkdirAll(configuredRoot, 0o700))
				definitionDir = filepath.Join(dir, "collection1", "wanted")
			}
			require.NoError(t, os.MkdirAll(definitionDir, 0o700))
			filename := "SKILL.md"
			if tc.agentOnly {
				filename = "review.agent.md"
			}
			require.NoError(t, os.WriteFile(filepath.Join(definitionDir, filename), []byte(definition), 0o600))
			eval := "schemaVersion: '2.0'\nname: required\nscenario: inventory\nconfig:\n" +
				"  executor: mock\n  timeout_seconds: 10\n  trials_per_task: 1\n" +
				"  skill_directories: ['" + configuredPath + "']\n  required_skills: [wanted]\n" +
				"tasks: [task.yaml]\n"
			task := "id: report\nname: task\ninputs:\n  prompt: do work\n"
			evalPath := filepath.Join(dir, "eval.yaml")
			require.NoError(t, os.WriteFile(evalPath, []byte(eval), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o600))
			out := filepath.Join(t.TempDir(), "tasks")

			_, err := Export(evalPath, Options{OutDir: out, VerifierBinary: testBinary(t)})
			if tc.shouldFail {
				require.ErrorContains(t, err, "required skills not found")
				require.NoDirExists(t, out)
				return
			}
			require.NoError(t, err)
			require.FileExists(t, filepath.Join(out, "report", "environment", "skills", "wanted", "SKILL.md"))
		})
	}
}

func TestExportRequiredSkillsReportsDanglingDirectSkillSymlink(t *testing.T) {
	dir := t.TempDir()
	skillRoot := filepath.Join(dir, "skills")
	require.NoError(t, os.MkdirAll(filepath.Join(skillRoot, "wanted"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(skillRoot, "wanted", "SKILL.md"), []byte("---\nname: wanted\n---\nBody\n"), 0o600))
	if err := os.Symlink(filepath.Join(dir, "missing.md"), filepath.Join(skillRoot, "SKILL.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	eval := "schemaVersion: '2.0'\nname: required\nscenario: inventory\nconfig:\n" +
		"  executor: mock\n  timeout_seconds: 10\n  trials_per_task: 1\n" +
		"  skill_directories: ['skills']\n  required_skills: [wanted]\n" +
		"tasks: [task.yaml]\n"
	evalPath := filepath.Join(dir, "eval.yaml")
	require.NoError(t, os.WriteFile(evalPath, []byte(eval), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte("id: report\nname: task\ninputs:\n  prompt: do work\n"), 0o600))
	out := filepath.Join(t.TempDir(), "tasks")

	_, err := Export(evalPath, Options{OutDir: out, VerifierBinary: testBinary(t)})
	require.ErrorContains(t, err, "not a regular file")
	require.NotContains(t, err.Error(), "required skills not found")
	require.NoDirExists(t, out)
}

func TestCopyTreeRejectsSymlinksAndRecursiveExport(t *testing.T) {
	dir := t.TempDir()
	err := copyTree(dir, filepath.Join(t.TempDir(), "copy"), filepath.Join(dir, "export"))
	require.ErrorContains(t, err, "outside copied source")
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Windows privileges")
	}
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "outside"), filepath.Join(dir, "link")))
	require.ErrorContains(t, copyTree(dir, filepath.Join(t.TempDir(), "copy"), filepath.Join(t.TempDir(), "export")), "symlinks")
}

func TestExportTrustsSymlinkedRootButRejectsInRootAssetLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Windows privileges")
	}
	parent := t.TempDir()
	physical, alias := filepath.Join(parent, "physical"), filepath.Join(parent, "alias")
	out := filepath.Join(t.TempDir(), "tasks")
	require.NoError(t, copyTree(examplePath(), physical, out))
	require.NoError(t, os.Symlink(physical, alias))
	_, err := Export(filepath.Join(alias, "eval.yaml"), Options{
		OutDir: out, VerifierBinary: testBinary(t), OutputFile: "report.json", FilesystemPrograms: true,
	})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(out, "write-report", "tests", "assets", "grader-3", "1-report.json"))
	require.NoError(t, os.Symlink(filepath.Join(physical, "snapshots"), filepath.Join(physical, "linked-assets")))
	_, err = sourceWithin(alias, filepath.Join("linked-assets", "report.json"))
	require.ErrorContains(t, err, "symlinks are unsupported beneath source root")
	err = copyTree(alias, filepath.Join(t.TempDir(), "copy"), filepath.Join(alias, "recursive-output"))
	require.ErrorContains(t, err, "outside copied source")
}

func TestExportTaskResourcesAndDatasetManifest(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "fixtures"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fixtures", "input.txt"), []byte("fixture content"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "input.txt"), []byte("wrong eval content"), 0o644))
	eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [first.yaml, second.yaml]\ngraders:\n  - name: diff\n    type: diff\n    config:\n      context_dir: snapshots\n      expected_files:\n        - path: output.txt\n          snapshot: input.txt\n  - name: program\n    type: program\n    config:\n      command: python3\n      args: [check.py]\n"
	require.NoError(t, os.Mkdir(filepath.Join(dir, "snapshots"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "snapshots", "input.txt"), []byte("expected"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "check.py"), []byte("print(1)"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o644))
	for _, id := range []string{"first", "second"} {
		task := "id: " + id + "\nname: task\ncontext_dir: fixtures\ninputs:\n  prompt: do work\n  files:\n    - path: input.txt\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, id+".yaml"), []byte(task), 0o644))
	}
	out := filepath.Join(t.TempDir(), "tasks")
	manifest, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t), FilesystemPrograms: true})
	require.NoError(t, err)
	require.Equal(t, []string{"first", "second"}, manifest.Tasks)
	for _, id := range manifest.Tasks {
		data, err := os.ReadFile(filepath.Join(out, id, "environment", "fixtures", "input.txt"))
		require.NoError(t, err)
		require.Equal(t, "fixture content", string(data))
		data, err = os.ReadFile(filepath.Join(out, id, MetadataFile))
		require.NoError(t, err)
		var metadata Metadata
		require.NoError(t, json.Unmarshal(data, &metadata))
		require.Empty(t, metadata.Tasks)
		require.Equal(t, id, metadata.TaskID)
		configs, err := decodeGraders(metadata.Graders)
		require.NoError(t, err)
		diff, ok := configs[0].Parameters.(models.DiffGraderParameters)
		require.True(t, ok)
		require.Equal(t, "1-input.txt", diff.ExpectedFiles[0].Snapshot)
		program, ok := configs[1].Parameters.(models.ProgramGraderParameters)
		require.True(t, ok)
		require.Equal(t, []string{"/tests/assets/grader-1/1-check.py"}, program.Args)
	}
}

func TestCopyTreePreservesPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not preserve POSIX file modes")
	}
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	for name, mode := range map[string]os.FileMode{"data": 0o640, "script": 0o750} {
		require.NoError(t, os.WriteFile(filepath.Join(src, name), []byte("content"), mode))
		require.NoError(t, os.Chmod(filepath.Join(src, name), mode))
	}
	require.NoError(t, copyTree(src, dst, filepath.Join(t.TempDir(), "export")))
	for name, mode := range map[string]os.FileMode{"data": 0o640, "script": 0o750} {
		info, err := os.Stat(filepath.Join(dst, name))
		require.NoError(t, err)
		require.Equal(t, mode, info.Mode().Perm())
	}
}

func TestExportMissingDefaultFixtureDoesNotReadEvalDirectory(t *testing.T) {
	dir := t.TempDir()
	eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [task.yaml]\n"
	task := "id: report\nname: task\ninputs:\n  prompt: do work\n  files:\n    - path: input.txt\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "input.txt"), []byte("not a fixture"), 0o644))
	out := filepath.Join(t.TempDir(), "tasks")
	_, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
	require.Error(t, err)
	require.Contains(t, err.Error(), filepath.Join(dir, "fixtures"))
	require.NoDirExists(t, out)
}

func TestVerifyRewardsAndFailures(t *testing.T) {
	dir := t.TempDir()
	meta := Metadata{SchemaVersion: 1, TaskID: "report", OutputFile: "report.json", Graders: []map[string]any{
		{"name": "exists", "type": "file", "weight": 3, "config": map[string]any{"must_exist": []string{"report.json"}}},
		{"name": "text", "type": "text", "config": map[string]any{"contains": []string{"ok"}}},
	}}
	path, reward := filepath.Join(dir, MetadataFile), filepath.Join(dir, "logs", "reward.json")
	require.NoError(t, writeMetadata(path, meta))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "report.json"), []byte(`{"status":"bad"}`), 0o600))
	require.NoError(t, Verify(context.Background(), path, dir, reward))
	data, err := os.ReadFile(reward)
	require.NoError(t, err)
	var rewards map[string]float64
	require.NoError(t, json.Unmarshal(data, &rewards))
	require.Equal(t, map[string]float64{"exists": 1, "text": 0, "aggregate": .75}, rewards)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "report.json"), []byte(`{"status":"ok"}`), 0o600))
	require.NoError(t, Verify(context.Background(), path, dir, reward))
	data, err = os.ReadFile(reward)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &rewards))
	require.Equal(t, 1.0, rewards["aggregate"])
	require.NoError(t, os.Remove(filepath.Join(dir, "report.json")))
	require.NoError(t, Verify(context.Background(), path, dir, reward))
	data, err = os.ReadFile(reward)
	require.NoError(t, err)
	require.JSONEq(t, `{"exists":0,"text":0,"aggregate":0}`, string(data))
	meta.OutputFile = "../outside"
	require.NoError(t, writeMetadata(path, meta))
	require.ErrorContains(t, Verify(context.Background(), path, dir, reward), "workspace-relative")
	require.NoFileExists(t, reward)
}

func TestVerifyRejectsOperationalAndTrajectoryGraders(t *testing.T) {
	for _, test := range []struct {
		name    string
		grader  map[string]any
		message string
	}{
		{"program-launch", map[string]any{"name": "bad", "type": "program", "config": map[string]any{"command": "waza-harbor-missing-executable"}}, "operational_error"},
		{"transcript", map[string]any{"name": "bad", "type": "behavior", "config": map[string]any{"max_tool_calls": 5}}, "non-filesystem"},
		{"reserved", map[string]any{"name": "aggregate", "type": "file", "config": map[string]any{"must_exist": []string{"report.json"}}}, "reserved"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path, reward := filepath.Join(dir, MetadataFile), filepath.Join(dir, "reward.json")
			require.NoError(t, writeMetadata(path, Metadata{SchemaVersion: 1, TaskID: "report", FilesystemPrograms: true, Graders: []map[string]any{test.grader}}))
			require.ErrorContains(t, Verify(context.Background(), path, dir, reward), test.message)
			require.NoFileExists(t, reward)
		})
	}
}

func TestVerifyEmptyGradersNotSuccess(t *testing.T) {
	dir := t.TempDir()
	path, reward := filepath.Join(dir, MetadataFile), filepath.Join(dir, "reward.json")
	require.NoError(t, writeMetadata(path, Metadata{SchemaVersion: 1, TaskID: "report"}))
	require.NoError(t, Verify(context.Background(), path, dir, reward))
	data, err := os.ReadFile(reward)
	require.NoError(t, err)
	require.JSONEq(t, `{"aggregate":0}`, string(data))
}

func TestPublishRefusesConcurrentDestination(t *testing.T) {
	stage, out := t.TempDir(), filepath.Join(t.TempDir(), "output")
	require.NoError(t, os.Mkdir(out, 0o755))
	require.ErrorContains(t, publish(stage, out), "reserving output")
	require.DirExists(t, out)
}

func TestPublicationCleanupPreservesReplacement(t *testing.T) {
	parent := t.TempDir()
	out := filepath.Join(parent, "output")
	require.NoError(t, os.Mkdir(out, 0o755))
	directory, err := os.Open(out)
	require.NoError(t, err)
	owner, err := directory.Stat()
	require.NoError(t, err)
	require.NoError(t, directory.Close())
	require.NoError(t, os.Rename(out, filepath.Join(parent, "displaced")))
	require.NoError(t, os.Mkdir(out, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(out, "competing.txt"), []byte("keep"), 0o644))
	require.ErrorContains(t, removeOwnedDirectory(out, owner), "output ownership changed")
	require.FileExists(t, filepath.Join(out, "competing.txt"))
	directory, err = os.Open(out)
	require.NoError(t, err)
	current, err := directory.Stat()
	require.NoError(t, err)
	require.NoError(t, directory.Close())
	require.NoError(t, removeOwnedDirectory(out, current))
	require.NoDirExists(t, out)
	entries, err := os.ReadDir(parent)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "displaced", entries[0].Name())
}

func TestExportRejectsContextFixtureGraderOverlap(t *testing.T) {
	for _, fixture := range []string{"data", "data/expected.json"} {
		t.Run(fixture, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "data"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "data", "expected.json"), []byte("{}"), 0o644))
			eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [task.yaml]\ngraders:\n  - name: diff\n    type: diff\n    config:\n      context_dir: data\n      expected_files:\n        - path: answer.json\n          snapshot: expected.json\n"
			task := "id: report\nname: task\ninputs:\n  prompt: do work\n  context:\n    fixture: " + fixture + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o644))
			out := filepath.Join(t.TempDir(), "tasks")
			_, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
			require.ErrorContains(t, err, "overlaps agent-visible fixtures")
			require.NoDirExists(t, out)
		})
	}
}

func TestExportExplicitFilesOverrideContextFixture(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "data"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data", "input.txt"), []byte("original"), 0o644))
	eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [task.yaml]\n"
	task := "id: report\nname: task\ninputs:\n  prompt: do work\n  context:\n    fixture: data\n  files:\n    - path: input.txt\n      content: customized\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o644))
	out := filepath.Join(t.TempDir(), "tasks")
	_, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	content, err := os.ReadFile(filepath.Join(out, "report", "environment", "fixtures", "input.txt"))
	require.NoError(t, err)
	require.Equal(t, "customized", string(content))
}

func TestExportRejectsHardlinkedVerifierAssetsInFixtures(t *testing.T) {
	for _, fixture := range []string{"fixtures", "data", "data/expected.json"} {
		t.Run(fixture, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, "snapshots"), 0o755))
			private := filepath.Join(dir, "snapshots", "expected.json")
			require.NoError(t, os.WriteFile(private, []byte(`{"secret":"expected"}`), 0o644))
			fixtureDir := "data"
			if fixture == "fixtures" {
				fixtureDir = "fixtures"
			}
			require.NoError(t, os.Mkdir(filepath.Join(dir, fixtureDir), 0o755))
			require.NoError(t, os.Link(private, filepath.Join(dir, fixtureDir, "expected.json")))
			eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [task.yaml]\ngraders:\n  - name: diff\n    type: diff\n    config:\n      context_dir: snapshots\n      expected_files:\n        - path: answer.json\n          snapshot: expected.json\n"
			task := "id: report\nname: task\ninputs:\n  prompt: do work\n"
			if fixture != "fixtures" {
				task += "  context:\n    fixture: " + fixture + "\n"
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "task.yaml"), []byte(task), 0o644))
			out := filepath.Join(t.TempDir(), "tasks")
			_, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
			require.ErrorContains(t, err, "aliases a private verifier dependency")
			require.NoDirExists(t, out)
		})
	}
}

func TestGraderDependencyIsolationAndSchemaPrecedence(t *testing.T) {
	fixtures := t.TempDir()
	snapshot := filepath.Join(fixtures, "answer.json")
	require.NoError(t, os.WriteFile(snapshot, []byte("{}"), 0o644))
	g := models.GraderConfig{Identifier: "schema", Kind: models.GraderKindJSONSchema,
		Parameters: models.JSONSchemaGraderParameters{SchemaFile: "answer.json"}}
	_, err := bundleGrader(g, 0, fixtures, fixtures, t.TempDir(), t.TempDir(), nil)
	require.ErrorContains(t, err, "overlaps agent-visible fixtures")
	g.Parameters = models.JSONSchemaGraderParameters{
		Schema: map[string]any{"type": "object"}, SchemaFile: "missing-unused-schema.json",
	}
	_, err = bundleGrader(g, 0, fixtures, fixtures, t.TempDir(), t.TempDir(), nil)
	require.NoError(t, err)
	g.Parameters = models.JSONSchemaGraderParameters{
		Schema: map[string]any{}, SchemaFile: "missing.json",
	}
	_, err = bundleGrader(g, 0, fixtures, fixtures, t.TempDir(), t.TempDir(), nil)
	require.NoError(t, err)
	object, err := graderObject(g)
	require.NoError(t, err)
	configs, err := decodeGraders([]map[string]any{object})
	require.NoError(t, err)
	schema, ok := configs[0].Parameters.(models.JSONSchemaGraderParameters)
	require.True(t, ok)
	require.NotNil(t, schema.Schema)
	require.Empty(t, schema.Schema)
	g.Parameters = models.JSONSchemaGraderParameters{SchemaFile: snapshot}
	_, err = bundleGrader(g, 0, fixtures, fixtures, t.TempDir(), t.TempDir(), nil)
	require.ErrorContains(t, err, "eval-relative")
	for _, parameters := range []models.GraderParameters{
		models.ProgramGraderParameters{Command: snapshot},
		models.ProgramGraderParameters{Command: "python3", Args: []string{snapshot}},
		models.JSONSchemaGraderParameters{SchemaFile: "../outside.json"},
	} {
		g.Parameters = parameters
		_, err := bundleGrader(g, 0, fixtures, fixtures, t.TempDir(), t.TempDir(), nil)
		require.ErrorContains(t, err, "eval-relative")
	}
}

func TestSourceTaskExcludesDisabledDuplicate(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"disabled", "active"} {
		task := "id: same\nname: task\ninputs:\n  prompt: do work\n"
		if name == "disabled" {
			task += "enabled: false\n"
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".yaml"), []byte(task), 0o644))
	}
	path, err := sourceTask(&models.EvalSpec{Tasks: []string{"disabled.yaml", "active.yaml"}}, dir, "same")
	require.NoError(t, err)
	require.Equal(t, "active.yaml", path)
}

func TestCopySkillsHonorsTaskOverride(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"eval-skill", "task-skill"} {
		require.NoError(t, os.Mkdir(filepath.Join(base, name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(base, name, "SKILL.md"), []byte("skill"), 0o644))
	}
	spec := &models.EvalSpec{SkillName: "eval-skill"}
	spec.Config.SkillPaths = []string{"eval-skill"}
	dest := t.TempDir()
	require.NoError(t, copySkills(spec, &models.TestCase{SkillPaths: []string{"task-skill"}}, base, dest, t.TempDir()))
	require.FileExists(t, filepath.Join(dest, "task-skill", "SKILL.md"))
	require.NoDirExists(t, filepath.Join(dest, "eval-skill"))
	blank := t.TempDir()
	require.NoError(t, copySkills(spec, &models.TestCase{SkillPaths: []string{" "}}, base, blank, t.TempDir()))
	require.FileExists(t, filepath.Join(blank, "eval-skill", "SKILL.md"))
	spec.Scenario = "without"
	empty := t.TempDir()
	require.NoError(t, copySkills(spec, &models.TestCase{SkillPaths: []string{}}, base, empty, t.TempDir()))
	entries, err := os.ReadDir(empty)
	require.NoError(t, err)
	require.Empty(t, entries)
	spec.Config.SkillPaths = []string{"none"}
	control := t.TempDir()
	require.NoError(t, copySkills(spec, &models.TestCase{}, base, control, t.TempDir()))
	entries, err = os.ReadDir(control)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestVerifyRejectsSymlinkToVerifierSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires Windows privileges")
	}
	workspace, private := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(private, "expected"), []byte("answer"), 0o644))
	require.NoError(t, os.Symlink(filepath.Join(private, "expected"), filepath.Join(workspace, "submission")))
	path, reward := filepath.Join(private, MetadataFile), filepath.Join(private, "reward.json")
	require.NoError(t, writeMetadata(path, Metadata{SchemaVersion: 1, TaskID: "test", Graders: []map[string]any{
		{"name": "exists", "type": "file", "config": map[string]any{"must_exist": []string{"submission"}}},
	}}))
	require.ErrorContains(t, Verify(context.Background(), path, workspace, reward), "symlinked submission")
	require.NoFileExists(t, reward)
}

func TestWorkspaceSkillDirectoriesStatOutcomes(t *testing.T) {
	workspace := func(t *testing.T, skills string) string {
		t.Helper()
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, ".waza.yaml"), []byte("paths:\n  skills: "+skills+"\n"), 0o644))
		return root
	}

	missing := workspace(t, "absent")
	dirs, err := WorkspaceSkillDirectories(missing)
	require.NoError(t, err)
	require.Empty(t, dirs)

	notDir := workspace(t, "skills-file")
	require.NoError(t, os.WriteFile(filepath.Join(notDir, "skills-file"), []byte("x"), 0o644))
	dirs, err = WorkspaceSkillDirectories(notDir)
	require.NoError(t, err)
	require.Empty(t, dirs)

	nestedUnderFile := workspace(t, "skills-file/nested")
	require.NoError(t, os.WriteFile(filepath.Join(nestedUnderFile, "skills-file"), []byte("x"), 0o644))
	dirs, err = WorkspaceSkillDirectories(nestedUnderFile)
	if runtime.GOOS == "windows" {
		// Windows reports a file in the path as not found.
		require.NoError(t, err)
		require.Empty(t, dirs)
	} else {
		require.ErrorIs(t, err, syscall.ENOTDIR)
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permission denial is not enforced for this platform or user")
	}
	locked := workspace(t, "locked/skills")
	lockedParent := filepath.Join(locked, "locked")
	require.NoError(t, os.MkdirAll(filepath.Join(lockedParent, "skills"), 0o755))
	require.NoError(t, os.Chmod(lockedParent, 0o000))
	t.Cleanup(func() { _ = os.Chmod(lockedParent, 0o755) })
	_, err = WorkspaceSkillDirectories(locked)
	require.ErrorIs(t, err, fs.ErrPermission)
}

func TestExportResolvesWorkspaceSkillsFromWazaYAML(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, ".waza.yaml"), []byte("paths:\n  skills: custom-skills\n  evals: evals\n"), 0o644))

	skillDir := filepath.Join(root, "custom-skills", "demo-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo-skill\ndescription: demo\n---\n# Demo\n"), 0o644))

	evalDir := filepath.Join(root, "evals", "demo-skill")
	tasksDir := filepath.Join(evalDir, "tasks")
	require.NoError(t, os.MkdirAll(tasksDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(tasksDir, "basic.yaml"), []byte("id: basic-usage-001\nname: basic\ninputs:\n  prompt: Use demo-skill\n"), 0o644))
	evalPath := filepath.Join(evalDir, "eval.yaml")
	require.NoError(t, os.WriteFile(evalPath, []byte("name: demo-skill-eval\nskill: demo-skill\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 60\n  executor: mock\n  model: mock\ntasks:\n  - tasks/*.yaml\n"), 0o644))

	out := filepath.Join(t.TempDir(), "harbor-out")
	meta, err := Export(evalPath, Options{OutDir: out, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	require.Equal(t, []string{"basic-usage-001"}, meta.Tasks)
	require.FileExists(t, filepath.Join(out, "basic-usage-001", "environment", "skills", "demo-skill", "SKILL.md"))

	// Explicit skill_directories: [none] must not be overridden by workspace paths.skills.
	disabledEvalPath := filepath.Join(evalDir, "eval-disabled.yaml")
	require.NoError(t, os.WriteFile(disabledEvalPath, []byte("name: demo-skill-disabled\nskill: demo-skill\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 60\n  executor: mock\n  model: mock\n  skill_directories:\n    - none\ntasks:\n  - tasks/*.yaml\n"), 0o644))
	disabledOut := filepath.Join(t.TempDir(), "harbor-disabled")
	_, err = Export(disabledEvalPath, Options{OutDir: disabledOut, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Join(disabledOut, "basic-usage-001", "environment", "skills", "demo-skill"))

	// An eval directory with an adjacent SKILL.md must keep the "." fallback even when .waza.yaml defines paths.skills.
	adjacentDir := filepath.Join(root, "tools", "local-demo")
	require.NoError(t, os.MkdirAll(filepath.Join(adjacentDir, "tasks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(adjacentDir, "SKILL.md"), []byte("---\nname: local-demo\ndescription: local\n---\n# Local\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(adjacentDir, "tasks", "basic.yaml"), []byte("id: local-001\nname: local\ninputs:\n  prompt: Use local-demo\n"), 0o644))
	adjacentEvalPath := filepath.Join(adjacentDir, "eval.yaml")
	require.NoError(t, os.WriteFile(adjacentEvalPath, []byte("name: local-demo-eval\nskill: local-demo\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 60\n  executor: mock\n  model: mock\ntasks:\n  - tasks/*.yaml\n"), 0o644))
	adjacentOut := filepath.Join(t.TempDir(), "harbor-adjacent")
	_, err = Export(adjacentEvalPath, Options{OutDir: adjacentOut, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(adjacentOut, "local-001", "environment", "skills", "local-demo", "SKILL.md"))

	// An eval directory with a nested <skill>/SKILL.md under specDir must also keep the "." fallback.
	nestedDir := filepath.Join(root, "tools", "local")
	require.NoError(t, os.MkdirAll(filepath.Join(nestedDir, "local"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(nestedDir, "tasks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(nestedDir, "local", "SKILL.md"), []byte("---\nname: local\ndescription: nested local\n---\n# Local\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(nestedDir, "tasks", "basic.yaml"), []byte("id: nested-001\nname: nested\ninputs:\n  prompt: Use local\n"), 0o644))
	nestedEvalPath := filepath.Join(nestedDir, "eval.yaml")
	require.NoError(t, os.WriteFile(nestedEvalPath, []byte("name: nested-local-eval\nskill: local\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 60\n  executor: mock\n  model: mock\ntasks:\n  - tasks/*.yaml\n"), 0o644))
	nestedOut := filepath.Join(t.TempDir(), "harbor-nested")
	_, err = Export(nestedEvalPath, Options{OutDir: nestedOut, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(nestedOut, "nested-001", "environment", "skills", "local", "SKILL.md"))

	// Without skill:, copySkills has no "." fallback, so a nested SKILL.md must not suppress paths.skills.
	unnamedEvalPath := filepath.Join(nestedDir, "eval-unnamed.yaml")
	require.NoError(t, os.WriteFile(unnamedEvalPath, []byte("name: unnamed-eval\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 60\n  executor: mock\n  model: mock\ntasks:\n  - tasks/*.yaml\n"), 0o644))
	unnamedOut := filepath.Join(t.TempDir(), "harbor-unnamed")
	_, err = Export(unnamedEvalPath, Options{OutDir: unnamedOut, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(unnamedOut, "nested-001", "environment", "skills", "demo-skill", "SKILL.md"))
}
