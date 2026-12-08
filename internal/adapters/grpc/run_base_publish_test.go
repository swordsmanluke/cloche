package grpc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

type failingKVStore struct{ ports.RunStore }

func (failingKVStore) SetContextKey(context.Context, string, string, string, string, string) error {
	return errors.New("disk full")
}

// Without the key a merge lands on the default, so a step must not run when the base
// branch can't be read or published.
func TestDaemonExecutor_Execute_FailsWhenRunBaseBranchCannotBePublished(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  DaemonExecutorConfig
		want string
	}{
		"write fails": {DaemonExecutorConfig{Store: failingKVStore{}, BaseBranch: "feature/a"}, "disk full"},
		"read failed": {DaemonExecutorConfig{BaseBranchErr: errors.New("db locked")}, "db locked"},
	} {
		t.Run(name, func(t *testing.T) {
			tc.cfg.ProjectDir, tc.cfg.TaskID, tc.cfg.AttemptID = t.TempDir(), "t1", "at01"
			d := NewDaemonExecutor(tc.cfg)
			d.SetHostExecutor(&host.Executor{HostRunID: "at01-main"})

			// No workflow in ctx: getting past the publish would fail differently.
			_, err := d.Execute(context.Background(), &domain.Step{Name: "merge"})

			assert.ErrorContains(t, err, tc.want)
		})
	}
}

// A default run names main for older merge modules only when that differs from
// the checkout, and never over a value a script or the user set.
func TestPublishDefaultBaseBranch(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	dir := t.TempDir()
	initGitRepo(t, dir)
	gitRun(t, dir, "checkout", "-q", "-B", "main")
	d := NewDaemonExecutor(DaemonExecutorConfig{Store: store, ProjectDir: dir, TaskID: "t1", AttemptID: "at01"})
	d.SetHostExecutor(&host.Executor{HostRunID: "at01-main"})
	key := func() (string, bool) {
		v, found, err := store.GetContextKey(ctx, "t1", "at01", "at01-main", "run_base_branch")
		require.NoError(t, err)
		return v, found
	}

	require.NoError(t, d.publishRunBaseBranch(ctx))
	_, found := key()
	assert.False(t, found, "main is checked out")

	gitRun(t, dir, "checkout", "-q", "-b", "develop")
	require.NoError(t, d.publishRunBaseBranch(ctx))
	v, _ := key()
	assert.Equal(t, "main", v)

	require.NoError(t, store.SetContextKey(ctx, "t1", "at01", "at01-main", "run_base_branch", "mine"))
	require.NoError(t, d.publishRunBaseBranch(ctx))
	v, _ = key()
	assert.Equal(t, "mine", v)
}
