package grpc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// The restart gate: a daemon restart re-enables a project's loop (and so
// resumes its runs) unless the operator stopped it, which DisableLoop records.
func TestDisableLoop_RestartGateSeesTheStop(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755))
	srv := server.NewClocheServer(store, nil)

	assert.False(t, server.LoopWasExplicitlyStopped(dir), "a loop nobody stopped is re-enabled on restart")

	_, err = srv.DisableLoop(context.Background(), &pb.DisableLoopRequest{ProjectDir: dir})
	require.NoError(t, err)
	assert.True(t, server.LoopWasExplicitlyStopped(dir), "a stopped loop stays stopped on restart")
}

// `cloche loop stop --hard` parks every in-flight run: they are not failed by
// the restart sweep, and the project reports them as resumable.
func TestQuiesceRuns_ParkedRunsSurviveRestart(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	dir := t.TempDir()
	srv := server.NewClocheServer(store, nil)

	for _, id := range []string{"run-a", "run-b"} {
		run := domain.NewRun(id, "develop")
		run.ProjectDir = dir
		require.NoError(t, store.CreateRun(ctx, run))
		run.Start()
		require.NoError(t, store.UpdateRun(ctx, run))
	}

	resp, err := srv.QuiesceRuns(ctx, &pb.QuiesceRunsRequest{ProjectDir: dir})
	require.NoError(t, err)
	assert.Equal(t, int32(2), resp.ParkedCount)

	failed, err := store.FailStaleRuns(ctx)
	require.NoError(t, err)
	assert.Empty(t, failed, "the restart sweep leaves parked runs alone")
	for _, id := range []string{"run-a", "run-b"} {
		run, err := store.GetRun(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, domain.RunStateParked, run.State)
	}

	info, err := srv.GetProjectInfo(ctx, &pb.GetProjectInfoRequest{ProjectDir: dir})
	require.NoError(t, err)
	assert.Equal(t, int32(2), info.ResumableRunsCount)
}
