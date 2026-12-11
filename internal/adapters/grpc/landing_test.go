package grpc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// exitedRuntime is a container whose agent has already exited cleanly.
type exitedRuntime struct{ mockInspectRuntime }

func (*exitedRuntime) Wait(context.Context, string) (int, error) { return 0, nil }

// A standalone run whose result is refused for leaving its landable paths fails
// and keeps its container, even though the agent reported success.
func TestTrackRun_OutsideLandablePathsFailsRunAndKeepsContainer(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	run := domain.NewRun("outside-run", "develop")
	run.ProjectDir = t.TempDir()
	run.BaseSHA = "abc123"
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	rt := &exitedRuntime{}
	srv := server.NewClocheServer(store, rt)
	srv.SetExtractResultsFn(func(context.Context, docker.ExtractOptions) (docker.ExtractResult, error) {
		return docker.ExtractResult{}, &docker.OutsideLandableError{Paths: []string{"scratch/notes.txt"}}
	})
	srv.SetExtractWorktree(run.ID, "cloche/outside-run")

	srv.TrackRun(run.ID, "c1", run.ProjectDir, "develop", false)

	got, err := store.GetRun(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateFailed, got.State)
	assert.Contains(t, got.ErrorMessage, "scratch/notes.txt")
	assert.True(t, got.ContainerKept)
}

// The standalone run path and `cloche extract` limit the project root's result
// to the set recorded on the attempt, when the monorepo is the project root.
func TestStandaloneExtractions_UseTheAttemptsPathSet(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	project := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(project, ".cloche", "config.toml"),
		[]byte("[[repositories]]\nname = \"mono\"\npath = \".\"\n"), 0o644))
	require.NoError(t, store.SaveAttempt(ctx, &domain.Attempt{
		ID: "a1", TaskID: "t1", StartedAt: time.Now(), Result: domain.AttemptResultRunning,
		Repos: []string{"billing"}, PathSet: map[string][]string{"mono": {"services/billing"}},
	}))
	run := domain.NewRun("subset-run", "develop")
	run.ProjectDir, run.BaseSHA, run.TaskID, run.AttemptID = project, "abc123", "t1", "a1"
	run.ContainerID = "c1"
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))

	var got [][]string
	srv := server.NewClocheServer(store, &exitedRuntime{})
	srv.SetExtractResultsFn(func(_ context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
		got = append(got, opts.LandablePaths)
		return docker.ExtractResult{}, nil
	})
	srv.SetPrepareWorktreeFn(func(_ context.Context, opts docker.PrepareOptions) (docker.ExtractWorktree, error) {
		return docker.ExtractWorktree{Branch: opts.Branch}, nil
	})
	srv.SetExtractWorktree(run.ID, "cloche/subset-run")

	srv.TrackRun(run.ID, "c1", project, "develop", true)
	_, err = srv.ExtractRun(ctx, &pb.ExtractRunRequest{Id: run.ID})
	require.NoError(t, err)

	want := []string{"services/billing"}
	assert.Equal(t, [][]string{want, want}, got)
}
