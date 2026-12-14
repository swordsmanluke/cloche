package grpc_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// The real executor, push seeding and extraction against real git repositories;
// only the container is fake: a directory per container, with the agent writing
// one file per step.

// localSeedTransport stands in for docker exec during docker.SeedWorkspace: dir
// is the container's /workspace.
type localSeedTransport struct{ dir string }

func (t localSeedTransport) Exec(ctx context.Context, user string, argv ...string) ([]byte, error) {
	return t.ExecStdin(ctx, user, nil, argv...)
}

func (t localSeedTransport) ExecStdin(ctx context.Context, user string, stdin io.Reader, argv ...string) ([]byte, error) {
	if user == "root" {
		return nil, nil // ownership fix-ups; there is no agent user here
	}
	args := make([]string, len(argv))
	for i, a := range argv {
		args[i] = strings.Replace(a, "/workspace", t.dir, 1)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = stdin
	return cmd.CombinedOutput()
}

func (t localSeedTransport) PushURL(dir string) string {
	return "ext::git -c receive.denyCurrentBranch=ignore -c receive.shallowUpdate=true %s " + strings.Replace(dir, "/workspace", t.dir, 1)
}

func seedGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// seedRuntime is a ports.ContainerRuntime whose Start seeds a directory the way
// the real runtime seeds /workspace; a start with no seed (a committed image)
// copies the project.
type seedRuntime struct {
	t          *testing.T
	tmp, repo  string
	pool       *docker.ContainerPool
	workspaces map[string]string // container ID -> its /workspace
	agentFiles []string          // files the next steps write
	result     string            // the agent's result; "" is success
	onStart    func(ws string, cfg ports.ContainerConfig)
	// stepActs runs in a container's workspace when it executes the named step,
	// and may return a result other than success. stepsSeen records each step
	// the containers were asked to run.
	stepActs  map[string]func(ws string) string
	stepsSeen []*pb.ExecuteStep
}

func (r *seedRuntime) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	id := fmt.Sprintf("keep-work-%d", len(r.workspaces)+1)
	ws := filepath.Join(r.tmp, id)
	if cfg.SeedPush != nil {
		if err := docker.SeedWorkspace(ctx, localSeedTransport{ws}, *cfg.SeedPush, docker.SeedFilter(cfg)); err != nil {
			return "", err
		}
	} else {
		seedGit(r.t, r.tmp, "clone", "-q", r.repo, ws)
	}
	r.workspaces[id] = ws
	if r.onStart != nil {
		r.onStart(ws, cfg)
	}
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		result := cmp.Or(r.result, "success")
		r.stepsSeen = append(r.stepsSeen, es)
		if act := r.stepActs[es.StepName]; act != nil {
			result = cmp.Or(act(ws), result)
		}
		for _, f := range r.agentFiles {
			p := filepath.Join(ws, f)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				result = "fail"
			} else if err := os.WriteFile(p, []byte("agent "+f+"\n"), 0o644); err != nil {
				result = "fail"
			}
		}
		go r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: result})
		return nil
	})
	return id, nil
}

func (r *seedRuntime) Stop(context.Context, string) error                     { return nil }
func (r *seedRuntime) Remove(context.Context, string) error                   { return nil }
func (r *seedRuntime) CopyFrom(context.Context, string, string, string) error { return nil }
func (r *seedRuntime) Logs(context.Context, string) (string, error)           { return "", nil }

func (r *seedRuntime) Wait(ctx context.Context, _ string) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func (r *seedRuntime) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{Running: true}, nil
}

func (r *seedRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) { return nil, nil }

func (r *seedRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("not supported")
}

// newSeedRun makes the project and an executor pinned to main as it is now, as
// the daemon does when a host run starts. A non-empty parkedImage resumes from a
// committed image, which the daemon does not seed.
func newSeedRun(t *testing.T, parkedImage string) (*seedRuntime, *server.DaemonExecutor, string) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "project")
	seedGit(t, tmp, "init", "-q", "-b", "main", repo)
	seedGit(t, repo, "config", "commit.gpgsign", "false")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o644))
	seedGit(t, repo, "add", "base.txt")
	seedGit(t, repo, "commit", "-q", "-m", "base")
	seeded := seedGit(t, repo, "rev-parse", "HEAD")

	rt := &seedRuntime{t: t, tmp: tmp, repo: repo, workspaces: map[string]string{}, agentFiles: []string{"run-one.txt"}}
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
	cfg := server.DaemonExecutorConfig{
		Pool:          rt.pool,
		ProjectDir:    repo,
		TaskID:        "task1",
		AttemptID:     "att1",
		AllWFs:        map[string]*domain.Workflow{"build": build},
		ContainerSeed: server.RepoSeed{SHA: seeded, Branch: "main"},
		ExtractResults: func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			return docker.ExtractFromLocalWorkspace(ctx, opts, rt.workspaces[opts.ContainerID])
		},
	}
	if parkedImage != "" {
		cfg.ParkedImage, cfg.ParkedContainerID = parkedImage, build.ContainerID()
	}
	exec := server.NewDaemonExecutor(cfg)
	t.Cleanup(func() { exec.Close(true) })
	return rt, exec, seeded
}

// runBuild runs one container sub-workflow; the daemon extracts the result when
// it finishes.
func runBuild(t *testing.T, exec *server.DaemonExecutor) domain.StepResult {
	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	step := &domain.Step{
		Name: "build", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
		Config: map[string]string{"workflow_name": "build"},
	}
	res, err := exec.Execute(engine.WithWorkflow(context.Background(), host), step)
	require.NoError(t, err)
	return res
}

const seedResultBranch = "cloche/att1-_default"

// Work merged to main while a run was in progress survives merging that run's
// result, because the result sits on the commit the container was seeded with.
func TestExtraction_KeepsWorkMergedDuringTheRun(t *testing.T) {
	rt, exec, seeded := newSeedRun(t, "")

	require.NoError(t, os.WriteFile(filepath.Join(rt.repo, "other-work.txt"), []byte("other\n"), 0o644))
	seedGit(t, rt.repo, "add", "other-work.txt")
	seedGit(t, rt.repo, "commit", "-q", "-m", "other work")

	res := runBuild(t, exec)
	require.Equal(t, "success", res.Result)
	seedGit(t, rt.repo, "merge", "-q", "--no-edit", seedResultBranch)

	for _, f := range []string{"run-one.txt", "other-work.txt"} {
		seedGit(t, rt.repo, "cat-file", "-e", "main:"+f)
	}
	assert.Equal(t, seeded, seedGit(t, rt.repo, "rev-parse", seedResultBranch+"^"))
}

// A container resumed from a committed image has no seeded commit to cut the
// result from, so extraction fails and publishes nothing.
func TestExtraction_FailsWhenTheSeededCommitCannotBeEstablished(t *testing.T) {
	rt, exec, seeded := newSeedRun(t, "cloche-park-img")

	res := runBuild(t, exec)
	require.Equal(t, "fail", res.Result)
	log, err := os.ReadFile(filepath.Join(rt.repo, ".cloche", "logs", "task1", "att1", "build.log"))
	require.NoError(t, err)
	assert.Contains(t, string(log), "seeded commit")
	assert.Equal(t, seeded, seedGit(t, rt.repo, "rev-parse", seedResultBranch))
}
