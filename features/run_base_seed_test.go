package features_test

// The seeding half of run_base_branch.feature. The daemon, git, push seeding
// and extraction are real; a container is a directory standing in for
// /workspace, and its "agent" adds one file to each repository it holds.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/protocol"
)

// runBaseTransport is localSeedTransport that also pushes nested repositories
// into their own directories.
type runBaseTransport struct{ localSeedTransport }

func (t runBaseTransport) PushURL(dir string) string {
	return t.localSeedTransport.PushURL(dir) + strings.TrimPrefix(dir, "/workspace")
}

// runBaseRuntime is the ports.ContainerRuntime of the --base scenarios.
type runBaseRuntime struct {
	pool *docker.ContainerPool

	mu       sync.Mutex
	dir      string // holds the workspaces and the stand-in docker CLI
	starts   []ports.ContainerConfig
	ws       string                   // the last container's /workspace
	writes   string                   // the file the agent adds; "": agent.txt
	seen     map[string]bool          // files in it right after seeding
	savedEnv map[string]*string       // nil: was unset
	exits    map[string]chan struct{} // session containers, closed when stopped
}

func (r *runBaseRuntime) setenv(k, v string) {
	if r.savedEnv == nil {
		r.savedEnv = map[string]*string{}
	}
	if _, saved := r.savedEnv[k]; !saved {
		r.savedEnv[k] = nil
		if old, ok := os.LookupEnv(k); ok {
			r.savedEnv[k] = &old
		}
	}
	os.Setenv(k, v)
}

func (r *runBaseRuntime) restoreEnv() {
	for k, v := range r.savedEnv {
		if v == nil {
			os.Unsetenv(k)
		} else {
			os.Setenv(k, *v)
		}
	}
	r.savedEnv = nil
}

// install puts a docker CLI on PATH that runs `docker exec` on the host, so
// the daemon's real extraction reads the workspace directory.
func (r *runBaseRuntime) install(dir string) error {
	r.dir = dir
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	r.setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return os.WriteFile(filepath.Join(bin, "docker"), []byte(docker.LocalDockerScript), 0o755)
}

func (r *runBaseRuntime) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg.SeedPush == nil {
		return "", errors.New("no seed")
	}
	id := fmt.Sprintf("run-base-%d", len(r.starts)+1)
	ws := filepath.Join(r.dir, id)
	if err := docker.SeedWorkspace(ctx, runBaseTransport{localSeedTransport{ws}}, *cfg.SeedPush, docker.SeedFilter(cfg)); err != nil {
		return "", err
	}
	r.starts = append(r.starts, cfg)
	r.ws, r.seen = ws, map[string]bool{}
	for _, repo := range []string{"", "api", "web"} {
		matches, err := filepath.Glob(filepath.Join(ws, repo, "*.txt"))
		if err != nil {
			return "", err
		}
		for _, m := range matches {
			r.seen[filepath.Join(repo, filepath.Base(m))] = true
		}
		if _, err := os.Stat(filepath.Join(ws, repo, ".git")); err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(ws, repo, cmp.Or(r.writes, "agent.txt")), []byte("agent\n"), 0o644); err != nil {
			return "", err
		}
	}
	r.setenv("FAKE_WS", ws)
	// The daemon's executor drives a session container; a standalone run's
	// agent runs the workflow itself and only reports back.
	if len(cfg.Cmd) > 0 {
		if r.exits == nil {
			r.exits = map[string]chan struct{}{}
		}
		r.exits[id] = make(chan struct{})
		go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
			if es := m.GetExecuteStep(); es != nil {
				go r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: "success"})
			}
			return nil
		})
	}
	return id, nil
}

func (r *runBaseRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) {
	line, err := json.Marshal(protocol.StatusMessage{Type: protocol.MsgRunCompleted, Result: "succeeded", Timestamp: time.Now()})
	return io.NopCloser(strings.NewReader(string(line) + "\n")), err
}

// Wait returns at once for a standalone run's agent; a session container runs
// until it is stopped.
func (r *runBaseRuntime) Wait(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	exit := r.exits[id]
	r.mu.Unlock()
	if exit == nil {
		return 0, nil
	}
	select {
	case <-exit:
		return 0, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (r *runBaseRuntime) Stop(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if exit := r.exits[id]; exit != nil {
		select {
		case <-exit:
		default:
			close(exit)
		}
	}
	return nil
}

func (r *runBaseRuntime) Remove(ctx context.Context, id string) error            { return r.Stop(ctx, id) }
func (r *runBaseRuntime) CopyFrom(context.Context, string, string, string) error { return nil }
func (r *runBaseRuntime) Logs(context.Context, string) (string, error)           { return "", nil }

func (r *runBaseRuntime) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{Running: true}, nil
}

func (r *runBaseRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("not supported")
}

const runBaseBuildWorkflow = `workflow build {
  step work {
    run     = "true"
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}
`

// runBaseFile is the file only branch holds.
func runBaseFile(branch string) string { return strings.ReplaceAll(branch, "/", "-") + ".txt" }

// commitOnBranch commits file on branch in dir, creating the branch from the
// current one if needed, and returns to the current branch.
func commitOnBranch(dir, branch, file string) error {
	head, err := simgGit(dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return err
	}
	if err := baseBranchGit(dir, "checkout", "-q", "-B", branch); err != nil {
		return err
	}
	if err := commitFile(dir, file); err != nil {
		return err
	}
	return baseBranchGit(dir, "checkout", "-q", strings.TrimSpace(head))
}

func commitFile(dir, file string) error {
	if err := os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o644); err != nil {
		return err
	}
	if err := baseBranchGit(dir, "add", file); err != nil {
		return err
	}
	return baseBranchGit(dir, "commit", "-q", "-m", "add "+file)
}

func (w *runBaseWorld) addWorkflow(name, source string) error {
	return os.WriteFile(filepath.Join(w.project, ".cloche", name+".cloche"), []byte(source), 0o644)
}

// addHostWorkflow writes workflow "orchestrate": the optional script step
// first, then the container workflow.
func (w *runBaseWorld) addHostWorkflow(script string) error {
	src := "workflow orchestrate {\n  host {}\n"
	if script != "" {
		src += fmt.Sprintf("  step prepare {\n    run     = %q\n    results = [success, fail]\n  }\n", script)
	}
	src += "  step build {\n    workflow_name = \"build\"\n    results       = [success, fail]\n  }\n"
	if script != "" {
		src += "  prepare:success -> build\n  prepare:fail    -> abort\n"
	}
	src += "  build:success -> done\n  build:fail    -> abort\n}\n"
	return w.addWorkflow("orchestrate", src)
}

// run runs `cloche run` and waits for the run it starts to end. The run ID is
// the command's first line.
func (w *runBaseWorld) run(workflow, args string) error {
	if err := w.fake.install(w.dir); err != nil {
		return err
	}
	if err := w.addWorkflow("build", runBaseBuildWorkflow); err != nil {
		return err
	}
	head, err := simgGit(w.project, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	w.hostHead = head
	out, err := w.cloche(append([]string{"run", workflow}, strings.Fields(args)...)...)
	if err != nil {
		return err
	}
	_, rest, ok := strings.Cut(out, "Started run: ")
	if !ok {
		return fmt.Errorf("no run reported:\n%s", out)
	}
	w.runID, _, _ = strings.Cut(rest, "\n")
	return w.waitForRunEnd(w.runID)
}

// waitForRunEnd blocks until the run has succeeded or failed.
func (w *runBaseWorld) waitForRunEnd(runID string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		run, err := w.store.GetRun(context.Background(), runID)
		if err == nil && (run.State == domain.RunStateSucceeded || run.State == domain.RunStateFailed) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("run %s did not end: %v", runID, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (w *runBaseWorld) runSucceeds(workflow, args string) error {
	if err := w.run(workflow, args); err != nil {
		return err
	}
	run, err := w.store.GetRun(context.Background(), w.runID)
	if err != nil {
		return err
	}
	if run.State != domain.RunStateSucceeded {
		return fmt.Errorf("run %s is %s: %s", w.runID, run.State, run.ErrorMessage)
	}
	return nil
}

// resultParentIs checks that repo has one result branch, holding one commit on
// top of ref.
func (w *runBaseWorld) resultParentIs(repo, ref string) error {
	dir := filepath.Join(w.project, repo)
	out, err := simgGit(dir, "for-each-ref", "--format=%(refname)", "refs/heads/cloche/")
	if err != nil {
		return err
	}
	branches := strings.Fields(out)
	if len(branches) != 1 {
		return fmt.Errorf("want one result branch in %s, got %v", dir, branches)
	}
	parent, err := simgGit(dir, "rev-parse", branches[0]+"^")
	if err != nil {
		return err
	}
	want, err := simgGit(dir, "rev-parse", ref)
	if err != nil {
		return err
	}
	if parent != want {
		return fmt.Errorf("result parent = %s, want the tip of %s (%s)", strings.TrimSpace(parent), ref, strings.TrimSpace(want))
	}
	return nil
}

func (w *runBaseWorld) containerSaw(repo, branch string, want bool) error {
	file := filepath.Join(repo, runBaseFile(branch))
	if len(w.fake.starts) != 1 {
		return fmt.Errorf("%d containers started, want 1", len(w.fake.starts))
	}
	if w.fake.seen[file] != want {
		return fmt.Errorf("container saw %s = %v, want %v (saw %v)", file, w.fake.seen[file], want, w.fake.seen)
	}
	return nil
}

func initRunBaseSeedingSteps(ctx *godog.ScenarioContext, w *runBaseWorld) {
	ctx.Step(`^a run-base project with "([^"]*)" checked out$`, func(head string) error {
		if err := w.newProject(nil); err != nil {
			return err
		}
		if err := baseBranchGit(w.project, "checkout", "-q", "-b", head); err != nil {
			return err
		}
		return commitFile(w.project, "base.txt")
	})
	ctx.Step(`^the branch "([^"]*)" holds a file that "([^"]*)" does not have$`, func(branch, _ string) error {
		return commitOnBranch(w.project, branch, runBaseFile(branch))
	})
	// api depends_on web, so web is in the container although --repos does not
	// select it; web and the project root have the branch too.
	ctx.Step(`^the branch "([^"]*)" in repository "([^"]*)" holds a file that its checkout does not have$`, func(branch, repo string) error {
		if err := os.WriteFile(filepath.Join(w.project, ".gitignore"), []byte("api/\nweb/\n.cloche/\n"), 0o644); err != nil {
			return err
		}
		if err := baseBranchGit(w.project, "add", ".gitignore"); err != nil {
			return err
		}
		if err := baseBranchGit(w.project, "commit", "-q", "-m", "ignore nested repos"); err != nil {
			return err
		}
		config := "[intent]\nscan_after_tasks = false\n\n" +
			"[[repositories]]\nname = \"api\"\npath = \"api\"\ndepends_on = [\"web\"]\n\n" +
			"[[repositories]]\nname = \"web\"\npath = \"web\"\n"
		if err := os.WriteFile(filepath.Join(w.project, ".cloche", "config.toml"), []byte(config), 0o644); err != nil {
			return err
		}
		for _, dir := range []string{w.project, filepath.Join(w.project, "web"), filepath.Join(w.project, repo)} {
			if err := commitOnBranch(dir, branch, runBaseFile(branch)); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the local branch "([^"]*)" differs from "([^"]*)"$`, func(local, remote string) error {
		if err := commitOnBranch(w.project, "elsewhere", "remote.txt"); err != nil {
			return err
		}
		if err := baseBranchGit(w.project, "update-ref", "refs/remotes/"+remote, "elsewhere"); err != nil {
			return err
		}
		return commitOnBranch(w.project, local, runBaseFile(local))
	})
	ctx.Step(`^the run-base origin cannot be fetched from$`, func() error {
		return baseBranchGit(w.project, "remote", "add", "origin", filepath.Join(w.dir, "no-such-origin"))
	})
	ctx.Step(`^"([^"]*)" exists only as the tracking ref "([^"]*)"$`, func(branch, remote string) error {
		if err := commitOnBranch(w.project, branch, runBaseFile(branch)); err != nil {
			return err
		}
		if err := baseBranchGit(w.project, "update-ref", "refs/remotes/"+remote, branch); err != nil {
			return err
		}
		return baseBranchGit(w.project, "branch", "-q", "-D", branch)
	})
	ctx.Step(`^a host workflow that deletes "([^"]*)" and then starts a container run$`, func(branch string) error {
		return w.addHostWorkflow("git branch -q -D " + branch)
	})
	ctx.Step(`^the user runs a container workflow with "([^"]*)" to completion$`, func(args string) error {
		return w.runSucceeds("build", args)
	})
	ctx.Step(`^the user runs a container workflow without --base to completion$`, func() error {
		return w.runSucceeds("build", "")
	})
	ctx.Step(`^the user runs a host workflow that starts a container run with "([^"]*)" to completion$`, func(args string) error {
		if err := w.addHostWorkflow(""); err != nil {
			return err
		}
		return w.runSucceeds("orchestrate", args)
	})
	ctx.Step(`^the user runs that host workflow with "([^"]*)"$`, func(args string) error {
		return w.run("orchestrate", args)
	})
	ctx.Step(`^the container saw the file from "([^"]*)"$`, func(branch string) error {
		return w.containerSaw("", branch, true)
	})
	ctx.Step(`^the container saw the file from "([^"]*)" in repository "([^"]*)"$`, func(branch, repo string) error {
		return w.containerSaw(repo, branch, true)
	})
	ctx.Step(`^the container did not see the file from "([^"]*)"$`, func(branch string) error {
		return w.containerSaw("", branch, false)
	})
	ctx.Step(`^the parent of the run's result branch is the tip of "([^"]*)"$`, func(ref string) error {
		return w.resultParentIs("", ref)
	})
	ctx.Step(`^the parent of the result branch in repository "([^"]*)" is the tip of "([^"]*)"$`, func(repo, ref string) error {
		return w.resultParentIs(repo, ref)
	})
	ctx.Step(`^the host still has "([^"]*)" checked out with its files unchanged$`, func(branch string) error {
		for args, want := range map[string]string{
			"symbolic-ref --short HEAD":         branch + "\n",
			"rev-parse HEAD":                    w.hostHead,
			"status --porcelain --untracked=no": "",
			"ls-files --others -- :(glob)*.txt": "",
		} {
			got, err := simgGit(w.project, strings.Fields(args)...)
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("git %s = %q, want %q", args, got, want)
			}
		}
		return nil
	})
	// seededFrom checks the commit pushed into the container for dir ("" is the
	// project root) against rev in that repository.
	seededFrom := func(dir, rev string) error {
		if len(w.fake.starts) != 1 {
			return fmt.Errorf("%d containers started, want 1", len(w.fake.starts))
		}
		want, err := simgGit(filepath.Join(w.project, dir), "rev-parse", rev)
		if err != nil {
			return err
		}
		if got := w.fake.starts[0].SeedPush.CommitFor(dir); got != strings.TrimSpace(want) {
			return fmt.Errorf("%q seeded from %s, want %s (%s)", dir, got, rev, strings.TrimSpace(want))
		}
		return nil
	}
	// A depends_on repository follows the run's base branch, like a selected
	// one (CLOCHE-A328); an unselected project root keeps its HEAD.
	ctx.Step(`^repository "([^"]*)", which "[^"]*" depends on, was seeded from the tip of "([^"]*)"$`, seededFrom)
	ctx.Step(`^the project root was seeded from its current HEAD$`, func() error { return seededFrom("", "HEAD") })
	ctx.Step(`^the run-base run fails with an error naming "([^"]*)"$`, func(branch string) error {
		run, err := w.store.GetRun(context.Background(), w.runID)
		if err != nil {
			return err
		}
		if run.State != domain.RunStateFailed || !strings.Contains(run.ErrorMessage, fmt.Sprintf("%q", branch)) {
			return fmt.Errorf("run %s: state %s, error %q", w.runID, run.State, run.ErrorMessage)
		}
		return nil
	})
	ctx.Step(`^the container workflow never ran$`, func() error {
		if n := len(w.fake.starts); n != 0 {
			return fmt.Errorf("%d containers started, want none", n)
		}
		return nil
	})
}
