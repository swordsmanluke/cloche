package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// activeAllRunning is this feature's world; stripWorld.openStatusPage defers to it.
var activeAllRunning *sarWorld

// sarOccupancy is the daemon's loop occupancy: one project, whose loop is
// either active (ok) or stopped.
type sarOccupancy struct {
	dir  string
	occ  web.LoopOccupancy
	loop bool
}

func (o *sarOccupancy) LoopOccupancySnapshot(dir string) (web.LoopOccupancy, bool) {
	if dir != o.dir || !o.loop {
		return web.LoopOccupancy{}, false
	}
	return o.occ, true
}

func (o *sarOccupancy) AllLoopOccupancy() []web.ProjectOccupancy {
	return []web.ProjectOccupancy{{ProjectDir: o.dir}}
}

// sarWorld runs the real handler over a real store, reading live daemon state.
type sarWorld struct {
	dluWorld // the jsdom driver and page helpers
	occ      *sarOccupancy
	body     string
}

func (w *sarWorld) boot(slots int) error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store, w.slug = store, "demo"
	if w.root, err = os.MkdirTemp("", "sar"); err != nil {
		return err
	}
	w.dir = filepath.Join(w.root, w.slug)
	if err := os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755); err != nil {
		return err
	}
	// A finished run makes the project known to the store.
	if err := w.finishedRun("baseline", domain.RunStateSucceeded); err != nil {
		return err
	}
	w.occ = &sarOccupancy{dir: w.dir, loop: true, occ: web.LoopOccupancy{MaxConcurrency: slots}}
	h, err := web.NewHandler(store, store, web.WithTaskStore(store), web.WithOccupancyProvider(w.occ),
		web.WithLoopStatusFunc(func(string) bool { return w.occ.loop }), web.WithTasksLoadBudget(2*time.Second))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	return nil
}

// runningRun stores a run in state running; dir "" is a run with no project.
func (w *sarWorld) runningRun(id, taskID, dir string, state domain.RunState) error {
	ctx := context.Background()
	run := domain.NewRun(id, "dev")
	run.ProjectDir, run.TaskID, run.State = dir, taskID, state
	run.StartedAt = time.Now().Add(-3 * time.Minute)
	if taskID != "" {
		att := &domain.Attempt{ID: id + "-att", TaskID: taskID, StartedAt: run.StartedAt, Result: domain.AttemptResultRunning}
		task := &domain.Task{ID: taskID, Title: "Title of " + taskID, Source: domain.TaskSourceExternal, ProjectDir: dir, CreatedAt: run.StartedAt}
		if err := w.store.SaveTask(ctx, task); err != nil {
			return err
		}
		if err := w.store.SaveAttempt(ctx, att); err != nil {
			return err
		}
		run.AttemptID = att.ID
	}
	if state == domain.RunStateRunning {
		run.ActiveSteps = []string{"implement"}
	} else {
		run.CompletedAt = time.Now()
	}
	return w.store.CreateRun(ctx, run)
}

func (w *sarWorld) inSlot(id, taskID string) error {
	if err := w.runningRun(id, taskID, w.dir, domain.RunStateRunning); err != nil {
		return err
	}
	w.occ.occ.Slots = append(w.occ.occ.Slots, web.OccupancySlot{Index: len(w.occ.occ.Slots), RunID: id, TaskID: taskID, CurrentStep: "implement"})
	return nil
}

var (
	sarRunningSection = regexp.MustCompile(`(?s)aria-labelledby="running-title".*?</section>`)
	sarRowStart       = regexp.MustCompile(`<div class="row status-row">`)
	sarTags           = regexp.MustCompile(`<[^>]*>`)
)

func (w *sarWorld) fetch() error {
	resp, err := http.Get(w.server.URL + "/")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("GET /: status %d", resp.StatusCode)
	}
	w.body = string(b)
	return nil
}

// rows is the HTML of each data row of the Running table.
func (w *sarWorld) rows() []string {
	sec := sarRunningSection.FindString(w.body)
	locs := sarRowStart.FindAllStringIndex(sec, -1)
	var out []string
	for i, l := range locs {
		end := len(sec)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		out = append(out, sec[l[0]:end])
	}
	return out
}

func (w *sarWorld) rowFor(s string) (string, error) {
	for _, r := range w.rows() {
		if strings.Contains(r, s) {
			return r, nil
		}
	}
	return "", fmt.Errorf("the Running table has no row for %q; rows: %d", s, len(w.rows()))
}

func (w *sarWorld) text(html string) string {
	return strings.Join(strings.Fields(sarTags.ReplaceAllString(html, " ")), " ")
}

// ---- steps ----

func (w *sarWorld) loopNoSlot() error { return w.boot(4) }

func (w *sarWorld) startedByHand(workflow, _ string, task string) error {
	// "cloche run <workflow> --issue" makes a running run that no slot holds.
	return w.runningRun("hand-"+task, task, w.dir, domain.RunStateRunning)
}

func (w *sarWorld) openStatus() error { return w.fetch() }

func (w *sarWorld) rowForTask(task string) error {
	_, err := w.rowFor(">" + task + " ·")
	return err
}

func (w *sarWorld) sameColumns() error {
	row, err := w.rowFor("wrapped_cloche-8yc3")
	if err != nil {
		return err
	}
	for _, want := range []string{`class="status-title"`, `<span>dev</span>`, `<span class="mono">implement</span>`, `class="pill`, `class="num"`, `data-stop-url="/api/runs/hand-wrapped_cloche-8yc3/stop"`, `class="proj-link" href="/demo"`} {
		if !strings.Contains(row, want) {
			return fmt.Errorf("the row lacks %s:\n%s", want, row)
		}
	}
	if n := strings.Count(row, `<span class="mono">`); n < 3 { // step, in step, elapsed
		return fmt.Errorf("the row has %d mono cells, want the step, in-step and elapsed columns too:\n%s", n, row)
	}
	return nil
}

func (w *sarWorld) slotRun(task string) error {
	if err := w.boot(4); err != nil {
		return err
	}
	return w.inSlot("slot-"+task, task)
}

func (w *sarWorld) loopStopped() error { w.occ.loop = false; return nil }

func (w *sarWorld) pageDoesNotSay(s string) error {
	if strings.Contains(w.text(w.body), s) {
		return fmt.Errorf("the Status page says %q", s)
	}
	return nil
}

func (w *sarWorld) noProjectRun(name string) error {
	if err := w.boot(4); err != nil {
		return err
	}
	return w.runningRun(name, "", "", domain.RunStateRunning)
}

func (w *sarWorld) rowForName(name string) error {
	_, err := w.rowFor(name)
	return err
}

func (w *sarWorld) rowNoProjectLink() error {
	row, err := w.rowFor("user-k9ao")
	if err != nil {
		return err
	}
	if strings.Contains(row, "proj-link") || strings.Contains(row, `href="//`) {
		return fmt.Errorf("the row has a project link:\n%s", row)
	}
	return nil
}

func (w *sarWorld) twentySlots() error {
	if err := w.boot(20); err != nil {
		return err
	}
	return w.inSlot("slot-a", "task-a")
}

func (w *sarWorld) twoOutside() error {
	for _, id := range []string{"b", "c"} {
		if err := w.runningRun("out-"+id, "task-"+id, w.dir, domain.RunStateRunning); err != nil {
			return err
		}
	}
	return nil
}

func (w *sarWorld) rowCount(n int) error {
	if got := len(w.rows()); got != n {
		return fmt.Errorf("the Running table has %d rows, want %d", got, n)
	}
	return nil
}

func (w *sarWorld) threeRows() error { return w.rowCount(3) }

func (w *sarWorld) pageReports(s string) error {
	if !strings.Contains(w.text(w.body), s) {
		return fmt.Errorf("the Status page does not say %q; heading: %s", s, w.text(sarRunningSection.FindString(w.body)[:200]))
	}
	return nil
}

func (w *sarWorld) finishedAndCancelled() error {
	if err := w.boot(4); err != nil {
		return err
	}
	if err := w.runningRun("old-ok", "task-ok", w.dir, domain.RunStateSucceeded); err != nil {
		return err
	}
	return w.runningRun("old-cancel", "task-cancel", w.dir, domain.RunStateCancelled)
}

func (w *sarWorld) oneOutside() error {
	return w.runningRun("out-live", "task-live", w.dir, domain.RunStateRunning)
}

func (w *sarWorld) onlyTheOne() error {
	if err := w.rowCount(1); err != nil {
		return err
	}
	_, err := w.rowFor("task-live ·")
	return err
}

func (w *sarWorld) pageOpenEmpty() error {
	if err := w.boot(4); err != nil {
		return err
	}
	if err := w.openPage("/"); err != nil {
		return err
	}
	if len(w.state.Running) != 0 {
		return fmt.Errorf("the page already shows %d running rows", len(w.state.Running))
	}
	return nil
}

func (w *sarWorld) runStartsOutside() error {
	if err := w.runningRun("out-live", "task-live", w.dir, domain.RunStateRunning); err != nil {
		return err
	}
	return w.wait(pollWait)
}

func (w *sarWorld) liveRowShown() error {
	if r := w.findRunning("task-live"); r == nil {
		return fmt.Errorf("the Running table has no row for task-live: %+v", w.state.Running)
	}
	return w.notReloaded()
}
