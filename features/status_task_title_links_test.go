package features_test

import (
	"context"
	"fmt"
	"html"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initStatusTaskTitleLinksScenarios) }

// Layer mapping: the real handler runs over an in-memory store with fake
// Running and Needs attention providers. Running and Needs attention rows are
// read from the served HTML; Recent rows are drawn by static/status-recent.js,
// so they come from the jsdom driver (status-recent-scenario-driver.js) that
// fetches /api/recent-runs from that same server.

type fakeRunning struct{ snap web.StatusSnapshot }

func (f *fakeRunning) StatusRuns(context.Context) web.StatusSnapshot { return f.snap }

type titleLinksWorld struct {
	recent  *statusRecentWorld // seeding and the Recent-panel driver
	running *fakeRunning
	daemon  *fakeAttentionDaemon
	server  *httptest.Server

	statusPage, tasksPage string
	project               string
}

func initStatusTaskTitleLinksScenarios(ctx *godog.ScenarioContext) {
	w := &titleLinksWorld{}
	activeTitleLinks = w
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = titleLinksWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.server != nil {
			w.server.Close()
		}
		if w.recent != nil && w.recent.store != nil {
			w.recent.store.Close()
		}
		return c, nil
	})

	ctx.Step(`^the project "([^"]*)" has a running task "([^"]*)" titled "([^"]*)"$`, w.runningTask)
	ctx.Step(`^the project "([^"]*)" has a finished run for task "([^"]*)" titled "([^"]*)"$`, w.finishedRun)
	ctx.Step(`^the project "([^"]*)" has a failed task "([^"]*)" titled "([^"]*)" needing attention$`, w.attentionTask)
	ctx.Step(`^the project "([^"]*)" has a finished run with no task$`, w.finishedNoTask)
	ctx.Step(`^the user opens the Status page and the "([^"]*)" Tasks tab$`, func(p string) error { w.project = p; return w.open(true) })
	ctx.Step(`^the user opens the "([^"]*)" Tasks tab$`, func(p string) error { w.project = p; return w.openTasks() })
	ctx.Step(`^the user reads docs/web-dashboard\.md$`, w.readDocs)
	ctx.Step(`^the Running row titled "([^"]*)" links to "([^"]*)"$`, func(t, href string) error {
		return w.wantLink(w.pageForRows(), "running", t, href)
	})
	ctx.Step(`^the Recent row titled "([^"]*)" links to "([^"]*)"$`, w.recentLinks)
	ctx.Step(`^the Needs attention row titled "([^"]*)" links to "([^"]*)"$`, func(t, href string) error {
		return w.wantLink(w.statusPage, "attention", t, href)
	})
	ctx.Step(`^the Recent row for that run has no link to a "([^"]*)" page$`, w.recentNoLink)
	ctx.Step(`^both pages link "([^"]*)" to the same Task page URL$`, w.samePages)
	ctx.Step(`^it says Status page task titles link to the Task page$`, w.docsSay)
}

// activeTitleLinks is the world of the running scenario; "the user opens the Status page" is shared (stripWorld.openStatusPage).
var activeTitleLinks *titleLinksWorld

// docsText is docs/web-dashboard.md once read.
var docsText string

func (w *titleLinksWorld) world() *statusRecentWorld {
	if w.recent == nil {
		w.recent = &statusRecentWorld{}
		w.running = &fakeRunning{}
		w.daemon = &fakeAttentionDaemon{items: map[string][]attention.Item{}}
	}
	return w.recent
}

// ensureStore opens the store and seeds a run so the project is known.
func (w *titleLinksWorld) ensureStore(project string) error {
	r := w.world()
	if r.store == nil {
		store, err := sqlite.NewStore(":memory:")
		if err != nil {
			return err
		}
		r.store = store
		r.day = time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	}
	seed := domain.NewRun("seed-"+project, "develop")
	seed.ProjectDir = "/work/" + project
	if err := r.store.CreateRun(context.Background(), seed); err != nil && !strings.Contains(err.Error(), "UNIQUE") {
		return err
	}
	return nil
}

func (w *titleLinksWorld) saveTask(project, id, title string) error {
	return w.recent.store.SaveTask(context.Background(), &domain.Task{ID: id, Title: title, Source: domain.TaskSourceExternal,
		ProjectDir: "/work/" + project, CreatedAt: time.Now()})
}

func (w *titleLinksWorld) runningTask(project, id, title string) error {
	if err := w.ensureStore(project); err != nil {
		return err
	}
	w.running.snap.Slots = 3
	w.running.snap.Running = append(w.running.snap.Running, web.StatusRunningRun{RunID: id + "-run", TaskID: id, TaskTitle: title,
		Project: project, Workflow: "develop", CurrentStep: "implement", Elapsed: 3 * time.Minute, Attempt: 1})
	return w.saveTask(project, id, title)
}

func (w *titleLinksWorld) finishedRun(project, id, title string) error {
	if err := w.ensureStore(project); err != nil {
		return err
	}
	r := mkRun(id, title, "passed", "", 1, w.recent.at("11:00"))
	r.Project = project
	w.recent.runs = append(w.recent.runs, r)
	return w.recent.seed(r)
}

func (w *titleLinksWorld) attentionTask(project, id, title string) error {
	if err := w.ensureStore(project); err != nil {
		return err
	}
	dir := "/work/" + project
	w.daemon.items[dir] = append(w.daemon.items[dir], attention.Item{Kind: attention.KindRepeatFailure, TaskID: id, RunID: id + "-run",
		ProjectDir: dir, Reason: "3 consecutive failed attempts, task still open in tracker", Since: time.Now().Add(-20 * time.Minute),
		Actions: []string{"release", "run-once"}, Key: "repeat-failure:" + id})
	return w.saveTask(project, id, title)
}

// finishedNoTask seeds a finished run that belongs to no task; the API gives
// it the run's own id as its id.
func (w *titleLinksWorld) finishedNoTask(project string) error {
	if err := w.ensureStore(project); err != nil {
		return err
	}
	run := domain.NewRun("orphan-run", "develop")
	run.ProjectDir, run.State = "/work/"+project, domain.RunStateSucceeded
	run.CompletedAt = w.recent.at("11:00")
	run.StartedAt = run.CompletedAt.Add(-5 * time.Minute)
	return w.recent.store.CreateRun(context.Background(), run)
}

func (w *titleLinksWorld) start() error {
	if w.server != nil {
		return nil
	}
	r := w.world()
	if r.store == nil {
		return fmt.Errorf("no project was set up")
	}
	h, err := web.NewHandler(r.store, r.store, web.WithTaskStore(r.store), web.WithStatusRuns(w.running),
		web.WithAttentionProvider(w.daemon), web.WithTaskProvider(w.daemon))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	r.server = w.server
	r.req.BaseURL = w.server.URL
	r.req.NowMs = r.at("12:00").UnixMilli()
	r.page = "opened"
	return nil
}

func (w *titleLinksWorld) get(path string) (string, error) {
	return (&webRedesignWorld{server: w.server}).get(path)
}

func (w *titleLinksWorld) open(alsoTasks bool) error {
	if err := w.start(); err != nil {
		return err
	}
	var err error
	if w.statusPage, err = w.get("/"); err != nil {
		return err
	}
	if alsoTasks {
		return w.openTasks()
	}
	return nil
}

func (w *titleLinksWorld) openTasks() error {
	if err := w.start(); err != nil {
		return err
	}
	var err error
	w.tasksPage, err = w.get("/" + w.project)
	return err
}

// pageForRows is the page the scenario opened: the Tasks tab when only that
// was opened, else the Status page.
func (w *titleLinksWorld) pageForRows() string {
	if w.statusPage == "" {
		return w.tasksPage
	}
	return w.statusPage
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// links returns the hrefs of the <a> elements whose text is title, within
// the section of the page whose panel id/class marker is kind.
func linksTitled(page, kind, title string) []string {
	var scope string
	switch kind {
	case "attention":
		scope = between(page, `id="attention"`, `</section>`)
	case "running":
		scope = between(page, `class="panel status-running"`, `</section>`)
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?s)<a\b([^>]*)>(.*?)</a>`).FindAllStringSubmatch(scope, -1) {
		if html.UnescapeString(strings.TrimSpace(tagRe.ReplaceAllString(m[2], ""))) != title {
			continue
		}
		if h := regexp.MustCompile(`href="([^"]*)"`).FindStringSubmatch(m[1]); h != nil {
			out = append(out, html.UnescapeString(h[1]))
		}
	}
	return out
}

func between(s, from, to string) string {
	i := strings.Index(s, from)
	if i < 0 {
		return ""
	}
	s = s[i:]
	if j := strings.Index(s, to); j >= 0 {
		s = s[:j]
	}
	return s
}

func (w *titleLinksWorld) wantLink(page, kind, title, href string) error {
	got := linksTitled(page, kind, title)
	if len(got) != 1 || got[0] != href {
		return fmt.Errorf("%s row %q links to %v, want [%s]", kind, title, got, href)
	}
	return nil
}

func (w *titleLinksWorld) drive(project string) error {
	w.recent.req.Project = project
	return w.recent.drive()
}

func (w *titleLinksWorld) recentLinks(title, href string) error {
	if err := w.drive(""); err != nil {
		return err
	}
	var seen []string
	for _, r := range w.recent.runRows() {
		if len(r.Cells) > 0 && strings.HasPrefix(r.Cells[0], title) {
			if r.Href == href {
				return nil
			}
			seen = append(seen, r.Href)
		}
	}
	return fmt.Errorf("no Recent row %q links to %q (links: %v)", title, href, seen)
}

func (w *titleLinksWorld) recentNoLink(fragment string) error {
	if err := w.drive(""); err != nil {
		return err
	}
	rows := w.recent.runRows()
	if len(rows) != 1 {
		return fmt.Errorf("want 1 Recent row, got %d", len(rows))
	}
	if strings.Contains(rows[0].Href, fragment) {
		return fmt.Errorf("the run's row links to %q", rows[0].Href)
	}
	return nil
}

func (w *titleLinksWorld) samePages(title string) error {
	st := linksTitled(w.statusPage, "running", title)
	tt := linksTitled(w.tasksPage, "running", title)
	if len(st) != 1 || len(tt) != 1 || st[0] != tt[0] {
		return fmt.Errorf("Status page links %v, Tasks tab links %v", st, tt)
	}
	return nil
}

func (w *titleLinksWorld) readDocs() error {
	b, err := os.ReadFile("../docs/web-dashboard.md")
	docsText = string(b)
	return err
}

func (w *titleLinksWorld) docsSay() error {
	re := regexp.MustCompile(`(?is)status page[^.]*task titles?[^.]*link[^.]*task page`)
	if !re.MatchString(docsText) {
		return fmt.Errorf("docs/web-dashboard.md does not say Status page task titles link to the Task page")
	}
	return nil
}
