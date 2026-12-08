package grpc

import (
	"context"
	"os"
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
