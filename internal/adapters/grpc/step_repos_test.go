package grpc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// envRuntime records each start's environment and then refuses it.
type envRuntime struct {
	errContainerRuntime
	envs [][]string
}

func (r *envRuntime) Start(_ context.Context, cfg ports.ContainerConfig) (string, error) {
	r.envs = append(r.envs, cfg.Env)
	return "", errors.New("recorded")
}

// A step's selection reaches the containers of a host sub-workflow's own
// workflow steps, which have no list of their own.
func TestStepRepos_InheritedThroughAHostSubWorkflow(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, twoRepoConfig)
	dispatch := func(name, target string) *domain.Workflow {
		return &domain.Workflow{
			Name: name, Location: domain.LocationHost, EntryStep: "go",
			Steps: map[string]*domain.Step{"go": {
				Name: "go", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
				Config: map[string]string{"workflow_name": target},
			}},
			Wiring: []domain.Wire{{From: "go", Result: "success", To: domain.StepDone}, {From: "go", Result: "fail", To: domain.StepAbort}},
		}
	}
	leaf := &domain.Workflow{
		Name: "leaf", Location: domain.LocationContainer, EntryStep: "work",
		Steps:  map[string]*domain.Step{"work": {Name: "work", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}}},
		Wiring: []domain.Wire{{From: "work", Result: "success", To: domain.StepDone}},
	}
	rt := &envRuntime{}
	d := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: dir, AttemptID: "at01", TaskID: "t1", Pool: docker.NewContainerPool(rt),
		Store:  newAttemptStore(&domain.Attempt{ID: "at01", Repos: []string{"pickup"}}),
		AllWFs: map[string]*domain.Workflow{"middle": dispatch("middle", "leaf"), "leaf": leaf},
	})
	defer d.Close(false)

	step := &domain.Step{Name: "check", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "middle"}, Repos: []string{"voxline"}}
	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	_, err := d.Execute(engine.WithWorkflow(context.Background(), host), step)
	require.NoError(t, err)

	require.Len(t, rt.envs, 1)
	assert.Contains(t, rt.envs[0], domain.ReposEnvVar+"=voxline")
}

// A repository the attempt did not select is still seeded by the run's base
// rule (local main), and one it did select keeps the attempt's pinned commit.
func TestStepBaseSeed_AppliesTheBaseRuleBeyondTheAttemptsSelection(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, "[[repositories]]\nname = \"api\"\npath = \"api\"\n\n[[repositories]]\nname = \"web\"\npath = \"web\"\n")
	main := map[string]string{}
	for _, repo := range []string{"api", "web"} {
		path := filepath.Join(dir, repo)
		initGitRepo(t, path)
		gitCmd(t, path, "branch", "-M", "main")
		main[repo] = gitHEAD(path)
		gitCmd(t, path, "checkout", "-q", "-b", "wip")
		gitCmd(t, path, "commit", "-q", "--allow-empty", "-m", "wip")
	}
	children, err := childRepoSeeds(dir)
	require.NoError(t, err)
	d := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: dir, AttemptID: "at01",
		Store:         newAttemptStore(&domain.Attempt{ID: "at01", Repos: []string{"api"}}),
		ContainerSeed: RepoSeed{SHA: "0000000000000000000000000000000000000000", Branch: "wip"}, ContainerSeedChildren: children,
	})
	require.NoError(t, d.pinBaseSeed(context.Background()))
	// api's main moving after the pin must not move the step's seed.
	gitCmd(t, filepath.Join(dir, "api"), "branch", "-f", "main", "wip")

	scope, err := d.newStepScope([]string{"api", "web"})
	require.NoError(t, err)
	seed, err := d.stepBaseSeed(context.Background(), scope)
	require.NoError(t, err)

	got := map[string]string{}
	for _, c := range seed.children {
		got[c.Name] = c.Seed.SHA
	}
	assert.Equal(t, main, got)
}

const monorepoConfig = `
[[repositories]]
name = "mono"
path = "./repos/mono"
shared = ["go.mod"]

[[components]]
name = "billing"
repo = "mono"
paths = ["services/billing"]
depends_on = ["money-lib"]

[[components]]
name = "money-lib"
repo = "mono"
paths = ["libs/money"]

[[components]]
name = "ledger"
repo = "mono"
paths = ["services/ledger"]
`

// A container started for a component selection is told which repository and
// which paths it holds.
func TestStepRepos_ComponentSelectionReachesTheContainerEnv(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, monorepoConfig)
	leaf := &domain.Workflow{
		Name: "leaf", Location: domain.LocationContainer, EntryStep: "work",
		Steps:  map[string]*domain.Step{"work": {Name: "work", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}}},
		Wiring: []domain.Wire{{From: "work", Result: "success", To: domain.StepDone}},
	}
	rt := &envRuntime{}
	d := NewDaemonExecutor(DaemonExecutorConfig{
		ProjectDir: dir, AttemptID: "at01", TaskID: "t1", Pool: docker.NewContainerPool(rt),
		Store:  newAttemptStore(&domain.Attempt{ID: "at01"}),
		AllWFs: map[string]*domain.Workflow{"leaf": leaf},
	})
	defer d.Close(false)

	step := &domain.Step{Name: "build", Type: domain.StepTypeWorkflow, Config: map[string]string{"workflow_name": "leaf"}, Repos: []string{"billing"}}
	_, err := d.Execute(engine.WithWorkflow(context.Background(), &domain.Workflow{Name: "main", Location: domain.LocationHost}), step)
	require.NoError(t, err)

	require.Len(t, rt.envs, 1)
	assert.Contains(t, rt.envs[0], domain.ReposEnvVar+"=billing")
	assert.Contains(t, rt.envs[0], domain.SubsetPathsEnvVar+"=services/billing,libs/money,go.mod")
}

// A component path the base commit lacks fails the dispatch naming the path,
// before any container starts.
func TestCheckPathSetAtBase_MissingComponentPathNamesIt(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, monorepoConfig)
	mono := filepath.Join(dir, "repos", "mono")
	initGitRepo(t, mono)
	require.NoError(t, os.MkdirAll(filepath.Join(mono, "libs", "money"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(mono, "libs", "money", "m.go"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(mono, "go.mod"), []byte("x"), 0o644))
	gitCmd(t, mono, "add", "-A")
	gitCmd(t, mono, "commit", "-q", "-m", "money")

	cfg, err := config.Load(dir)
	require.NoError(t, err)
	sel, err := cfg.SelectRepositories(dir, []string{"billing"})
	require.NoError(t, err)
	children, err := childRepoSeeds(dir)
	require.NoError(t, err)

	err = checkPathSetAtBase(sel, RepoSeed{}, children)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "services/billing")

	require.NoError(t, os.MkdirAll(filepath.Join(mono, "services", "billing"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(mono, "services", "billing", "b.go"), []byte("x"), 0o644))
	gitCmd(t, mono, "add", "-A")
	gitCmd(t, mono, "commit", "-q", "-m", "billing")
	children, err = childRepoSeeds(dir)
	require.NoError(t, err)
	assert.NoError(t, checkPathSetAtBase(sel, RepoSeed{}, children))
}
