package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initTasksTableElapsedScenarios) }

// activeTasksTableElapsed is the running scenario's world, so the shared Status page step can open the page for it.
var activeTasksTableElapsed *elapsedWorld

// elapsedDoc is the docs/web-dashboard.md text read by the shared "the tracked file" step.
var elapsedDoc string

const elapsedWorkflow = `workflow develop {
  step s1 { run = "true"
    results = [success, fail] }
  step s2 { run = "true"
    results = [success, fail] }
  s1:success -> s2
  s1:fail -> abort
  s2:success -> done
  s2:fail -> abort
}
`

// occupancy stands in for the daemon's in-memory loop state.
type elapsedOccupancy struct {
	dir string
	occ web.LoopOccupancy
}

func (o *elapsedOccupancy) LoopOccupancySnapshot(dir string) (web.LoopOccupancy, bool) {
	return o.occ, dir == o.dir
}
func (o *elapsedOccupancy) AllLoopOccupancy() []web.ProjectOccupancy {
	return []web.ProjectOccupancy{{ProjectDir: o.dir}}
}

type elapsedWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	root   string
	dir    string
	slug   string
	occ    elapsedOccupancy
	page   string
	runID  string
}

func (w *elapsedWorld) close() {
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

func (w *elapsedWorld) setup() error {
	if w.store != nil {
		return nil
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	if w.root, err = os.MkdirTemp("", "tasks-elapsed"); err != nil {
		return err
	}
	w.slug = "elapsedproj"
	w.dir = filepath.Join(w.root, w.slug)
	if err := os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.dir, ".cloche", "develop.cloche"), []byte(elapsedWorkflow), 0o644); err != nil {
		return err
	}
	w.occ = elapsedOccupancy{dir: w.dir, occ: web.LoopOccupancy{MaxConcurrency: 4}}
	// A finished run makes the project known to the dashboard, as in a real daemon.
	old := domain.NewRun("run-old", "develop")
	old.ProjectDir, old.State = w.dir, domain.RunStateSucceeded
	old.StartedAt = time.Now().Add(-3 * time.Hour)
	old.CompletedAt = old.StartedAt.Add(time.Minute)
	return w.store.CreateRun(context.Background(), old)
}

// running records a running run (attempt number attempt) started runAgo ago,
// whose current step began stepAgo ago (0: no step capture yet).
func (w *elapsedWorld) running(attempt int, runAgo, stepAgo time.Duration, firstAgo time.Duration) error {
	if err := w.setup(); err != nil {
		return err
	}
	ctx := context.Background()
	now := time.Now()
	task := &domain.Task{ID: "t-1", Title: "Elapsed task", Source: domain.TaskSourceExternal, ProjectDir: w.dir, CreatedAt: now.Add(-2 * time.Hour)}
	if err := w.store.SaveTask(ctx, task); err != nil {
		return err
	}
	var attID string
	for i := 1; i <= attempt; i++ {
		attID = fmt.Sprintf("t-1-att%d", i)
		start := now.Add(-runAgo)
		if i < attempt {
			start = now.Add(-firstAgo)
		}
		if err := w.store.SaveAttempt(ctx, &domain.Attempt{ID: attID, TaskID: "t-1", StartedAt: start, Result: domain.AttemptResultRunning}); err != nil {
			return err
		}
	}
	w.runID = "run-t-1"
	r := domain.NewRun(w.runID, "develop")
	r.ProjectDir, r.TaskID, r.AttemptID, r.State, r.StartedAt = w.dir, "t-1", attID, domain.RunStateRunning, now.Add(-runAgo)
	r.ActiveSteps = []string{"s2"}
	if err := w.store.CreateRun(ctx, r); err != nil {
		return err
	}
	if stepAgo > 0 {
		if err := w.store.SaveCapture(ctx, w.runID, &domain.StepExecution{StepName: "s2", StartedAt: now.Add(-stepAgo)}); err != nil {
			return err
		}
	}
	w.occ.occ.Slots = append(w.occ.occ.Slots, web.OccupancySlot{RunID: w.runID, TaskID: "t-1", CurrentStep: "s2"})
	return nil
}

func (w *elapsedWorld) get(path string) error {
	if w.server == nil {
		h, err := web.NewHandler(w.store, w.store, web.WithTaskStore(w.store), web.WithOccupancyProvider(&w.occ))
		if err != nil {
			return err
		}
		w.server = httptest.NewServer(h)
	}
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	w.page = string(b)
	return nil
}

var (
	elapsedHeadRe = regexp.MustCompile(`(?s)<div class="row status-row status-head".*?</div>`)
	elapsedSpanRe = regexp.MustCompile(`<span[^>]*>([^<]*)</span>`)
	elapsedRowRe  = regexp.MustCompile(`(?s)<div class="row status-row">.*?\n                </div>`)
)

func (w *elapsedWorld) headers() ([]string, error) {
	m := elapsedHeadRe.FindString(w.page)
	if m == "" {
		return nil, fmt.Errorf("the page has no Running table header row")
	}
	var out []string
	for _, s := range elapsedSpanRe.FindAllStringSubmatch(m, -1) {
		out = append(out, s[1])
	}
	return out, nil
}

// cell returns the text of the named column in the first Running row.
func (w *elapsedWorld) cell(name string) (string, error) {
	hs, err := w.headers()
	if err != nil {
		return "", err
	}
	row := elapsedRowRe.FindString(w.page)
	if row == "" {
		return "", fmt.Errorf("no Running row on the page")
	}
	// Top-level cells of the grid row: split on the row's direct children.
	var cells []string
	depth, start := 0, -1
	body := row[strings.Index(row, ">")+1:]
	for i := 0; i < len(body); i++ {
		switch {
		case strings.HasPrefix(body[i:], "<span"):
			if depth == 0 {
				start = i
			}
			depth++
		case strings.HasPrefix(body[i:], "</span>"):
			depth--
			if depth == 0 {
				cells = append(cells, body[start:i+7])
			}
		}
	}
	for i, h := range hs {
		if h == name && i < len(cells) {
			return strings.TrimSpace(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(cells[i], " ")), nil
		}
	}
	return "", fmt.Errorf("no %q cell in %v", name, cells)
}

func (w *elapsedWorld) cellIs(name, want string) error {
	got, err := w.cell(name)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s cell is %q, want %q", name, got, want)
	}
	return nil
}

// trackedWebFiles are the tracked templates, stylesheets, scripts and non-test handlers.
func trackedWebFiles() (map[string]string, error) {
	out, err := exec.Command("git", "-C", "..", "ls-files", "internal/adapters/web").Output()
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, f := range strings.Fields(string(out)) {
		if strings.Contains(f, "node_modules") || strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join("..", f))
		if err != nil {
			return nil, err
		}
		files[f] = string(b)
	}
	return files, nil
}

func initTasksTableElapsedScenarios(ctx *godog.ScenarioContext) {
	w := &elapsedWorld{}
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		w.close()
		*w = elapsedWorld{}
		// Hooks run for every feature; only this feature's scenarios own the shared steps.
		if strings.HasSuffix(sc.Uri, "tasks_table_elapsed.feature") || strings.HasSuffix(sc.Uri, "elapsed_attempt_start.feature") {
			activeTasksTableElapsed = w
		}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		activeTasksTableElapsed = nil
		return c, nil
	})
	// "the user opens the project Tasks tab" and "the tracked file ..." are shared; see queuedTitlesWorld.open and trackedFile.
	// "the user opens the Status page" is shared; see stripWorld.openStatusPage.

}
