package features_test

// Step definitions for task_base_branch.feature (wrapped_cloche-lg2: tasks
// carry a first-class base branch, default main). They drive the real cloche
// binary against the real gRPC server and sqlite store; dispatch is the
// daemon's own task loop over a temporary git project whose list-tasks
// workflow prints the tracker task.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initTaskBaseBranchScenarios) }

const baseBranchTaskID = "base-task"

type baseBranchWorld struct {
	dir     string // holds the database, the CLI's HOME and the project
	project string
	store   *sqlite.Store
	srv     *grpc.Server
	addr    string
	stdout  string
	labels  []string
	repos   []string               // the tracker task's selected repositories
	runtime ports.ContainerRuntime // nil: the daemon has no containers
}

func (w *baseBranchWorld) tempDir() error {
	if w.dir != "" {
		return nil
	}
	dir, err := os.MkdirTemp("", "cloche-base-branch-")
	if err != nil {
		return err
	}
	w.dir = dir
	w.project = filepath.Join(dir, "project")
	return nil
}

func (w *baseBranchWorld) dbPath() string { return filepath.Join(w.dir, "cloche.db") }

// start serves the daemon over a real socket on the world's task database.
func (w *baseBranchWorld) start() error {
	if err := w.tempDir(); err != nil {
		return err
	}
	var err error
	if w.store, err = sqlite.NewStore(w.dbPath()); err != nil {
		return err
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	cs := server.NewClocheServerWithCaptures(w.store, w.store, w.runtime, "")
	cs.SetTaskStore(w.store)
	if w.runtime != nil {
		pool := docker.NewContainerPool(w.runtime)
		if fake, ok := w.runtime.(*runBaseRuntime); ok {
			fake.pool = pool
		}
		cs.SetContainerPool(pool)
	}
	w.srv = grpc.NewServer()
	pb.RegisterClocheServiceServer(w.srv, cs)
	w.addr = lis.Addr().String()
	go w.srv.Serve(lis)
	return nil
}

func (w *baseBranchWorld) stop() {
	if w.srv != nil {
		w.srv.Stop()
		w.srv = nil
	}
	if w.store != nil {
		w.store.Close()
		w.store = nil
	}
}

func (w *baseBranchWorld) restart() error {
	w.stop()
	return w.start()
}

func (w *baseBranchWorld) teardown() {
	w.stop()
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
}

func baseBranchGit(dir string, args ...string) error {
	args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return nil
}

// baseBranchRepo makes a git repository at dir with one commit on trunk and the
// given extra branches. It has no main branch.
func baseBranchRepo(dir string, branches ...string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := baseBranchGit(dir, "init", "-q"); err != nil {
		return err
	}
	if err := baseBranchGit(dir, "symbolic-ref", "HEAD", "refs/heads/trunk"); err != nil {
		return err
	}
	if err := baseBranchGit(dir, "commit", "-q", "--allow-empty", "-m", "init"); err != nil {
		return err
	}
	for _, b := range branches {
		if err := baseBranchGit(dir, "branch", b); err != nil {
			return err
		}
	}
	return nil
}

const baseBranchWorkflows = `workflow list-tasks {
  host {}
  step list {
    run     = "cat .cloche/tasks.jsonl"
    results = [success, fail]
  }
  list:success -> done
  list:fail    -> abort
}

workflow main {
  host {}
  step work {
    run     = "echo ran >> .cloche/steps.log"
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}
`

// newProject builds the project repository, optionally with nested
// repositories, and starts the daemon.
func (w *baseBranchWorld) newProject(branches []string, repos ...string) error {
	if err := w.tempDir(); err != nil {
		return err
	}
	if err := baseBranchRepo(w.project, branches...); err != nil {
		return err
	}
	cloche := filepath.Join(w.project, ".cloche")
	if err := os.MkdirAll(cloche, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(cloche, "host.cloche"), []byte(baseBranchWorkflows), 0o644); err != nil {
		return err
	}
	// The post-task intent scan would hold the loop's only slot.
	config := "[intent]\nscan_after_tasks = false\n\n"
	for _, name := range repos {
		config += fmt.Sprintf("[[repositories]]\nname = %q\npath = %q\n\n", name, name)
		if err := baseBranchRepo(filepath.Join(w.project, name)); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(cloche, "config.toml"), []byte(config), 0o644); err != nil {
		return err
	}
	return w.start()
}

// dispatch runs the daemon's task loop once over the tracker task and waits
// for the resulting attempt to finish.
func (w *baseBranchWorld) dispatch() error {
	line, err := json.Marshal(host.Task{ID: baseBranchTaskID, Status: "open", Title: "Labelled work", Labels: w.labels, Repos: w.repos})
	if err != nil {
		return err
	}
	return w.dispatchLine(line)
}

// dispatchLine is dispatch over a list-tasks line given as raw JSON.
func (w *baseBranchWorld) dispatchLine(line []byte) error {
	if err := os.WriteFile(filepath.Join(w.project, ".cloche", "tasks.jsonl"), append(line, '\n'), 0o644); err != nil {
		return err
	}
	ctx := context.Background()
	before, err := w.store.ListAttempts(ctx, baseBranchTaskID)
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(w.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := pb.NewClocheServiceClient(conn).EnableLoop(ctx, &pb.EnableLoopRequest{ProjectDir: w.project, Once: true}); err != nil {
		return err
	}
	return w.waitForAttempts(len(before) + 1)
}

// waitForAttempts waits until the task has n attempts and none is running.
func (w *baseBranchWorld) waitForAttempts(n int) error {
	deadline := time.Now().Add(20 * time.Second)
	for {
		attempts, err := w.store.ListAttempts(context.Background(), baseBranchTaskID)
		if err != nil {
			return err
		}
		finished := 0
		for _, a := range attempts {
			if a.Result != domain.AttemptResultRunning {
				finished++
			}
		}
		if finished >= n {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out: %d of %d attempts finished", finished, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (w *baseBranchWorld) cloche(args ...string) (string, error) {
	bin, err := questionsBinary() // the shared build of cmd/cloche
	if err != nil {
		return "", err
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR="+w.addr, "HOME="+w.dir, "CLOCHE_FORCE_COLOR=")
	if _, err := os.Stat(w.project); err == nil {
		cmd.Dir = w.project
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("cloche %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

func (w *baseBranchWorld) status() error {
	out, err := w.cloche("status", baseBranchTaskID, "--no-color")
	w.stdout = out
	return err
}

func (w *baseBranchWorld) statusPrints(line string) error {
	if err := w.status(); err != nil {
		return err
	}
	return w.printsLine(line)
}

func (w *baseBranchWorld) printsLine(line string) error {
	for _, got := range strings.Split(w.stdout, "\n") {
		if got == line {
			return nil
		}
	}
	return fmt.Errorf("no line %q in status output:\n%s", line, w.stdout)
}

// waitForRunToEnd waits until n of the task's runs have succeeded.
func (w *baseBranchWorld) waitForRunToEnd(n int) error {
	deadline := time.Now().Add(20 * time.Second)
	for {
		runs, err := w.store.ListRunsFiltered(context.Background(), domain.RunListFilter{TaskID: baseBranchTaskID})
		if err != nil {
			return err
		}
		finished := 0
		for _, r := range runs {
			if r.State == domain.RunStateSucceeded {
				finished++
			}
		}
		if finished >= n {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out: %d of %d runs succeeded", finished, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// latestRun returns the main run of the task's latest attempt.
func (w *baseBranchWorld) latestRun() (*domain.Run, error) {
	ctx := context.Background()
	attempts, err := w.store.ListAttempts(ctx, baseBranchTaskID)
	if err != nil || len(attempts) == 0 {
		return nil, fmt.Errorf("no attempt for the labelled task: %v", err)
	}
	id := attempts[len(attempts)-1].ID
	return w.store.GetRunByAttempt(ctx, id, domain.GenerateRunID("main", id))
}

func (w *baseBranchWorld) runStarted() error {
	run, err := w.latestRun()
	if err != nil {
		return err
	}
	if run.State != domain.RunStateSucceeded {
		return fmt.Errorf("run state %s: %s", run.State, run.ErrorMessage)
	}
	if _, err := os.Stat(filepath.Join(w.project, ".cloche", "steps.log")); err != nil {
		return fmt.Errorf("the main workflow step did not run: %w", err)
	}
	return nil
}

func (w *baseBranchWorld) dispatchFailed(mentions ...string) error {
	run, err := w.latestRun()
	if err != nil {
		return err
	}
	if run.State != domain.RunStateFailed {
		return fmt.Errorf("run state %s, want failed", run.State)
	}
	// What the user sees: poll exits non-zero and prints the reason.
	_, err = w.cloche("poll", baseBranchTaskID, "--no-color")
	if err == nil {
		return fmt.Errorf("cloche poll succeeded for a refused dispatch")
	}
	for _, m := range mentions {
		if !strings.Contains(err.Error(), "Error: ") || !strings.Contains(err.Error(), m) {
			return fmt.Errorf("cloche poll output does not report %q: %v", m, err)
		}
	}
	return nil
}

func (w *baseBranchWorld) noStepRan() error {
	if _, err := os.Stat(filepath.Join(w.project, ".cloche", "steps.log")); !os.IsNotExist(err) {
		return fmt.Errorf("a workflow step ran (stat: %v)", err)
	}
	return nil
}

// oldDatabase creates a tasks table as it was before base_branch existed.
func (w *baseBranchWorld) oldDatabase(title string) error {
	if err := w.tempDir(); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", w.dbPath())
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE tasks (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT 'external',
		project_dir TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO tasks (id, title) VALUES (?, ?)`, baseBranchTaskID, title)
	return err
}

func initTaskBaseBranchScenarios(ctx *godog.ScenarioContext) {
	w := &baseBranchWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = baseBranchWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.teardown()
		return c, nil
	})

	ctx.Step(`^a base-branch task titled "([^"]*)" with no base branch set$`, func(title string) error {
		if err := w.start(); err != nil {
			return err
		}
		return w.store.SaveTask(context.Background(), &domain.Task{ID: baseBranchTaskID, Title: title})
	})
	ctx.Step(`^a base-branch task whose record holds the base branch "([^"]*)"$`, func(branch string) error {
		if err := w.start(); err != nil {
			return err
		}
		return w.store.SaveTask(context.Background(), &domain.Task{ID: baseBranchTaskID, BaseBranch: branch})
	})
	ctx.Step(`^the user runs cloche status for the base-branch task$`, w.status)
	ctx.Step(`^the task status prints the line "([^"]*)"$`, w.printsLine)
	ctx.Step(`^the task status still shows the title "([^"]*)"$`, func(title string) error {
		return w.printsLine("Title:   " + title)
	})
	ctx.Step(`^a base-branch project with the local branch "([^"]*)"$`, func(b string) error {
		return w.newProject([]string{b})
	})
	ctx.Step(`^a base-branch project with the local branches "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		return w.newProject([]string{a, b})
	})
	ctx.Step(`^a base-branch project with the local branches "([^"]*)" and "([^"]*)" and no "([^"]*)" branch$`, func(a, b, absent string) error {
		if err := w.newProject([]string{a, b}); err != nil {
			return err
		}
		if baseBranchGit(w.project, "rev-parse", "--verify", "--quiet", "refs/heads/"+absent) == nil {
			return fmt.Errorf("branch %s exists", absent)
		}
		return nil
	})
	ctx.Step(`^a base-branch project where "([^"]*)" exists only as "([^"]*)"$`, func(_, remote string) error {
		if err := w.newProject(nil); err != nil {
			return err
		}
		return baseBranchGit(w.project, "update-ref", "refs/remotes/"+remote, "HEAD")
	})
	ctx.Step(`^a base-branch project with repositories "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		return w.newProject(nil, a, b)
	})
	ctx.Step(`^the branch "([^"]*)" exists in repository "([^"]*)" only$`, func(branch, repo string) error {
		return baseBranchGit(filepath.Join(w.project, repo), "branch", branch)
	})
	ctx.Step(`^a tracker task labelled "([^"]*)"$`, func(label string) error {
		w.labels = []string{label}
		return nil
	})
	ctx.Step(`^a tracker task labelled "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		w.labels = []string{a, b}
		return nil
	})
	ctx.Step(`^a tracker task labelled "([^"]*)" selecting repositories "([^"]*)" and "([^"]*)"$`, func(label, a, b string) error {
		w.labels, w.repos = []string{label}, []string{a, b}
		return nil
	})
	ctx.Step(`^a tracker task labelled "([^"]*)" selecting repository "([^"]*)"$`, func(label, repo string) error {
		w.labels, w.repos = []string{label}, []string{repo}
		return nil
	})
	ctx.Step(`^a tracker task labelled "([^"]*)" that has been dispatched once$`, func(label string) error {
		w.labels = []string{label}
		return w.dispatch()
	})
	ctx.Step(`^the task\'s base label is changed to "([^"]*)"$`, func(label string) error {
		w.labels = []string{label}
		return nil
	})
	ctx.Step(`^the task\'s base label is removed$`, func() error {
		w.labels = nil
		return nil
	})
	ctx.Step(`^the task loop dispatches the labelled task$`, w.dispatch)
	ctx.Step(`^the daemon is restarted over the same task database$`, w.restart)
	ctx.Step(`^the user starts another run for the labelled task with cloche run$`, func() error {
		if _, err := w.cloche("run", "main", "--issue", baseBranchTaskID); err != nil {
			return err
		}
		return w.waitForRunToEnd(2)
	})
	ctx.Step(`^a run is started for the labelled task$`, w.runStarted)
	ctx.Step(`^cloche status for the task prints the base line "([^"]*)"$`, w.statusPrints)
	ctx.Step(`^the dispatch fails with an error naming "([^"]*)" and the project directory$`, func(branch string) error {
		return w.dispatchFailed(branch, "project directory "+w.project)
	})
	ctx.Step(`^the dispatch fails with an error mentioning "([^"]*)"$`, func(offender string) error {
		return w.dispatchFailed(offender)
	})
	ctx.Step(`^the dispatch fails with an error naming "([^"]*)" and repository "([^"]*)"$`, func(branch, repo string) error {
		return w.dispatchFailed(branch, fmt.Sprintf("repository %q", repo))
	})
	ctx.Step(`^no workflow step runs for the labelled task$`, w.noStepRan)
	ctx.Step(`^a task database created before tasks had a base branch, holding a task titled "([^"]*)"$`, w.oldDatabase)
	ctx.Step(`^the daemon starts on that task database$`, w.start)
}
