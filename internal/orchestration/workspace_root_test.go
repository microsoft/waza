package orchestration

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/microsoft/waza/internal/cache"
	"github.com/microsoft/waza/internal/config"
	"github.com/microsoft/waza/internal/execution"
	"github.com/microsoft/waza/internal/hooks"
	"github.com/microsoft/waza/internal/models"
	"github.com/stretchr/testify/require"
)

func TestWorkspacePlacementHookHelperProcess(t *testing.T) {
	args := hookHelperArgs()
	if len(args) == 0 {
		return
	}
	require.Len(t, args, 4)
	require.Equal(t, "retarget-if-marked", args[0])
	marker, target, alias := args[1], args[2], args[3]
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return
	}
	require.NoError(t, os.Remove(alias))
	require.NoError(t, os.Symlink(target, alias))
}

func TestValidateTaskWorkspacePlacementRejectsMissingFixtureOverlap(t *testing.T) {
	specDir := t.TempDir()
	fixture := filepath.Join("fixtures", "created-by-hook")
	workspaceRoot := filepath.Join(specDir, fixture)
	task := &models.TestCase{
		Stimulus: models.TaskStimulus{
			Metadata: map[string]any{"fixture": fixture},
		},
	}

	err := validateTaskWorkspacePlacement(workspaceRoot, specDir, task)
	require.ErrorContains(t, err, "cannot be inside fixture directory")
}

func TestValidateWorkspaceRootOverlapRejectsMissingFixtureInsideRoot(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	fixtureDir := filepath.Join(workspaceRoot, "fixtures")

	err := ValidateWorkspaceRootOverlap(workspaceRoot, fixtureDir)
	require.ErrorContains(t, err, "fixture directory")
	require.ErrorContains(t, err, "cannot be inside workspace root")
}

func TestValidateWorkspaceRootOverlapRejectsCaseVariantAncestor(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared")
	fixture := filepath.Join(shared, "Data")
	require.NoError(t, os.MkdirAll(fixture, 0o755))
	fixtureInfo, err := os.Stat(fixture)
	require.NoError(t, err)
	alternateInfo, err := os.Stat(filepath.Join(shared, "data"))
	if err != nil || !os.SameFile(fixtureInfo, alternateInfo) {
		t.Skip("filesystem is case-sensitive")
	}

	workspaceRoot := filepath.Join(shared, "data", "workspaces")
	require.ErrorContains(t,
		ValidateWorkspaceRootOverlap(workspaceRoot, fixture),
		"cannot be inside fixture directory",
	)

	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	fixtureChild := filepath.Join(shared, "DATA", "workspaces", "fixture")
	require.NoError(t, os.MkdirAll(fixtureChild, 0o755))
	require.ErrorContains(t,
		ValidateWorkspaceRootOverlap(workspaceRoot, fixtureChild),
		"cannot be inside workspace root",
	)
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsSkillWorkingDirectory(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	specDir := t.TempDir()
	workspaceRoot := filepath.Join(cwd, "workspaces")
	spec := &models.EvalSpec{}
	task := &models.TestCase{TestID: "task"}

	err := ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, []*models.TestCase{task})
	require.ErrorContains(t, err, "skill discovery working directory")
}

func TestValidateWorkspaceRootDiscoveryOverlapDoesNotWalkUnrelatedWorkingDirectoryTrees(t *testing.T) {
	cwd := t.TempDir()
	workspaceRoot := t.TempDir()
	alias := filepath.Join(cwd, "unrelated", "deep", "alias")
	require.NoError(t, os.MkdirAll(filepath.Dir(alias), 0o755))
	if err := os.Symlink(workspaceRoot, alias); err != nil {
		t.Skipf("directory symlinks are unavailable: %v", err)
	}
	t.Chdir(cwd)

	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		&models.EvalSpec{},
		t.TempDir(),
		[]*models.TestCase{{TestID: "task"}},
	))
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsConfiguredSkillDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	specDir := t.TempDir()
	skillDir := filepath.Join(specDir, "skills")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	workspaceRoot := filepath.Join(skillDir, "workspaces")
	spec := &models.EvalSpec{Config: models.Config{SkillPaths: []string{"skills"}}}

	err := ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		spec,
		specDir,
		[]*models.TestCase{{TestID: "task"}},
	)
	require.ErrorContains(t, err, "skill discovery directory")
}

func TestValidateWorkspaceRootDiscoveryOverlapTrimsConfiguredSkillDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	specDir := t.TempDir()
	workspaceRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	spec := &models.EvalSpec{Config: models.Config{SkillPaths: []string{workspaceRoot + " "}}}
	task := &models.TestCase{TestID: "task"}

	err := ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, []*models.TestCase{task})
	require.ErrorContains(t, err, "skill discovery directory")
	err = ValidateWorkspaceRootTriggerDiscoveryOverlap(workspaceRoot, spec, specDir)
	require.ErrorContains(t, err, "trigger skill discovery directory")
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsConfiguredAgentDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	specDir := t.TempDir()
	agentDir := filepath.Join(specDir, "agents")
	require.NoError(t, os.MkdirAll(agentDir, 0o755))
	workspaceRoot := filepath.Join(agentDir, "workspaces")
	spec := &models.EvalSpec{Config: models.Config{
		AgentPaths:     models.AgentPathList{"agents"},
		DisabledSkills: []string{"*"},
	}}

	err := ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		spec,
		specDir,
		[]*models.TestCase{{TestID: "task"}},
	)
	require.ErrorContains(t, err, "agent discovery directory")
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsEvalDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	repoRoot := t.TempDir()
	specDir := filepath.Join(repoRoot, "evals", "demo")
	require.NoError(t, os.MkdirAll(specDir, 0o755))
	spec := &models.EvalSpec{SkillName: "echoer"}
	tasks := []*models.TestCase{{TestID: "task"}}

	err := ValidateWorkspaceRootDiscoveryOverlap(specDir, spec, specDir, tasks)
	require.ErrorContains(t, err, "eval definition discovery directory")
	child := filepath.Join(specDir, "workspaces")
	// Roots containing the eval directory can write its definition files too.
	for _, root := range []string{child, filepath.Join(specDir, "absent"), filepath.Join(specDir, ".workspaces"), filepath.Join(specDir, "node_modules"), repoRoot, filepath.Dir(specDir)} {
		err = ValidateWorkspaceRootDiscoveryOverlap(root, spec, specDir, tasks)
		require.ErrorContains(t, err, "eval definition discovery directory", root)
	}
	require.NoError(t, os.Mkdir(child, 0o755))
	aliasDir := t.TempDir()
	for target, alias := range map[string]string{specDir: filepath.Join(aliasDir, "eval"), child: filepath.Join(aliasDir, "child")} {
		if os.Symlink(target, alias) == nil {
			err = ValidateWorkspaceRootDiscoveryOverlap(alias, spec, specDir, tasks)
			require.ErrorContains(t, err, "eval definition discovery directory", alias)
		}
	}
	// Roots two levels below the eval directory are never read.
	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(filepath.Join(child, "nested"), spec, specDir, tasks))
	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(t.TempDir(), spec, specDir, tasks))
	spec.Config.DisabledSkills = []string{"*"}
	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(specDir, spec, specDir, tasks))
}

// A child of the eval directory that aliases the workspace root would let the
// definition fallback read workspace-written SKILL.md or .agent.md files.
func TestValidateWorkspaceRootDiscoveryOverlapRejectsEvalChildAlias(t *testing.T) {
	t.Chdir(t.TempDir())
	specDir := t.TempDir()
	workspaceRoot := t.TempDir()
	spec := &models.EvalSpec{SkillName: "echoer"}
	tasks := []*models.TestCase{{TestID: "task"}}
	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks))
	if err := os.Symlink(workspaceRoot, filepath.Join(specDir, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	err := ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks)
	require.ErrorContains(t, err, "immediate skill discovery alias")
	require.ErrorContains(t, err, "linked")
	require.NoError(t, os.Remove(filepath.Join(specDir, "linked")))

	// Definition files read at either level must not resolve into the root.
	target := filepath.Join(workspaceRoot, "echoer.agent.md")
	require.NoError(t, os.WriteFile(target, []byte("---\nname: echoer\n---\n"), 0o600))
	child := filepath.Join(specDir, "child")
	require.NoError(t, os.Mkdir(child, 0o755))
	for _, link := range []string{filepath.Join(specDir, "echoer.agent.md"), filepath.Join(child, "skill.md")} {
		require.NoError(t, os.Symlink(target, link))
		err = ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks)
		require.ErrorContains(t, err, "skill definition symlink", link)
		require.NoError(t, os.Remove(link))
	}
	// A dangling definition alias is checked by its future target, not rejected outright.
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "missing"), filepath.Join(child, "SKILL.md")))
	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks))
	require.NoError(t, os.Remove(filepath.Join(child, "SKILL.md")))
	require.NoError(t, os.Symlink(filepath.Join(workspaceRoot, "later.md"), filepath.Join(child, "SKILL.md")))
	require.Error(t, ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks))
}

func TestValidateWorkspaceRootDiscoveryOverlapAllowsWorkingDirectoryWhenSkillsDisabled(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	spec := &models.EvalSpec{Config: models.Config{DisabledSkills: []string{"*"}}}

	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(
		filepath.Join(cwd, "workspaces"),
		spec,
		t.TempDir(),
		[]*models.TestCase{{TestID: "task"}},
	))
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsSettingsSelectedAncestorRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	agentRoot := filepath.Join(root, "vendor", "agents")
	workspaceRoot := filepath.Join(agentRoot, "workspaces")
	settings := filepath.Join(root, ".github", "copilot", "settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o755))
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.WriteFile(
		settings,
		[]byte(`{"agentDirectories":["vendor/agents"]}`),
		0o600,
	))
	spec := &models.EvalSpec{Config: models.Config{DisabledSkills: []string{"*"}}}

	err := ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		spec,
		t.TempDir(),
		[]*models.TestCase{{TestID: "task"}},
	)
	require.ErrorContains(t, err, "workspace root")
	require.ErrorContains(t, err, "repository discovery directory")
}

func TestValidateWorkspaceRootDiscoveryOverlapTrimsSettingsSelectedAncestorRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "vendor", "skills", "workspaces")
	settings := filepath.Join(root, ".github", "copilot", "settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o755))
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.WriteFile(
		settings,
		[]byte(`{"skillDirectories":["vendor/skills "]}`),
		0o600,
	))
	spec := &models.EvalSpec{Config: models.Config{DisabledSkills: []string{"*"}}}

	err := ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		spec,
		t.TempDir(),
		[]*models.TestCase{{TestID: "task"}},
	)
	require.ErrorContains(t, err, "repository discovery directory")
}

func TestValidateWorkspaceRootRepositoryDiscoveryOverlapRejectsMalformedSettings(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	settings := filepath.Join(root, ".github", "copilot", "settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o755))
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.WriteFile(settings, []byte("{"), 0o600))

	require.ErrorContains(t,
		ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot),
		"parsing workspace ancestor settings",
	)
}

func TestValidateWorkspaceRootRepositoryDiscoveryOverlapRejectsNonFileSettings(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	settings := filepath.Join(root, ".github", "copilot", "settings.json")
	require.NoError(t, os.MkdirAll(settings, 0o755))

	require.ErrorContains(t,
		ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot),
		"is not a regular file",
	)
}

func TestValidateWorkspaceRootRepositoryDiscoveryOverlapFollowsSettingsSymlink(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "vendor", "skills", "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	settingsDir := filepath.Join(root, ".github", "copilot")
	require.NoError(t, os.MkdirAll(settingsDir, 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(settingsDir, "team.json"),
		[]byte(`{"skillDirectories":["vendor/skills"]}`),
		0o600,
	))
	if err := os.Symlink("team.json", filepath.Join(settingsDir, "settings.json")); err != nil {
		t.Skipf("file symlinks unavailable: %v", err)
	}

	require.ErrorContains(t,
		ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot),
		"repository discovery directory",
	)
}

func TestValidateWorkspaceRootRepositoryDiscoveryOverlapChecksAbsoluteSettingsRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	content, err := json.Marshal(map[string]any{
		"skillDirectories": []string{workspaceRoot},
	})
	require.NoError(t, err)
	writeAncestorInstructionFile(
		t,
		root,
		filepath.Join(".github", "copilot", "settings.json"),
		string(content),
	)

	require.ErrorContains(t,
		ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot),
		"repository discovery directory",
	)
}

func TestValidateWorkspaceRootRepositoryDiscoveryOverlapRejectsNestedAlias(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	discoveryRoot := filepath.Join(root, ".agents", "skills")
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.MkdirAll(discoveryRoot, 0o755))
	alias := filepath.Join(discoveryRoot, "generated")
	if err := os.Symlink(workspaceRoot, alias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	err := ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot)
	require.ErrorContains(t, err, "repository discovery directory symlink")
	expectedRoot := filepath.Clean(workspaceRoot)
	if canonical, canonicalErr := filepath.EvalSymlinks(workspaceRoot); canonicalErr == nil {
		expectedRoot = canonical
	}
	require.ErrorContains(t, err, strconv.Quote(expectedRoot))
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsRetargetedSkillSymlink(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	skillRoot := filepath.Join(root, "skills")
	workspaceRoot := filepath.Join(root, "workspaces")
	safeTarget := filepath.Join(root, "safe")
	require.NoError(t, os.MkdirAll(skillRoot, 0o755))
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	require.NoError(t, os.MkdirAll(safeTarget, 0o755))
	link := filepath.Join(skillRoot, "helper")
	if err := os.Symlink(safeTarget, link); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	spec := &models.EvalSpec{Config: models.Config{SkillPaths: []string{skillRoot}}}
	tasks := []*models.TestCase{{TestID: "task"}}
	specDir := t.TempDir()

	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(workspaceRoot, link))
	err := ValidateWorkspaceRootDiscoveryOverlap(workspaceRoot, spec, specDir, tasks)
	require.ErrorContains(t, err, "discovery directory symlink")
}

func TestValidateWorkspaceRootRepositoryDiscoveryOverlapRejectsMissingAncestor(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "new-checkout", ".github", "skills", "workspaces")

	err := ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot)
	require.ErrorContains(t, err, "workspace root")
	require.ErrorContains(t, err, "repository discovery directory")
}

func TestPathVolumesAreDistinct(t *testing.T) {
	require.True(t, pathVolumesAreDistinct(`C:`, `D:`))
	require.True(t, pathVolumesAreDistinct(`C:`, `\\server\share`))
	require.False(t, pathVolumesAreDistinct(`C:`, `c:`))
	require.False(t, pathVolumesAreDistinct("", `D:`))
	require.False(t, pathVolumesAreDistinct(`C:`, ""))
}

func TestValidateWorkspaceRootRepositoryDiscoveryOverlapAllowsConfinedSymlink(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	safeTarget := filepath.Join(root, "vendor", "skills")
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, ".github", "skills")), 0o755))
	require.NoError(t, os.MkdirAll(safeTarget, 0o755))
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	link := filepath.Join(root, ".github", "skills")
	relativeTarget, err := filepath.Rel(filepath.Dir(link), safeTarget)
	require.NoError(t, err)
	if err := os.Symlink(relativeTarget, link); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	require.NoError(t, ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(workspaceRoot, link))
	require.ErrorContains(t,
		ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot),
		"repository discovery directory",
	)
}

func TestValidateWorkspaceRootDiscoveryOverlapSkipsDanglingAndNoiseTrees(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	workspaceRoot := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(cwd, ".git", "hooks"), 0o755))
	if err := os.Symlink("missing", filepath.Join(cwd, "dangling-dir")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	require.NoError(t, os.Symlink("missing", filepath.Join(cwd, ".git", "hooks", "unused")))

	require.NoError(t, ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		&models.EvalSpec{},
		t.TempDir(),
		[]*models.TestCase{{TestID: "task"}},
	))
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsDanglingImmediateCwdAlias(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	workspaceRoot := filepath.Join(t.TempDir(), "custom-workspaces")
	alias := filepath.Join(cwd, "generated")
	if err := os.Symlink(workspaceRoot, alias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	err := ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		&models.EvalSpec{},
		t.TempDir(),
		[]*models.TestCase{{TestID: "task"}},
	)
	require.ErrorContains(t, err, "immediate skill discovery alias")
	require.ErrorContains(t, err, strconv.Quote(filepath.Clean(workspaceRoot)))
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsDanglingWorkspaceTarget(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	discoveryRoot := filepath.Join(root, ".github", "skills")
	workspaceRoot := filepath.Join(root, "custom-workspaces")
	require.NoError(t, os.MkdirAll(discoveryRoot, 0o755))
	link := filepath.Join(discoveryRoot, "generated")
	if err := os.Symlink(workspaceRoot, link); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	spec := &models.EvalSpec{Config: models.Config{SkillPaths: []string{discoveryRoot}}}

	err := ValidateWorkspaceRootDiscoveryOverlap(
		workspaceRoot,
		spec,
		root,
		[]*models.TestCase{{TestID: "task"}},
	)
	require.ErrorContains(t, err, "discovery directory symlink")
	require.ErrorContains(t, err, strconv.Quote(filepath.Clean(workspaceRoot)))
}

func TestValidateWorkspaceRootDiscoveryOverlapRejectsDanglingRootSymlink(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	githubDir := filepath.Join(root, ".github")
	discoveryRoot := filepath.Join(githubDir, "skills")
	workspaceRoot := filepath.Join(root, "custom-workspaces")
	require.NoError(t, os.MkdirAll(githubDir, 0o755))
	if err := os.Symlink(workspaceRoot, discoveryRoot); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	err := ValidateWorkspaceRootRepositoryDiscoveryOverlap(workspaceRoot)
	require.ErrorContains(t, err, "repository discovery directory symlink")
	require.ErrorContains(t, err, strconv.Quote(filepath.Clean(workspaceRoot)))
}

func TestDiscoverySymlinkTraversalBoundsAliasesNotOrdinaryEntries(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := t.TempDir()
	for i := range 200 {
		require.NoError(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%d", i)), []byte("x"), 0o600))
	}
	validator := discoverySymlinkValidator{
		workspaceRoot: workspaceRoot,
		root:          root,
		description:   "test discovery directory",
		visited:       make(map[string]struct{}),
		aliasLimit:    1,
	}
	require.NoError(t, validator.visit(root, 0))

	target := t.TempDir()
	for i := range 2 {
		if err := os.Symlink(target, filepath.Join(root, fmt.Sprintf("alias-%d", i))); err != nil {
			t.Skipf("directory symlinks unavailable: %v", err)
		}
	}
	validator = discoverySymlinkValidator{
		workspaceRoot: workspaceRoot,
		root:          root,
		description:   "test discovery directory",
		visited:       make(map[string]struct{}),
		aliasLimit:    1,
	}
	require.ErrorContains(t, validator.visit(root, 0), "maximum symlink alias expansions")
}

func TestValidateTaskWorkspacePlacementAllowsExistingRegularFileFixture(t *testing.T) {
	specDir := t.TempDir()
	fixture := filepath.Join("fixtures", "input.txt")
	path := filepath.Join(specDir, fixture)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("fixture"), 0o600))
	task := &models.TestCase{
		Stimulus: models.TaskStimulus{
			Metadata: map[string]any{"fixture": fixture},
		},
	}

	require.NoError(t, validateTaskWorkspacePlacement(path, specDir, task))
}

func TestValidateTaskWorkspacePlacementUsesFixturePathValidation(t *testing.T) {
	specDir := t.TempDir()
	for _, fixture := range []string{
		"",
		filepath.Join(specDir, "absolute.txt"),
		"../outside",
		"fixtures/../outside",
	} {
		t.Run(fixture, func(t *testing.T) {
			task := &models.TestCase{
				Stimulus: models.TaskStimulus{
					Metadata: map[string]any{"fixture": fixture},
				},
			}

			require.Error(t, validateTaskWorkspacePlacement(t.TempDir(), specDir, task))
		})
	}
}

func TestRunBenchmark_RevalidatesWorkspacePlacementAfterBeforeTaskSymlinkRetarget(t *testing.T) {
	for _, concurrent := range []bool{false, true} {
		name := "sequential"
		if concurrent {
			name = "concurrent"
		}
		t.Run(name, func(t *testing.T) {
			specDir := t.TempDir()
			safe := filepath.Join(specDir, "safe")
			shared := filepath.Join(specDir, "shared")
			workspaceRoot := filepath.Join(shared, "data", "workspaces")
			require.NoError(t, os.MkdirAll(filepath.Join(safe, "data"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(safe, "data", "ok.txt"), []byte("ok"), 0o600))
			require.NoError(t, os.MkdirAll(filepath.Join(shared, "data"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(shared, "data", "ok.txt"), []byte("ok"), 0o600))
			require.NoError(t, os.MkdirAll(filepath.Join(safe, "data", "workspaces", "waza-1"), 0o755))
			require.NoError(t, os.WriteFile(
				filepath.Join(safe, "data", "workspaces", "waza-1", "secret.txt"),
				[]byte("do not copy"),
				0o600,
			))
			require.NoError(t, os.MkdirAll(filepath.Join(workspaceRoot, "waza-1"), 0o755))
			require.NoError(t, os.WriteFile(
				filepath.Join(workspaceRoot, "waza-1", "secret.txt"),
				[]byte("do not copy"),
				0o600,
			))
			alias := filepath.Join(specDir, "alias")
			if err := os.Symlink(safe, alias); err != nil {
				t.Skipf("directory symlinks are unavailable: %v", err)
			}
			marker := filepath.Join(specDir, "retarget-marker")
			hookParts := []string{
				os.Args[0],
				"-test.run=^TestWorkspacePlacementHookHelperProcess$",
				"--",
				"retarget-if-marked",
				marker,
				shared,
				alias,
			}
			for _, part := range hookParts {
				if strings.ContainsAny(part, " \t") {
					t.Skipf("hook command argument %q contains whitespace", part)
				}
			}

			require.NoError(t, os.WriteFile(filepath.Join(specDir, "task.yaml"), []byte(`id: placement
name: Placement
inputs:
  prompt: Read the fixture.
  context:
    fixture: alias/data
`), 0o600))

			spec := &models.EvalSpec{
				SpecIdentity: models.SpecIdentity{Name: "placement"},
				SkillName:    "example",
				Tasks:        []string{"task.yaml"},
				Config: models.Config{
					EngineType: "mock", ModelID: "offline", TrialsPerTask: 1, TimeoutSec: 30,
					Concurrent: concurrent,
				},
				Hooks: hooks.HooksConfig{
					BeforeTask: []hooks.HookConfig{{
						Command:     strings.Join(hookParts, " "),
						ErrorOnFail: true,
					}},
				},
			}
			resultCache := cache.New(t.TempDir())
			prewarm := NewEvalRunner(config.NewEvalConfig(
				spec,
				config.WithSpecDir(specDir),
				config.WithFixtureDir(safe),
				config.WithWorkspaceRoot(workspaceRoot),
			), execution.NewMockEngine("offline"), WithCache(resultCache), WithSkipGraders())
			prewarmed, err := prewarm.RunBenchmark(t.Context())
			require.NoError(t, err)
			require.False(t, prewarmed.TestOutcomes[0].Cached)

			positiveEngine := &hookCacheEngine{AgentEngine: execution.NewMockEngine("offline")}
			positive := NewEvalRunner(config.NewEvalConfig(
				spec,
				config.WithSpecDir(specDir),
				config.WithFixtureDir(safe),
				config.WithWorkspaceRoot(workspaceRoot),
			), positiveEngine, WithCache(resultCache), WithSkipGraders())
			positiveOutcome, err := positive.RunBenchmark(t.Context())
			require.NoError(t, err)
			require.True(t, positiveOutcome.TestOutcomes[0].Cached)
			require.Zero(t, positiveEngine.calls)

			require.NoError(t, os.WriteFile(marker, []byte("retarget"), 0o600))
			engine := &hookCacheEngine{AgentEngine: execution.NewMockEngine("offline")}
			runner := NewEvalRunner(config.NewEvalConfig(
				spec,
				config.WithSpecDir(specDir),
				config.WithFixtureDir(safe),
				config.WithWorkspaceRoot(workspaceRoot),
			), engine, WithCache(resultCache), WithSkipGraders())

			outcome, err := runner.RunBenchmark(t.Context())
			require.NoError(t, err)
			require.Len(t, outcome.TestOutcomes, 1)
			require.Equal(t, models.StatusError, outcome.TestOutcomes[0].Status)
			require.Len(t, outcome.TestOutcomes[0].Runs, 1)
			require.Contains(t, outcome.TestOutcomes[0].Runs[0].ErrorMsg, "cannot be inside fixture directory")
			require.ErrorContains(t, runner.OperationalCause(), "cannot be inside fixture directory")
			require.Zero(t, engine.calls)
			require.False(t, outcome.TestOutcomes[0].Cached)
		})
	}
}

func TestRunBenchmark_RevalidatesDiscoveryPlacementAfterBeforeTask(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "suite")
	skillRoot := filepath.Join(specDir, "skills")
	safeTarget := filepath.Join(root, "safe-skill")
	workspaceRoot := filepath.Join(root, "workspaces")
	alias := filepath.Join(skillRoot, "helper")
	require.NoError(t, os.MkdirAll(skillRoot, 0o755))
	require.NoError(t, os.MkdirAll(safeTarget, 0o755))
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	if err := os.Symlink(safeTarget, alias); err != nil {
		t.Skipf("directory symlinks are unavailable: %v", err)
	}
	marker := filepath.Join(root, "retarget-marker")
	require.NoError(t, os.WriteFile(marker, []byte("retarget"), 0o600))
	hookParts := []string{
		os.Args[0],
		"-test.run=^TestWorkspacePlacementHookHelperProcess$",
		"--",
		"retarget-if-marked",
		marker,
		workspaceRoot,
		alias,
	}
	for _, part := range hookParts {
		if strings.ContainsAny(part, " \t") {
			t.Skipf("hook command argument %q contains whitespace", part)
		}
	}
	require.NoError(t, os.WriteFile(filepath.Join(specDir, "task.yaml"), []byte(`id: placement
name: Placement
inputs:
  prompt: run
`), 0o600))
	t.Chdir(t.TempDir())

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "discovery-placement"},
		Tasks:        []string{"task.yaml"},
		Config: models.Config{
			EngineType: "mock", ModelID: "offline", TrialsPerTask: 1, TimeoutSec: 30,
			SkillPaths: []string{"skills"},
		},
		Hooks: hooks.HooksConfig{
			BeforeTask: []hooks.HookConfig{{
				Command:     strings.Join(hookParts, " "),
				ErrorOnFail: true,
			}},
		},
	}
	engine := &hookCacheEngine{AgentEngine: execution.NewMockEngine("offline")}
	runner := NewEvalRunner(config.NewEvalConfig(
		spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(specDir),
		config.WithWorkspaceRoot(workspaceRoot),
	), engine, WithSkipGraders())

	outcome, err := runner.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Equal(t, models.StatusError, outcome.TestOutcomes[0].Status)
	require.ErrorContains(t, runner.OperationalCause(), "discovery directory symlink")
	require.Zero(t, engine.calls)
}

func TestRunBenchmark_RevalidatesPlacementAfterTaskHook(t *testing.T) {
	specDir := t.TempDir()
	safe := filepath.Join(specDir, "safe")
	shared := filepath.Join(specDir, "shared")
	workspaceRoot := filepath.Join(shared, "data", "workspaces")
	require.NoError(t, os.MkdirAll(filepath.Join(safe, "data"), 0o755))
	require.NoError(t, os.MkdirAll(workspaceRoot, 0o755))
	alias := filepath.Join(specDir, "alias")
	if err := os.Symlink(safe, alias); err != nil {
		t.Skipf("directory symlinks are unavailable: %v", err)
	}
	marker := filepath.Join(specDir, "retarget-marker")
	require.NoError(t, os.WriteFile(marker, []byte("retarget"), 0o600))
	hookParts := []string{
		os.Args[0],
		"-test.run=^TestWorkspacePlacementHookHelperProcess$",
		"--",
		"retarget-if-marked",
		marker,
		shared,
		alias,
	}
	for _, part := range hookParts {
		if strings.ContainsAny(part, " \t") {
			t.Skipf("hook command argument %q contains whitespace", part)
		}
	}
	for _, task := range []struct {
		name, id string
	}{
		{name: "first.yaml", id: "first"},
		{name: "second.yaml", id: "second"},
	} {
		require.NoError(t, os.WriteFile(
			filepath.Join(specDir, task.name),
			[]byte("id: "+task.id+"\nname: "+task.id+"\ninputs:\n  prompt: run\n  context:\n    fixture: alias/data\n"),
			0o600,
		))
	}

	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "after-task-placement"},
		Tasks:        []string{"first.yaml", "second.yaml"},
		Config: models.Config{
			EngineType: "mock", ModelID: "offline", TrialsPerTask: 1, TimeoutSec: 30,
		},
		Hooks: hooks.HooksConfig{
			AfterTask: []hooks.HookConfig{{
				Command:     strings.Join(hookParts, " "),
				ErrorOnFail: true,
			}},
		},
	}
	engine := &hookCacheEngine{AgentEngine: execution.NewMockEngine("offline")}
	runner := NewEvalRunner(config.NewEvalConfig(
		spec,
		config.WithSpecDir(specDir),
		config.WithFixtureDir(safe),
		config.WithWorkspaceRoot(workspaceRoot),
	), engine, WithSkipGraders())

	outcome, err := runner.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Len(t, outcome.TestOutcomes, 2)
	require.Equal(t, models.StatusSkipped, outcome.TestOutcomes[0].Status)
	require.Equal(t, models.StatusError, outcome.TestOutcomes[1].Status)
	require.Contains(t, outcome.TestOutcomes[1].Runs[0].ErrorMsg, "cannot be inside fixture directory")
	require.Equal(t, 1, engine.calls)
}

func TestRunBenchmarkAvoidsRepeatedPlacementValidationWithoutBeforeTaskHook(t *testing.T) {
	specDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(specDir, "task.yaml"), []byte(`id: placement
name: Placement
inputs:
  prompt: run
`), 0o600))
	spec := &models.EvalSpec{
		SpecIdentity: models.SpecIdentity{Name: "placement-count"},
		Tasks:        []string{"task.yaml"},
		Config: models.Config{
			EngineType: "mock", ModelID: "offline", TrialsPerTask: 1, TimeoutSec: 30,
		},
	}
	validationCalls := 0
	runner := NewEvalRunner(
		config.NewEvalConfig(spec, config.WithSpecDir(specDir), config.WithFixtureDir(specDir)),
		execution.NewMockEngine("offline"),
		WithSkipGraders(),
	)
	runner.workspacePlacementValidator = func([]*models.TestCase) error {
		validationCalls++
		return nil
	}

	outcome, err := runner.RunBenchmark(t.Context())
	require.NoError(t, err)
	require.Len(t, outcome.TestOutcomes, 1)
	require.Equal(t, 2, validationCalls, "preflight and post-initialization admission should be the only unchanged-tree walks")
}
