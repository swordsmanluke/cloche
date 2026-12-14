package grpc_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
)

// runAppOnlyStep runs a container sub-workflow whose step selects only the
// `app` repo (not the wrapper root), with the container reporting `changed`.
func runAppOnlyStep(t *testing.T, changed []string) (domain.StepResult, string) {
	t.Helper()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "project")
	seedGit(t, tmp, "init", "-q", "-b", "main", repo)
	seedGit(t, repo, "config", "commit.gpgsign", "false")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".cloche", "config.toml"), []byte(`
[[repositories]]
name = "wrapper"
path = "."

[[repositories]]
name = "app"
path = "./app"
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("/app/\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README.md"), []byte("wrapper\n"), 0o644))
	seedGit(t, repo, "add", ".")
	seedGit(t, repo, "commit", "-q", "-m", "base")
	seeded := seedGit(t, repo, "rev-parse", "HEAD")
	app := filepath.Join(repo, "app")
	seedGit(t, tmp, "init", "-q", "-b", "main", app)
	seedGit(t, app, "config", "commit.gpgsign", "false")
	require.NoError(t, os.WriteFile(filepath.Join(app, "main.go"), []byte("package main\n"), 0o644))
	seedGit(t, app, "add", ".")
	seedGit(t, app, "commit", "-q", "-m", "app")
	appSHA := seedGit(t, app, "rev-parse", "HEAD")

	rt := &seedRuntime{t: t, tmp: tmp, repo: repo, workspaces: map[string]string{}}
	rt.pool = docker.NewContainerPool(rt)
	build := &domain.Workflow{
		Name:     "build",
		Location: domain.LocationContainer,
		Steps: map[string]*domain.Step{
			"work": {Name: "work", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}},
		},
		Wiring:    []domain.Wire{{From: "work", Result: "success", To: domain.StepDone}},
		EntryStep: "work",
	}
	exec := server.NewDaemonExecutor(server.DaemonExecutorConfig{
		Pool:          rt.pool,
		ProjectDir:    repo,
		TaskID:        "task1",
		AttemptID:     "att1",
		AllWFs:        map[string]*domain.Workflow{"build": build},
		ContainerSeed: server.RepoSeed{SHA: seeded, Branch: "main"},
		ContainerSeedChildren: []server.ChildRepoSeed{
			{Name: "app", Path: "app", Seed: server.RepoSeed{SHA: appSHA, Branch: "main"}},
		},
		ExtractResults: func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			return docker.ExtractResult{Branch: opts.Branch}, nil
		},
		ChangedPaths: func(context.Context, string) ([]string, error) { return changed, nil },
	})
	t.Cleanup(func() { exec.Close(true) })

	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	step := &domain.Step{
		Name: "build", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
		Config: map[string]string{"workflow_name": "build"},
		Repos:  []string{"app"},
	}
	res, err := exec.Execute(engine.WithWorkflow(context.Background(), host), step)
	require.NoError(t, err)
	log, _ := os.ReadFile(filepath.Join(repo, ".cloche", "logs", "task1", "att1", "build.log"))
	return res, string(log)
}

func TestExecuteWorkflowStep_RefusesEditsOutsideTheSelectedRepos(t *testing.T) {
	res, log := runAppOnlyStep(t, []string{"README.md", "app/main.go"})
	assert.Equal(t, "fail", res.Result)
	assert.Contains(t, log, "outside the selected repos")
	assert.Contains(t, log, "README.md")
}

func TestExecuteWorkflowStep_DaemonPathsAreNotRootEdits(t *testing.T) {
	res, log := runAppOnlyStep(t, []string{".cloche/output/x", ".cloche/runs/r1/y", "app/main.go"})
	assert.Equal(t, "success", res.Result)
	assert.NotContains(t, log, "outside the selected repos")
}
