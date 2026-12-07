package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

func seededWorkspace(t *testing.T, repo, tip string, filter PathFilter) (*fakeExecTransport, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr := &fakeExecTransport{root: root}
	require.NoError(t, SeedWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip, Branch: "master"}, filter))
	require.FileExists(t, filepath.Join(root, ".git", "shallow"))
	require.Equal(t, "1", git(t, root, "rev-list", "--count", "--all"))
	return tr, root
}

func TestDeepenWorkspace_AttachesHistoryAndKeepsWork(t *testing.T) {
	repo, tip := seedRepo(t)
	tr, root := seededWorkspace(t, repo, tip, nil)
	// Work done in the container: a commit, an uncommitted file, a dirty edit.
	require.NoError(t, os.WriteFile(filepath.Join(root, "dev.txt"), []byte("dev\n"), 0o644))
	git(t, root, "add", "dev.txt")
	git(t, root, "commit", "-q", "-m", "dev")
	devHead := git(t, root, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(root, "scratch.txt"), []byte("scratch\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("edited"), 0o644))

	require.NoError(t, DeepenWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip}))

	assert.NoFileExists(t, filepath.Join(root, ".git", "shallow"))
	assert.Equal(t, "4", git(t, root, "rev-list", "--count", "HEAD"))
	assert.Equal(t, devHead, git(t, root, "rev-parse", "HEAD"))
	assert.Equal(t, git(t, repo, "rev-list", "--max-parents=0", "HEAD"), git(t, root, "rev-list", "--max-parents=0", "HEAD"))
	b, _ := os.ReadFile(filepath.Join(root, "scratch.txt"))
	assert.Equal(t, "scratch\n", string(b))
	b, _ = os.ReadFile(filepath.Join(root, "a.txt"))
	assert.Equal(t, "edited", string(b))
	git(t, root, "fsck", "--strict")
}

func TestDeepenWorkspace_SeedCommitAttachesThroughItsParents(t *testing.T) {
	repo, tip := seedRepo(t)
	filter := func(rel string) bool { return rel == "a.txt" }
	require.NoError(t, os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("k"), 0o644))
	git(t, repo, "add", "keep.txt")
	git(t, repo, "commit", "-q", "-m", "four")
	tip = git(t, repo, "rev-parse", "HEAD")
	tr, root := seededWorkspace(t, repo, tip, filter)
	assert.NoFileExists(t, filepath.Join(root, "a.txt"))

	require.NoError(t, DeepenWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip}))
	assert.Equal(t, "4", git(t, root, "rev-list", "--count", "HEAD"))
	assert.NoFileExists(t, filepath.Join(root, "a.txt"), "the tip checkout still hides the excluded path")
	git(t, root, "fsck", "--strict")
}

func TestDeepenWorkspace_NestedRepositories(t *testing.T) {
	outer, outerTip := seedRepo(t)
	child, childTip := seedRepo(t)
	root := filepath.Join(t.TempDir(), "workspace")
	require.NoError(t, os.MkdirAll(root, 0o755))
	tr := &fakeExecTransport{root: root}
	seed := ports.PushSeed{RepoDir: outer, BaseSHA: outerTip, Branch: "master",
		Nested: []ports.PushSeedRepo{{Path: "libs/core", RepoDir: child, BaseSHA: childTip, Branch: "master"}}}
	require.NoError(t, SeedWorkspace(context.Background(), tr, seed, nil))
	require.NoError(t, DeepenWorkspace(context.Background(), tr, seed))
	assert.Equal(t, "3", git(t, root, "rev-list", "--count", "HEAD"))
	assert.Equal(t, "3", git(t, filepath.Join(root, "libs", "core"), "rev-list", "--count", "HEAD"))
	assert.NoFileExists(t, filepath.Join(root, "libs", "core", ".git", "shallow"))
}

func TestDeepenWorkspace_MergeBaseBringsEveryParent(t *testing.T) {
	repo, _ := seedRepo(t)
	git(t, repo, "checkout", "-q", "-b", "side", "HEAD~1")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "side.txt"), []byte("s"), 0o644))
	git(t, repo, "add", "side.txt")
	git(t, repo, "commit", "-q", "-m", "side")
	git(t, repo, "checkout", "-q", "master")
	git(t, repo, "merge", "-q", "--no-ff", "-m", "merge", "side")
	tip := git(t, repo, "rev-parse", "HEAD")
	tr, root := seededWorkspace(t, repo, tip, nil)
	require.NoError(t, DeepenWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip}))
	assert.Equal(t, git(t, repo, "rev-list", "--count", "HEAD"), git(t, root, "rev-list", "--count", "HEAD"))
	git(t, root, "fsck", "--strict")
}

func TestDeepenWorkspace_RootCommitHasNothingToPush(t *testing.T) {
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "master")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "a"), []byte("a"), 0o644))
	git(t, repo, "add", "a")
	git(t, repo, "commit", "-q", "-m", "only")
	tip := git(t, repo, "rev-parse", "HEAD")
	tr, root := seededWorkspace(t, repo, tip, nil)
	require.NoError(t, DeepenWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip}))
	assert.NoFileExists(t, filepath.Join(root, ".git", "shallow"))
}

func TestDeepenWorkspace_PushFailureIsAClearError(t *testing.T) {
	repo, tip := seedRepo(t)
	tr, root := seededWorkspace(t, repo, tip, nil)
	tr.failPush = true
	err := DeepenWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deepening workspace")
	assert.Contains(t, err.Error(), "container is not running")
	assert.FileExists(t, filepath.Join(root, ".git", "shallow"), "a failed push leaves the workspace shallow")
}

func TestDeepenWorkspace_NeverSendsAnotherRunsObjects(t *testing.T) {
	repo, tip := seedRepo(t)
	git(t, repo, "checkout", "-q", "-b", "other", "HEAD~1")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "secret.txt"), []byte("other run"), 0o644))
	git(t, repo, "add", "secret.txt")
	git(t, repo, "commit", "-q", "-m", "other run")
	other := git(t, repo, "rev-parse", "HEAD")
	git(t, repo, "checkout", "-q", "master")
	tr, root := seededWorkspace(t, repo, tip, nil)
	require.NoError(t, DeepenWorkspace(context.Background(), tr, ports.PushSeed{RepoDir: repo, BaseSHA: tip}))
	assert.Equal(t, "commit", git(t, root, "cat-file", "-t", git(t, root, "rev-parse", "HEAD~1")))
	cmd := gitCmdIn(root, "cat-file", "-e", other)
	assert.Error(t, cmd.Run(), "the container must not hold the other run's commit")
}

func TestDeepenWorkspace_RequiresABase(t *testing.T) {
	err := DeepenWorkspace(context.Background(), &fakeExecTransport{root: t.TempDir()}, ports.PushSeed{RepoDir: t.TempDir()})
	require.Error(t, err)
}

func gitCmdIn(dir string, args ...string) *exec.Cmd {
	return exec.Command("git", append([]string{"-C", dir}, args...)...)
}
