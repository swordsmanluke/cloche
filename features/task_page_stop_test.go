package features_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initTaskPageStopScenarios) }

// stopRuntime is a container runtime that records what the daemon does to it,
// in order, and plays the workflow's failure path: when a container is
// stopped, the step fails and the failure path reads the attempt at once.
type stopRuntime struct {
	w *stopWorld
}

func (r *stopRuntime) Start(context.Context, ports.ContainerConfig) (string, error) { return "", nil }
func (r *stopRuntime) Stop(_ context.Context, id string) error {
	return r.w.onContainerStop(id)
}
func (r *stopRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("unsupported")
}
func (r *stopRuntime) Wait(context.Context, string) (int, error)              { return 0, nil }
func (r *stopRuntime) CopyFrom(context.Context, string, string, string) error { return nil }
func (r *stopRuntime) Logs(context.Context, string) (string, error)           { return "", nil }
func (r *stopRuntime) Remove(context.Context, string) error                   { return nil }
func (r *stopRuntime) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (r *stopRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("unsupported")
}

type stopRun struct {
	task, attempt, run, container string
	ctx                           context.Context
	cancel                        context.CancelFunc
	// observed at the moment the container was stopped
	stopped            bool
	runAtStop          domain.RunState
	attemptAtStop      domain.AttemptResult
	ctxCancelledAtStop bool
	containerGone      bool
}

type stopWorld struct {
	store *sqlite.Store
	srv   *adaptgrpc.ClocheServer
	web   *httptest.Server
	dir   string
	slug  string
	runs  []*stopRun
	mu    sync.Mutex
	n     int
}

// StatusRuns serves the Tasks table (the Running section) from live runs.
func (w *stopWorld) StatusRuns(ctx context.Context) web.StatusSnapshot {
	snap := web.StatusSnapshot{Slots: 5}
	for _, r := range w.runs {
		run, err := w.store.GetRun(ctx, r.run)
		if err == nil && run.State == domain.RunStateRunning {
			snap.Running = append(snap.Running, web.StatusRunningRun{RunID: r.run, TaskID: r.task, TaskTitle: "Title of " + r.task,
				Project: w.slug, Workflow: "develop", CurrentStep: "code", Attempt: 1})
		}
	}
	return snap
}

func (w *stopWorld) onContainerStop(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range w.runs {
		if r.container != id {
			continue
		}
		r.stopped = true
		run, _ := w.store.GetRun(context.Background(), r.run)
		if run != nil {
			r.runAtStop = run.State
		}
		if a, err := w.store.GetAttempt(context.Background(), r.attempt); err == nil {
			r.attemptAtStop = a.Result
		}
		r.ctxCancelledAtStop = r.ctx.Err() != nil
		if r.containerGone {
			return errors.New("no such container " + id)
		}
	}
	return nil
}

func (w *stopWorld) setup() error {
	if w.store != nil {
		return nil
	}
	var err error
	if w.store, err = sqlite.NewStore(":memory:"); err != nil {
		return err
	}
	if w.dir, err = os.MkdirTemp("", "task-stop-"); err != nil {
		return err
	}
	w.slug = "wrapped_cloche"
	w.dir = filepath.Join(w.dir, w.slug)
	if err := os.MkdirAll(w.dir, 0o755); err != nil {
		return err
	}
	w.srv = adaptgrpc.NewClocheServerWithCaptures(w.store, w.store, &stopRuntime{w}, "")
	h, err := web.NewHandler(w.store, w.store, web.WithTaskStore(w.store), web.WithStatusRuns(w),
		web.WithStopRunFunc(func(ctx context.Context, taskID string) error {
			_, err := w.srv.StopRun(ctx, &pb.StopRunRequest{TaskId: taskID})
			return err
		}))
	if err != nil {
		return err
	}
	w.web = httptest.NewServer(h)
	return nil
}

func (w *stopWorld) close() {
	if w.web != nil {
		w.web.Close()
	}
	if w.store != nil {
		_ = w.store.Close()
	}
	if w.dir != "" {
		_ = os.RemoveAll(filepath.Dir(w.dir))
	}
	*w = stopWorld{}
}

func (w *stopWorld) addRun(task, attempt string) (*stopRun, error) {
	if err := w.setup(); err != nil {
		return nil, err
	}
	w.n++
	ctx := context.Background()
	at := &domain.Attempt{ID: attempt, TaskID: task, StartedAt: time.Now().Add(-5 * time.Minute), Result: domain.AttemptResultRunning}
	if err := w.store.SaveAttempt(ctx, at); err != nil {
		return nil, err
	}
	run := domain.NewRun(fmt.Sprintf("%s-run-%d", attempt, w.n), "develop")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.AttemptID = w.dir, task, "Title of "+task, attempt
	run.Start()
	run.StartedAt = time.Now().Add(-5 * time.Minute)
	if err := w.store.CreateRun(ctx, run); err != nil {
		return nil, err
	}
	r := &stopRun{task: task, attempt: attempt, run: run.ID, container: "ctr-" + run.ID}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	w.srv.TrackContainerRun(run.ID, r.container, r.cancel)
	w.mu.Lock()
	w.runs = append(w.runs, r)
	w.mu.Unlock()
	return r, nil
}

func (w *stopWorld) get(path string) (string, error) {
	resp, err := http.Get(w.web.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	return string(b), nil
}

var stopBtnRe = regexp.MustCompile(`<button[^>]*data-action="stop"[^>]*>`)
var stopURLRe = regexp.MustCompile(`data-stop-url="([^"]*)"`)

// taskPageStopURL reads the Stop button's endpoint from the rendered Task page.
func (w *stopWorld) taskPageStopURL(task string) (string, error) {
	page, err := w.get("/" + w.slug + "/tasks/" + task)
	if err != nil {
		return "", err
	}
	btn := stopBtnRe.FindString(page)
	if btn == "" {
		return "", fmt.Errorf("Task page of %s has no Stop button", task)
	}
	m := stopURLRe.FindStringSubmatch(btn)
	if m == nil {
		return "", fmt.Errorf("Stop button has no endpoint: %s", btn)
	}
	return m[1], nil
}

// post does what task-page.js and status.js do: POST to the button's endpoint.
func (w *stopWorld) post(url string) error {
	resp, err := http.Post(w.web.URL+url, "application/json", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("POST %s: status %d: %s", url, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (w *stopWorld) pressStop(task string) error {
	url, err := w.taskPageStopURL(task)
	if err != nil {
		return err
	}
	return w.post(url)
}

func (w *stopWorld) pressTableCancel(task string) error {
	page, err := w.get("/")
	if err != nil {
		return err
	}
	re := regexp.MustCompile(`data-cancel-target="` + regexp.QuoteMeta(task) + `"[^>]*data-stop-url="([^"]*)"`)
	m := re.FindStringSubmatch(page)
	if m == nil {
		return fmt.Errorf("Tasks table has no Cancel button for %s", task)
	}
	return w.post(m[1])
}

func (w *stopWorld) attemptResult(id string) (domain.AttemptResult, error) {
	a, err := w.store.GetAttempt(context.Background(), id)
	if err != nil {
		return "", err
	}
	return a.Result, nil
}

func (w *stopWorld) stopRunReq(task string) error {
	_, err := w.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: task})
	return err
}

func initTaskPageStopScenarios(ctx *godog.ScenarioContext) {
	w := &stopWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})
	var stopErr error
	var tasks []string

	ctx.Step(`^task "([^"]*)" has a running attempt "([^"]*)"$`, func(task, attempt string) error {
		stopErr = nil
		_, err := w.addRun(task, attempt)
		return err
	})
	ctx.Step(`^the user opens the Task page for "([^"]*)" and presses Stop$`, func(task string) error {
		stopErr = w.pressStop(task)
		return nil
	})
	ctx.Step(`^no error is shown on the page$`, func() error {
		// The page shows an error when the Stop request fails (task-page.js).
		return stopErr
	})
	ctx.Step(`^attempt "([^"]*)" is cancelled$`, func(id string) error {
		res, err := w.attemptResult(id)
		if err != nil {
			return err
		}
		if res != domain.AttemptResultCancelled {
			return fmt.Errorf("attempt %s is %s, want cancelled", id, res)
		}
		return nil
	})
	ctx.Step(`^the attempt's container is stopped$`, func() error {
		for _, r := range w.runs {
			if !r.stopped {
				return fmt.Errorf("container %s was not stopped", r.container)
			}
		}
		return nil
	})
	ctx.Step(`^attempt "([^"]*)" still has the final status cancelled once the container has stopped$`, func(id string) error {
		time.Sleep(100 * time.Millisecond)
		res, err := w.attemptResult(id)
		if err != nil {
			return err
		}
		if res != domain.AttemptResultCancelled {
			return fmt.Errorf("attempt %s ended as %s, want cancelled", id, res)
		}
		return nil
	})
	ctx.Step(`^two tasks each have a running attempt$`, func() error {
		tasks = []string{"task-a", "task-b"}
		for i, t := range tasks {
			if _, err := w.addRun(t, fmt.Sprintf("att%d", i)); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the user presses Stop on the Task page of one and Cancel in the Tasks table for the other$`, func() error {
		if err := w.pressStop(tasks[0]); err != nil {
			return err
		}
		return w.pressTableCancel(tasks[1])
	})
	ctx.Step(`^both attempts end up cancelled$`, func() error {
		for i := range tasks {
			res, err := w.attemptResult(fmt.Sprintf("att%d", i))
			if err != nil {
				return err
			}
			if res != domain.AttemptResultCancelled {
				return fmt.Errorf("attempt att%d is %s", i, res)
			}
		}
		return nil
	})
	ctx.Step(`^both tasks show the same status$`, func() error {
		var pills []string
		for _, t := range tasks {
			page, err := w.get("/" + w.slug + "/tasks/" + t)
			if err != nil {
				return err
			}
			m := regexp.MustCompile(`<div class="task-banner" role="status"><span class="pill [^"]*">([^<]*)</span>`).FindStringSubmatch(page)
			if m == nil {
				return fmt.Errorf("no status banner on Task page of %s", t)
			}
			pills = append(pills, m[1])
		}
		if pills[0] != pills[1] {
			return fmt.Errorf("task statuses differ: %q vs %q", pills[0], pills[1])
		}
		return nil
	})
	ctx.Step(`^the Task page of a task with a running attempt is rendered$`, func() error {
		_, err := w.addRun("task-a", "att0")
		tasks = []string{"task-a"}
		return err
	})
	ctx.Step(`^its Stop button targets the same stop endpoint as the Tasks table Cancel button for that attempt$`, func() error {
		pageURL, err := w.taskPageStopURL(tasks[0])
		if err != nil {
			return err
		}
		status, err := w.get("/")
		if err != nil {
			return err
		}
		m := regexp.MustCompile(`data-cancel-target="task-a"[^>]*data-stop-url="([^"]*)"`).FindStringSubmatch(status)
		if m == nil {
			return errors.New("Tasks table has no Cancel button for task-a")
		}
		if m[1] != pageURL {
			return fmt.Errorf("Stop targets %q, Cancel targets %q", pageURL, m[1])
		}
		return nil
	})
	ctx.Step(`^a run with an attempt is running in a container$`, func() error {
		_, err := w.addRun("task-a", "att0")
		tasks = []string{"task-a"}
		return err
	})
	ctx.Step(`^a run with an attempt whose container no longer exists$`, func() error {
		r, err := w.addRun("task-a", "att0")
		if err != nil {
			return err
		}
		r.containerGone = true
		tasks = []string{"task-a"}
		return nil
	})
	ctx.Step(`^the daemon handles a StopRun request for it$`, func() error {
		return w.stopRunReq(tasks[0])
	})
	ctx.Step(`^the daemon handles a StopRun request and the stopped container fails the workflow step$`, func() error {
		// The runtime's Stop plays the failed step: it reads the attempt at once.
		return w.stopRunReq(tasks[0])
	})
	ctx.Step(`^the run and the attempt are recorded as cancelled before the container is stopped$`, func() error {
		r := w.runs[0]
		if !r.stopped {
			return errors.New("container was never stopped")
		}
		if r.runAtStop != domain.RunStateCancelled || r.attemptAtStop != domain.AttemptResultCancelled {
			return fmt.Errorf("when the container stopped, run was %s and attempt %s", r.runAtStop, r.attemptAtStop)
		}
		return nil
	})
	ctx.Step(`^the container is stopped and the run's context is cancelled afterwards$`, func() error {
		r := w.runs[0]
		if !r.stopped {
			return errors.New("container was not stopped")
		}
		if r.ctx.Err() == nil {
			return errors.New("run's context was not cancelled")
		}
		if r.ctxCancelledAtStop {
			return errors.New("run's context was cancelled before the container was stopped")
		}
		return nil
	})
	ctx.Step(`^the failure path observes the attempt as already cancelled with no waiting$`, func() error {
		r := w.runs[0]
		if !r.stopped {
			return errors.New("the container step was never stopped")
		}
		if r.attemptAtStop != domain.AttemptResultCancelled {
			return fmt.Errorf("failure path saw attempt %q", r.attemptAtStop)
		}
		return nil
	})
	ctx.Step(`^the run and the attempt are recorded as cancelled$`, func() error {
		r := w.runs[0]
		run, err := w.store.GetRun(context.Background(), r.run)
		if err != nil {
			return err
		}
		res, err := w.attemptResult(r.attempt)
		if err != nil {
			return err
		}
		if run.State != domain.RunStateCancelled || res != domain.AttemptResultCancelled {
			return fmt.Errorf("run %s, attempt %s", run.State, res)
		}
		return nil
	})
	ctx.Step(`^docs/web-dashboard\.md describes the Task page Stop button and what it does$`, func() error {
		b, err := os.ReadFile("../docs/web-dashboard.md")
		if err != nil {
			return err
		}
		doc := string(b)
		for _, want := range []string{"**Stop**", "/api/runs/{id}/stop", "cancelled"} {
			if !strings.Contains(doc, want) {
				return fmt.Errorf("docs/web-dashboard.md does not mention %s", want)
			}
		}
		return nil
	})
}
