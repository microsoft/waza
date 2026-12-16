package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetupWorkspaceResources_WritesFiles(t *testing.T) {
	workspace := t.TempDir()

	resources := []ResourceFile{
		{Path: "root.txt", Content: []byte("root")},
		{Path: "nested/child.txt", Content: []byte("child")},
		{Path: "nested/sibling.txt", Content: []byte("sibling")},
		{Path: "", Content: []byte("ignored")},
	}

	err := setupWorkspaceResources(workspace, resources)
	require.NoError(t, err)

	rootContent, err := os.ReadFile(filepath.Join(workspace, "root.txt"))
	require.NoError(t, err)
	assert.Equal(t, "root", string(rootContent))

	childContent, err := os.ReadFile(filepath.Join(workspace, "nested", "child.txt"))
	require.NoError(t, err)
	assert.Equal(t, "child", string(childContent))

	siblingContent, err := os.ReadFile(filepath.Join(workspace, "nested", "sibling.txt"))
	require.NoError(t, err)
	assert.Equal(t, "sibling", string(siblingContent))
}

func TestSetupWorkspaceResources_RejectsAbsolutePath(t *testing.T) {
	absPath := "/etc/passwd"
	if runtime.GOOS == "windows" {
		absPath = `C:\etc\passwd`
	}
	err := setupWorkspaceResources(t.TempDir(), []ResourceFile{{Path: absPath, Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be relative")
}

func TestSetupWorkspaceResources_RejectsPathTraversal(t *testing.T) {
	err := setupWorkspaceResources(t.TempDir(), []ResourceFile{{Path: "../outside.txt", Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes workspace")
}

// filesystemRoot returns the root that contains dir: the volume root on
// Windows and "/" elsewhere.
func filesystemRoot(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return string(os.PathSeparator)
	}
	volume := filepath.VolumeName(dir)
	require.NotEmpty(t, volume, "temporary directory %q has no volume name", dir)
	return volume + string(os.PathSeparator)
}

func TestSetupWorkspaceResources_AcceptsFilesystemRootWorkspace(t *testing.T) {
	owned := t.TempDir()
	root := filesystemRoot(t, owned)
	target := filepath.Join(owned, "nested", "staged.txt")
	relPath, err := filepath.Rel(root, target)
	require.NoError(t, err)
	require.False(t, filepath.IsAbs(relPath))
	require.Equal(t, target, filepath.Join(root, relPath), "relative path must resolve inside test-owned storage")
	require.Equal(t, root, filepath.Clean(root), "workspace must be a root whose clean form keeps its separator")

	err = setupWorkspaceResources(root, []ResourceFile{{Path: relPath, Content: []byte("root")}})
	require.NoError(t, err)

	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "root", string(content))
}

func TestSetupWorkspaceResources_RootWorkspaceRejectsEscapes(t *testing.T) {
	owned := t.TempDir()
	root := filesystemRoot(t, owned)
	relOwned, err := filepath.Rel(root, filepath.Join(owned, "outside.txt"))
	require.NoError(t, err)
	sep := string(os.PathSeparator)
	// If traversal were accepted, Join would collapse each input back into
	// test-owned storage rather than writing at the filesystem root.
	inputs := []string{".." + sep + relOwned, "a" + sep + ".." + sep + ".." + sep + relOwned}
	if runtime.GOOS == "windows" {
		inputs = append(inputs, sep+".."+sep+relOwned, sep+relOwned)
	}
	for _, path := range inputs {
		err := setupWorkspaceResources(root, []ResourceFile{{Path: path, Content: []byte("x")}})
		require.Error(t, err, path)
		assert.Contains(t, err.Error(), "escapes workspace", path)
	}
	assert.NoFileExists(t, filepath.Join(owned, "outside.txt"))
}

func TestResolveResourcePath_UNCShareRoot(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("UNC share roots exist only on Windows")
	}
	// Validation is pure, so the share is never contacted even if detection regresses.
	const share = `\\waza-test.invalid\share`
	for _, root := range []string{share, share + `\`} {
		cleanRoot := filepath.Clean(root)
		dest, err := resolveResourcePath(cleanRoot, `nested\f.txt`)
		require.NoError(t, err, root)
		assert.Equal(t, share+`\nested\f.txt`, dest, root)

		_, err = resolveResourcePath(cleanRoot, `\..\nested\f.txt`)
		require.Error(t, err, root)
		assert.Contains(t, err.Error(), "escapes workspace", root)
	}
}

func TestSetupWorkspaceResources_NonRootWorkspaceKeepsRootedPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("rooted relative paths exist only on Windows")
	}
	workspace := t.TempDir()
	require.NoError(t, setupWorkspaceResources(workspace, []ResourceFile{{Path: `\..\nested\f.txt`, Content: []byte("x")}}))
	assert.FileExists(t, filepath.Join(workspace, "nested", "f.txt"))
}

func TestSetupWorkspaceResources_RejectsVolumeQualifiedPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("volume-qualified relative paths exist only on Windows")
	}
	workspace := t.TempDir()
	err := setupWorkspaceResources(workspace, []ResourceFile{{Path: "D:fixture.txt", Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be relative")
	entries, err := os.ReadDir(workspace)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestResolveResourcePath_RejectsNormalizedVolumeQualifiedPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("volume-qualified relative paths exist only on Windows")
	}
	for _, root := range []string{`C:\`, `C:\ws`} {
		for _, path := range []string{`.\D:fixture.txt`, `nested\..\D:fixture.txt`} {
			// Check the lexical resolver so no resource can be written on failure.
			_, err := resolveResourcePath(root, path)
			assert.ErrorContains(t, err, "must be relative", "workspace %q, resource %q", root, path)
		}
	}
}

func TestSetupWorkspaceResources_RejectsSiblingPrefixEscape(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "ws")
	require.NoError(t, os.Mkdir(workspace, 0o755))

	err := setupWorkspaceResources(workspace, []ResourceFile{{Path: filepath.Join("..", "ws2", "f.txt"), Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes workspace")
	assert.NoFileExists(t, filepath.Join(parent, "ws2", "f.txt"))

	// Re-entering the workspace through its parent stays valid, as before.
	require.NoError(t, setupWorkspaceResources(workspace, []ResourceFile{{Path: filepath.Join("..", "ws", "f.txt"), Content: []byte("x")}}))
	assert.FileExists(t, filepath.Join(workspace, "f.txt"))
}

func TestResolveResourcePathRequiresExactWorkspaceSpelling(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("filepath.Rel folds case on Windows")
	}
	const workspace = `C:\ws`
	target, err := resolveResourcePath(workspace, `..\ws\f.txt`)
	require.NoError(t, err)
	assert.Equal(t, `C:\ws\f.txt`, target)

	_, err = resolveResourcePath(workspace, `..\WS\f.txt`)
	require.ErrorContains(t, err, "escapes workspace")
}

func TestPathWithinWorkspace(t *testing.T) {
	sep := string(os.PathSeparator)
	root := sep
	base := filepath.Join(sep, "ws")
	if runtime.GOOS == "windows" {
		root = `C:\`
		base = `C:\ws`
	}
	cases := []struct {
		name   string
		base   string
		target string
		want   bool
	}{
		{"child of root", root, filepath.Join(root, "tmp", "f.txt"), true},
		{"root itself", root, root, true},
		{"child of non-root", base, filepath.Join(base, "f.txt"), true},
		{"dot-dot prefixed name", base, filepath.Join(base, "..f.txt"), true},
		{"parent of non-root", base, root, false},
		{"sibling prefix", base, base + "2" + sep + "f.txt", false},
		{"unset workspace", ".", "f.txt", false},
		{"unset workspace itself", ".", ".", true},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, struct {
			name   string
			base   string
			target string
			want   bool
		}{"cross volume", root, `D:\f.txt`, false}, struct {
			name   string
			base   string
			target string
			want   bool
		}{"drive current directory", `C:`, `C:f.txt`, false})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, pathWithinWorkspace(filepath.Clean(tc.base), filepath.Clean(tc.target)))
		})
	}
}

func TestSetupWorkspaceResources_EmptyWorkspace(t *testing.T) {
	err := setupWorkspaceResources("", []ResourceFile{{Path: "file.txt", Content: []byte("x")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes workspace")
}

func BenchmarkSetupWorkspaceResourcesSharedDirectories(b *testing.B) {
	const fileCount = 2048
	resources := make([]ResourceFile, fileCount)
	for i := range resources {
		resources[i] = ResourceFile{
			Path:    filepath.Join("fixtures", fmt.Sprintf("group-%02d", i%16), fmt.Sprintf("file-%04d.txt", i)),
			Content: []byte("benchmark fixture"),
		}
	}

	root := b.TempDir()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		workspace := filepath.Join(root, fmt.Sprintf("run-%d", i))
		if err := setupWorkspaceResources(workspace, resources); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		if err := os.RemoveAll(workspace); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
}

func TestCaptureWorkspaceFiles_CapturesAllFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "root.txt"), []byte("root content"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "nested.txt"), []byte("nested content"), 0o644))

	files, err := captureWorkspaceFiles(dir, nil)
	require.NoError(t, err)
	require.Len(t, files, 2)
	assert.Equal(t, "root content", string(files["root.txt"]))
	assert.Equal(t, "nested content", string(files["sub/nested.txt"]))
}

func TestCaptureWorkspaceFiles_EmptyDir(t *testing.T) {
	files, err := captureWorkspaceFiles(t.TempDir(), nil)
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestCaptureWorkspaceFiles_EmptyString(t *testing.T) {
	files, err := captureWorkspaceFiles("", nil)
	require.NoError(t, err)
	assert.Nil(t, files)
}

func TestCaptureWorkspaceFiles_UsesForwardSlashes(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "b", "c.txt"), []byte("deep"), 0o644))

	files, err := captureWorkspaceFiles(dir, nil)
	require.NoError(t, err)
	_, ok := files["a/b/c.txt"]
	assert.True(t, ok, "keys should use forward slashes regardless of OS")
}

func TestCaptureWorkspaceFiles_ExcludesMetadataAndDependencies(t *testing.T) {
	dir := t.TempDir()
	for path, content := range map[string]string{
		"src/main.go":                  "package main",
		".git/objects/large":           "repository metadata",
		"node_modules/pkg/index.js":    "dependency",
		"nested/node_modules/pkg/data": "nested dependency",
	} {
		name := filepath.Join(dir, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o755))
		require.NoError(t, os.WriteFile(name, []byte(content), 0o644))
	}

	files, err := captureWorkspaceFiles(dir, nil)
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"src/main.go": []byte("package main")}, files)
}

func TestCaptureWorkspaceFiles_PreservesGraderTargetInsideExcludedDirectory(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "node_modules", "generated", "result.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
	require.NoError(t, os.WriteFile(target, []byte("graded output"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(target), "dependency.js"), []byte("ignored"), 0o644))

	files, err := captureWorkspaceFiles(dir, []string{"node_modules/generated/result.txt"})
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"node_modules/generated/result.txt": []byte("graded output")}, files)
}

func TestCaptureWorkspaceFiles_RejectsIncompleteCapture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits workspaceCaptureLimits
		files  map[string]string
		want   string
		code   models.InfrastructureDiagnosticCode
		limit  int64
	}{
		{
			name:   "file count",
			limits: workspaceCaptureLimits{maxFiles: 1, maxEntries: 10, maxFileBytes: 10, maxTotalBytes: 20},
			files:  map[string]string{"a.txt": "a", "b.txt": "b"},
			want:   "file count exceeds limit",
			code:   models.CaptureFileCount, limit: 1,
		},
		{
			name:   "per file",
			limits: workspaceCaptureLimits{maxFiles: 2, maxEntries: 10, maxFileBytes: 3, maxTotalBytes: 20},
			files:  map[string]string{"large.txt": "four"},
			want:   "exceeds per-file limit",
			code:   models.CaptureFileBytes, limit: 3,
		},
		{
			name:   "total bytes",
			limits: workspaceCaptureLimits{maxFiles: 2, maxEntries: 10, maxFileBytes: 10, maxTotalBytes: 5},
			files:  map[string]string{"a.txt": "aaa", "b.txt": "bbb"},
			want:   "would exceed total limit",
			code:   models.CaptureTotalBytes, limit: 5,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for path, content := range tc.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, path), []byte(content), 0o644))
			}

			files, err := captureWorkspaceFilesWithLimits(dir, nil, tc.limits)
			require.ErrorContains(t, err, tc.want)
			require.Nil(t, files, "partial captures must not reach graders")
			require.Equal(t, &models.InfrastructureDiagnostic{Code: tc.code, Limit: tc.limit}, CaptureDiagnostic(err))
		})
	}
}

func TestCaptureWorkspaceFiles_BoundsTraversalEntries(t *testing.T) {
	dir := t.TempDir()
	for i := range 4 {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.txt", i)), nil, 0o644))
	}

	files, err := captureWorkspaceFilesWithLimits(dir, nil, workspaceCaptureLimits{
		maxFiles: 10, maxEntries: 3, maxFileBytes: 10, maxTotalBytes: 10,
	})
	require.ErrorContains(t, err, "traversal entries exceed limit")
	require.Nil(t, files)
	require.Equal(t, &models.InfrastructureDiagnostic{Code: models.CaptureEntryCount, Limit: 3}, CaptureDiagnostic(err))
}

func TestCaptureWorkspaceFiles_PreservedSymlinkCannotEscapeWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("outside"), 0o644))
	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(dir, "output")))

	files, err := captureWorkspaceFiles(dir, []string{"output/outside.txt"})
	require.Error(t, err)
	require.Nil(t, files)
}

func TestCaptureWorkspaceFiles_PreservesConfinedSymlinkTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "target.txt"), []byte("ready"), 0o644))
	require.NoError(t, os.Symlink("target.txt", filepath.Join(dir, "result.txt")))

	files, err := captureWorkspaceFiles(dir, []string{"result.txt"})
	require.NoError(t, err)
	require.Equal(t, []byte("ready"), files["result.txt"])
}

func BenchmarkCaptureWorkspaceFilesDependencyTree(b *testing.B) {
	dir := b.TempDir()
	require.NoError(b, os.WriteFile(filepath.Join(dir, "source.go"), []byte("package sample\n"), 0o644))
	dependencies := filepath.Join(dir, "node_modules", "package")
	require.NoError(b, os.MkdirAll(dependencies, 0o755))
	content := make([]byte, 4<<10)
	for i := range 4096 {
		require.NoError(b, os.WriteFile(filepath.Join(dependencies, fmt.Sprintf("file-%04d.js", i)), content, 0o644))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_, err := captureWorkspaceFiles(dir, nil)
		if err != nil {
			b.Fatal(err)
		}
	}
}
