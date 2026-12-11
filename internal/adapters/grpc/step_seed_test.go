package grpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/module"
)

// seedFixture is a repository with a branch per name, each one commit on main.
func seedFixture(t *testing.T, branches ...string) (*DaemonExecutor, resolvedRepo) {
	t.Helper()
	dir := t.TempDir()
	initGitRepo(t, dir)
	gitCmd(t, dir, "branch", "-M", "main")
	for _, b := range branches {
		gitCmd(t, dir, "checkout", "-q", "-b", b, "main")
		require.NoError(t, os.WriteFile(filepath.Join(dir, b+".txt"), []byte(b), 0o644))
		gitCmd(t, dir, "add", "-A")
		gitCmd(t, dir, "commit", "-q", "-m", b)
	}
	gitCmd(t, dir, "checkout", "-q", "main")
	store, err := sqlite.NewStore(filepath.Join(t.TempDir(), "db"))
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	d := NewDaemonExecutor(DaemonExecutorConfig{ProjectDir: dir, Store: store, TaskID: "t1", AttemptID: "at01"})
	d.hostExec = &host.Executor{HostRunID: "run1"}
	return d, resolvedRepo{Name: "mono", Path: dir}
}

func publish(d *DaemonExecutor, r resolvedRepo, branch string) error {
	return d.publishStepResult(context.Background(), &stepScope{recordKey: "check"},
		[]repoWorktree{{Repo: r, Worktree: worktreeOn(branch)}})
}

func (d *DaemonExecutor) setKV(t *testing.T, key, value string) {
	t.Helper()
	require.NoError(t, d.store.SetContextKey(context.Background(), d.taskID, d.attemptID, d.kvRunID(), key, value))
}

func (d *DaemonExecutor) kv(key string) string {
	v, _ := d.kvGet(context.Background(), key)
	return v
}

// Publishing keeps repositories published earlier listed, and refuses a branch
// that lacks commits already published.
func TestPublishStepResult(t *testing.T) {
	d, r := seedFixture(t, "develop", "other")
	gitCmd(t, r.Path, "branch", "check-repos-1", "develop")
	d.setKV(t, "child_repos", "web")
	d.setKV(t, "child_branch:mono", "develop")

	require.NoError(t, publish(d, r, "check-repos-1"))
	assert.Equal(t, "web,mono", d.kv("child_repos"))
	assert.Equal(t, "check-repos-1", d.kv("child_branch:mono"))
	assert.Empty(t, d.kv("child_branch"), "two repositories have no single branch")

	err := publish(d, r, "other")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "holds commits it does not")
	assert.Equal(t, "check-repos-1", d.kv("child_branch:mono"))
}

// A container reused after a step with repos published must not drop new work
// silently; one that changed nothing is fine.
func TestStrandedWork(t *testing.T) {
	ctx := context.Background()
	d, r := seedFixture(t, "develop", "check-repos-1")
	d.setKV(t, "child_branch:mono", "check-repos-1")
	p := repoWorktree{Repo: r, Worktree: worktreeOn("develop")}

	assert.NoError(t, d.strandedWork(ctx, p, gitRev(ctx, r.Path, "develop^{tree}")))
	err := d.strandedWork(ctx, p, gitRev(ctx, r.Path, "main^{tree}"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "container.id")
}

func TestRestoreKeys(t *testing.T) {
	ctx := context.Background()
	d, _ := seedFixture(t)
	d.setKV(t, "child_branch", "develop")
	before, err := d.publishedKeys(ctx)
	require.NoError(t, err)
	d.setKV(t, "child_branch", "check")
	d.setKV(t, "child_repos", "mono")

	require.NoError(t, d.restoreKeys(ctx, before))
	assert.Equal(t, "develop", d.kv("child_branch"))
	assert.Empty(t, d.kv("child_repos"))
}

// A recorded seed is reused only by the first dispatch under the resumed step,
// and not once its result was published.
func TestResumedRecord(t *testing.T) {
	ctx := context.Background()
	d, _ := seedFixture(t)
	stack := module.CallStack{{Step: "check"}}
	require.NoError(t, d.saveStepRecord(ctx, "check/w", stepRecord{Repos: []string{"mono"}}))
	require.NoError(t, d.saveStepRecord(ctx, "check/done", stepRecord{Done: true}))

	_, found, err := d.resumedRecord(ctx, stack, "check/w")
	require.NoError(t, err)
	assert.False(t, found, "not a resume")

	d.hostExec.ResumeStep = "check"
	rec, found, err := d.resumedRecord(ctx, stack, "check/w")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, []string{"mono"}, rec.Repos)
	_, found, _ = d.resumedRecord(ctx, stack, "check/w")
	assert.False(t, found, "a loop's next dispatch seeds anew")
	_, found, _ = d.resumedRecord(ctx, stack, "check/done")
	assert.False(t, found, "published")
}

func worktreeOn(branch string) docker.ExtractWorktree { return docker.ExtractWorktree{Branch: branch} }
