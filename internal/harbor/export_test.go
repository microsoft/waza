package harbor

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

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
		SolutionsDir: filepath.Join(base, "solutions"),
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

func TestExportDefersOutputAndRejectsUnsafeInputs(t *testing.T) {
	out := filepath.Join(t.TempDir(), "tasks")
	_, err := Export(filepath.Join(examplePath(), "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(out, "write-report", MetadataFile))
	require.NoError(t, err)
	var meta Metadata
	require.NoError(t, json.Unmarshal(data, &meta))
	require.Len(t, meta.Graders, 3)
	require.Len(t, meta.DeferredGraders, 4)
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

func TestExportTaskResourcesAndDatasetManifest(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "fixtures"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fixtures", "input.txt"), []byte("fixture content"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "input.txt"), []byte("wrong eval content"), 0o644))
	eval := "name: example\nconfig:\n  trials_per_task: 1\n  timeout_seconds: 30\n  executor: mock\ntasks: [first.yaml, second.yaml]\ngraders:\n  - name: diff\n    type: diff\n    config:\n      expected_files:\n        - path: output.txt\n          snapshot: input.txt\n  - name: program\n    type: program\n    config:\n      command: python3\n      args: [check.py]\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "check.py"), []byte("print(1)"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "eval.yaml"), []byte(eval), 0o644))
	for _, id := range []string{"first", "second"} {
		task := "id: " + id + "\nname: task\ncontext_dir: fixtures\ninputs:\n  prompt: do work\n  files:\n    - path: input.txt\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, id+".yaml"), []byte(task), 0o644))
	}
	out := filepath.Join(t.TempDir(), "tasks")
	manifest, err := Export(filepath.Join(dir, "eval.yaml"), Options{OutDir: out, VerifierBinary: testBinary(t)})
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
			require.NoError(t, writeMetadata(path, Metadata{SchemaVersion: 1, TaskID: "report", Graders: []map[string]any{test.grader}}))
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
