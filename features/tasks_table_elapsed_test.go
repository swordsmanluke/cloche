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

func (w *elapsedWorld) noHeader(name string) error {
	hs, err := w.headers()
	if err != nil {
		return err
	}
	for _, h := range hs {
		if h == name {
			return fmt.Errorf("Running table still has a %q header: %v", name, hs)
		}
	}
	return nil
}

func (w *elapsedWorld) elapsedAfterInStep(before string) error {
	hs, err := w.headers()
	if err != nil {
		return err
	}
	for i, h := range hs {
		if h == "Elapsed" {
			if i == 0 || hs[i-1] != "In step" {
				return fmt.Errorf("Elapsed is not directly after In step: %v", hs)
			}
			if before != "" && (i+1 >= len(hs) || hs[i+1] != before) {
				return fmt.Errorf("Elapsed is not directly before %s: %v", before, hs)
			}
			return nil
		}
	}
	return fmt.Errorf("no Elapsed header: %v", hs)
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

func (w *elapsedWorld) noBar() error {
	for _, bad := range []string{`class="segs"`, `class="seg `, "status-progress"} {
		if strings.Contains(w.page, bad) {
			return fmt.Errorf("page still has the progress bar (%s)", bad)
		}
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
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = elapsedWorld{}
		activeTasksTableElapsed = w
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		activeTasksTableElapsed = nil
		return c, nil
	})
	ctx.Step(`^a project with a task running its second step of twelve$`, func() error { return w.running(1, 5*time.Minute, time.Minute, 0) })
	ctx.Step(`^a project with a task running its fifth step of twelve$`, func() error { return w.running(1, 5*time.Minute, time.Minute, 0) })
	ctx.Step(`^the user opens the project Tasks tab$`, func() error { return w.get("/" + w.slug) })
	// "the user opens the Status page" is shared; see stripWorld.openStatusPage.
	ctx.Step(`^the Running table has no "Progress" header$`, func() error { return w.noHeader("Progress") })
	ctx.Step(`^the page has no "Progress" column header$`, func() error { return w.noHeader("Progress") })
	ctx.Step(`^the Running table header "Elapsed" comes directly after "In step" and before "Attempt"$`, func() error { return w.elapsedAfterInStep("Attempt") })
	ctx.Step(`^the Running table has an "Elapsed" column after "In step"$`, func() error { return w.elapsedAfterInStep("") })
	ctx.Step(`^a project with a task whose current attempt started 3 minutes and 5 seconds ago$`, func() error {
		return w.setup()
	})
	ctx.Step(`^the task's current step started 20 seconds ago$`, func() error {
		return w.running(1, 3*time.Minute+5*time.Second, 20*time.Second, 0)
	})
	ctx.Step(`^the task's Elapsed cell shows about 3 minutes$`, func() error { return w.cellIs("Elapsed", "3m") })
	ctx.Step(`^the task's "In step" cell shows about 20 seconds$`, func() error { return w.cellIs("In step", "20s") })
	ctx.Step(`^the page has no segmented progress bar$`, w.noBar)
	ctx.Step(`^the page does not show "Step 5 of 12"$`, func() error {
		if strings.Contains(w.page, "Step 5 of 12") || regexp.MustCompile(`Step \d+ of \d+`).MatchString(w.page) {
			return fmt.Errorf("page still shows a step count")
		}
		return nil
	})
	ctx.Step(`^the task's "Current step" cell still names the step in progress$`, func() error { return w.cellIs("Current step", "s2") })
	ctx.Step(`^a project with a task on its second attempt that began 10 seconds ago$`, func() error { return w.setup() })
	ctx.Step(`^the task's first attempt began 1 hour ago$`, func() error {
		return w.running(2, 10*time.Second, 0, time.Hour)
	})
	ctx.Step(`^the task's Elapsed cell shows about 10 seconds$`, func() error { return w.cellIs("Elapsed", "10s") })
	ctx.Step(`^a project with a queued task and nothing running$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		w.occ.occ.Queued = []web.QueuedItem{{TaskID: "t-queued", Reason: "capacity", Since: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}}
		return nil
	})
	ctx.Step(`^the queued task is listed$`, func() error {
		if !strings.Contains(w.page, "t-queued") || !strings.Contains(w.page, "Queued 1") {
			return fmt.Errorf("queued task not listed")
		}
		return nil
	})
	ctx.Step(`^the page shows no Running table headers$`, func() error {
		if strings.Contains(w.page, "status-head") {
			return fmt.Errorf("page has a Running table header row")
		}
		return nil
	})

	var files map[string]string
	ctx.Step(`^the repository's tracked web adapter files$`, func() (err error) { files, err = trackedWebFiles(); return })
	ctx.Step(`^no tracked template, stylesheet or handler mentions the progress bar segments$`, func() error {
		re := regexp.MustCompile(`\.segs?\b|class="seg|seg-(done|failed|current|todo|\{)|status-progress|statusSegment|Segments|StepTodo|StepCurrent`)
		for f, c := range files {
			if strings.HasSuffix(f, ".go") && !strings.Contains(f, "handler_") {
				continue
			}
			if m := re.FindString(c); m != "" {
				return fmt.Errorf("%s still mentions %q", f, m)
			}
		}
		return nil
	})
	ctx.Step(`^the Running table template has no progress text or label fields$`, func() error {
		for _, f := range []string{"internal/adapters/web/templates/task_sections.html", "internal/adapters/web/handler_status.go"} {
			if strings.Contains(files[f], "ProgressText") || strings.Contains(files[f], "ProgressLabel") {
				return fmt.Errorf("%s still has progress text or label fields", f)
			}
		}
		if files["internal/adapters/web/templates/task_sections.html"] == "" {
			return fmt.Errorf("template not found among tracked files")
		}
		return nil
	})

	var doc string
	ctx.Step(`^the tracked file "docs/web\-dashboard\.md"$`, func() error {
		if err := exec.Command("git", "-C", "..", "ls-files", "--error-unmatch", "docs/web-dashboard.md").Run(); err != nil {
			return fmt.Errorf("docs/web-dashboard.md is not tracked: %w", err)
		}
		out, err := os.ReadFile("../docs/web-dashboard.md")
		if err != nil {
			return err
		}
		doc = string(out)
		return nil
	})
	ctx.Step(`^it describes the Elapsed column of the Running table$`, func() error {
		if !regexp.MustCompile(`(?i)elapsed`).MatchString(doc) {
			return fmt.Errorf("docs/web-dashboard.md does not mention Elapsed")
		}
		return nil
	})
	ctx.Step(`^it no longer describes a Progress column or segmented bar$`, func() error {
		if m := regexp.MustCompile(`(?i)progress (column|bar)|segmented|progress segments`).FindString(doc); m != "" {
			return fmt.Errorf("docs/web-dashboard.md still mentions %q", m)
		}
		return nil
	})
}
