// Package systemtest builds a real daemon (SQLite store, ClocheServer and web
// handler, wired as cmd/cloched wires them) over real project directories, for
// the System page tests.
package systemtest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Project describes one project directory.
type Project struct {
	Name        string
	Tracker     string   // tracker module bound to list-tasks; "" means beads-tasks
	Workflows   int      // workflows in the project's own .cloche files; at least 1 (main)
	Concurrency int      // [orchestration] concurrency; 0 leaves it unset
	Tasks       []string // open task IDs the tracker lists
}

// Daemon is a daemon over temporary project directories. The main workflow of
// every project runs until Release is called for it.
type Daemon struct {
	Root    string
	Store   *sqlite.Store
	Server  *adaptgrpc.ClocheServer
	Handler *web.Handler
	dirs    []string
	seq     int
}

// New starts a daemon with no projects. info is shown in the page header.
func New(info web.DaemonInfo) (*Daemon, error) {
	root, err := os.MkdirTemp("", "cloche-system-")
	if err != nil {
		return nil, err
	}
	store, err := sqlite.NewStore(filepath.Join(root, "cloche.db"))
	if err != nil {
		return nil, err
	}
	srv := adaptgrpc.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)
	h, err := web.NewHandler(store, store,
		web.WithTaskProvider(srv),
		web.WithOccupancyProvider(srv),
		web.WithOrchestrateFunc(func(ctx context.Context, dir string) (int, error) {
			if _, err := srv.EnableLoop(ctx, &pb.EnableLoopRequest{ProjectDir: dir}); err != nil {
				return 0, err
			}
			return 1, nil
		}),
		web.WithLoopStatusFunc(srv.LoopRunning),
		web.WithStopLoopFunc(srv.StopLoop),
		web.WithConcurrencyFunc(srv.SetLoopConcurrency),
		web.WithPurgeProjectFunc(func(ctx context.Context, dir string) (int64, error) {
			resp, err := srv.PurgeProject(ctx, &pb.PurgeProjectRequest{ProjectDir: dir})
			if err != nil {
				return 0, err
			}
			return resp.RunsDeleted, nil
		}),
		web.WithDaemonInfo(info),
	)
	if err != nil {
		return nil, err
	}
	return &Daemon{Root: root, Store: store, Server: srv, Handler: h}, nil
}

// Dir is the project directory of the named project.
func (d *Daemon) Dir(name string) string { return filepath.Join(d.Root, name) }

// AddProject writes the project directory and registers it with the daemon by
// recording one finished run.
func (d *Daemon) AddProject(p Project) error {
	if p.Tracker == "" {
		p.Tracker = "beads-tasks"
	}
	dir := d.Dir(p.Name)
	module := filepath.Join(dir, ".cloche", "modules", p.Tracker)
	if err := os.MkdirAll(module, 0o755); err != nil {
		return err
	}
	var tasks strings.Builder
	for _, id := range p.Tasks {
		line, err := json.Marshal(map[string]string{"id": id, "status": "open", "title": id})
		if err != nil {
			return err
		}
		tasks.Write(append(line, '\n'))
	}
	var wfs strings.Builder
	wfs.WriteString(hostWorkflow("main", "while [ ! -f .cloche/release ]; do f=$(ls .cloche/tokens 2>/dev/null | head -n 1); if [ -n \"$f\" ] && rm .cloche/tokens/\"$f\" 2>/dev/null; then break; fi; sleep 0.05; done"))
	for i := 1; i < p.Workflows; i++ {
		wfs.WriteString(hostWorkflow(fmt.Sprintf("extra-%d", i), "true"))
	}
	config := ""
	if p.Concurrency > 0 {
		config += fmt.Sprintf("[orchestration]\nconcurrency = %d\nstagger_seconds = 0.0\n", p.Concurrency)
	}
	for path, content := range map[string]string{
		filepath.Join(dir, ".cloche", "host.cloche"):    wfs.String(),
		filepath.Join(dir, ".cloche", "config.toml"):    config,
		filepath.Join(dir, ".cloche", "tasks.jsonl"):    tasks.String(),
		filepath.Join(dir, ".cloche", "project.cloche"): fmt.Sprintf("bind {\n  list-tasks = %s\n}\n", p.Tracker),
		filepath.Join(module, "module.toml"):            fmt.Sprintf("name = %q\nexports = [\"list-tasks\"]\n", p.Tracker),
		filepath.Join(module, "tasks.cloche"):           hostWorkflow("list-tasks", "cat .cloche/tasks.jsonl"),
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	d.dirs = append(d.dirs, dir)
	return d.AddRun(p.Name, domain.RunStateSucceeded)
}

func hostWorkflow(name, command string) string {
	return fmt.Sprintf(`workflow %s {
  host {}
  step work {
    run     = %q
    results = [success, fail]
  }
  work:success -> done
  work:fail    -> abort
}
`, name, command)
}

// AddRun records a top-level host run of the project in the given state.
func (d *Daemon) AddRun(project string, state domain.RunState) error {
	d.seq++
	run := domain.NewRun(fmt.Sprintf("%s-run-%d", project, d.seq), "main")
	run.ProjectDir = d.Dir(project)
	run.IsHost = true
	run.State = state
	run.StartedAt = time.Now()
	return d.Store.CreateRun(context.Background(), run)
}

// StartLoop enables the project's loop, as `cloche loop` does.
func (d *Daemon) StartLoop(project string) error {
	_, err := d.Server.EnableLoop(context.Background(), &pb.EnableLoopRequest{ProjectDir: d.Dir(project)})
	return err
}

// Release lets the project's main runs finish.
func (d *Daemon) Release(project string) error {
	return os.WriteFile(filepath.Join(d.Dir(project), ".cloche", "release"), nil, 0o644)
}

// ReleaseOne lets exactly one waiting main run of the project finish.
func (d *Daemon) ReleaseOne(project string) error {
	dir := filepath.Join(d.Dir(project), ".cloche", "tokens")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	d.seq++
	return os.WriteFile(filepath.Join(dir, fmt.Sprintf("t%d", d.seq)), nil, 0o644)
}

// SetTasks replaces the open tasks the project's tracker lists.
func (d *Daemon) SetTasks(project string, ids ...string) error {
	var b strings.Builder
	for _, id := range ids {
		line, err := json.Marshal(map[string]string{"id": id, "status": "open", "title": id})
		if err != nil {
			return err
		}
		b.Write(append(line, '\n'))
	}
	return os.WriteFile(filepath.Join(d.Dir(project), ".cloche", "tasks.jsonl"), []byte(b.String()), 0o644)
}

// Attempted reports whether the loop has picked up the task.
func (d *Daemon) Attempted(taskID string) (bool, error) {
	attempts, err := d.Store.ListAttempts(context.Background(), taskID)
	return len(attempts) > 0, err
}

// WaitAttempt waits for the task's first attempt to reach the given result.
func (d *Daemon) WaitAttempt(taskID string, result domain.AttemptResult) error {
	return Wait(fmt.Sprintf("task %s to be %s", taskID, result), func() (bool, error) {
		attempts, err := d.Store.ListAttempts(context.Background(), taskID)
		return len(attempts) > 0 && attempts[0].Result == result, err
	})
}

// Wait polls cond for up to 20 seconds.
func Wait(what string, cond func() (bool, error)) error {
	deadline := time.Now().Add(20 * time.Second)
	for {
		ok, err := cond()
		if ok || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Close stops every loop, lets in-flight runs finish and removes the files.
func (d *Daemon) Close() {
	// Teardown is best effort: errors are ignored because the test has already
	// made its assertions and everything here lives in a temporary directory.
	ctx := context.Background()
	for _, dir := range d.dirs {
		_, _ = d.Server.DisableLoop(ctx, &pb.DisableLoopRequest{ProjectDir: dir})
		_ = os.WriteFile(filepath.Join(dir, ".cloche", "release"), nil, 0o644)
	}
	// Only what the server is really running: a run a test seeded as "running"
	// never finishes, and waiting on it cost 20 seconds a scenario.
	d.Server.WaitHostRuns(20 * time.Second)
	d.Store.Close()
	os.RemoveAll(d.Root)
}
