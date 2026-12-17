package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func TestRegisterProject_ListedWithZeroRuns(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	var reg ports.ProjectRegistrar = store
	require.NoError(t, reg.RegisterProject(ctx, "/proj/new"))
	projects, err := store.ListProjects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"/proj/new"}, projects)
}

func TestRegisterProject_SurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloche.db")
	ctx := context.Background()
	store, err := sqlite.NewStore(path)
	require.NoError(t, err)
	require.NoError(t, store.RegisterProject(ctx, "/proj/new"))
	require.NoError(t, store.Close())

	store, err = sqlite.NewStore(path)
	require.NoError(t, err)
	defer store.Close()
	projects, err := store.ListProjects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"/proj/new"}, projects)
}

func TestListProjects_UnionOfRegisteredAndRuns(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	r := domain.NewRun("r1", "develop")
	r.ProjectDir = "/proj/a"
	require.NoError(t, store.CreateRun(ctx, r))
	require.NoError(t, store.RegisterProject(ctx, "/proj/b"))
	require.NoError(t, store.RegisterProject(ctx, "/proj/a"))

	projects, err := store.ListProjects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"/proj/a", "/proj/b"}, projects)
}

func TestRegisterProject_Idempotent(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	require.NoError(t, store.RegisterProject(ctx, "/proj/a"))
	require.NoError(t, store.RegisterProject(ctx, "/proj/a"))
	projects, err := store.ListProjects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"/proj/a"}, projects)
}

func TestRegisterProject_IgnoresWorktreesAndEmpty(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	require.NoError(t, store.RegisterProject(ctx, "/x/.gitworktrees/y"))
	require.NoError(t, store.RegisterProject(ctx, ""))
	projects, err := store.ListProjects(ctx)
	require.NoError(t, err)
	assert.Empty(t, projects)
}

func TestPurgeProject_RemovesRegistration(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()

	require.NoError(t, store.RegisterProject(ctx, "/proj/p"))
	require.NoError(t, store.RegisterProject(ctx, "/proj/q"))
	r := domain.NewRun("r1", "develop")
	r.ProjectDir = "/proj/q"
	require.NoError(t, store.CreateRun(ctx, r))

	_, err = store.PurgeProject(ctx, "/proj/p")
	require.NoError(t, err)
	projects, _ := store.ListProjects(ctx)
	assert.Equal(t, []string{"/proj/q"}, projects)

	_, err = store.PurgeProject(ctx, "/proj/q")
	require.NoError(t, err)
	projects, _ = store.ListProjects(ctx)
	assert.Empty(t, projects, "runs and registration both gone")
}
