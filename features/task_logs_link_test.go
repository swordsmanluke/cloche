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
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initTaskLogsLinkScenarios) }

// Layer mapping: the real handler over an in-memory store with fake Running,
// Needs attention and tracker providers. Running and Needs attention rows and
// the Task page are read from the served HTML; Recent rows are drawn by
// static/status-recent.js, so they come from the jsdom driver.

// logsTracker serves the tracker's task list of the scenario.
type logsTracker struct {
	*fakeAttentionDaemon
	entries []web.TaskEntry
}

func (t *logsTracker) GetLoopTasks(string) []web.TaskEntry { return t.entries }

type logsTask struct{ id, title, run string }

type logsLinkWorld struct {
	tl      *titleLinksWorld // store, providers and the Recent driver
	tracker *logsTracker
	server  *httptest.Server

	project               string
	tasks                 []logsTask // the tasks the scenario seeded
	statusPage, tasksPage string
	taskPages             map[string]string
	docs                  string
}

var logsLinkAnchor = regexp.MustCompile(`(?s)<a\b([^>]*)>(.*?)</a>`)

func initTaskLogsLinkScenarios(ctx *godog.ScenarioContext) {
	w := &logsLinkWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = logsLinkWorld{taskPages: map[string]string{}}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.server != nil {
			w.server.Close()
		}
		if w.tl != nil && w.tl.recent != nil && w.tl.recent.store != nil {
			w.tl.recent.store.Close()
		}
		return c, nil
	})

	ctx.Step(`^project "([^"]*)" has task "([^"]*)" titled "([^"]*)" running as attempt "([^"]*)"$`, w.runningAs)
	ctx.Step(`^project "([^"]*)" has task "([^"]*)" titled "([^"]*)" needing attention after attempt "([^"]*)"$`, w.needingAttention)
	ctx.Step(`^project "([^"]*)" has task "([^"]*)" titled "([^"]*)" finished as attempt "([^"]*)"$`, w.finishedAs)
	ctx.Step(`^project "([^"]*)" has a running, a needs-attention and a recent task, each with an attempt$`, w.oneOfEach)
	ctx.Step(`^project "([^"]*)" has task "([^"]*)" titled "([^"]*)" with attempts "([^"]*)" then "([^"]*)"$`, w.twoAttempts)
	ctx.Step(`^project "([^"]*)" has task "([^"]*)" titled "([^"]*)" with no attempt$`, w.noAttempt)
	ctx.Step(`^the user opens the Status page for the Logs link check$`, w.openStatus)
	ctx.Step(`^the user opens the "([^"]*)" Tasks tab for the Logs link check$`, w.openTasksTab)
	ctx.Step(`^the user opens the Task page "([^"]*)"$`, w.openTaskPage)
	ctx.Step(`^the user opens the Status page and the Task page "([^"]*)" for the Logs link check$`, func(p string) error {
		if err := w.openStatus(); err != nil {
			return err
		}
		return w.openTaskPage(p)
	})
	ctx.Step(`^the user reads docs/web-dashboard\.md for the Logs link$`, func() error {
		b, err := os.ReadFile("../docs/web-dashboard.md")
		w.docs = string(b)
		return err
	})
	ctx.Step(`^the Running row "([^"]*)" has a Logs link to "([^"]*)"$`, func(t, href string) error {
		return w.wantOne("Running", w.runningLinks(w.statusPage, t), t, href)
	})
	ctx.Step(`^the Needs attention row "([^"]*)" has a Logs link to "([^"]*)"$`, func(t, href string) error {
		return w.wantOne("Needs attention", w.attentionLinks(w.statusPage, t), t, href)
	})
	ctx.Step(`^the Recent row "([^"]*)" has a Logs link to "([^"]*)"$`, func(t, href string) error {
		got, err := w.recentLinks(t)
		if err != nil {
			return err
		}
		return w.wantOne("Recent", got, t, href)
	})
	ctx.Step(`^the Needs attention, Running and Recent rows each have a Logs link to their task's latest attempt$`, w.tabRowsLinked)
	ctx.Step(`^the Task page header has a Logs link to "([^"]*)"$`, func(href string) error {
		for _, p := range w.taskPages {
			return w.wantOne("Task page header", headerLogsLinks(p), "", href)
		}
		return fmt.Errorf("no Task page was opened")
	})
	ctx.Step(`^every Logs link for "([^"]*)" points at "([^"]*)" and none at "([^"]*)"$`, w.latestOnly)
	ctx.Step(`^the page has no Logs link$`, func() error {
		for path, p := range w.taskPages {
			if n := len(allLogsLinks(p)); n != 0 {
				return fmt.Errorf("%s has %d Logs links: %v", path, n, allLogsLinks(p))
			}
		}
		return nil
	})
	ctx.Step(`^it says task rows and the Task page header have a Logs link to the latest attempt's Run page$`, w.docsSay)
}

// ---- Given ----

func (w *logsLinkWorld) setup(project string) error {
	if w.tl == nil {
		w.tl = &titleLinksWorld{}
		w.tl.world()
		w.tracker = &logsTracker{fakeAttentionDaemon: w.tl.daemon}
	}
	w.project = project
	return w.tl.ensureStore(project)
}

// seedRun stores a top-level run of task id in the project.
func (w *logsLinkWorld) seedRun(project, id, title, runID string, state domain.RunState, started time.Time) error {
	run := domain.NewRun(runID, "develop")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.State = "/work/"+project, id, title, state
	run.StartedAt = started
	if state != domain.RunStateRunning {
		run.CompletedAt = started.Add(5 * time.Minute)
	}
	return w.tl.recent.store.CreateRun(context.Background(), run)
}

func (w *logsLinkWorld) addTask(project, id, title, run string) error {
	w.tasks = append(w.tasks, logsTask{id, title, run})
	w.tracker.entries = append(w.tracker.entries, web.TaskEntry{ID: id, Title: title, Status: "open"})
	return w.tl.saveTask(project, id, title)
}

var logsBase = time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)

func (w *logsLinkWorld) runningAs(project, id, title, run string) error {
	if err := w.setup(project); err != nil {
		return err
	}
	if err := w.seedRun(project, id, title, run, domain.RunStateRunning, logsBase); err != nil {
		return err
	}
	w.tl.running.snap.Slots = 3
	w.tl.running.snap.Running = append(w.tl.running.snap.Running, web.StatusRunningRun{RunID: run, TaskID: id, TaskTitle: title,
		Project: project, Workflow: "develop", CurrentStep: "implement", Elapsed: 3 * time.Minute, Attempt: 1})
	return w.addTask(project, id, title, run)
}

func (w *logsLinkWorld) needingAttention(project, id, title, run string) error {
	if err := w.setup(project); err != nil {
		return err
	}
	if err := w.seedRun(project, id, title, run, domain.RunStateFailed, logsBase); err != nil {
		return err
	}
	dir := "/work/" + project
	w.tl.daemon.items[dir] = append(w.tl.daemon.items[dir], attention.Item{Kind: attention.KindRepeatFailure, TaskID: id, RunID: run,
		ProjectDir: dir, Reason: "3 consecutive failed attempts, task still open in tracker", Since: time.Now().Add(-20 * time.Minute),
		Actions: []string{"release", "run-once"}, Key: "repeat-failure:" + id})
	return w.addTask(project, id, title, run)
}

func (w *logsLinkWorld) finishedAs(project, id, title, run string) error {
	if err := w.setup(project); err != nil {
		return err
	}
	if err := w.seedRun(project, id, title, run, domain.RunStateSucceeded, logsBase); err != nil {
		return err
	}
	return w.addTask(project, id, title, run)
}

func (w *logsLinkWorld) oneOfEach(project string) error {
	if err := w.runningAs(project, "alpha-1", "Fix login", "run-11"); err != nil {
		return err
	}
	if err := w.finishedAs(project, "alpha-2", "Add search", "run-21"); err != nil {
		return err
	}
	return w.needingAttention(project, "alpha-3", "Migrate db", "run-31")
}

// twoAttempts seeds a failed first attempt and a later, passed one.
func (w *logsLinkWorld) twoAttempts(project, id, title, first, second string) error {
	if err := w.setup(project); err != nil {
		return err
	}
	if err := w.seedRun(project, id, title, first, domain.RunStateFailed, logsBase); err != nil {
		return err
	}
	if err := w.seedRun(project, id, title, second, domain.RunStateSucceeded, logsBase.Add(time.Hour)); err != nil {
		return err
	}
	return w.addTask(project, id, title, second)
}

// noAttempt puts the task in the tracker only.
func (w *logsLinkWorld) noAttempt(project, id, title string) error {
	if err := w.setup(project); err != nil {
		return err
	}
	w.tasks = append(w.tasks, logsTask{id, title, ""})
	w.tracker.entries = append(w.tracker.entries, web.TaskEntry{ID: id, Title: title, Status: "open"})
	return nil
}

// ---- When ----

func (w *logsLinkWorld) start() error {
	if w.server != nil {
		return nil
	}
	r := w.tl.recent
	h, err := web.NewHandler(r.store, r.store, web.WithTaskStore(r.store), web.WithStatusRuns(w.tl.running),
		web.WithAttentionProvider(w.tl.daemon), web.WithTaskProvider(w.tracker))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	w.tl.server, r.server = w.server, w.server
	r.req.BaseURL = w.server.URL
	r.req.NowMs = logsBase.Add(24 * time.Hour).UnixMilli()
	r.page = "opened"
	return nil
}

func (w *logsLinkWorld) get(path string) (string, error) {
	return (&webRedesignWorld{server: w.server}).get(path)
}

func (w *logsLinkWorld) openStatus() error {
	if err := w.start(); err != nil {
		return err
	}
	var err error
	w.statusPage, err = w.get("/")
	return err
}

func (w *logsLinkWorld) openTasksTab(project string) error {
	if err := w.start(); err != nil {
		return err
	}
	w.project = project
	var err error
	w.tasksPage, err = w.get("/" + project)
	return err
}

func (w *logsLinkWorld) openTaskPage(path string) error {
	if err := w.start(); err != nil {
		return err
	}
	p, err := w.get(path)
	w.taskPages[path] = p
	return err
}

// ---- reading the pages ----

func anchorText(s string) string {
	return html.UnescapeString(strings.TrimSpace(tagRe.ReplaceAllString(s, "")))
}

func anchorHref(attrs string) string {
	if m := regexp.MustCompile(`href="([^"]*)"`).FindStringSubmatch(attrs); m != nil {
		return html.UnescapeString(m[1])
	}
	return ""
}

// rowLogsLinks returns the Logs links of every row of the section that holds
// an <a> titled title; rows are the chunks of the section opened by rowMark.
func rowLogsLinks(section, rowMark, title string) []string {
	var out []string
	for _, row := range strings.Split(section, rowMark)[1:] {
		titled := false
		var logs []string
		for _, m := range logsLinkAnchor.FindAllStringSubmatch(row, -1) {
			switch {
			case anchorText(m[2]) == title:
				titled = true
			case anchorText(m[2]) == "Logs":
				logs = append(logs, anchorHref(m[1]))
			}
		}
		if titled {
			out = append(out, logs...)
		}
	}
	return out
}

func (w *logsLinkWorld) runningLinks(page, title string) []string {
	return rowLogsLinks(between(page, `class="panel status-running"`, `</section>`), `<div class="row status-row">`, title)
}

func (w *logsLinkWorld) attentionLinks(page, title string) []string {
	return rowLogsLinks(between(page, `id="attention"`, `</section>`), `<div class="row attn-row`, title)
}

// recentLinks drives the Recent panel script over the server's recent runs
// and returns the Logs links of the rows titled title.
func (w *logsLinkWorld) recentLinks(title string) ([]string, error) {
	w.tl.recent.req.Project = ""
	if w.project != "" && w.statusPage == "" {
		w.tl.recent.req.Project = w.project
	}
	if err := w.tl.recent.drive(); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range w.tl.recent.runRows() {
		if len(r.Cells) > 0 && strings.HasPrefix(r.Cells[0], title) && r.LogsHref != "" {
			out = append(out, r.LogsHref)
		}
	}
	return out, nil
}

func headerLogsLinks(page string) []string {
	var out []string
	for _, m := range logsLinkAnchor.FindAllStringSubmatch(between(page, `class="page-head"`, `id="task-action-status"`), -1) {
		if anchorText(m[2]) == "Logs" {
			out = append(out, anchorHref(m[1]))
		}
	}
	return out
}

func allLogsLinks(page string) []string {
	var out []string
	for _, m := range logsLinkAnchor.FindAllStringSubmatch(page, -1) {
		if anchorText(m[2]) == "Logs" {
			out = append(out, anchorHref(m[1]))
		}
	}
	return out
}

// ---- Then ----

func (w *logsLinkWorld) wantOne(where string, got []string, title, href string) error {
	if len(got) != 1 || got[0] != href {
		return fmt.Errorf("%s %q has Logs links %v, want [%s]", where, title, got, href)
	}
	return nil
}

func (w *logsLinkWorld) tabRowsLinked() error {
	if w.tasksPage == "" {
		return fmt.Errorf("the Tasks tab was not opened")
	}
	for _, t := range w.tasks {
		want := fmt.Sprintf("/%s/tasks/%s/runs/%s?tab=logs", w.project, t.id, t.run)
		var got []string
		var kind string
		switch t.id {
		case "alpha-1":
			kind, got = "Running", w.runningLinks(w.tasksPage, t.title)
		case "alpha-3":
			kind, got = "Needs attention", w.attentionLinks(w.tasksPage, t.title)
		default:
			kind = "Recent"
			var err error
			if got, err = w.recentLinks(t.title); err != nil {
				return err
			}
		}
		if err := w.wantOne(kind, got, t.title, want); err != nil {
			return err
		}
	}
	return nil
}

// latestOnly checks every Logs link of the task, on the Status page and the
// Task page, opens the later attempt.
func (w *logsLinkWorld) latestOnly(title, latest, earlier string) error {
	var all []string
	recent, err := w.recentLinks(title)
	if err != nil {
		return err
	}
	all = append(all, recent...)
	all = append(all, w.runningLinks(w.statusPage, title)...)
	all = append(all, w.attentionLinks(w.statusPage, title)...)
	for _, p := range w.taskPages {
		all = append(all, headerLogsLinks(p)...)
	}
	if len(all) < 2 {
		return fmt.Errorf("only %d Logs links for %q: %v", len(all), title, all)
	}
	for _, l := range all {
		if !strings.Contains(l, "/runs/"+latest+"?") || strings.Contains(l, "/runs/"+earlier) {
			return fmt.Errorf("Logs link %q does not open %s", l, latest)
		}
	}
	return nil
}

func (w *logsLinkWorld) docsSay() error {
	for _, line := range strings.Split(w.docs, "\n") {
		if !strings.Contains(line, "**Logs**") {
			continue
		}
		l := strings.ToLower(line)
		ok := true
		for _, want := range []string{"task row", "task page header", "latest attempt", "run page"} {
			ok = ok && strings.Contains(l, want)
		}
		if ok {
			return nil
		}
	}
	return fmt.Errorf("docs/web-dashboard.md has no passage saying task rows and the Task page header have a Logs link to the latest attempt's Run page")
}
