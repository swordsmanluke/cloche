package grpc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The seed moves onto the base branch when a container first needs it, then
// stays there: a branch that moves later must not part the container from the
// result branch cut for it.
func TestPinBaseSeed_ResolvesOnceAtFirstUse(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	head := captureRepoSeed(dir)
	d := &DaemonExecutor{projectDir: dir, baseBranch: "feature/a", containerSeed: head}

	// Created after the executor, so only a lookup at first use finds it.
	gitRun(t, dir, "checkout", "-q", "-b", "feature/a")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644))
	gitRun(t, dir, "add", "a.txt")
	gitRun(t, dir, "commit", "-q", "-m", "a")
	tip := gitHEAD(dir)

	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, RepoSeed{SHA: tip, Branch: "feature/a"}, d.containerSeed)

	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "later")
	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, tip, d.containerSeed.SHA)
}

func TestPinBaseSeed_MissingBranchIsAnError(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	head := captureRepoSeed(dir)
	d := &DaemonExecutor{projectDir: dir, baseBranch: "feature/gone", containerSeed: head}

	err := d.pinBaseSeed(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), `"feature/gone"`)
}

// With no base branch the seed is local main, else the captured HEAD;
// origin/main does not count.
func TestPinBaseSeed_Default(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	gitRun(t, dir, "checkout", "-q", "-B", "work")
	// Error ignored: git fails for whichever of the two does not exist.
	_ = exec.Command("git", "-C", dir, "branch", "-q", "-D", "main", "master").Run()
	gitRun(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "work")
	head := captureRepoSeed(dir)

	d := &DaemonExecutor{projectDir: dir, containerSeed: head}
	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, head, d.containerSeed)

	gitRun(t, dir, "branch", "main", "HEAD~1")
	d = &DaemonExecutor{projectDir: dir, containerSeed: head}
	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, "main", d.containerSeed.Branch)
	assert.NotEqual(t, head.SHA, d.containerSeed.SHA)

	// A DRA wake-up reads the checkout.
	d = &DaemonExecutor{projectDir: dir, containerSeed: head, seedFromHEAD: true}
	require.NoError(t, d.pinBaseSeed(context.Background()))
	assert.Equal(t, head, d.containerSeed)
}
