package features_test

import (
	"context"
	"fmt"
	"html"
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

func init() { registerScenarios(initQueuedTaskTitlesScenarios) }

const queuedProject = "demo"

type queuedTitlesWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	root   string
	snap   web.StatusSnapshot
	page   string
	titles map[string]string // queued task id -> title, in order of queuedIDs
	ids    []string
	file   string
}

func (w *queuedTitlesWorld) close() {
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

func (w *queuedTitlesWorld) StatusRuns(context.Context) web.StatusSnapshot { return w.snap }

func (w *queuedTitlesWorld) setup() error {
	if w.store != nil {
		return nil
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	if w.root, err = os.MkdirTemp("", "queued-titles"); err != nil {
		return err
	}
	dir := filepath.Join(w.root, queuedProject)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// A finished run makes the project known to the daemon.
	run := domain.NewRun("run-known", "develop")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.State = dir, "demo-known", "Known", domain.RunStateSucceeded
	run.StartedAt = time.Now().Add(-time.Hour)
	run.CompletedAt = run.StartedAt.Add(4 * time.Minute)
	w.snap.Slots = 5
	w.titles = map[string]string{}
	return w.store.CreateRun(context.Background(), run)
}

func (w *queuedTitlesWorld) addQueued(id, title string) error {
	if err := w.setup(); err != nil {
		return err
	}
	w.ids = append(w.ids, id)
	w.titles[id] = title
	w.snap.Queued = append(w.snap.Queued, web.StatusQueuedRun{TaskID: id, TaskTitle: title,
		Project: queuedProject, ProjectSlug: queuedProject, Waiting: 3 * time.Minute})
	return nil
}

func (w *queuedTitlesWorld) addRunning(id, title string) error {
	if err := w.setup(); err != nil {
		return err
	}
	w.snap.Running = append(w.snap.Running, web.StatusRunningRun{RunID: "run-" + id, TaskTitle: title, TaskID: id,
		Project: queuedProject, Workflow: "develop", CurrentStep: "code", InStep: time.Minute, Attempt: 1})
	return nil
}

func (w *queuedTitlesWorld) queuedTitled(title string) error {
	return w.addQueued(fmt.Sprintf("demo-%d", len(w.ids)+1), title)
}

func (w *queuedTitlesWorld) twoQueued(a, b string) error {
	if err := w.queuedTitled(a); err != nil {
		return err
	}
	return w.queuedTitled(b)
}

func (w *queuedTitlesWorld) open() error {
	if activeTasksTableElapsed != nil { // shared step: the Elapsed feature's world is running
		return activeTasksTableElapsed.get("/" + activeTasksTableElapsed.slug)
	}
	h, err := web.NewHandler(w.store, w.store, web.WithTaskStore(w.store), web.WithStatusRuns(w))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	resp, err := http.Get(w.server.URL + "/" + queuedProject)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /%s: status %d", queuedProject, resp.StatusCode)
	}
	w.page = string(body)
	return nil
}

var queuedRowRe = regexp.MustCompile(`(?s)<div class="row status-queued">.*?</div>`)

func (w *queuedTitlesWorld) rows() ([]string, error) {
	rows := queuedRowRe.FindAllString(w.page, -1)
	if len(rows) == 0 {
		return nil, fmt.Errorf("the Tasks tab has no queued rows:\n%s", w.page)
	}
	return rows, nil
}

func (w *queuedTitlesWorld) rowFor(id string) (string, error) {
	rows, err := w.rows()
	if err != nil {
		return "", err
	}
	for _, r := range rows {
		if strings.Contains(r, `data-cancel-target="`+id+`"`) {
			return r, nil
		}
	}
	return "", fmt.Errorf("no queued row for %s", id)
}

func titleLink(row string) (href, class, text string, ok bool) {
	m := regexp.MustCompile(`<a class="([^"]*)" href="([^"]*)">([^<]*)</a>`).FindAllStringSubmatch(row, -1)
	for _, x := range m {
		if strings.Contains(x[1], "status-title") {
			return x[2], x[1], x[3], true
		}
	}
	return "", "", "", false
}

func (w *queuedTitlesWorld) rowShowsText(text string) error {
	rows, err := w.rows()
	if err != nil {
		return err
	}
	for _, r := range rows {
		if _, _, got, ok := titleLink(r); ok && html.UnescapeString(got) == text {
			return nil
		}
	}
	return fmt.Errorf("no queued row shows %q:\n%s", text, strings.Join(rows, "\n"))
}

func (w *queuedTitlesWorld) titleLinksTo(href string) error {
	rows, err := w.rows()
	if err != nil {
		return err
	}
	for _, r := range rows {
		if got, _, _, ok := titleLink(r); ok && got == href {
			return nil
		}
	}
	return fmt.Errorf("no queued title links to %q:\n%s", href, strings.Join(rows, "\n"))
}

func (w *queuedTitlesWorld) sameStyle() error {
	run := regexp.MustCompile(`(?s)<div class="row status-row">.*?</div>`).FindString(w.page)
	_, runClass, _, ok := titleLink(run)
	if !ok {
		return fmt.Errorf("the running row has no title link:\n%s", run)
	}
	rows, err := w.rows()
	if err != nil {
		return err
	}
	_, qClass, _, ok := titleLink(rows[0])
	if !ok || qClass != runClass {
		return fmt.Errorf("queued title class %q (found %v), running title class %q", qClass, ok, runClass)
	}
	return nil
}

func (w *queuedTitlesWorld) showsID(id string) error {
	r, err := w.rowFor(id)
	if err != nil {
		return err
	}
	if !strings.Contains(r, ">"+id+"<") {
		return fmt.Errorf("queued row does not show id %s:\n%s", id, r)
	}
	return nil
}

func (w *queuedTitlesWorld) eachOwn() error {
	for _, id := range w.ids {
		r, err := w.rowFor(id)
		if err != nil {
			return err
		}
		href, _, text, ok := titleLink(r)
		if !ok || href != "/"+queuedProject+"/tasks/"+id || html.UnescapeString(text) != w.titles[id] {
			return fmt.Errorf("row %s: title link %q %q, want %q -> /%s/tasks/%s:\n%s", id, text, href, w.titles[id], queuedProject, id, r)
		}
	}
	return nil
}

func (w *queuedTitlesWorld) escaped() error {
	title := w.titles[w.ids[0]]
	if strings.Contains(w.page, "<b>bold</b>") {
		return fmt.Errorf("the page injects the title's <b> markup")
	}
	if !strings.Contains(w.page, html.EscapeString(title)) {
		return fmt.Errorf("the page does not show the escaped title %q", html.EscapeString(title))
	}
	return nil
}

func (w *queuedTitlesWorld) cancelButton() error {
	r, err := w.rowFor(w.ids[0])
	if err != nil {
		return err
	}
	if !strings.Contains(r, `data-queued="true"`) || !strings.Contains(r, ">Cancel</button>") ||
		!strings.Contains(r, `data-stop-url="/api/projects/demo/tasks/`+w.ids[0]+`/release"`) {
		return fmt.Errorf("queued row lacks a working Cancel button:\n%s", r)
	}
	return nil
}

func (w *queuedTitlesWorld) tabCount() error {
	want := fmt.Sprintf(`id="pp-count-tasks">%d<`, len(w.snap.Queued)+len(w.snap.Running))
	if !strings.Contains(w.page, want) {
		return fmt.Errorf("the Tasks tab count is not %q", want)
	}
	return nil
}

func (w *queuedTitlesWorld) trackedFile(path string) error {
	w.file = path
	if activeTasksTableElapsed != nil { // the Elapsed feature reads the doc too
		out, err := os.ReadFile(filepath.Join("..", path))
		if err != nil {
			return err
		}
		elapsedDoc = string(out)
	}
	cmd := exec.Command("git", "ls-files", "--error-unmatch", path)
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s is not tracked: %v %s", path, err, out)
	}
	return nil
}

func (w *queuedTitlesWorld) docSays() error {
	b, err := os.ReadFile(filepath.Join("..", w.file))
	if err != nil {
		return err
	}
	text := strings.ToLower(strings.Join(strings.Fields(string(b)), " "))
	if !strings.Contains(text, "queued rows on the tasks tab show the task title linking to the task page") {
		return fmt.Errorf("%s does not describe queued titles", w.file)
	}
	return nil
}

func initQueuedTaskTitlesScenarios(ctx *godog.ScenarioContext) {
	w := &queuedTitlesWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = queuedTitlesWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})
	ctx.Step(`^a project with a queued task titled "([^"]*)" and nothing running$`, w.queuedTitled)
	ctx.Step(`^the user opens the project Tasks tab$`, w.open)
	ctx.Step(`^the queued row shows the text "([^"]*)"$`, w.rowShowsText)
	ctx.Step(`^a project with a queued task "([^"]*)" titled "([^"]*)"$`, w.addQueued)
	ctx.Step(`^the queued row's title links to "([^"]*)"$`, w.titleLinksTo)
	ctx.Step(`^a project with a running task "([^"]*)" titled "([^"]*)"$`, w.addRunning)
	ctx.Step(`^the project has a queued task "([^"]*)" titled "([^"]*)"$`, w.addQueued)
	ctx.Step(`^the queued title uses the same title style as the running task's title$`, w.sameStyle)
	ctx.Step(`^the queued row still shows the task id "([^"]*)" beside the title$`, w.showsID)
	ctx.Step(`^a project with queued tasks titled "([^"]*)" and "([^"]*)"$`, w.twoQueued)
	ctx.Step(`^each queued row shows its own title linking to its own Task page$`, w.eachOwn)
	ctx.Step(`^a project with a queued task titled "([^"]*)"$`, w.queuedTitled)
	ctx.Step(`^the page shows the title as text with no bold markup injected$`, w.escaped)
	ctx.Step(`^the queued row still has a Cancel button for that task$`, w.cancelButton)
	ctx.Step(`^the Tasks tab count includes the queued task$`, w.tabCount)
	ctx.Step(`^the tracked file "([^"]*)"$`, w.trackedFile)
	ctx.Step(`^it says queued rows on the Tasks tab show the task title linking to the Task page$`, w.docSays)
}
