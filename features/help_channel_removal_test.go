package features_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"google.golang.org/grpc/metadata"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/budget"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initHelpChannelRemovalScenarios) }

var (
	cloBuildOnce sync.Once
	cloBinary    string
	cloBuildErr  error
)

// cloBinaryPath builds the in-container clo CLI once.
func cloBinaryPath() (string, error) {
	cloBuildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "clo-bin-")
		if err != nil {
			cloBuildErr = err
			return
		}
		cloBinary = filepath.Join(dir, "clo")
		out, err := exec.Command("go", "build", "-o", cloBinary, "github.com/swordsmanluke/cloche/cmd/clo").CombinedOutput()
		if err != nil {
			cloBuildErr = fmt.Errorf("build clo: %v\n%s", err, out)
		}
	})
	return cloBinary, cloBuildErr
}

// hcrWorld is one help_channel_removal scenario.
type hcrWorld struct {
	out  string
	exit int

	createArgs []string // docker create args of the started container
	cleanup    []func()

	srv        *httptest.Server
	page       string
	threadCode []int

	daemon *daemonProc

	// upgrade: a run parked on a thread by an older version
	threadSeed       bool
	threadRunID      string
	threadRowsBefore string
	mentions         []string

	// budget parking
	store     *sqlite.Store
	grpcSrv   *server.ClocheServer
	monitor   *budget.Monitor
	reader    *hcrBudgetReader
	runID     string
	resumedID string
	oldRun    *domain.Run
}

type hcrBudgetReader struct {
	mu  sync.Mutex
	pct float64
}

func (b *hcrBudgetReader) Read(context.Context) (budget.Reading, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return budget.Reading{WeeklyPercent: b.pct}, nil
}

func (b *hcrBudgetReader) set(p float64) { b.mu.Lock(); b.pct = p; b.mu.Unlock() }

func (w *hcrWorld) runBinary(bin string, args []string) error {
	dir, err := os.MkdirTemp("", "hcr-cmd-")
	if err != nil {
		return err
	}
	w.cleanup = append(w.cleanup, func() { os.RemoveAll(dir) })
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_CONFIG_HOME="+filepath.Join(dir, ".config"),
		"CLOCHE_ADDR=127.0.0.1:1", "CLOCHE_TASK_ID=t", "CLOCHE_ATTEMPT_ID=a")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err = cmd.Run()
	w.out, w.exit = buf.String(), 0
	if ee, ok := err.(*exec.ExitError); ok {
		w.exit = ee.ExitCode()
		return nil
	}
	return err
}

func (w *hcrWorld) userRuns(cmdline string) error {
	fields := strings.Fields(cmdline)
	switch fields[0] {
	case "clo":
		bin, err := cloBinaryPath()
		if err != nil {
			return err
		}
		return w.runBinary(bin, fields[1:])
	case "cloche":
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		return w.runBinary(bin, fields[1:])
	}
	return fmt.Errorf("unsupported command %q", cmdline)
}

// startContainer starts an agent container through the real docker runtime
// (fake docker CLI) with the daemon's HTTP address and secret configured, as
// cloched does when the dashboard is on.
func (w *hcrWorld) startContainer() error {
	fakeDir, err := os.MkdirTemp("", "hcr-docker-")
	if err != nil {
		return err
	}
	home, err := os.MkdirTemp("", "hcr-home-")
	if err != nil {
		return err
	}
	proj, err := os.MkdirTemp("", "hcr-proj-")
	if err != nil {
		return err
	}
	w.cleanup = append(w.cleanup, func() { os.RemoveAll(fakeDir); os.RemoveAll(home); os.RemoveAll(proj) })
	fake, err := fakedocker.Install(fakeDir)
	if err != nil {
		return err
	}
	if err := fake.AddImage("cloche-agent:latest", nil); err != nil {
		return err
	}
	env := map[string]string{"PATH": fake.BinDir() + ":" + os.Getenv("PATH"), "HOME": home, "CLOCHE_HTTP": "127.0.0.1:8080"}
	for k, v := range env {
		old, had := os.LookupEnv(k)
		os.Setenv(k, v)
		k, old, had := k, old, had
		w.cleanup = append(w.cleanup, func() {
			if had {
				os.Setenv(k, old)
			} else {
				os.Unsetenv(k)
			}
		})
	}
	rt := &docker.Runtime{}
	rt.SetMCPSecret([]byte("hcr-secret"))
	pool := docker.NewContainerPool(rt)
	// A start seeds the container from a committed base.
	for _, args := range [][]string{{"init", "-q", "-b", "master"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", proj}, args...)...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %s: %w", args, out, err)
		}
	}
	sha, err := exec.Command("git", "-C", proj, "rev-parse", "HEAD").Output()
	if err != nil {
		return err
	}
	if _, err := fake.EnableWorkspace("att1-develop"); err != nil {
		return err
	}
	cfg := ports.ContainerConfig{
		Image: "cloche-agent:latest", ImageSpec: &ports.ImageSpec{Tag: "cloche-agent:latest"},
		SeedPush:     &ports.PushSeed{RepoDir: proj, BaseSHA: strings.TrimSpace(string(sha)), Branch: "master"},
		WorkflowName: "develop", ProjectDir: proj, RunID: "hcr-run", AttemptID: "att1", TaskID: "task1",
		Cmd: []string{"cloche-agent"},
	}
	pool.NotifyReady("att1-develop")
	if _, err := pool.SessionFor(context.Background(), "att1:develop:img", cfg); err != nil {
		return err
	}
	calls, err := fake.Calls()
	if err != nil {
		return err
	}
	for _, c := range calls {
		if len(c) > 0 && c[0] == "create" {
			w.createArgs = c
		}
	}
	if w.createArgs == nil {
		return fmt.Errorf("no docker create call recorded: %v", calls)
	}
	return nil
}

func (w *hcrWorld) serveDashboard() error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	run := domain.NewRun("run-1", "develop")
	run.ProjectDir = "/proj"
	run.State = domain.RunStateRunning
	if err := store.CreateRun(context.Background(), run); err != nil {
		return err
	}
	h, err := web.NewHandler(store, store)
	if err != nil {
		return err
	}
	w.srv = httptest.NewServer(h)
	return nil
}

func (w *hcrWorld) get(method, path string) (int, string, error) {
	req, err := http.NewRequest(method, w.srv.URL+path, strings.NewReader("{}"))
	if err != nil {
		return 0, "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	b.ReadFrom(resp.Body)
	return resp.StatusCode, b.String(), nil
}

func (w *hcrWorld) openRunPage() error {
	if _, body, err := w.get("GET", "/"); err == nil {
		w.page = body
	} else {
		return err
	}
	for _, r := range [][2]string{
		{"GET", "/api/runs/run-1/thread"}, {"POST", "/api/runs/run-1/thread/reply"}, {"POST", "/mcp?run_id=run-1"},
	} {
		code, _, err := w.get(r[0], r[1])
		if err != nil {
			return err
		}
		w.threadCode = append(w.threadCode, code)
	}
	return nil
}

func (w *hcrWorld) startDaemonWithHelpSection() error {
	d, err := startDaemonProcWith(func(p *daemonProc) error {
		cfgDir := filepath.Join(p.home, ".config", "cloche")
		if err := os.MkdirAll(cfgDir, 0o755); err != nil {
			return err
		}
		if w.threadSeed {
			if err := w.seedThreadParkedRun(p.db); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(cfgDir, "config"), []byte("[help]\npark_after = \"1m\"\n\n[[help.channel]]\ntype = \"slack\"\nchannel = \"#x\"\n"), 0o644)
	})
	w.daemon = d
	return err
}

const (
	hcrThreadName  = "schema-choice-7"
	hcrThreadTitle = "Which schema should the migration use?"
)

// seedThreadParkedRun writes the database an older version left behind: a run
// parked on a help thread, and the thread row itself.
func (w *hcrWorld) seedThreadParkedRun(dbPath string) error {
	ctx := context.Background()
	store, err := sqlite.NewStore(dbPath)
	if err != nil {
		return err
	}
	run := domain.NewRun("parked-on-thread", "develop")
	run.State = domain.RunStateParked
	run.ParkedThreadID = "thread-seeded"
	run.ParkedTitle = hcrThreadTitle
	run.ProjectDir = "/seeded/project"
	err = store.CreateRun(ctx, run)
	store.Close()
	if err != nil {
		return err
	}
	w.threadRunID = run.ID
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO help_threads (id, channel, name, run_id, title, state, created_at, updated_at)
		VALUES ('thread-seeded', 'project', ?, ?, ?, 'awaiting_user', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		hcrThreadName, run.ID, hcrThreadTitle); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO help_messages (id, thread_id, author, body, created_at)
		VALUES ('msg-seeded', 'thread-seeded', 'agent', 'which schema?', '2026-01-01T00:00:00Z')`); err != nil {
		return err
	}
	w.threadRowsBefore, err = w.threadRowsAt(dbPath)
	return err
}

func (w *hcrWorld) threadRows() (string, error) { return w.threadRowsAt(w.daemon.db) }

// threadRowsAt dumps the stored thread and message rows, read directly from
// the database file.
func (w *hcrWorld) threadRowsAt(dbPath string) (string, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var out []string
	for _, q := range []string{
		`SELECT id || '|' || channel || '|' || name || '|' || run_id || '|' || title || '|' || state || '|' || created_at || '|' || updated_at FROM help_threads ORDER BY id`,
		`SELECT id || '|' || thread_id || '|' || author || '|' || body || '|' || created_at FROM help_messages ORDER BY id`,
	} {
		rows, err := db.Query(q)
		if err != nil {
			return "", err
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				return "", err
			}
			out = append(out, line)
		}
		rows.Close()
	}
	return strings.Join(out, "\n"), nil
}

// threadRunRow reads the seeded run's state and error message from the
// daemon's database.
func (w *hcrWorld) threadRunRow() (state, msg string, err error) {
	if w.daemon == nil {
		return "", "", fmt.Errorf("the daemon was not started")
	}
	db, err := sql.Open("sqlite", w.daemon.db)
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	err = db.QueryRow(`SELECT state, COALESCE(error_message, '') FROM runs WHERE id = ?`, w.threadRunID).Scan(&state, &msg)
	return state, msg, err
}

// parkedRun builds a store with an in-flight run, hits the daily cap with a
// short grace, and waits for the grace timer to park the run.
func (w *hcrWorld) parkedRun() error {
	ctx := context.Background()
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	srv := server.NewClocheServerWithCaptures(store, store, nil, "")
	srv.SetTaskStore(store)
	w.grpcSrv = srv
	taskID, attemptID := "user-hc11", "hc11"
	if err := store.SaveTask(ctx, &domain.Task{ID: taskID, Title: "t", ProjectDir: "/proj", CreatedAt: time.Now()}); err != nil {
		return err
	}
	if err := store.SaveAttempt(ctx, &domain.Attempt{ID: attemptID, TaskID: taskID, StartedAt: time.Now().Add(-time.Minute), Result: domain.AttemptResultRunning}); err != nil {
		return err
	}
	run := domain.NewRun(domain.GenerateRunID("main", attemptID), "main")
	run.TaskID, run.AttemptID, run.IsHost, run.ProjectDir = taskID, attemptID, true, "/proj"
	run.State = domain.RunStateRunning
	run.StartedAt = time.Now().Add(-time.Minute)
	run.ActiveSteps = []string{"build"}
	if err := store.CreateRun(ctx, run); err != nil {
		return err
	}
	if err := store.UpdateRun(ctx, run); err != nil {
		return err
	}
	w.runID = run.ID
	w.reader = &hcrBudgetReader{pct: 1}
	w.monitor = budget.NewMonitor(budget.Config{UsagePercentPerDay: 5, Grace: 50 * time.Millisecond}, w.reader, "")
	srv.SetBudget(w.monitor)
	w.monitor.Check(ctx) // baseline: under the cap
	return nil
}

func (w *hcrWorld) exhaustBudget() error {
	w.reader.set(9)
	if !w.monitor.Check(context.Background()).Over {
		return fmt.Errorf("budget is not over the cap")
	}
	return nil
}

func (w *hcrWorld) waitParked() error {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if g, err := w.store.GetRun(context.Background(), w.runID); err == nil && g.State == domain.RunStateParked {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("run %s did not park for the daily budget", w.runID)
}

// resumeParked is what `cloche resume` does: RunWorkflow carrying the
// resume-run-id metadata.
func (w *hcrWorld) resumeParked() error {
	md := metadata.Pairs("x-cloche-resume-run-id", w.runID)
	resp, err := w.grpcSrv.RunWorkflow(metadata.NewIncomingContext(context.Background(), md), &pb.RunWorkflowRequest{})
	if err != nil {
		return err
	}
	w.resumedID = resp.RunId
	w.oldRun, err = w.store.GetRun(context.Background(), w.runID)
	return err
}

func initHelpChannelRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &hcrWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = hcrWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.srv != nil {
			w.srv.Close()
		}
		if w.daemon != nil {
			w.daemon.cleanup()
			os.RemoveAll(w.daemon.dir)
		}
		if w.store != nil {
			w.store.Close()
		}
		for _, f := range w.cleanup {
			f()
		}
		return c, nil
	})

	// L1: user-facing surface
	ctx.Step(`^the help removal user runs "([^"]*)"$`, w.userRuns)
	ctx.Step(`^the help removal command fails with an unknown command error$`, func() error {
		if w.exit == 0 || !strings.Contains(w.out, "unknown command") {
			return fmt.Errorf("want an unknown command failure; exit %d, output %q", w.exit, w.out)
		}
		return nil
	})
	ctx.Step(`^the help removal usage output does not list "([^"]*)"$`, func(name string) error {
		if regexp.MustCompile(`(?m)^\s+` + regexp.QuoteMeta(name) + `\s`).MatchString(w.out) {
			return fmt.Errorf("usage lists %q:\n%s", name, w.out)
		}
		return nil
	})
	ctx.Step(`^a project with an agent step$`, func() error { return nil })
	ctx.Step(`^the step's container is started$`, w.startContainer)
	ctx.Step(`^the container's MCP tools do not include "([^"]*)"$`, func(tool string) error {
		// The container only learns of an MCP tool server through the
		// CLOCHE_MCP_* env vars the runtime injects, and the daemon only
		// serves tools on /mcp.
		for _, a := range w.createArgs {
			if strings.Contains(a, "CLOCHE_MCP") || strings.Contains(a, tool) {
				return fmt.Errorf("docker create arg %q exposes %s", a, tool)
			}
		}
		if err := w.serveDashboard(); err != nil {
			return err
		}
		code, body, err := w.get("POST", "/mcp?run_id=hcr-run")
		if err != nil {
			return err
		}
		if strings.Contains(body, tool) || (code != http.StatusNotFound && code != http.StatusMethodNotAllowed) {
			return fmt.Errorf("/mcp answered %d: %s", code, body)
		}
		return nil
	})
	ctx.Step(`^the dashboard is serving a project with a run$`, w.serveDashboard)
	ctx.Step(`^a client opens the run page and requests the thread routes$`, w.openRunPage)
	ctx.Step(`^the page has no thread panel$`, func() error {
		if strings.Contains(w.page, "thread-panel") || strings.Contains(w.page, "/thread") {
			return fmt.Errorf("page mentions the thread panel")
		}
		return nil
	})
	ctx.Step(`^the thread routes return 404$`, func() error {
		for _, c := range w.threadCode {
			if c != http.StatusNotFound && c != http.StatusMethodNotAllowed {
				return fmt.Errorf("thread route status %d (all: %v)", c, w.threadCode)
			}
		}
		return nil
	})
	ctx.Step(`^a config file with a \[help\] section$`, func() error { return nil })
	ctx.Step(`^the daemon starts$`, w.startDaemonWithHelpSection)
	ctx.Step(`^the daemon is running$`, func() error {
		select {
		case <-w.daemon.exited:
			return fmt.Errorf("cloched exited:\n%s", w.daemon.log.String())
		default:
			return nil
		}
	})
	ctx.Step(`^the log contains a warning that \[help\] is no longer supported$`, func() error {
		if l := w.daemon.log.String(); !strings.Contains(l, "[help] section is no longer supported") {
			return fmt.Errorf("no [help] warning in log:\n%s", l)
		}
		return nil
	})

	// L2: internals and upgrade
	ctx.Step(`^a store with a run parked on a thread$`, func() error { w.threadSeed = true; return nil })
	ctx.Step(`^the run is failed$`, func() error {
		state, _, err := w.threadRunRow()
		if err != nil {
			return err
		}
		if state != string(domain.RunStateFailed) {
			return fmt.Errorf("run state %q, want failed", state)
		}
		return nil
	})
	ctx.Step(`^the failure message says to use an ask step$`, func() error {
		_, msg, err := w.threadRunRow()
		if err != nil {
			return err
		}
		if !strings.Contains(msg, "use an ask step") {
			return fmt.Errorf("failure message %q does not say to use an ask step", msg)
		}
		return nil
	})
	ctx.Step(`^the stored thread rows are unchanged$`, func() error {
		got, err := w.threadRows()
		if err != nil {
			return err
		}
		if got == "" || got != w.threadRowsBefore {
			return fmt.Errorf("thread rows changed:\nbefore: %s\nafter:  %s", w.threadRowsBefore, got)
		}
		return nil
	})
	ctx.Step(`^the thread rows are not offered by any command or page$`, func() error {
		for _, args := range [][]string{{"threads"}, {"threads", "list"}, {"list"}, {"status"}} {
			stdout, stderr, _, err := w.daemon.cli(args...)
			if err != nil {
				return err
			}
			if out := stdout + stderr; strings.Contains(out, hcrThreadName) || strings.Contains(out, hcrThreadTitle) {
				return fmt.Errorf("`cloche %s` offers the stored thread:\n%s", strings.Join(args, " "), out)
			}
			if args[0] == "threads" && !strings.Contains(stdout+stderr, "unknown command") {
				return fmt.Errorf("`cloche threads` is not an unknown command:\n%s%s", stdout, stderr)
			}
		}
		return nil
	})
	ctx.Step(`^the tracked files are searched for the removed help channel$`, func() error {
		w.mentions = nil
		for _, term := range []string{"ask_user", "clo ask", "cloche threads"} {
			out, err := exec.Command("git", "-C", qrRepoRoot(), "grep", "-lIF", term, "--", ".",
				":!features", ":!node_modules", ":!CHANGELOG.md", ":!docs/CHANGELOG-DETAILED.md", ":!docs/plans").CombinedOutput()
			if err != nil {
				if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
					continue // no match
				}
				return fmt.Errorf("git grep %q: %v: %s", term, err, out)
			}
			for _, f := range strings.Fields(string(out)) {
				w.mentions = append(w.mentions, term+" in "+f)
			}
		}
		return nil
	})
	ctx.Step(`^no tracked file other than changelogs and design plans mentions "ask_user", "clo ask" or "cloche threads"$`, func() error {
		if len(w.mentions) > 0 {
			return fmt.Errorf("tracked files still mention the removed help channel: %s", strings.Join(w.mentions, ", "))
		}
		return nil
	})

	// Kept behaviour: daily-budget parking and cloche resume
	ctx.Step(`^a project whose daily budget is exhausted$`, w.parkedRun)
	ctx.Step(`^a help removal run starts$`, w.exhaustBudget)
	ctx.Step(`^the run parks for the daily budget$`, w.waitParked)
	ctx.Step(`^a run parked for the daily budget$`, func() error {
		if err := w.parkedRun(); err != nil {
			return err
		}
		if err := w.exhaustBudget(); err != nil {
			return err
		}
		return w.waitParked()
	})
	ctx.Step(`^the user runs "cloche resume" for that run$`, func() error { return w.resumeParked() })
	ctx.Step(`^the run continues$`, func() error {
		if w.resumedID == "" || w.resumedID == w.runID {
			return fmt.Errorf("resume did not start a continuation (got %q)", w.resumedID)
		}
		if w.oldRun.State != domain.RunStateCancelled {
			return fmt.Errorf("parked run state %s, want cancelled after resume", w.oldRun.State)
		}
		return nil
	})
}
