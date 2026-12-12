package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

func init() { registerScenarios(initProjectPagesWorkflowsScenarios) }

// Project page scenarios run the real handler over HTTP on a real daemon, and
// load the served pages with their real scripts in jsdom (node, from
// internal/adapters/web/node_modules). With no browser the overflow step checks
// the served stylesheet.
func initProjectPagesWorkflowsScenarios(ctx *godog.ScenarioContext) {
	w := &ppWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = ppWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^a project page daemon with a project "([^"]*)" that has a loop, tasks and these workflows:$`, w.daemon)
	ctx.Step(`^the project page daemon has an available module "([^"]*)" providing the workflow "([^"]*)"$`, w.module)

	// Header and navigation
	ctx.Step(`^the visitor follows the project name "([^"]*)" in the System page's Projects table$`, w.followFromSystem)
	ctx.Step(`^the project page for "([^"]*)" shows the breadcrumb "([^"]*)" and the title "([^"]*)"$`, w.breadcrumbAndTitle)
	ctx.Step(`^the project page header shows the Loop pill, the loop button and the project directory$`, w.headerShows)
	ctx.Step(`^the project page has no project picker$`, w.noPicker)
	ctx.Step(`^the visitor follows the project name "([^"]*)" on the Status page$`, w.followFromStatus)
	ctx.Step(`^the project page for "([^"]*)" is shown$`, w.isShown)
	ctx.Step(`^the visitor follows the "([^"]*)" breadcrumb from one of its task pages$`, w.followBreadcrumb)

	// Tabs
	ctx.Step(`^the visitor loads the project page URL "([^"]*)"$`, w.load)
	ctx.Step(`^the project page tabs are "([^"]*)", each with a count$`, w.tabsAre)
	ctx.Step(`^the project page tab "([^"]*)" is current and counts the tasks it lists$`, w.tabCountsTasks)
	ctx.Step(`^the project page tab "([^"]*)" is current and its count equals System's Workflows count for "([^"]*)"$`, w.tabCountsWorkflows)
	ctx.Step(`^the visitor reloads the project page$`, w.reload)
	ctx.Step(`^the project page tab "([^"]*)" is (?:still )?current$`, w.tabCurrent)

	// Loop and removal
	ctx.Step(`^the project page loop for "([^"]*)" is Running$`, w.loopRunning)
	ctx.Step(`^the visitor activates "(Stop loop|Start loop)" in the project page header$`, w.toggleLoop)
	ctx.Step(`^the project page Loop pill reads "([^"]*)" and the loop button reads "([^"]*)"$`, w.loopReads)
	ctx.Step(`^the visitor activates "Remove project" on the project page for "([^"]*)"$`, w.remove)
	ctx.Step(`^a project page confirmation names "([^"]*)"$`, w.confirmationNames)
	ctx.Step(`^the visitor cancels the project page confirmation$`, w.cancelRemoval)
	ctx.Step(`^the project "([^"]*)" is still registered$`, w.stillRegistered)
	ctx.Step(`^the visitor confirms the project page removal$`, w.confirmRemoval)
	ctx.Step(`^the project "([^"]*)" is no longer registered$`, w.notRegistered)

	// Tasks tab
	ctx.Step(`^the project page Tasks tab lists the project's tasks with its footer$`, w.listsTasks)
	ctx.Step(`^each project page task still opens at "([^"]*)"$`, w.tasksOpenAt)
	ctx.Step(`^the project page offers no project switcher, Tools menu, Requirements, Containers or Ledger view$`, w.noRetiredViews)
	ctx.Step(`^the project page shows no slots, queue or burn readout$`, w.noReadouts)
	ctx.Step(`^pressing "([^"]*)", "([^"]*)" or "([^"]*)" on the project page opens no other view$`, w.keysOpenNothing)

	// Workflows tab
	ctx.Step(`^the project page workflow toggle offers "([^"]*)"$`, w.toggleOffers)
	ctx.Step(`^the project page workflow tabs are "([^"]*)"$`, w.workflowTabsAre)
	ctx.Step(`^the project page shows the path "([^"]*)" followed by "([^"]*)" and a revision$`, w.showsPath)
	ctx.Step(`^the visitor activates "View source" on the project page$`, w.viewSource)
	ctx.Step(`^the project page source viewer shows the develop workflow file with line numbers$`, w.showsWorkflowSource)
	ctx.Step(`^the visitor chooses "([^"]*)" on the project page workflow toggle$`, w.chooseKind)
	ctx.Step(`^the project page workflow tabs include "([^"]*)"$`, w.workflowTabsInclude)
	ctx.Step(`^the visitor views the "([^"]*)" workflow graph on the project page$`, w.viewGraph)
	ctx.Step(`^the project page graph shows the steps "([^"]*)"$`, w.graphShows)
	ctx.Step(`^prompt steps and script steps are coloured differently, with a legend naming "([^"]*)" and "([^"]*)"$`, w.colours)
	ctx.Step(`^the project page wire from "([^"]*)" to "([^"]*)" is labelled "([^"]*)"$`, w.wireLabelled)
	ctx.Step(`^every project page wire has a text alternative naming its source, result and target$`, w.wireAlternatives)
	ctx.Step(`^at widths 375 and 1440 pixels the graph scrolls inside its panel and the project page does not overflow$`, w.noOverflow)
	ctx.Step(`^the visitor clicks the project page step "([^"]*)"$`, w.clickStep)
	ctx.Step(`^the project page step panel shows "([^"]*)" as a prompt step with results "([^"]*)" and timeout "([^"]*)"$`, w.promptPanel)
	ctx.Step(`^the project page step panel shows the prompt file "([^"]*)" with its revision$`, w.promptFile)
	ctx.Step(`^the project page step panel shows the prompt source with line numbers$`, w.numberedSource)
	ctx.Step(`^the project page step panel links "([^"]*)" to Trends$`, w.linksToTrends)
	ctx.Step(`^the visitor selects the project page step "([^"]*)" with the keyboard$`, w.keyStep)
	ctx.Step(`^the project page step panel shows "([^"]*)" as a script step with the script it runs$`, w.scriptPanel)

	// L2: real workflow data
	ctx.Step(`^the "([^"]*)" prompt of "([^"]*)" was changed and committed$`, w.promptCommitted)
	ctx.Step(`^the project page is not marked "([^"]*)"$`, w.notMarked)
	ctx.Step(`^the project page graph matches the steps and wires in "([^"]*)"'s develop workflow file$`, w.graphMatchesFile)
	ctx.Step(`^the project page shows the commit that last changed the develop workflow file$`, w.showsFileCommit)
	ctx.Step(`^the project page step "([^"]*)" shows the committed prompt text, its new revision and the date of that commit$`, w.showsCommittedPrompt)
	ctx.Step(`^the project page "([^"]*)" link opens Trends for project "([^"]*)" and workflow "([^"]*)"$`, w.opensTrends)
	ctx.Step(`^a project page project "([^"]*)" with no \.cloche directory$`, w.bareProject)
	ctx.Step(`^the project page says no workflows were found and offers a next action$`, w.saysNoWorkflows)
	ctx.Step(`^the "([^"]*)" workflow file of "([^"]*)" cannot be parsed$`, w.breakWorkflow)
	ctx.Step(`^the "([^"]*)" prompt file of "([^"]*)" is missing$`, w.removePrompt)
	ctx.Step(`^the project page says the document workflow file could not be read and offers a next action$`, w.saysUnreadable)
	ctx.Step(`^the project page step panel says the prompt file is missing and offers a next action$`, w.saysPromptMissing)
	ctx.Step(`^the "([^"]*)" prompt file of "([^"]*)" is a symlink to a file outside the project$`, w.linkPromptOutside)
	ctx.Step(`^the project page step panel refuses to show the file$`, w.refusesFile)
	ctx.Step(`^the outside file's contents appear nowhere on the project page$`, w.outsideNowhere)
}

// ppDriver loads a served page with its real scripts in jsdom, performs the
// actions and reports what the page then shows.
const ppDriver = `
const { JSDOM, VirtualConsole } = require('jsdom');
const [base, path, actionsJSON] = process.argv.slice(1);
const get = async (p) => (await fetch(base + p)).text();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
(async () => {
  const dom = new JSDOM(await get(path), { url: base + path, runScripts: 'outside-only', virtualConsole: new VirtualConsole() });
  const w = dom.window, doc = w.document;
  const requests = [];
  let pending = 0;
  w.HTMLElement.prototype.scrollIntoView = function () {};
  w.EventSource = function () { this.addEventListener = () => {}; this.close = () => {}; };
  w.fetch = (u, o) => {
    requests.push(((o && o.method) || 'GET') + ' ' + u);
    pending++;
    return fetch(new URL(u, base), o).finally(() => { pending--; });
  };
  const settle = async () => { do { await sleep(60); } while (pending > 0); await sleep(60); };
  for (const s of doc.querySelectorAll('script[src]')) w.eval(await get(s.getAttribute('src')));
  await settle();
  const prevented = [];
  for (const a of JSON.parse(actionsJSON)) {
    const el = a.target ? doc.querySelector(a.target) : doc.body;
    if (!el) throw new Error('no element ' + a.target);
    if (a.key) {
      const ev = new w.KeyboardEvent('keydown', { key: a.key, bubbles: true, cancelable: true });
      el.dispatchEvent(ev);
      prevented.push(ev.defaultPrevented);
    } else {
      el.dispatchEvent(new w.MouseEvent('click', { bubbles: true, cancelable: true }));
    }
    await settle();
  }
  const text = (s, root) => { const e = (root || doc).querySelector(s); return e ? e.textContent.replace(/\s+/g, ' ').trim() : ''; };
  const all = (s, fn) => [...doc.querySelectorAll(s)].map(fn);
  const dialog = doc.getElementById('pp-remove-dialog');
  console.log(JSON.stringify({
    path: w.location.pathname, requests, prevented,
    loopPill: text('#pp-loop-pill').replace('Loop ', ''), loopButton: text('#pp-loop-button'),
    dialogOpen: !!dialog && dialog.hasAttribute('open'), dialog: dialog ? dialog.textContent : '',
    taskCount: text('#pp-count-tasks'),
    projectLinks: all('a.proj-link', (a) => a.textContent + ' ' + a.getAttribute('href')),
    rows: all('.console-stack-row, .attn-row, .status-row:not(.status-head), .status-queued, .rd-recent-row:not(.rd-recent-colhead)', (e) => e.textContent), footer: !!doc.getElementById('console-footbar'),
    liveRows: all('.attn-row, .status-row:not(.status-head), .status-queued', (e) => e).length,
    overlaysOpen: all('[class*="overlay"]', (e) => e).filter((e) => !e.hidden).length,
    kinds: all('.pw-toggle [data-kind]', (e) => e.textContent),
    workflowTabs: all('#pw-tabs .pw-tab-name', (e) => e.textContent),
    filePath: text('#pw-path'),
    chosenKind: text('.pw-toggle [aria-pressed="true"]'),
    chosenWorkflow: all('#pw-tabs [aria-pressed="true"]', (e) => e.dataset.module + '/' + e.dataset.workflow).join(),
    graphSteps: all('#pw-graph [data-node]', (e) => e.getAttribute('data-node') === '@start' ? 'start' : e.getAttribute('data-node')),
    nodeClasses: Object.fromEntries(all('#pw-graph .dag-node', (e) => [e.dataset.step, e.querySelector('rect').getAttribute('class')])),
    edgeLabels: all('#pw-graph .dag-edge-label', (e) => ({ from: e.dataset.from, to: e.dataset.to, text: e.textContent })),
    edges: all('#pw-graph .dag-edge', (e) => ({ from: e.dataset.from, to: e.dataset.to })),
    wireTexts: all('#pw-wires li', (e) => e.textContent),
    data: doc.getElementById('pw-data') ? JSON.parse(doc.getElementById('pw-data').textContent) : null,
    legend: text('.pw-legend'),
    problem: text('#pw-problem'), sourceProblem: text('#pw-source .pw-problem'), empty: text('[aria-label="No workflows"]'),
    step: { name: text('#pw-details h2'), type: text('#pw-details .pw-type'), results: text('.pw-results'),
      timeout: text('.pw-timeout'), file: text('.pw-step-file'),
      link: [...doc.querySelectorAll('#pw-details a')].map((a) => a.textContent + ' ' + a.getAttribute('href')).join() },
    sourceTitle: text('.pw-source-title'),
    sourceLines: all('.pw-code li', (e) => ({ n: e.querySelector('.pw-ln').textContent, text: e.querySelector('.pw-lt').textContent })),
  }));
  process.exit(0);
})().catch((e) => { console.error(e.stack || e); process.exit(1); });
`

type ppView struct {
	Path, LoopPill, LoopButton, Dialog, TaskCount, FilePath, Legend, SourceTitle string
	Problem, SourceProblem, Empty                                                string
	ChosenKind, ChosenWorkflow                                                   string
	Requests, Rows, Kinds, WorkflowTabs, GraphSteps, WireTexts, ProjectLinks     []string
	Prevented                                                                    []bool
	LiveRows                                                                     int
	DialogOpen, Footer                                                           bool
	OverlaysOpen                                                                 int
	NodeClasses                                                                  map[string]string
	Edges, EdgeLabels                                                            []struct{ From, To, Text string }
	Data                                                                         *struct {
		Workflows []struct {
			Name  string
			Wires []struct{ From, Result, To string }
		}
	}
	Step        struct{ Name, Type, Results, Timeout, File, Link string }
	SourceLines []struct{ N, Text string }
}

type ppAction struct {
	Target string `json:"target,omitempty"`
	Key    string `json:"key,omitempty"`
}

// ppWorld is one scenario's daemon, the page being looked at and what has been
// done on it.
type ppWorld struct {
	d       *systemtest.Daemon
	server  *httptest.Server
	project string
	path    string
	page    string // served HTML
	actions []ppAction
	view    ppView
}

const ppTask = "pp-done-1"

func (w *ppWorld) close() {
	if w.server != nil {
		w.server.Close()
		w.server = nil
	}
	if w.d != nil {
		w.d.Close()
		w.d = nil
	}
}

func (w *ppWorld) daemon(project string, table *godog.Table) error {
	var err error
	if w.d, err = systemtest.New(web.DaemonInfo{Version: "v0.0.0", Addr: "localhost:8080"}); err != nil {
		return err
	}
	w.server = httptest.NewServer(w.d.Handler)
	w.project = project
	if err := w.d.AddProject(systemtest.Project{Name: project, Tasks: []string{"pp-ready-1"}}); err != nil {
		return err
	}
	dir := w.d.Dir(project)
	if _, err := w.git(time.Now(), "init", "-q"); err != nil {
		return err
	}
	for path, content := range map[string]string{
		".cloche/prompts/implement.md":      "# Implement the task\n",
		".cloche/scripts/verify-changes.sh": "#!/bin/sh\ngit diff --stat\n",
	} {
		if err := w.commit(time.Now(), path, content); err != nil {
			return err
		}
	}
	for _, row := range table.Rows[1:] {
		kind, name := row.Cells[0].Value, row.Cells[1].Value
		if kind == "Host" {
			continue // AddProject wrote the host workflow "main"
		}
		src := fmt.Sprintf("workflow %s {\n  step work {\n    run     = \"true\"\n    results = [success]\n  }\n  work:success -> done\n}\n", name)
		if name == "develop" {
			src = ppDevelop
		}
		// Committed one by one: tabs keep the order the files were added.
		if err := w.commit(time.Now(), ".cloche/"+name+".cloche", src); err != nil {
			return err
		}
	}

	// A finished task, for the stack, the Status page and the task page.
	ctx := context.Background()
	end := time.Now().Add(-time.Minute)
	if err := w.d.Store.SaveTask(ctx, &domain.Task{ID: ppTask, Title: "Add the project pages", Source: domain.TaskSourceExternal, ProjectDir: dir, CreatedAt: end}); err != nil {
		return err
	}
	if err := w.d.Store.SaveAttempt(ctx, &domain.Attempt{ID: "pp-att-1", TaskID: ppTask, StartedAt: end.Add(-time.Minute), Result: domain.AttemptResultSucceeded}); err != nil {
		return err
	}
	run := domain.NewRun("pp-run-1", "develop")
	run.ProjectDir, run.TaskID, run.AttemptID, run.State = dir, ppTask, "pp-att-1", domain.RunStateSucceeded
	run.StartedAt, run.CompletedAt = end.Add(-time.Minute), end
	return w.d.Store.CreateRun(ctx, run)
}

func (w *ppWorld) module(name, workflow string) error {
	dir := filepath.Join(w.d.Dir(w.project), ".cloche", "modules", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "module.toml"), []byte(fmt.Sprintf("name = %q\nexports = [%q]\n", name, workflow)), 0o644); err != nil {
		return err
	}
	src := fmt.Sprintf("workflow %s {\n  host {}\n  step work {\n    run     = \"true\"\n    results = [success]\n  }\n  work:success -> done\n}\n", workflow)
	return os.WriteFile(filepath.Join(dir, workflow+".cloche"), []byte(src), 0o644)
}

func (w *ppWorld) get(path string) (int, string, error) {
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), err
}

// drive loads path in jsdom and performs actions on it.
func (w *ppWorld) drive(path string, actions []ppAction) error {
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	if actions == nil {
		actions = []ppAction{}
	}
	acts, err := json.Marshal(actions)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", ppDriver, w.server.URL, path, string(acts))
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, stderr.String())
	}
	w.view = ppView{}
	return json.Unmarshal(out, &w.view)
}

// load fetches the page and runs its scripts.
func (w *ppWorld) load(path string) error {
	code, page, err := w.get(path)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("GET %s: %d", path, code)
	}
	w.path, w.page, w.actions = path, page, nil
	return w.drive(path, nil)
}

func (w *ppWorld) reload() error { return w.load(w.path) }

// do performs one more action on the current page (replaying the earlier ones,
// so it is only for actions that change nothing on the server).
func (w *ppWorld) do(a ppAction) error {
	w.actions = append(w.actions, a)
	return w.drive(w.path, w.actions)
}

// followLink loads from, finds the link with the given text matching re (whose
// first group is the href) and loads its target.
func (w *ppWorld) followLink(from, re string) error {
	code, page, err := w.get(from)
	if err != nil {
		return err
	}
	m := regexp.MustCompile(re).FindStringSubmatch(page)
	if code != http.StatusOK || m == nil {
		return fmt.Errorf("%s (%d) has no link like %s", from, code, re)
	}
	return w.load(m[1])
}

func (w *ppWorld) followFromSystem(name string) error {
	return w.followLink("/system?idle=1", `<a class="proj-link" href="([^"]+)"><b>`+regexp.QuoteMeta(name)+`</b></a>`)
}

// The Recent table is drawn by script, so its link is read from the rendered
// page.
func (w *ppWorld) followFromStatus(name string) error {
	if err := w.load("/"); err != nil {
		return err
	}
	want := "/" + name
	if !slices.Contains(w.view.ProjectLinks, name+" "+want) {
		return fmt.Errorf("Status links no project page for %s: %v", name, w.view.ProjectLinks)
	}
	return w.load(want)
}

func (w *ppWorld) followBreadcrumb(name string) error {
	return w.followLink("/"+name+"/tasks/"+ppTask, `<nav class="crumbs"[\s\S]*?<a href="([^"]+)">`+regexp.QuoteMeta(name)+`</a>`)
}

func (w *ppWorld) isShown(name string) error {
	if w.path != "/"+name || !strings.Contains(w.page, "<h1>"+name+"</h1>") || !strings.Contains(w.page, `class="pp-tabs"`) {
		return fmt.Errorf("%s is not the %s project page", w.path, name)
	}
	return nil
}

func (w *ppWorld) breadcrumbAndTitle(name, crumbs, title string) error {
	m := regexp.MustCompile(`(?s)<nav class="crumbs"[^>]*>(.*?)</nav>`).FindStringSubmatch(w.page)
	if m == nil {
		return fmt.Errorf("no breadcrumb")
	}
	got := strings.Join(strings.Fields(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(m[1], " ")), " ")
	if got != crumbs {
		return fmt.Errorf("breadcrumb %q, want %q", got, crumbs)
	}
	if !strings.Contains(w.page, "<h1>"+title+"</h1>") {
		return fmt.Errorf("no title %q", title)
	}
	return w.isShown(name)
}

func (w *ppWorld) headerShows() error {
	for _, want := range []string{`id="pp-loop-pill"`, `id="pp-loop-button"`, `class="mono pp-dir">` + w.d.Dir(w.project) + `<`, `class="rd-header"`} {
		if !strings.Contains(w.page, want) {
			return fmt.Errorf("header lacks %s", want)
		}
	}
	return nil
}

func (w *ppWorld) noPicker() error {
	for _, unwanted := range []string{"<select", "console-project-tabs", "console-more-btn"} {
		if strings.Contains(w.page, unwanted) {
			return fmt.Errorf("page contains %s", unwanted)
		}
	}
	return nil
}

var ppTabRe = regexp.MustCompile(`<a href="[^"]*"( aria-current="page")?>(\w+) <span class="pp-count" id="pp-count-\w+">(\d+)</span></a>`)

// tab returns a tab of the served page.
func (w *ppWorld) tab(label string) (current bool, count int, err error) {
	for _, m := range ppTabRe.FindAllStringSubmatch(w.page, -1) {
		if m[2] == label {
			count, err = strconv.Atoi(m[3])
			return m[1] != "", count, err
		}
	}
	return false, 0, fmt.Errorf("no %q tab with a count", label)
}

func (w *ppWorld) tabsAre(list string) error {
	var got []string
	for _, m := range ppTabRe.FindAllStringSubmatch(w.page, -1) {
		got = append(got, m[2])
	}
	if strings.Join(got, ", ") != list {
		return fmt.Errorf("tabs %v, want %s", got, list)
	}
	return nil
}

func (w *ppWorld) tabCurrent(label string) error {
	current, _, err := w.tab(label)
	if err == nil && (!current || strings.Count(w.page, ` aria-current="page">`+label+` <span`) != 1) {
		err = fmt.Errorf("tab %q is not current on %s", label, w.path)
	}
	return err
}

func (w *ppWorld) tabCountsTasks(label string) error {
	if err := w.tabCurrent(label); err != nil {
		return err
	}
	_, served, err := w.tab(label)
	if err != nil {
		return err
	}
	// The label counts what is live (Needs attention, Running, queued), not Recent.
	if n := w.view.LiveRows; served != n || w.view.TaskCount != strconv.Itoa(n) {
		return fmt.Errorf("tab says %d then %s for %d live tasks", served, w.view.TaskCount, n)
	}
	return nil
}

func (w *ppWorld) tabCountsWorkflows(label, project string) error {
	if err := w.tabCurrent(label); err != nil {
		return err
	}
	_, count, err := w.tab(label)
	if err != nil {
		return err
	}
	_, system, err := w.get("/system?idle=1")
	if err != nil {
		return err
	}
	m := regexp.MustCompile(`(?s)data-slug="` + project + `".*?<span role="cell" class="num">(\d+)</span>`).FindStringSubmatch(system)
	if m == nil || m[1] != strconv.Itoa(count) {
		return fmt.Errorf("tab count %d, System says %v", count, m)
	}
	return nil
}

func (w *ppWorld) loopRunning(project string) error {
	if err := w.d.StartLoop(project); err != nil {
		return err
	}
	return w.load("/" + project)
}

func (w *ppWorld) toggleLoop(label string) error {
	if err := w.load("/" + w.project); err != nil {
		return err
	}
	if w.view.LoopButton != label {
		return fmt.Errorf("loop button reads %q, want %q", w.view.LoopButton, label)
	}
	return w.drive(w.path, []ppAction{{Target: "#pp-loop-button"}})
}

func (w *ppWorld) loopReads(pill, button string) error {
	if w.view.LoopPill != pill || w.view.LoopButton != button {
		return fmt.Errorf("header shows %q and %q", w.view.LoopPill, w.view.LoopButton)
	}
	// And the server agrees.
	if err := w.load(w.path); err != nil {
		return err
	}
	if w.view.LoopPill != pill || w.view.LoopButton != button {
		return fmt.Errorf("after a reload the header shows %q and %q", w.view.LoopPill, w.view.LoopButton)
	}
	return nil
}

func (w *ppWorld) remove(project string) error {
	if err := w.load("/" + project); err != nil {
		return err
	}
	return w.do(ppAction{Target: "#pp-remove"})
}

func (w *ppWorld) confirmationNames(project string) error {
	if !w.view.DialogOpen || !strings.Contains(w.view.Dialog, "Remove "+project+"?") {
		return fmt.Errorf("no confirmation naming %s (open %v)", project, w.view.DialogOpen)
	}
	return nil
}

func (w *ppWorld) cancelRemoval() error {
	if err := w.do(ppAction{Target: "#pp-remove-cancel"}); err != nil {
		return err
	}
	if w.view.DialogOpen || slices.ContainsFunc(w.view.Requests, func(r string) bool { return strings.HasPrefix(r, "DELETE") }) {
		return fmt.Errorf("cancel left the dialog open %v or sent %v", w.view.DialogOpen, w.view.Requests)
	}
	return nil
}

func (w *ppWorld) confirmRemoval() error { return w.do(ppAction{Target: "#pp-remove-confirm"}) }

func (w *ppWorld) stillRegistered(project string) error {
	if code, _, err := w.get("/" + project); err != nil || code != http.StatusOK {
		return fmt.Errorf("GET /%s: %d %v", project, code, err)
	}
	return nil
}

func (w *ppWorld) notRegistered(project string) error {
	code, _, err := w.get("/" + project)
	if err == nil && code != http.StatusNotFound {
		err = fmt.Errorf("GET /%s: %d, want 404 (requests %v)", project, code, w.view.Requests)
	}
	return err
}

func (w *ppWorld) listsTasks() error {
	// The Tasks tab is the Status sections; the console's footer is gone.
	if !slices.ContainsFunc(w.view.Rows, func(r string) bool { return strings.Contains(r, ppTask) }) {
		return fmt.Errorf("footer %v, rows %v", w.view.Footer, w.view.Rows)
	}
	return nil
}

func (w *ppWorld) tasksOpenAt(pattern string) error {
	if len(w.view.Rows) == 0 {
		return fmt.Errorf("no tasks")
	}
	// Click the finished task's row, then load the address it leads to.
	i := slices.IndexFunc(w.view.Rows, func(r string) bool { return strings.Contains(r, ppTask) })
	if i < 0 {
		return fmt.Errorf("the task is not listed: %v", w.view.Rows)
	}
	want := strings.Replace(pattern, "{task id}", ppTask, 1)
	if err := w.drive("/"+w.project+"/"+ppTask, []ppAction{{Key: "j"}, {Key: "Enter"}}); err != nil {
		return err
	}
	if !strings.HasPrefix(w.view.Path, "/"+w.project+"/") {
		return fmt.Errorf("opening a task went to %s", w.view.Path)
	}
	code, page, err := w.get(want)
	if err == nil && (code != http.StatusOK || !strings.Contains(page, `data-task-id="`+ppTask+`"`)) {
		err = fmt.Errorf("%s does not open the task (%d)", want, code)
	}
	return err
}

func (w *ppWorld) noRetiredViews() error {
	for _, unwanted := range []string{"console-project-tabs", "console-tools", "console-view-overlay", "console-ledger", "intent-drawer", "Requirements", "Containers", "Ledger", "ledger"} {
		if strings.Contains(w.page, unwanted) {
			return fmt.Errorf("page contains %s", unwanted)
		}
	}
	return nil
}

func (w *ppWorld) noReadouts() error {
	_, js, err := w.get("/static/console.js")
	if err != nil {
		return err
	}
	for _, unwanted := range []string{"console-instruments", "console-slot-meter", "console-queue", "console-burn"} {
		if strings.Contains(w.page, unwanted) || strings.Contains(js, unwanted) {
			return fmt.Errorf("the page still has %s", unwanted)
		}
	}
	return nil
}

func (w *ppWorld) keysOpenNothing(a, b, c string) error {
	if err := w.drive(w.path, []ppAction{{Key: a}, {Key: b}, {Key: c}}); err != nil {
		return err
	}
	if w.view.OverlaysOpen != 0 || slices.Contains(w.view.Prevented, true) {
		return fmt.Errorf("%d views open, keys handled %v", w.view.OverlaysOpen, w.view.Prevented)
	}
	return nil
}

func ppList(got []string, want string) error {
	if strings.Join(got, ", ") != want {
		return fmt.Errorf("got %v, want %s", got, want)
	}
	return nil
}

func (w *ppWorld) toggleOffers(list string) error    { return ppList(w.view.Kinds, list) }
func (w *ppWorld) workflowTabsAre(list string) error { return ppList(w.view.WorkflowTabs, list) }

func (w *ppWorld) workflowTabsInclude(name string) error {
	if !slices.Contains(w.view.WorkflowTabs, name) {
		return fmt.Errorf("workflow tabs %v lack %s", w.view.WorkflowTabs, name)
	}
	return nil
}

func (w *ppWorld) showsPath(path, sep string) error {
	if !regexp.MustCompile(`^` + regexp.QuoteMeta(path+" "+sep) + ` [0-9a-f]{7,}$`).MatchString(w.view.FilePath) {
		return fmt.Errorf("path line reads %q", w.view.FilePath)
	}
	return nil
}

func (w *ppWorld) viewSource() error { return w.do(ppAction{Target: "#pw-view-source"}) }

func (w *ppWorld) numberedSource() error {
	if len(w.view.SourceLines) == 0 {
		return fmt.Errorf("the source viewer is empty")
	}
	for i, l := range w.view.SourceLines {
		if l.N != strconv.Itoa(i+1) {
			return fmt.Errorf("line %d is numbered %q", i+1, l.N)
		}
	}
	return nil
}

func (w *ppWorld) showsWorkflowSource() error {
	if err := w.numberedSource(); err != nil {
		return err
	}
	if w.view.SourceTitle != ".cloche/develop.cloche" || w.view.SourceLines[0].Text != "workflow develop {" {
		return fmt.Errorf("viewer shows %q starting %q", w.view.SourceTitle, w.view.SourceLines[0].Text)
	}
	return nil
}

func (w *ppWorld) chooseKind(label string) error {
	kind := map[string]string{"Container": "container", "Host": "host", "Modules": "module"}[label]
	return w.do(ppAction{Target: `.pw-toggle [data-kind="` + kind + `"]`})
}

func (w *ppWorld) viewGraph(workflow string) error {
	if err := w.load("/" + w.project + "/workflows"); err != nil {
		return err
	}
	return w.do(ppAction{Target: `#pw-tabs [data-workflow="` + workflow + `"]`})
}

func (w *ppWorld) graphShows(list string) error {
	for _, step := range strings.Split(list, ", ") {
		if !slices.Contains(w.view.GraphSteps, step) {
			return fmt.Errorf("graph shows %v, missing %s", w.view.GraphSteps, step)
		}
	}
	return nil
}

func (w *ppWorld) colours(prompt, script string) error {
	if w.view.NodeClasses["implement"] == w.view.NodeClasses["test"] {
		return fmt.Errorf("implement and test share class %q", w.view.NodeClasses["test"])
	}
	_, css, err := w.get("/static/style.css")
	if err != nil {
		return err
	}
	for _, rule := range []string{`.dag-type-agent { fill: #2d2757; stroke: #8e7cf0; }`, `.dag-type-script { fill: #123b30; stroke: #2fd0a0; }`} {
		if !strings.Contains(css, ".rd .pw-graph "+rule) {
			return fmt.Errorf("stylesheet lacks %s", rule)
		}
	}
	for _, name := range []string{prompt, script} {
		if !strings.Contains(w.view.Legend, name) {
			return fmt.Errorf("legend %q lacks %q", w.view.Legend, name)
		}
	}
	return nil
}

func (w *ppWorld) wireLabelled(from, to, result string) error {
	for _, l := range w.view.EdgeLabels {
		if l.From == from && l.To == to && l.Text == result {
			return nil
		}
	}
	return fmt.Errorf("no %q label from %s to %s: %v", result, from, to, w.view.EdgeLabels)
}

func (w *ppWorld) wireAlternatives() error {
	if w.view.Data == nil {
		return fmt.Errorf("no workflow data")
	}
	for _, wf := range w.view.Data.Workflows {
		if wf.Name != "develop" {
			continue
		}
		for _, wire := range wf.Wires {
			want := fmt.Sprintf("From %s, on %s, go to %s.", wire.From, wire.Result, wire.To)
			if !slices.Contains(w.view.WireTexts, want) {
				return fmt.Errorf("no text alternative %q", want)
			}
		}
		if len(wf.Wires) == 0 || len(w.view.WireTexts) != len(wf.Wires) {
			return fmt.Errorf("%d alternatives for %d wires", len(w.view.WireTexts), len(wf.Wires))
		}
	}
	return nil
}

func (w *ppWorld) noOverflow() error {
	_, css, err := w.get("/static/style.css")
	if err != nil {
		return err
	}
	for _, rule := range []string{
		`\.rd \.pw-graph \{ overflow-x: auto`,                        // the graph scrolls, not the page
		`\.rd \.pw-panel \{ [^}]*300px minmax\(0, 1fr\)`,             // the step panel shrinks
		`\.rd \.pw-panel \{ grid-template-columns: minmax\(0, 1fr\)`, // and stacks when narrow
		`\.rd \.pw-bar \{ [^}]*flex-wrap: wrap`,
	} {
		if !regexp.MustCompile(rule).MatchString(css) {
			return fmt.Errorf("stylesheet lacks %s", rule)
		}
	}
	return nil
}

func (w *ppWorld) clickStep(name string) error {
	return w.do(ppAction{Target: `#pw-graph .dag-node[data-step="` + name + `"]`})
}

func (w *ppWorld) keyStep(name string) error {
	target := `#pw-graph .dag-node[data-step="` + name + `"][tabindex="0"]`
	return w.do(ppAction{Target: target, Key: "Enter"})
}

func (w *ppWorld) promptPanel(name, results, timeout string) error {
	s := w.view.Step
	// The panel lists every wired result; the scenario names them all.
	if s.Name != name || s.Type != "prompt step" || s.Results != results || s.Timeout != timeout {
		return fmt.Errorf("panel shows %+v", s)
	}
	return nil
}

func (w *ppWorld) promptFile(path string) error {
	if !regexp.MustCompile(`^` + regexp.QuoteMeta(path) + ` @ [0-9a-f]{7,}`).MatchString(w.view.Step.File) {
		return fmt.Errorf("panel file reads %q", w.view.Step.File)
	}
	return nil
}

func (w *ppWorld) linksToTrends(label string) error {
	if !strings.HasPrefix(w.view.Step.Link, label+" /trends") {
		return fmt.Errorf("panel links %q", w.view.Step.Link)
	}
	return nil
}

func (w *ppWorld) scriptPanel(name string) error {
	s := w.view.Step
	if s.Name != name || s.Type != "script step" {
		return fmt.Errorf("panel shows %+v", s)
	}
	if len(w.view.SourceLines) == 0 || w.view.SourceLines[0].Text == "" {
		return fmt.Errorf("panel shows no script")
	}
	return nil
}

// ---- L2: real workflow data ----

const ppOutsideSecret = "OUTSIDE-THE-PROJECT-7f3a"

// ppDevelop is the develop workflow of the fixture project.
const ppDevelop = `workflow develop {
  step implement {
    prompt  = file(".cloche/prompts/implement.md")
    timeout = "90m"
    results = [success, fail]
  }
  step verify-changes {
    run     = "bash .cloche/scripts/verify-changes.sh"
    results = [success, fail]
  }
  step test {
    run     = "make test 2>&1"
    results = [success, fail]
  }
  step review {
    prompt  = "Review the change."
    results = [success, fail]
  }
  step update-docs {
    prompt  = "Update the docs."
    results = [success]
  }
  step fix {
    prompt  = "Fix the failure."
    results = [success, fail]
  }

  implement:success -> verify-changes
  implement:fail -> abort
  verify-changes:success -> test
  verify-changes:fail -> abort
  test:success -> review
  test:fail -> fix
  fix:success -> test
  fix:fail -> abort
  review:success -> update-docs
  review:fail -> fix
  update-docs:success -> done
}
`

func ppWrite(dir, path, content string) error {
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

// git runs git in the project, dating any commit at when.
func (w *ppWorld) git(when time.Time, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = w.d.Dir(w.project)
	date := when.Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func (w *ppWorld) commit(when time.Time, path, content string) error {
	if err := ppWrite(w.d.Dir(w.project), path, content); err != nil {
		return err
	}
	if _, err := w.git(when, "add", "--", path); err != nil {
		return err
	}
	_, err := w.git(when, "commit", "-q", "-m", "change "+path)
	return err
}

func (w *ppWorld) lastCommit(path string) (string, error) {
	return w.git(time.Now(), "log", "-1", "--format=%h", "--abbrev=7", "--", path)
}

var ppPromptDate = time.Now().Add(-48 * time.Hour)

const ppNewPrompt = "# Implement the task\n\nThe committed wording.\n"

func (w *ppWorld) promptCommitted(step, _ string) error {
	return w.commit(ppPromptDate, ".cloche/prompts/"+step+".md", ppNewPrompt)
}

func (w *ppWorld) notMarked(mark string) error {
	if strings.Contains(w.page, mark) {
		return fmt.Errorf("the page is marked %q", mark)
	}
	return nil
}

func (w *ppWorld) graphMatchesFile(string) error {
	wfs, err := dsl.ParseAll(ppDevelop)
	if err != nil {
		return err
	}
	wf := wfs["develop"]
	var steps, wires []string
	for name := range wf.Steps {
		steps = append(steps, name)
	}
	for _, wire := range wf.Wiring {
		if !wire.Implicit {
			wires = append(wires, fmt.Sprintf("From %s, on %s, go to %s.", wire.From, wire.Result, wire.To))
		}
	}
	var drawn []string
	for name := range w.view.NodeClasses {
		drawn = append(drawn, name)
	}
	got := slices.Clone(w.view.WireTexts)
	for _, list := range [][]string{steps, wires, drawn, got} {
		slices.Sort(list)
	}
	if !slices.Equal(steps, drawn) || !slices.Equal(wires, got) {
		return fmt.Errorf("graph shows %v %v, the file has %v %v", drawn, got, steps, wires)
	}
	return nil
}

func (w *ppWorld) showsFileCommit() error {
	rev, err := w.lastCommit(".cloche/develop.cloche")
	if err == nil && w.view.FilePath != ".cloche/develop.cloche @ "+rev {
		err = fmt.Errorf("path line reads %q, last commit %s", w.view.FilePath, rev)
	}
	return err
}

func (w *ppWorld) showsCommittedPrompt(step string) error {
	if err := w.clickStep(step); err != nil {
		return err
	}
	path := ".cloche/prompts/" + step + ".md"
	rev, err := w.lastCommit(path)
	if err != nil {
		return err
	}
	date := ppPromptDate.Format("Jan 2")
	if ppPromptDate.Year() != time.Now().Year() {
		date = ppPromptDate.Format("Jan 2, 2006")
	}
	if want := path + " @ " + rev + "last edited " + date; w.view.Step.File != want {
		return fmt.Errorf("panel file reads %q, want %q", w.view.Step.File, want)
	}
	var text strings.Builder
	for _, l := range w.view.SourceLines {
		text.WriteString(l.Text + "\n")
	}
	if text.String() != ppNewPrompt {
		return fmt.Errorf("source reads %q", text.String())
	}
	return nil
}

func (w *ppWorld) opensTrends(label, project, workflow string) error {
	href, ok := strings.CutPrefix(w.view.Step.Link, label+" ")
	if !ok {
		return fmt.Errorf("panel links %q", w.view.Step.Link)
	}
	code, page, err := w.get(href)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("GET %s: %d %v", href, code, err)
	}
	for _, v := range []string{project, workflow} {
		if !regexp.MustCompile(`value="` + v + `"[^>]*aria-pressed="true"`).MatchString(page) {
			return fmt.Errorf("Trends at %s does not have %q selected", href, v)
		}
	}
	return nil
}

func (w *ppWorld) bareProject(name string) error {
	if err := w.d.AddProject(systemtest.Project{Name: name}); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(w.d.Dir(name), ".cloche"))
}

func (w *ppWorld) saysNoWorkflows() error {
	for _, want := range []string{"No workflows were found", "cloche init", "Reload"} {
		if !strings.Contains(w.view.Empty, want) {
			return fmt.Errorf("the page says %q, without %q", w.view.Empty, want)
		}
	}
	return nil
}

func (w *ppWorld) breakWorkflow(name, project string) error {
	return ppWrite(w.d.Dir(project), ".cloche/"+name+".cloche", "workflow "+name+" {{{\n")
}

func (w *ppWorld) removePrompt(step, project string) error {
	return os.Remove(filepath.Join(w.d.Dir(project), ".cloche", "prompts", step+".md"))
}

func (w *ppWorld) saysUnreadable() error {
	for _, want := range []string{".cloche/document.cloche could not be read", "cloche validate", "Reload"} {
		if !strings.Contains(w.view.Problem, want) {
			return fmt.Errorf("the page says %q, without %q", w.view.Problem, want)
		}
	}
	return nil
}

func (w *ppWorld) saysPromptMissing() error {
	for _, want := range []string{".cloche/prompts/implement.md is missing", "then reload"} {
		if !strings.Contains(w.view.SourceProblem, want) {
			return fmt.Errorf("the panel says %q, without %q", w.view.SourceProblem, want)
		}
	}
	return nil
}

func (w *ppWorld) linkPromptOutside(step, project string) error {
	outside := filepath.Join(w.d.Root, "outside.md")
	if err := os.WriteFile(outside, []byte(ppOutsideSecret+"\n"), 0o644); err != nil {
		return err
	}
	if err := w.removePrompt(step, project); err != nil {
		return err
	}
	return os.Symlink(outside, filepath.Join(w.d.Dir(project), ".cloche", "prompts", step+".md"))
}

func (w *ppWorld) refusesFile() error {
	if !strings.Contains(w.view.SourceProblem, "leads outside the project") || len(w.view.SourceLines) != 0 {
		return fmt.Errorf("the panel says %q and shows %d lines", w.view.SourceProblem, len(w.view.SourceLines))
	}
	return nil
}

func (w *ppWorld) outsideNowhere() error {
	if strings.Contains(w.page, ppOutsideSecret) {
		return fmt.Errorf("the page contains the outside file")
	}
	code, body, err := w.get("/api/projects/" + w.project + "/workflows/develop/steps/implement/content")
	if err != nil || strings.Contains(body, ppOutsideSecret) {
		return fmt.Errorf("the step content API serves the outside file (%d %v)", code, err)
	}
	return nil
}
