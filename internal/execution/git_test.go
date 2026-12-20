package execution

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/microsoft/waza/internal/models"
	"github.com/microsoft/waza/internal/testutil/fixturedir"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// initSourceRepo creates a tiny local git repository with a single commit
// containing a known file. It returns the absolute path to the repo. The
// repo's user identity is set per-repo so the test doesn't depend on the
// caller's global git config (important on CI).
func initSourceRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not available: %v", err)
	}

	repoDir := t.TempDir()
	runOrFail(t, repoDir, "git", "init", "--initial-branch=main", ".")
	runOrFail(t, repoDir, "git", "config", "user.email", "waza-test@example.com")
	runOrFail(t, repoDir, "git", "config", "user.name", "Waza Test")
	// Disable autocrlf so checked-out files always use LF, matching the literal
	// "hello\n" assertions. Without this, Windows git converts to CRLF on checkout.
	runOrFail(t, repoDir, "git", "config", "core.autocrlf", "false")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644))
	runOrFail(t, repoDir, "git", "add", "README.md")
	runOrFail(t, repoDir, "git", "commit", "-m", "initial")
	return repoDir
}

func runOrFail(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "%s %s failed: %s", name, strings.Join(args, " "), string(out))
}

func TestCloneGitResources_WorktreeFromHEAD(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resources, err := CloneGitResources(ctx, []models.GitResource{{
		Type:   models.GitResourceTypeWorktree,
		Source: source,
		Dest:   "checkout",
	}}, workspace)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	t.Cleanup(func() {
		_ = resources[0].Cleanup(ctx)
	})

	// File from the source HEAD must be visible in the checkout.
	got, err := os.ReadFile(filepath.Join(workspace, "checkout", "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "hello\n", string(got))

	// Cleanup removes the worktree.
	require.NoError(t, resources[0].Cleanup(ctx))
	_, err = os.Stat(filepath.Join(workspace, "checkout"))
	assert.True(t, os.IsNotExist(err), "expected checkout dir to be removed, got %v", err)

	// Cleanup is idempotent.
	require.NoError(t, resources[0].Cleanup(ctx))
}

func TestCloneGitResources_WorktreeWithBranchName_UsesDetach(t *testing.T) {
	source := initSourceRepo(t)
	// `main` is already checked out at the source repo. Without --detach
	// `git worktree add` would refuse with "already checked out".
	workspace := t.TempDir()
	ctx := context.Background()

	resources, err := CloneGitResources(ctx, []models.GitResource{{
		Type:   models.GitResourceTypeWorktree,
		Source: source,
		Commit: "main",
		Dest:   "wt",
	}}, workspace)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resources[0].Cleanup(ctx) })

	got, err := os.ReadFile(filepath.Join(workspace, "wt", "README.md"))
	require.NoError(t, err)
	assert.Equal(t, "hello\n", string(got))
}

func TestWorktreeOperationsShareCommonDirectory(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	linked, err := gitWorktreeAdd(t.Context(), source, "", filepath.Join(workspace, "linked"), nil)
	require.NoError(t, err)
	defer func() { assert.NoError(t, linked.Cleanup(t.Context())) }()
	worktree, err := gitWorktreeAdd(t.Context(), source, "", filepath.Join(workspace, "checkout"), nil)
	require.NoError(t, err)
	metadataOnly, err := gitWorktreeAdd(t.Context(), source, "", filepath.Join(workspace, "metadata-only"), nil)
	require.NoError(t, err)
	require.NoError(t, fixturedir.RemoveAll(metadataOnly.target))
	resources := []models.GitResource{{Type: models.GitResourceTypeWorktree, Source: linked.target, Dest: "nested"}}

	t.Run("while common directory is busy", func(t *testing.T) {
		commonDir := worktree.commonDir
		if runtime.GOOS == "windows" && len(filepath.VolumeName(commonDir)) == 2 {
			commonDir = `\\?\` + strings.ToUpper(commonDir)
		}
		identity, err := directoryIdentity(commonDir)
		require.NoError(t, err)
		unlock, err := lockWorktreeOperations(t.Context(), commonDir, identity)
		require.NoError(t, err)
		defer unlock()

		ctx, cancelWait := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancelWait()
		_, err = CloneGitResources(ctx, resources, workspace)
		for _, err := range []error{err, worktree.Cleanup(ctx), metadataOnly.CleanupMetadata(ctx)} {
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.ErrorContains(t, err, "waiting for git worktree operations")
		}
		require.NoDirExists(t, filepath.Join(workspace, "nested"))
	})

	nested, err := CloneGitResources(t.Context(), resources, workspace)
	require.NoError(t, err)
	defer func() { assert.NoError(t, nested[0].Cleanup(t.Context())) }()
	require.NoError(t, worktree.Cleanup(t.Context()))
	require.NoError(t, metadataOnly.CleanupMetadata(t.Context()))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.NoError(t, worktree.Cleanup(ctx))
	require.NoError(t, metadataOnly.CleanupMetadata(ctx))
}

func TestShutdownReportsContendedWorktreeMetadataCleanup(t *testing.T) {
	source := initSourceRepo(t)
	worktree, err := gitWorktreeAdd(t.Context(), source, "", filepath.Join(t.TempDir(), "checkout"), nil)
	require.NoError(t, err)
	defer func() { assert.NoError(t, worktree.Cleanup(t.Context())) }()
	require.NoError(t, fixturedir.RemoveAll(worktree.target))

	synctest.Test(t, func(t *testing.T) {
		unlock, err := lockWorktreeOperations(t.Context(), worktree.commonDir, worktree.commonIdentity)
		require.NoError(t, err)
		defer unlock()
		engine := &CopilotEngine{}
		err = engine.cleanupShutdownResources(t.Context(), nil, []GitResource{worktree})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, filepath.Base(worktree.adminDir))
		require.Equal(t, []GitResource{worktree}, engine.gitResources)
	})
	require.NoError(t, worktree.CleanupMetadata(t.Context()))
	require.NoDirExists(t, worktree.adminDir)
}

func TestDiagnosticTeardownRetainsContendedWorktreeMetadataCleanup(t *testing.T) {
	source := initSourceRepo(t)
	worktree, err := gitWorktreeAdd(t.Context(), source, "", filepath.Join(t.TempDir(), "checkout"), nil)
	require.NoError(t, err)
	defer func() { assert.NoError(t, worktree.Cleanup(t.Context())) }()
	require.NoError(t, fixturedir.RemoveAll(worktree.target))
	engine := &CopilotEngine{}
	newOp := func() *diagnosticOperation {
		return &diagnosticOperation{state: &diagnosticState{observer: func(ExecutionDiagnostic) error { return nil }}}
	}

	synctest.Test(t, func(t *testing.T) {
		unlock, err := lockWorktreeOperations(t.Context(), worktree.commonDir, worktree.commonIdentity)
		require.NoError(t, err)
		defer unlock()
		op := newOp()
		engine.cleanupDiagnosticResources(t.Context(), op, nil, []GitResource{worktree})
		require.Error(t, op.err())
		require.Equal(t, []GitResource{worktree}, engine.gitResources)
	})
	retained := engine.gitResources
	engine.gitResources = nil
	op := newOp()
	engine.cleanupDiagnosticResources(t.Context(), op, nil, retained)
	require.NoError(t, op.err())
	require.Empty(t, engine.gitResources)
	require.NoDirExists(t, worktree.adminDir)
}

func TestCloneGitResourcesCleansEarlierWorktreeWhenLaterResourceFails(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	checkout := filepath.Join(workspace, "checkout")

	_, err := CloneGitResources(t.Context(), []models.GitResource{
		{Type: models.GitResourceTypeWorktree, Source: source, Dest: "checkout"},
		{Type: models.GitResourceTypeWorktree, Source: source, Commit: "missing-commit", Dest: "second"},
	}, workspace)
	require.Error(t, err)
	require.ErrorContains(t, err, "git resource 1")
	require.NoDirExists(t, checkout)
	output, gitErr := runGit(t.Context(), source, "worktree", "list", "--porcelain")
	require.NoError(t, gitErr)
	require.Equal(t, 1, strings.Count(output, "worktree "), output)
}

// failingGitResource injects a cleanup failure into batch-rollback tests.
type failingGitResource struct {
	err error
}

// Cleanup returns the configured rollback failure.
func (r *failingGitResource) Cleanup(context.Context) error {
	return r.err
}

func TestRollbackGitResourcesUsesUncanceledContextAndJoinsCleanupErrors(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	resources, err := CloneGitResources(t.Context(), []models.GitResource{{
		Type: models.GitResourceTypeWorktree, Source: source, Dest: "checkout",
	}}, workspace)
	require.NoError(t, err)
	require.Len(t, resources, 1)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	materializationErr := errors.New("git resource 1: checkout canceled")
	cleanupErr := errors.New("cleanup probe failed")

	failed, err := rollbackGitResources(
		ctx,
		[]GitResource{resources[0], &failingGitResource{err: cleanupErr}},
		nil,
		materializationErr,
	)
	require.ErrorIs(t, err, materializationErr)
	require.ErrorIs(t, err, cleanupErr)
	require.Len(t, failed, 1)
	require.NoDirExists(t, filepath.Join(workspace, "checkout"))
	output, gitErr := runGit(t.Context(), source, "worktree", "list", "--porcelain")
	require.NoError(t, gitErr)
	require.Equal(t, 1, strings.Count(output, "worktree "), output)
}

func TestRollbackGitWorktreeAddIgnoresCanceledMaterializationContext(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	worktree, err := gitWorktreeAdd(t.Context(), source, "", filepath.Join(workspace, "checkout"), nil)
	require.NoError(t, err)
	adminDir := worktree.adminDir
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cause := errors.New("record administrative directory")

	unlock, err := lockWorktreeOperations(t.Context(), worktree.commonDir, worktree.commonIdentity)
	require.NoError(t, err)
	defer unlock()
	err = rollbackGitWorktreeAdd(ctx, worktree, nil, cause)
	require.ErrorIs(t, err, cause)
	require.NoDirExists(t, worktree.target)
	require.NoDirExists(t, adminDir)
}

func TestRollbackGitWorktreeAddUsesRecordedMetadataWithoutTargetIdentity(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	target := filepath.Join(workspace, "checkout")
	worktree, err := gitWorktreeAdd(t.Context(), source, "", target, nil)
	require.NoError(t, err)
	adminDir := worktree.adminDir
	worktree.targetIdentity = nil

	err = rollbackGitWorktreeAdd(t.Context(), worktree, nil, errors.New("identify target"))
	require.ErrorContains(t, err, "identify target")
	require.NoDirExists(t, adminDir)
	require.DirExists(t, target, "metadata-only rollback must not remove an unverified target")
	output, gitErr := runGit(t.Context(), source, "worktree", "list", "--porcelain")
	require.NoError(t, gitErr)
	require.Equal(t, 1, strings.Count(output, "worktree "), output)
}

func TestRollbackGitWorktreeAddRecoversMetadataAfterTargetDisappears(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	unrelated, err := gitWorktreeAdd(
		t.Context(),
		source,
		"",
		filepath.Join(workspace, "unrelated"),
		nil,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = unrelated.Cleanup(context.Background()) })

	target := filepath.Join(workspace, "checkout")
	_, err = runGit(t.Context(), source, "worktree", "add", "--detach", target)
	require.NoError(t, err)
	require.NoError(t, fixturedir.RemoveAll(target))

	commonDir, err := gitCommonDir(t.Context(), source)
	require.NoError(t, err)
	identity, err := directoryIdentity(commonDir)
	require.NoError(t, err)
	worktree := &gitWorktree{sourceDir: source, commonDir: commonDir, commonIdentity: identity, target: target}
	require.ErrorIs(t, worktree.recordAdminDir(), fs.ErrNotExist)
	recordedAdminDir := worktree.adminDir
	require.NotEmpty(t, recordedAdminDir)
	_, err = os.Lstat(target)
	require.ErrorIs(t, err, os.ErrNotExist)

	err = rollbackGitWorktreeAdd(t.Context(), worktree, nil, errors.New("identify target"))
	require.ErrorContains(t, err, "identify target")
	require.NoDirExists(t, recordedAdminDir)
	require.DirExists(t, unrelated.adminDir)
	output, gitErr := runGit(t.Context(), source, "worktree", "list", "--porcelain")
	require.NoError(t, gitErr)
	require.Equal(t, 2, strings.Count(output, "worktree "), output)
	require.NotContains(t, output, "worktree "+filepath.ToSlash(target))
}

func TestCanonicalWorktreeBacklinkResolvesAliasedAncestorForMissingLeaf(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	require.NoError(t, os.MkdirAll(realDir, 0o755))
	aliasDir := filepath.Join(root, "alias")
	if err := os.Symlink(realDir, aliasDir); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	got, err := canonicalWorktreeBacklink(filepath.Join(aliasDir, "missing", ".git"))
	require.NoError(t, err)
	want, err := canonicalWorktreeBacklink(filepath.Join(realDir, "missing", ".git"))
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestRollbackGitWorktreeAddPropagatesCleanupFailure(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	worktree, err := gitWorktreeAdd(t.Context(), source, "", filepath.Join(workspace, "checkout"), nil)
	require.NoError(t, err)
	originalSource := worktree.sourceDir
	worktree.sourceDir = filepath.Join(workspace, "missing-repository")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cause := errors.New("record administrative directory")

	err = rollbackGitWorktreeAdd(ctx, worktree, nil, cause)
	require.ErrorIs(t, err, cause)
	require.ErrorContains(t, err, "git worktree remove failed")

	worktree.sourceDir = originalSource
	require.NoError(t, worktree.Cleanup(t.Context()))
}

func TestGitWorktreeCleanupMetadataRetainsMismatchedBacklink(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	resources, err := CloneGitResources(t.Context(), []models.GitResource{{
		Type: models.GitResourceTypeWorktree, Source: source, Dest: "checkout",
	}}, workspace)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	worktree, ok := resources[0].(*gitWorktree)
	require.True(t, ok)
	backlinkPath := filepath.Join(worktree.adminDir, "gitdir")
	originalBacklink, err := os.ReadFile(backlinkPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(
		backlinkPath,
		[]byte(filepath.Join(workspace, "different-checkout", ".git")+"\n"),
		0o600,
	))

	require.NoError(t, worktree.CleanupMetadata(t.Context()))
	require.DirExists(t, worktree.adminDir)

	require.NoError(t, os.WriteFile(backlinkPath, originalBacklink, 0o600))
	worktree.cleaned.Store(false)
	require.NoError(t, worktree.Cleanup(t.Context()))
}

func TestGitWorktreeCleanupRetainsReplacedRegistrationWithSameBacklink(t *testing.T) {
	source := initSourceRepo(t)
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	require.NoError(t, os.Mkdir(workspace, 0o700))
	resources, err := CloneGitResources(t.Context(), []models.GitResource{{
		Type: models.GitResourceTypeWorktree, Source: source, Dest: "checkout",
	}}, workspace)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	worktree, ok := resources[0].(*gitWorktree)
	require.True(t, ok)
	originalAdminDir := worktree.adminDir
	originalBacklink, err := os.ReadFile(filepath.Join(originalAdminDir, "gitdir"))
	require.NoError(t, err)

	require.NoError(t, os.Rename(workspace, workspace+"-moved"))
	_, err = runGit(t.Context(), source, "worktree", "prune")
	require.NoError(t, err)
	require.NoDirExists(t, originalAdminDir)

	require.NoError(t, os.Mkdir(workspace, 0o700))
	_, err = runGit(t.Context(), source, "worktree", "add", "--detach", worktree.target)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = runGit(context.Background(), source, "worktree", "remove", "--force", worktree.target)
	})
	replacementBacklink, err := os.ReadFile(filepath.Join(originalAdminDir, "gitdir"))
	require.NoError(t, err)
	require.Equal(t, string(originalBacklink), string(replacementBacklink))

	require.NoError(t, worktree.CleanupMetadata(t.Context()))
	require.DirExists(t, originalAdminDir)
	list, err := runGit(t.Context(), source, "worktree", "list", "--porcelain")
	require.NoError(t, err)
	require.Contains(t, list, "worktree "+filepath.ToSlash(canonicalTestPath(t, worktree.target)))
	status, err := runGit(t.Context(), worktree.target, "status", "--porcelain")
	require.NoError(t, err)
	require.Empty(t, status)
}

func TestGitWorktreeCleanupRetainsRegistrationWithoutOwnedMarker(t *testing.T) {
	for _, test := range []struct {
		name         string
		changeMarker func(string) error
	}{
		{
			name: "removed marker",
			changeMarker: func(path string) error {
				return os.Remove(path)
			},
		},
		{
			name: "replacement marker",
			changeMarker: func(path string) error {
				return os.WriteFile(path, []byte("replacement"), 0o600)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := initSourceRepo(t)
			workspace := t.TempDir()
			resources, err := CloneGitResources(t.Context(), []models.GitResource{{
				Type: models.GitResourceTypeWorktree, Source: source, Dest: "checkout",
			}}, workspace)
			require.NoError(t, err)
			require.Len(t, resources, 1)
			worktree, ok := resources[0].(*gitWorktree)
			require.True(t, ok)
			t.Cleanup(func() {
				_, _ = runGit(context.Background(), source, "worktree", "remove", "--force", worktree.target)
			})

			require.NoError(t, test.changeMarker(filepath.Join(worktree.adminDir, gitWorktreeOwnerMarker)))
			require.NoError(t, worktree.Cleanup(t.Context()))

			require.DirExists(t, worktree.adminDir)
			list, err := runGit(t.Context(), source, "worktree", "list", "--porcelain")
			require.NoError(t, err)
			require.Contains(t, list, "worktree "+filepath.ToSlash(canonicalTestPath(t, worktree.target)))
			status, err := runGit(t.Context(), worktree.target, "status", "--porcelain")
			require.NoError(t, err)
			require.Empty(t, status)
		})
	}
}

func TestCloneGitResources_RejectsMissingSource(t *testing.T) {
	workspace := t.TempDir()
	_, err := CloneGitResources(context.Background(), []models.GitResource{{
		Type: models.GitResourceTypeWorktree,
	}}, workspace)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "source")
}

func TestCloneGitResources_RejectsTraversalDest(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	_, err := CloneGitResources(context.Background(), []models.GitResource{{
		Type:   models.GitResourceTypeWorktree,
		Source: source,
		Dest:   "../outside",
	}}, workspace)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "..")
}

func TestCloneGitResources_RejectsUnsupportedType(t *testing.T) {
	workspace := t.TempDir()
	_, err := CloneGitResources(context.Background(), []models.GitResource{{
		Type:   "ftp",
		Source: "/tmp",
	}}, workspace)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported")
}

func TestCloneGitResources_RequiresDest(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()

	// The engine creates the workspace directory before calling
	// CloneGitResources, so `git worktree add` cannot use the workspace
	// root as its target. Dest is therefore required for the worktree
	// strategy.
	_, err := CloneGitResources(context.Background(), []models.GitResource{{
		Type:   models.GitResourceTypeWorktree,
		Source: source,
	}}, workspace)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "dest is required")
}

func TestCloneGitResources_RejectsTraversalSegmentInDest(t *testing.T) {
	source := initSourceRepo(t)
	workspace := t.TempDir()
	// "foo/../bar" normalizes to "bar" and would slip past a post-Clean
	// check, but validation should reject the raw '..' segment outright.
	_, err := CloneGitResources(context.Background(), []models.GitResource{{
		Type:   models.GitResourceTypeWorktree,
		Source: source,
		Dest:   "foo/../bar",
	}}, workspace)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "..")
}

func TestResolveWorkDir_RejectsTraversalSegment(t *testing.T) {
	ws := t.TempDir()
	_, err := ResolveWorkDir(ws, "foo/../bar")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "..")
}

func TestResolveWorkDir(t *testing.T) {
	ws := t.TempDir()

	got, err := ResolveWorkDir(ws, "")
	require.NoError(t, err)
	assert.Equal(t, ws, got)

	got, err = ResolveWorkDir(ws, "sub/dir")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(ws, "sub", "dir"), got)

	_, err = ResolveWorkDir(ws, "../escape")
	require.Error(t, err)

	_, err = ResolveWorkDir(ws, "/abs/path")
	require.Error(t, err)
}
