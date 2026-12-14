package grpc_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// A host workflow step's `repos` list through the real daemon executor, push
// seed and container pool; a local directory stands in for each container.

const stepReposMonoConfig = `[intent]
scan_after_tasks = false

[[repositories]]
name = "mono"
path = "."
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

// every file the monorepo tracks.
var stepReposTracked = []string{
	"docs/outside.md", "go.mod", "libs/money/money.go",
	"services/billing/billing.go", "services/ledger/ledger.go", "services/ledger/old.go",
}

const stepReposCheckWorkflow = `workflow check {
  container {
    id = "shared"
  }
  step work {
    run     = "true"
    results = [success, fail]
  }
  work:success -> done
  work:fail -> abort
}
`

// startedContainer is what one container held right after seeding.
type startedContainer struct {
	files []string
	env   map[string]string
	head  string // the commit the workspace was seeded at
}

type stepReposFixture struct {
	t        *testing.T
	repo     string
	rt       *seedRuntime
	exec     *server.DaemonExecutor
	store    *sqlite.Store
	started  []startedContainer
	logsDir  string
	workflow map[string]*domain.Workflow
	// parentTransport wraps the transport that reaches a parent container.
	parentTransport func(docker.SeedTransport) docker.SeedTransport
	// seedChildren are the nested repositories pushed with the root.
	seedChildren []server.ChildRepoSeed
}

// newStepReposFixture builds the monorepo and an executor for an attempt that
// selected attemptRepos, tracking every file but omit. extra workflows are
// added to the parsed ones.
func newStepReposFixture(t *testing.T, attemptRepos, omit []string, extra ...string) *stepReposFixture {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "project")
	seedGit(t, tmp, "init", "-q", "-b", "main", repo)
	seedGit(t, repo, "config", "commit.gpgsign", "false")
	write := func(rel, content string) {
		p := filepath.Join(repo, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	for _, f := range stepReposTracked {
		if !slices.Contains(omit, f) {
			write(f, "base "+f+"\n")
		}
	}
	write(".git/info/exclude", ".cloche/\n")
	write(".cloche/config.toml", stepReposMonoConfig)
	seedGit(t, repo, "add", "-A")
	seedGit(t, repo, "commit", "-q", "-m", "base")
	return finishStepReposFixture(t, tmp, repo, attemptRepos, extra...)
}

func finishStepReposFixture(t *testing.T, tmp, repo string, attemptRepos []string, extra ...string) *stepReposFixture {
	store, err := sqlite.NewStore(filepath.Join(tmp, "cloche.db"))
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	require.NoError(t, store.SaveAttempt(context.Background(), &domain.Attempt{
		ID: "att1", TaskID: "task1", StartedAt: time.Now(), Result: domain.AttemptResultRunning,
		Repos: attemptRepos, PathSet: config.PathSetFor(repo, attemptRepos),
	}))

	f := &stepReposFixture{t: t, repo: repo, store: store, workflow: map[string]*domain.Workflow{}}
	for _, src := range append([]string{stepReposCheckWorkflow}, extra...) {
		wfs, err := dsl.ParseAll(src)
		require.NoError(t, err)
		for name, wf := range wfs {
			f.workflow[name] = wf
		}
	}
	f.rt = &seedRuntime{t: t, tmp: tmp, repo: repo, workspaces: map[string]string{}}
	f.rt.pool = docker.NewContainerPool(f.rt)
	f.rt.onStart = func(ws string, cfg ports.ContainerConfig) {
		var files []string
		require.NoError(t, filepath.WalkDir(ws, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if e.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(ws, p)
			files = append(files, filepath.ToSlash(rel))
			return err
		}))
		slices.Sort(files)
		env := map[string]string{}
		for _, kv := range cfg.Env {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
		f.started = append(f.started, startedContainer{files: files, env: env, head: seedGit(t, ws, "rev-parse", "HEAD")})
	}
	f.newExecutor("host1", "")
	return f
}

// newExecutor replaces the fixture's executor with one for the host run
// hostRunID, resuming resumeStep when it is not empty.
func (f *stepReposFixture) newExecutor(hostRunID, resumeStep string) {
	base := seedGit(f.t, f.repo, "rev-parse", "HEAD")
	f.exec = server.NewDaemonExecutor(server.DaemonExecutorConfig{
		Pool: f.rt.pool, Store: f.store, ProjectDir: f.repo, TaskID: "task1", AttemptID: "att1", AllWFs: f.workflow,
		ContainerSeed: server.RepoSeed{SHA: base, Branch: "main"}, ContainerSeedChildren: f.seedChildren,
		ChangedPaths: func(context.Context, string) ([]string, error) { return nil, nil },
		ExtractResults: func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			return docker.ExtractFromLocalWorkspace(ctx, opts, f.rt.workspaces[opts.ContainerID])
		},
		ParentTransport: func(id string) docker.SeedTransport {
			var t docker.SeedTransport = localSeedTransport{f.rt.workspaces[id]}
			if f.parentTransport != nil {
				t = f.parentTransport(t)
			}
			return t
		},
	})
	f.exec.SetHostExecutor(&host.Executor{HostRunID: hostRunID, ResumeStep: resumeStep})
	exec := f.exec
	f.t.Cleanup(func() { exec.Close(true) })
}

// dispatch runs a workflow step of a host workflow with the given repos list.
func (f *stepReposFixture) dispatch(name string, repos []string) (domain.StepResult, error) {
	return f.dispatchWorkflow(name, "check", repos)
}

// dispatchWorkflow runs a workflow step calling target from a host workflow.
func (f *stepReposFixture) dispatchWorkflow(name, target string, repos []string) (domain.StepResult, error) {
	step := &domain.Step{
		Name: name, Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
		Config: map[string]string{"workflow_name": target}, Repos: repos,
	}
	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	return f.exec.Execute(engine.WithWorkflow(context.Background(), host), step)
}

// tracked is the monorepo files under the given paths.
func tracked(paths ...string) []string {
	var out []string
	for _, f := range stepReposTracked {
		for _, p := range paths {
			if f == p || strings.HasPrefix(f, p+"/") {
				out = append(out, f)
			}
		}
	}
	return out
}

// A step with repos holds exactly its own selection, not the attempt's.
func TestStepRepos_ContainerHoldsExactlyTheStepsSelection(t *testing.T) {
	f := newStepReposFixture(t, []string{"billing"}, nil)

	res, err := f.dispatch("check", []string{"ledger"})
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)

	require.Len(t, f.started, 1)
	c := f.started[0]
	assert.Equal(t, tracked("services/ledger", "go.mod"), c.files)
	assert.Equal(t, "ledger", c.env[domain.ReposEnvVar])
	got := strings.Split(c.env[domain.SubsetPathsEnvVar], ",")
	slices.Sort(got)
	assert.Equal(t, []string{"go.mod", "services/ledger"}, got)
}

// Steps naming the same container id with different selections each get their
// own container: a subset one and a whole-repository one.
func TestStepRepos_DifferentSelectionsNeverShareAContainer(t *testing.T) {
	f := newStepReposFixture(t, nil, nil)

	for i, repos := range []string{"billing", "mono"} {
		res, err := f.dispatch("step"+string(rune('1'+i)), []string{repos})
		require.NoError(t, err)
		require.Equal(t, "success", res.Result)
	}

	require.Len(t, f.started, 2, "one container per selection")
	billing, mono := f.started[0], f.started[1]
	assert.Equal(t, tracked("services/billing", "libs/money", "go.mod"), billing.files)
	assert.NotContains(t, billing.files, "services/ledger/ledger.go")
	assert.Equal(t, stepReposTracked, mono.files)
	assert.NotContains(t, mono.env, domain.SubsetPathsEnvVar)
}

// A step that cannot be given its repos takes its fail wiring, with the reason
// in its log and the repo_error key, and starts no container.
func TestStepRepos_UnservableStepTakesItsFailWiring(t *testing.T) {
	probe := func(repos string) string {
		return "workflow probe {\n  host {}\n  step check {\n    workflow_name = \"check\"\n    repos = [" + repos + "]\n" +
			"    results = [success, fail]\n  }\n  check:success -> abort\n  check:fail -> done\n}\n"
	}
	for _, tc := range []struct {
		name, workflow, failedStep, message string
		omit                                []string
		src                                 string
	}{
		{name: "unknown repository", workflow: "probe", failedStep: "check", message: "billng", src: probe(`"billng"`)},
		{name: "base lacks a component's path", workflow: "probe", failedStep: "check", message: "services/ledger", src: probe(`"ledger"`),
			omit: []string{"services/ledger/ledger.go", "services/ledger/old.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStepReposFixture(t, nil, tc.omit, tc.src)

			run, err := engine.New(f.exec).Run(context.Background(), f.workflow[tc.workflow])
			require.NoError(t, err)
			assert.Equal(t, domain.RunStateSucceeded, run.State, "the step took its fail wiring")
			assert.Empty(t, f.started, "no container is started")

			log, err := os.ReadFile(filepath.Join(f.repo, ".cloche", "logs", "task1", "att1", tc.failedStep+".log"))
			require.NoError(t, err)
			assert.Contains(t, string(log), tc.message)
			reason, _, err := f.store.GetContextKey(context.Background(), "task1", "att1", "host1", domain.RepoErrorKey)
			require.NoError(t, err)
			assert.Contains(t, reason, tc.message)
		})
	}
}

// A step with repos that fails, or whose result leaves its landable set,
// leaves child_branch where the earlier step published it.
func TestStepRepos_FailedStepLeavesChildBranchAtTheEarlierResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  []string
		result string
	}{
		{name: "agent edits then fails", files: []string{"services/billing/billing.go"}, result: "fail"},
		{name: "agent also edits outside its set", files: []string{"services/billing/billing.go", "docs/outside.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStepReposFixture(t, nil, nil)
			ctx := context.Background()
			published := func() (branch, tip string) {
				branch, ok, err := f.store.GetContextKey(ctx, "task1", "att1", "host1", "child_branch")
				require.NoError(t, err)
				require.True(t, ok, "child_branch is set")
				return branch, seedGit(t, f.repo, "rev-parse", "refs/heads/"+branch)
			}

			// The earlier step publishes a change.
			f.rt.agentFiles = []string{"services/billing/billing.go"}
			res, err := f.dispatch("develop", nil)
			require.NoError(t, err)
			require.Equal(t, "success", res.Result)
			branch, tip := published()

			f.rt.agentFiles, f.rt.result = tc.files, tc.result
			res, err = f.dispatch("check", []string{"billing"})
			require.NoError(t, err)
			assert.Equal(t, "fail", res.Result)

			gotBranch, gotTip := published()
			assert.Equal(t, branch, gotBranch)
			assert.Equal(t, tip, gotTip, "the earlier result is untouched")
		})
	}
}

// Resuming the step's run rebuilds the same selection and seed, though the
// published result has moved and the config has changed since.
func TestStepRepos_ResumeRebuildsTheSameSelectionAndSeed(t *testing.T) {
	f := newStepReposFixture(t, nil, nil)
	ctx := context.Background()

	f.rt.agentFiles = []string{"services/billing/billing.go"}
	res, err := f.dispatch("develop", nil)
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)

	// The check run stops before it publishes.
	f.rt.agentFiles, f.rt.result = nil, "fail"
	res, err = f.dispatch("check", []string{"billing"})
	require.NoError(t, err)
	require.Equal(t, "fail", res.Result)
	original := f.started[len(f.started)-1]

	// Since then the published result has moved and billing gained a path.
	branch, _, err := f.store.GetContextKey(ctx, "task1", "att1", "host1", "child_branch")
	require.NoError(t, err)
	moved := seedGit(t, f.repo, "commit-tree", "refs/heads/"+branch+"^{tree}", "-p", "refs/heads/"+branch, "-m", "moved")
	seedGit(t, f.repo, "update-ref", "refs/heads/"+branch, moved)
	config := strings.Replace(stepReposMonoConfig, `paths = ["services/billing"]`, `paths = ["services/billing", "libs/extra"]`, 1)
	require.NoError(t, os.WriteFile(filepath.Join(f.repo, ".cloche", "config.toml"), []byte(config), 0o644))

	// The resume is a new host run that inherits the first one's records.
	require.NoError(t, f.store.CopyStepSeeds(ctx, "host1", "host2"))
	f.newExecutor("host2", "check")
	f.rt.result = ""
	res, err = f.dispatch("check", []string{"billing"})
	require.NoError(t, err)
	require.Equal(t, "success", res.Result)

	rebuilt := f.started[len(f.started)-1]
	require.Len(t, f.started, 3, "develop, the check and its rebuild")
	assert.Equal(t, original.files, rebuilt.files)
	assert.NotContains(t, rebuilt.files, "libs/extra")
	assert.Equal(t, original.head, rebuilt.head)
}
