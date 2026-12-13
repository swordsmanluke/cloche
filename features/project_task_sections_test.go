package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initProjectTaskSectionsScenarios) }

// activeTaskSections is the world of the running scenario, so the Status page
// step shared with the Status features can open the page for it.
var activeTaskSections *taskSectionsWorld

func initProjectTaskSectionsScenarios(ctx *godog.ScenarioContext) {
	w := &taskSectionsWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = taskSectionsWorld{}
		activeTaskSections = w
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		activeTaskSections = nil
		return c, nil
	})
	ctx.Step(`^a daemon with projects "alpha" and "beta" and the System pseudo-project$`, w.setup)
	ctx.Step(`^project "([a-z]+)" has a failed task, a running task and a finished task$`, w.oneOfEach)
	ctx.Step(`^the user opens "([^"]*)"$`, w.open)
	ctx.Step(`^the Needs attention, Running and Recent sections list only alpha's tasks$`, w.onlyAlpha)
	ctx.Step(`^project "alpha" has (\d+) running tasks and (\d+) queued task$`, w.runningAndQueued)
	ctx.Step(`^the Running section lists the 2 running tasks and the queued task$`, w.runningListed)
	ctx.Step(`^the Tasks tab label shows a live count of (\d+)$`, w.tabCount)
}

type taskSectionsWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	root   string
	dirs   map[string]string // slug -> project dir
	snap   web.StatusSnapshot
	items  map[string][]attention.Item // project dir ("" is System) -> attention items
	path   string
	page   string
	nRuns  int
}

func (w *taskSectionsWorld) close() {
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
	if w.root != "" {
		os.RemoveAll(w.root)
	}
}

// StatusRuns and AttentionSnapshot stand in for the daemon's loops.
func (w *taskSectionsWorld) StatusRuns(context.Context) web.StatusSnapshot { return w.snap }
func (w *taskSectionsWorld) AttentionSnapshot(dir string) attention.Snapshot {
	return attention.Snapshot{Items: w.items[dir]}
}

func (w *taskSectionsWorld) setup() error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	if w.root, err = os.MkdirTemp("", "task-sections"); err != nil {
		return err
	}
	w.dirs = map[string]string{}
	w.items = map[string][]attention.Item{}
	w.snap.Slots = 5
	for _, slug := range []string{"alpha", "beta"} {
		dir := filepath.Join(w.root, slug)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		w.dirs[slug] = dir
		// A finished run makes the project known to the daemon.
		if err := w.addFinished(slug, domain.RunStateSucceeded, slug+"-known"); err != nil {
			return err
		}
	}
	return nil
}

func (w *taskSectionsWorld) addFinished(slug string, state domain.RunState, taskID string) error {
	w.nRuns++
	run := domain.NewRun(fmt.Sprintf("run-%s-%d", slug, w.nRuns), "develop")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.State = w.dirs[slug], taskID, "Title of "+taskID, state
	run.StartedAt = time.Now().Add(-time.Duration(w.nRuns+10) * time.Minute)
	run.CompletedAt = run.StartedAt.Add(4 * time.Minute)
	return w.store.CreateRun(context.Background(), run)
}

func (w *taskSectionsWorld) addAttention(slug, taskID, reason string) {
	dir := w.dirs[slug]
	w.items[dir] = append(w.items[dir], attention.Item{Kind: attention.KindRepeatFailure, ProjectDir: dir, TaskID: taskID,
		RunID: "run-" + taskID, Reason: reason, Since: time.Now().Add(-22 * time.Minute),
		Actions: []string{"release", "run-once"}, Key: "repeat-failure:" + taskID})
}

func (w *taskSectionsWorld) addRunning(slug, taskID string) {
	w.snap.Running = append(w.snap.Running, web.StatusRunningRun{RunID: "run-" + taskID, TaskTitle: "Title of " + taskID, TaskID: taskID,
		Project: slug, Workflow: "develop", CurrentStep: "code",
		InStep: 90 * time.Second, Attempt: 1, Tokens: 1200})
}

func (w *taskSectionsWorld) addQueued(slug, taskID string) {
	w.snap.Queued = append(w.snap.Queued, web.StatusQueuedRun{TaskID: taskID, Project: slug, ProjectSlug: slug, Waiting: 3 * time.Minute})
}

func (w *taskSectionsWorld) oneOfEach(slug string) error {
	w.addAttention(slug, slug+"-failed", "3 consecutive failed attempts, task still open in tracker")
	w.addRunning(slug, slug+"-running")
	return w.addFinished(slug, domain.RunStateSucceeded, slug+"-finished")
}

func (w *taskSectionsWorld) runningTask(id string) error { w.addRunning("alpha", id); return nil }

func (w *taskSectionsWorld) runningAndQueued(running, _ int) error {
	for i := 1; i <= running; i++ {
		w.addRunning("alpha", fmt.Sprintf("alpha-run-%d", i))
	}
	w.addQueued("alpha", "alpha-queued")
	return nil
}

func (w *taskSectionsWorld) start() error {
	if w.server != nil {
		return nil
	}
	h, err := web.NewHandler(w.store, w.store, web.WithTaskStore(w.store),
		web.WithStatusRuns(w), web.WithAttentionProvider(w))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	return nil
}

func (w *taskSectionsWorld) get(path string) (string, error) {
	if err := w.start(); err != nil {
		return "", err
	}
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	return string(body), nil
}

func (w *taskSectionsWorld) open(path string) (err error) {
	w.path = path
	w.page, err = w.get(path)
	return err
}

// openStatus is the Status page step shared with the Status features.
func (w *taskSectionsWorld) openStatus() error { return w.open("/") }

var (
	sectionAttnRe   = regexp.MustCompile(`(?s)<section aria-labelledby="attn-title">.*?</section>`)
	sectionRunRe    = regexp.MustCompile(`(?s)<section aria-labelledby="running-title">.*?</section>`)
	sectionRecentRe = regexp.MustCompile(`(?s)<section class="rd-recent".*?</section>`)
	sectionCountRe  = regexp.MustCompile(`id="pp-count-tasks">(\d+)<`)
)

func (w *taskSectionsWorld) section(re *regexp.Regexp, name string) (string, error) {
	if m := re.FindString(w.page); m != "" {
		return m, nil
	}
	return "", fmt.Errorf("%s has no %s section", w.path, name)
}

func (w *taskSectionsWorld) sections() (attn, run, recent string, err error) {
	if attn, err = w.section(sectionAttnRe, "Needs attention"); err != nil {
		return
	}
	if run, err = w.section(sectionRunRe, "Running"); err != nil {
		return
	}
	recent, err = w.section(sectionRecentRe, "Recent")
	return
}

// recentRuns reads the rows the Recent section loads for the page's scope.
func (w *taskSectionsWorld) recentRuns(project string) ([]map[string]any, error) {
	path := "/api/recent-runs?limit=50"
	if project != "" {
		path += "&project=" + project
	}
	body, err := w.get(path)
	if err != nil {
		return nil, err
	}
	var resp struct{ Runs []map[string]any }
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		return nil, err
	}
	return resp.Runs, nil
}

func (w *taskSectionsWorld) onlyAlpha() error {
	attn, run, recent, err := w.sections()
	if err != nil {
		return err
	}
	for name, s := range map[string]string{"Needs attention": attn, "Running": run} {
		if !strings.Contains(s, "alpha-") || strings.Contains(s, "beta-") {
			return fmt.Errorf("%s section is not just alpha's tasks:\n%s", name, s)
		}
	}
	if !strings.Contains(attn, "alpha-failed") || !strings.Contains(run, "alpha-running") {
		return fmt.Errorf("alpha's failed and running tasks are not listed")
	}
	if !strings.Contains(recent, `data-recent-project="alpha"`) {
		return fmt.Errorf("the Recent section is not scoped to alpha")
	}
	runs, err := w.recentRuns("alpha")
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		return fmt.Errorf("alpha has finished tasks but Recent lists none")
	}
	for _, r := range runs {
		if r["projectSlug"] != "alpha" {
			return fmt.Errorf("Recent lists another project's task: %v", r)
		}
	}
	return nil
}

func (w *taskSectionsWorld) runningListed() error {
	run, err := w.section(sectionRunRe, "Running")
	if err != nil {
		return err
	}
	if n := strings.Count(run, `<div class="row status-row">`); n != 2 {
		return fmt.Errorf("Running lists %d running tasks, want 2", n)
	}
	if !strings.Contains(run, "alpha-queued") || strings.Count(run, `<div class="row status-queued">`) != 1 {
		return fmt.Errorf("Running does not list the queued task:\n%s", run)
	}
	if !strings.Contains(run, `>3 tasks<`) {
		return fmt.Errorf("Running heading does not count 3 tasks")
	}
	return nil
}

func (w *taskSectionsWorld) tabCount(want int) error {
	m := sectionCountRe.FindStringSubmatch(w.page)
	if m == nil {
		return fmt.Errorf("%s has no Tasks tab count", w.path)
	}
	if got, _ := strconv.Atoi(m[1]); got != want {
		return fmt.Errorf("Tasks tab count is %d, want %d", got, want)
	}
	return nil
}
