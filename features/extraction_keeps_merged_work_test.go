package features_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// The real executor, push seeding and extraction against real git repositories;
// only the container is fake: a directory per container, with the agent writing
// one file per step.

func init() { registerScenarios(initExtractionKeepsMergedWorkScenarios) }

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

func (t localSeedTransport) PushURL(string) string {
	return "ext::git -c receive.denyCurrentBranch=ignore -c receive.shallowUpdate=true %s " + t.dir
}

type keepWorkWorld struct {
	tmp, repo string
	seeded    string // main when the run began
	attempt   string
	exec      *adaptgrpc.DaemonExecutor
	pool      *docker.ContainerPool

	workspaces map[string]string // container ID -> its /workspace
	agentFile  string            // file the next step writes
	runFiles   []string          // files written by the runs
	otherFiles []string          // files merged to main by others
	result     domain.StepResult
}

func (w *keepWorkWorld) git(dir string, args ...string) (string, error) {
	out, err := simgGit(dir, args...)
	return strings.TrimSpace(out), err
}

func (w *keepWorkWorld) commitOnMain(file string) error {
	if err := os.WriteFile(filepath.Join(w.repo, file), []byte(file+"\n"), 0o644); err != nil {
		return err
	}
	if _, err := w.git(w.repo, "add", file); err != nil {
		return err
	}
	_, err := w.git(w.repo, "commit", "-q", "-m", "add "+file)
	return err
}

func (w *keepWorkWorld) otherWorkMerged() error {
	w.otherFiles = append(w.otherFiles, "other-work.txt")
	return w.commitOnMain("other-work.txt")
}

// newRun makes the project and an executor pinned to main as it is now, as the
// daemon does when a host run starts. A non-empty parkedImage resumes from a
// committed image, which the daemon does not seed.
func (w *keepWorkWorld) newRun(parkedImage string) error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "keep-work-"); err != nil {
		return err
	}
	w.repo = filepath.Join(w.tmp, "project")
	if _, err = w.git(w.tmp, "init", "-q", "-b", "main", w.repo); err != nil {
		return err
	}
	if _, err = w.git(w.repo, "config", "commit.gpgsign", "false"); err != nil {
		return err
	}
	if err = w.commitOnMain("base.txt"); err != nil {
		return err
	}
	if w.seeded, err = w.git(w.repo, "rev-parse", "HEAD"); err != nil {
		return err
	}
	w.workspaces = map[string]string{}
	w.pool = docker.NewContainerPool(w)
	w.attempt = "att1"

	build := &domain.Workflow{
		Name:     "build",
		Location: domain.LocationContainer,
		Steps: map[string]*domain.Step{
			"work": {Name: "work", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}},
		},
		Wiring:    []domain.Wire{{From: "work", Result: "success", To: domain.StepDone}},
		EntryStep: "work",
	}
	cfg := adaptgrpc.DaemonExecutorConfig{
		Pool:          w.pool,
		ProjectDir:    w.repo,
		TaskID:        "task1",
		AttemptID:     w.attempt,
		AllWFs:        map[string]*domain.Workflow{"build": build},
		ContainerSeed: adaptgrpc.RepoSeed{SHA: w.seeded, Branch: "main"},
		ExtractResults: func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			return docker.ExtractFromLocalWorkspace(ctx, opts, w.workspaces[opts.ContainerID])
		},
	}
	if parkedImage != "" {
		cfg.ParkedImage, cfg.ParkedContainerID = parkedImage, build.ContainerID()
	}
	w.exec = adaptgrpc.NewDaemonExecutor(cfg)
	return nil
}

// runBuild runs one container sub-workflow, whose agent writes file; the daemon
// extracts the result when it finishes.
func (w *keepWorkWorld) runBuild(file string) error {
	w.agentFile = file
	w.runFiles = append(w.runFiles, file)
	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	step := &domain.Step{
		Name: "build", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
		Config: map[string]string{"workflow_name": "build"},
	}
	var err error
	w.result, err = w.exec.Execute(engine.WithWorkflow(context.Background(), host), step)
	return err
}

func (w *keepWorkWorld) resultBranch() string { return "cloche/" + w.attempt + "-_default" }

func (w *keepWorkWorld) extractAndMerge(file string) error {
	if err := w.runBuild(file); err != nil {
		return err
	}
	if w.result.Result != "success" {
		return fmt.Errorf("run result = %q, want success", w.result.Result)
	}
	_, err := w.git(w.repo, "merge", "-q", "--no-edit", w.resultBranch())
	return err
}

func (w *keepWorkWorld) mainContainsEverything() error {
	for _, f := range append(append([]string{}, w.runFiles...), w.otherFiles...) {
		if _, err := w.git(w.repo, "cat-file", "-e", "main:"+f); err != nil {
			return fmt.Errorf("main lost %s: %w", f, err)
		}
	}
	return nil
}

func (w *keepWorkWorld) parentIsSeededCommit() error {
	parent, err := w.git(w.repo, "rev-parse", w.resultBranch()+"^")
	if err != nil {
		return err
	}
	if parent != w.seeded {
		return fmt.Errorf("result parent = %s, want the seeded commit %s", parent, w.seeded)
	}
	return nil
}

func (w *keepWorkWorld) failsNamingTheSeed() error {
	if w.result.Result != "fail" {
		return fmt.Errorf("run result = %q, want fail", w.result.Result)
	}
	log, err := os.ReadFile(filepath.Join(w.repo, ".cloche", "logs", "task1", w.attempt, "build.log"))
	if err != nil {
		return err
	}
	if !strings.Contains(string(log), "seeded commit") {
		return fmt.Errorf("step log does not name the seeded commit problem: %q", log)
	}
	return nil
}

func (w *keepWorkWorld) nothingPublished() error {
	tip, err := w.git(w.repo, "rev-parse", w.resultBranch())
	if err != nil {
		return err
	}
	if tip != w.seeded {
		return fmt.Errorf("result branch moved to %s", tip)
	}
	return nil
}

// ports.ContainerRuntime. Start seeds a directory the way the real runtime
// seeds /workspace; a start with no seed (a committed image) copies the project.
func (w *keepWorkWorld) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	id := fmt.Sprintf("keep-work-%d", len(w.workspaces)+1)
	ws := filepath.Join(w.tmp, id)
	if cfg.SeedPush != nil {
		if err := docker.SeedWorkspace(ctx, localSeedTransport{ws}, *cfg.SeedPush, nil); err != nil {
			return "", err
		}
	} else if _, err := w.git(w.tmp, "clone", "-q", w.repo, ws); err != nil {
		return "", err
	}
	w.workspaces[id] = ws
	go w.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		result := "success"
		if err := os.WriteFile(filepath.Join(ws, w.agentFile), []byte("agent\n"), 0o644); err != nil {
			result = "fail"
		}
		go w.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: result})
		return nil
	})
	return id, nil
}

func (w *keepWorkWorld) Stop(context.Context, string) error                     { return nil }
func (w *keepWorkWorld) Remove(context.Context, string) error                   { return nil }
func (w *keepWorkWorld) CopyFrom(context.Context, string, string, string) error { return nil }
func (w *keepWorkWorld) Logs(context.Context, string) (string, error)           { return "", nil }

func (w *keepWorkWorld) Wait(ctx context.Context, _ string) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func (w *keepWorkWorld) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{Running: true}, nil
}

func (w *keepWorkWorld) AttachOutput(context.Context, string) (io.ReadCloser, error) { return nil, nil }

func (w *keepWorkWorld) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("not supported")
}

func initExtractionKeepsMergedWorkScenarios(ctx *godog.ScenarioContext) {
	w := &keepWorkWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = keepWorkWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.exec != nil {
			w.exec.Close(true)
			os.RemoveAll(w.tmp)
		}
		return c, err
	})

	// The run pins main when it starts; its container starts later, after the
	// host steps ahead of it, which is when main moved in the real reverts.
	ctx.Step(`^a run whose container was seeded from main$`, func() error { return w.newRun("") })
	ctx.Step(`^other work is merged to main while the run is in progress$`, w.otherWorkMerged)
	ctx.Step(`^the run's result is extracted and merged into main$`, func() error { return w.extractAndMerge("run-one.txt") })
	ctx.Step(`^main contains both the run's changes and the other work$`, w.mainContainsEverything)
	ctx.Step(`^the result commit's parent is the commit the container was seeded with$`, w.parentIsSeededCommit)

	ctx.Step(`^an attempt whose container was seeded from main and has finished one run$`, func() error {
		if err := w.newRun(""); err != nil {
			return err
		}
		return w.runBuild("run-one.txt")
	})
	ctx.Step(`^other work is merged to main before the next run reuses that container$`, w.otherWorkMerged)
	ctx.Step(`^the next run's result is extracted and merged into main$`, func() error {
		if err := w.extractAndMerge("run-two.txt"); err != nil {
			return err
		}
		if n := len(w.workspaces); n != 1 {
			return fmt.Errorf("%d containers started, want the first one reused", n)
		}
		return nil
	})
	ctx.Step(`^main contains the changes of both runs and the other work$`, w.mainContainsEverything)

	ctx.Step(`^a finished run whose container's seeded commit cannot be established$`, func() error { return w.newRun("cloche-park-img") })
	ctx.Step(`^the run's result is extracted$`, func() error { return w.runBuild("run-one.txt") })
	ctx.Step(`^the extraction fails with an error naming the seeded commit problem$`, w.failsNamingTheSeed)
	ctx.Step(`^nothing new is published on the run's result branch$`, w.nothingPublished)
}
