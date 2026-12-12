package features_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/activitylog"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

// The L2 steps keep one jsdom tab open across steps, running the served page's
// real scripts against the real handler.

const sweptLogLine = "swept: a line written while the tab was open"

// sweptTabDriver reads one JSON command per line and answers each with one JSON
// line. "open" loads a page (localStorage carries over, as in a browser),
// "eval" evaluates an expression in it and "wait" does so until it is truthy.
const sweptTabDriver = `
const { JSDOM, VirtualConsole } = require('jsdom');
const base = process.argv[1];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
let dom, errors = [], pending = 0;
const streams = new Set();
process.on('unhandledRejection', (e) => errors.push(String((e && e.stack) || e)));
const ask = async (u, o) => {
  pending++;
  try { return await fetch(new URL(u, base), o); } finally { pending--; }
};
// Enough of EventSource for the log stream: data, named events and close.
function source(u) {
  const stop = new AbortController(), on = {};
  streams.add(stop);
  this.addEventListener = (name, fn) => { on[name] = fn; };
  this.close = () => stop.abort();
  (async () => {
    const res = await fetch(new URL(u, base), { signal: stop.signal });
    let text = '';
    for await (const chunk of res.body) {
      text += Buffer.from(chunk).toString();
      for (let end; (end = text.indexOf('\n\n')) >= 0; text = text.slice(end + 2)) {
        let name = '', data = '';
        for (const line of text.slice(0, end).split('\n')) {
          if (line.startsWith('event: ')) name = line.slice(7);
          if (line.startsWith('data: ')) data += line.slice(6);
        }
        const fn = name ? on[name] : this.onmessage;
        if (fn && !stop.signal.aborted) fn({ data });
      }
    }
  })().catch((e) => { if (!stop.signal.aborted) errors.push('stream ' + u + ': ' + e); });
}
async function open(path) {
  const stored = [];
  if (dom) {
    const s = dom.window.localStorage;
    for (let i = 0; i < s.length; i++) stored.push([s.key(i), s.getItem(s.key(i))]);
    streams.forEach((c) => c.abort());
    dom.window.close();
  }
  const html = await (await ask(path)).text();
  const virtualConsole = new VirtualConsole();
  virtualConsole.on('jsdomError', (e) => errors.push(String((e.detail && e.detail.stack) || e.message)));
  virtualConsole.on('error', (...a) => errors.push(a.join(' ')));
  dom = new JSDOM(html, { url: base + path, runScripts: 'dangerously', virtualConsole });
  const w = dom.window, doc = w.document;
  stored.forEach(([k, v]) => w.localStorage.setItem(k, v));
  w.fetch = ask;
  w.EventSource = source;
  w.HTMLElement.prototype.scrollIntoView = function () {};
  for (const s of [...doc.querySelectorAll('script[src]')]) {
    const run = doc.createElement('script');
    run.textContent = await (await ask(s.getAttribute('src'))).text();
    doc.body.appendChild(run);
  }
  do { await sleep(150); } while (pending > 0);
}
async function handle(cmd) {
  const w = dom && dom.window;
  if (cmd.op === 'open') { await open(cmd.arg); return null; }
  if (cmd.op === 'eval') return w.eval(cmd.arg);
  if (cmd.op === 'errors') return errors;
  for (let i = 0; i < 200; i++) {
    if (w.eval(cmd.arg)) return true;
    await sleep(50);
  }
  return false;
}
(async () => {
  for await (const line of require('readline').createInterface({ input: process.stdin })) {
    let answer;
    try { answer = { value: await handle(JSON.parse(line)) }; }
    catch (e) { answer = { error: String(e.stack || e) }; }
    process.stdout.write(JSON.stringify(answer) + '\n');
  }
  process.exit(0);
})();
`

type sweptBrowser struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr strings.Builder
	path   string
}

func newSweptBrowser(base string) (*sweptBrowser, error) {
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return nil, err
	}
	b := &sweptBrowser{cmd: exec.Command("node", "-e", sweptTabDriver, base)}
	b.cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	b.cmd.Stderr = &b.stderr
	if b.in, err = b.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := b.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	b.out = bufio.NewReader(out)
	return b, b.cmd.Start()
}

func (b *sweptBrowser) close() {
	b.in.Close()
	b.cmd.Process.Kill()
	b.cmd.Wait()
}

func (b *sweptBrowser) do(op, arg string, into any) error {
	line, err := json.Marshal(map[string]string{"op": op, "arg": arg})
	if err != nil {
		return err
	}
	if _, err := b.in.Write(append(line, '\n')); err != nil {
		return err
	}
	answer, err := b.out.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, b.stderr.String())
	}
	var got struct {
		Value json.RawMessage `json:"value"`
		Error string          `json:"error"`
	}
	if err := json.Unmarshal(answer, &got); err != nil {
		return err
	}
	if got.Error != "" {
		return fmt.Errorf("%s %s: %s", op, arg, got.Error)
	}
	if into == nil || len(got.Value) == 0 {
		return nil
	}
	return json.Unmarshal(got.Value, into)
}

// wait fails unless the expression becomes truthy.
func (b *sweptBrowser) wait(expr, what string) error {
	var ok bool
	if err := b.do("wait", expr, &ok); err != nil || ok {
		return err
	}
	var seen string
	if err := b.do("eval", `document.body.textContent.replace(/\s+/g, ' ')`, &seen); err != nil {
		return err
	}
	return fmt.Errorf("%s never happened; the page reads: %.800s", what, seen)
}

func (b *sweptBrowser) open(path string) error {
	b.path = path
	return b.do("open", path, nil)
}

func (b *sweptBrowser) key(key string) error {
	return b.do("eval", fmt.Sprintf(`document.body.dispatchEvent(new KeyboardEvent('keydown', { key: %q, bubbles: true }))`, key), nil)
}

// texts returns the collapsed text of every element matching the selector.
func (b *sweptBrowser) texts(selector string) ([]string, error) {
	var got []string
	err := b.do("eval", fmt.Sprintf(`[...document.querySelectorAll(%q)].map((e) => e.textContent.replace(/\s+/g, ' ').trim())`, selector), &got)
	return got, err
}

func initConsoleRemovalL2Scenarios(ctx *godog.ScenarioContext, w *sweptWorld) {
	ctx.Step(`^a swept dashboard with a task "([^"]*)" running and a task "([^"]*)" finished$`, w.runningAndFinished)
	ctx.Step(`^the operator opens the swept Tasks tab and selects "([^"]*)"$`, w.selectTask)
	ctx.Step(`^the swept task stack groups both tasks by state$`, w.stackGrouped)
	ctx.Step(`^the swept task detail shows the header, facts and step strip of "([^"]*)"$`, w.detailShown)
	ctx.Step(`^the swept run of "([^"]*)" writes a new log line$`, w.writeLog)
	ctx.Step(`^the line appears in the swept task's log without a reload$`, w.logAppears)
	ctx.Step(`^the swept Tasks tab has no script errors$`, w.noScriptErrors)
	ctx.Step(`^a swept dashboard project with repositories "([^"]*)" and "([^"]*)", each with its own task$`, w.twoRepos)
	ctx.Step(`^the operator chooses the swept repository sub-tab "([^"]*)"$`, w.chooseRepo)
	ctx.Step(`^the swept task stack lists only the task of "([^"]*)"$`, func(repo string) error { return w.stackLists(repo) })
	ctx.Step(`^the swept task stack lists the tasks of "([^"]*)" and "([^"]*)"$`, func(a, b string) error { return w.stackLists(a, b) })
	ctx.Step(`^the operator presses "([^"]*)" and then "([^"]*)" on the swept Tasks tab$`, func(a, b string) error {
		if err := w.press(a); err != nil {
			return err
		}
		return w.press(b)
	})
	ctx.Step(`^a swept task is open in the detail pane$`, w.someTaskOpen)
	ctx.Step(`^the operator presses "([^"]*)" on the swept Tasks tab$`, w.press)
	ctx.Step(`^the swept activity overlay lists recent activity with its project and failure filters$`, w.activityListed)
	ctx.Step(`^the swept help overlay lists the keyboard shortcuts$`, w.helpListed)
	ctx.Step(`^the swept help overlay offers no shortcut for a dropped view$`, w.helpHasNoDropped)
	ctx.Step(`^the operator switches the swept Tasks tab to "([^"]*)" density$`, w.switchDensity)
	ctx.Step(`^the operator reloads the swept Tasks tab$`, func() error { return w.tab.open(w.tab.path) })
	ctx.Step(`^the swept Tasks tab is in "([^"]*)" density$`, w.densityIs)
	// The dashboard has one palette, so both schemes get the same check.
	ctx.Step(`^the operator views every swept dashboard page in the (?:light|dark) colour scheme$`, w.viewEveryPage)
	ctx.Step(`^every visible element on those swept pages is styled as it was before the sweep$`, w.stylingKept)
	ctx.Step(`^every address listed in the tracked document "([^"]*)" is served by the swept dashboard$`, w.addressesServed)
}

// openTab opens the project's Tasks tab, once the dashboard is seeded.
func (w *sweptWorld) openTab() error {
	if w.tab != nil {
		return nil
	}
	tab, err := newSweptBrowser(w.server.URL)
	if err != nil {
		return err
	}
	w.tab = tab
	if err := tab.open("/" + w.project + "/" + sweptTask); err != nil {
		return err
	}
	return tab.wait(`document.querySelector('.console-stack-row')`, "the task stack listing a task")
}

// seedTask adds a task with one attempt and run; done is its end, or zero while
// it is still running.
func (w *sweptWorld) seedTask(task, repo string, done time.Time) error {
	ctx, dir, start := context.Background(), w.d.Dir(w.project), time.Now().Add(-5*time.Minute)
	attempt := &domain.Attempt{ID: "att-" + task, TaskID: task, StartedAt: start}
	run := domain.NewRun("run-"+task, "main")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.AttemptID = dir, task, "Title of "+task, attempt.ID
	run.IsHost, run.State, run.StartedAt, run.Repository = true, domain.RunStateRunning, start, repo
	step := &domain.StepExecution{StepName: "implement", StartedAt: start}
	if !done.IsZero() {
		attempt.Result, attempt.EndedAt = domain.AttemptResultSucceeded, done
		run.State, run.CompletedAt = domain.RunStateSucceeded, done
		step.Result, step.CompletedAt = "success", done
	}
	if err := w.d.Store.SaveTask(ctx, &domain.Task{ID: task, Title: run.TaskTitle, Source: domain.TaskSourceExternal, ProjectDir: dir, CreatedAt: start}); err != nil {
		return err
	}
	if err := w.d.Store.SaveAttempt(ctx, attempt); err != nil {
		return err
	}
	if err := w.d.Store.CreateRun(ctx, run); err != nil {
		return err
	}
	return w.d.Store.SaveCapture(ctx, run.ID, step)
}

func (w *sweptWorld) runningAndFinished(running, finished string) error {
	if err := w.start("cloche"); err != nil {
		return err
	}
	if err := w.seedTask(running, "", time.Time{}); err != nil {
		return err
	}
	w.logs.Start("run-" + running)
	if err := w.seedTask(finished, "", time.Now().Add(-time.Minute)); err != nil {
		return err
	}
	return w.d.Store.AppendActivityEntry(context.Background(), w.d.Dir(w.project), activitylog.Entry{
		Timestamp: time.Now(), Kind: activitylog.KindAttemptEnded, TaskID: finished, AttemptID: "att-" + finished,
		WorkflowName: "main", State: "succeeded"})
}

func (w *sweptWorld) selectTask(task string) error {
	if err := w.openTab(); err != nil {
		return err
	}
	if err := w.tab.do("eval", fmt.Sprintf(`[...document.querySelectorAll('.console-stack-row')].find((r) => r.textContent.includes(%q)).click()`, task), nil); err != nil {
		return err
	}
	return w.tab.wait(`document.querySelector('.console-step-segment')`, "the step strip of "+task)
}

func (w *sweptWorld) stackGrouped() error {
	for group, task := range map[string]string{"running": "cloche-run1", "done": "cloche-done1"} {
		rows, err := w.tab.texts("#console-stack-list-" + group + " .console-stack-row")
		if err != nil {
			return err
		}
		if len(rows) != 1 || !strings.Contains(rows[0], task) {
			return fmt.Errorf("%s group lists %q, want %s", group, rows, task)
		}
	}
	return nil
}

func (w *sweptWorld) detailShown(task string) error {
	for selector, want := range map[string]string{
		"#console-task-header": task,
		"#console-facts-block": "run-" + task,
		"#console-step-strip":  "implement",
	} {
		got, err := w.tab.texts(selector)
		if err != nil {
			return err
		}
		if len(got) != 1 || !strings.Contains(got[0], want) {
			return fmt.Errorf("%s reads %q, want %q", selector, got, want)
		}
	}
	return nil
}

func (w *sweptWorld) writeLog(task string) error {
	w.logs.Publish("run-"+task, logstream.LogLine{Timestamp: time.Now().UTC().Format(time.RFC3339),
		Type: "script", Content: sweptLogLine, StepName: "implement", RunID: "run-" + task})
	return nil
}

func (w *sweptWorld) logAppears() error {
	return w.tab.wait(fmt.Sprintf(`(document.getElementById('console-log-content') || {textContent: ''}).textContent.includes(%q)`, sweptLogLine),
		"the new log line")
}

func (w *sweptWorld) noScriptErrors() error {
	var errs []string
	if err := w.tab.do("errors", "", &errs); err != nil {
		return err
	}
	if len(errs) > 0 {
		return fmt.Errorf("script errors: %v", errs)
	}
	return nil
}

func (w *sweptWorld) twoRepos(first, second string) error {
	if err := w.start("cloche"); err != nil {
		return err
	}
	config := "[intent]\nscan_after_tasks = false\n"
	for _, repo := range []string{first, second} {
		config += fmt.Sprintf("\n[[repositories]]\nname = %q\npath = %q\n", repo, "repos/"+repo)
		if err := os.MkdirAll(filepath.Join(w.d.Dir(w.project), "repos", repo), 0o755); err != nil {
			return err
		}
		if err := w.seedTask("task-"+repo, repo, time.Now().Add(-time.Minute)); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(w.d.Dir(w.project), ".cloche", "config.toml"), []byte(config), 0o644)
}

func (w *sweptWorld) chooseRepo(tab string) error {
	if err := w.openTab(); err != nil {
		return err
	}
	button := fmt.Sprintf(`[...document.querySelectorAll('.console-subtab')].find((b) => b.firstChild.textContent === %q)`, tab)
	if err := w.tab.wait(button, "the sub-tab "+tab); err != nil {
		return err
	}
	return w.tab.do("eval", button+".click()", nil)
}

// stackLists waits for the stack to hold exactly the tasks of the given repos.
func (w *sweptWorld) stackLists(repos ...string) error {
	checks := []string{fmt.Sprintf(`rows.length === %d`, len(repos))}
	for _, repo := range repos {
		checks = append(checks, fmt.Sprintf(`rows.some((t) => t.includes(%q))`, "task-"+repo))
	}
	return w.tab.wait(`(() => { const rows = [...document.querySelectorAll('.console-stack-row')].map((r) => r.textContent); return `+
		strings.Join(checks, " && ")+`; })()`, "a stack of the tasks of "+strings.Join(repos, " and "))
}

func (w *sweptWorld) press(key string) error {
	if err := w.openTab(); err != nil {
		return err
	}
	return w.tab.key(key)
}

func (w *sweptWorld) someTaskOpen() error {
	return w.tab.wait(`/cloche-(run|done)1/.test((document.getElementById('console-task-header') || {textContent: ''}).textContent)`,
		"a task opening in the detail pane")
}

func (w *sweptWorld) activityListed() error {
	return w.tab.wait(`!document.getElementById('console-activity-overlay').hidden &&
		document.querySelector('.console-activity-row') !== null &&
		['console-activity-scope-project', 'console-activity-scope-all', 'console-activity-failures-only'].every((id) => document.getElementById(id))`,
		"the activity overlay with its entries and filters")
}

func (w *sweptWorld) helpListed() error {
	return w.tab.wait(`!document.getElementById('console-help-overlay').hidden &&
		document.querySelectorAll('#console-help-overlay dt').length > 10`, "the help overlay")
}

func (w *sweptWorld) helpHasNoDropped() error {
	text, err := w.tab.texts("#console-help-overlay dl")
	if err != nil {
		return err
	}
	dropped := regexp.MustCompile(`(?i)ledger|requirement|containers|tools menu|switch project`)
	if len(text) != 1 || dropped.MatchString(text[0]) {
		return fmt.Errorf("help offers a dropped view: %q", text)
	}
	return nil
}

func (w *sweptWorld) switchDensity(density string) error {
	if err := w.openTab(); err != nil {
		return err
	}
	return w.tab.do("eval", fmt.Sprintf(`(() => { const b = document.getElementById('console-density-toggle');
		if (b.textContent !== %q) b.click(); })()`, density), nil)
}

func (w *sweptWorld) densityIs(density string) error {
	return w.tab.wait(fmt.Sprintf(`document.getElementById('console-density-toggle').textContent === %q &&
		document.getElementById('console-app').getAttribute('data-density') === %q`, density, strings.ToLower(density)),
		density+" density")
}

// sweptPseudo matches the pseudo-classes and elements a static DOM cannot be in.
var sweptPseudo = regexp.MustCompile(`::?(-webkit-[\w-]+|hover|focus-visible|focus|last-child|disabled|empty|before|after|backdrop)|\[aria-expanded="true"\]`)

// sweptRemovedSelectors are the selectors the sweep took out of style.css that
// the stylesheet does not declare again.
func sweptRemovedSelectors(css string) ([]string, error) {
	list, err := os.ReadFile("testdata/console_removal_removed_selectors.txt")
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, selector := range strings.Split(strings.TrimSpace(string(list)), "\n") {
		declared := regexp.MustCompile(`(?m)(^|,)\s*` + regexp.QuoteMeta(selector) + `\s*[,{]`)
		if !declared.MatchString(css) {
			removed = append(removed, selector)
		}
	}
	return removed, nil
}

// viewEveryPage renders each page, and the Tasks tab with a task, the activity
// stream and the help open, and records the removed selectors that match any
// element: only such a rule could have styled something.
func (w *sweptWorld) viewEveryPage() error {
	_, css, _, err := w.send("GET", "/static/style.css", "", "")
	if err != nil {
		return err
	}
	removed, err := sweptRemovedSelectors(css)
	if err != nil {
		return err
	}
	plain := map[string]string{}
	for _, selector := range removed {
		plain[selector] = sweptPseudo.ReplaceAllString(selector, "")
	}
	arg, err := json.Marshal(plain)
	if err != nil {
		return err
	}
	match := `(() => Object.entries(` + string(arg) + `).filter(([, s]) => document.querySelector(s)).map(([name]) => name))()`
	record := func(page string) error {
		var found []string
		if err := w.tab.do("eval", match, &found); err != nil {
			return err
		}
		for _, selector := range found {
			w.unmatched = append(w.unmatched, page+": "+selector)
		}
		w.pages = append(w.pages, sweptPage{name: page})
		return nil
	}

	// A step, so the step strip, step table and step detail are drawn.
	now := time.Now()
	if err := w.d.Store.SaveCapture(context.Background(), sweptRun, &domain.StepExecution{StepName: "implement",
		Result: "success", StartedAt: now.Add(-time.Minute), CompletedAt: now}); err != nil {
		return err
	}
	if err := w.openTab(); err != nil {
		return err
	}
	if err := w.selectTask(sweptTask); err != nil {
		return err
	}
	for _, key := range []string{"", "a", "Escape", "?"} {
		if key != "" {
			if err := w.tab.key(key); err != nil {
				return err
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err := record("Tasks " + key); err != nil {
			return err
		}
	}
	base := "/" + w.project
	for _, path := range []string{"/", "/trends", "/system", base + "/workflows", base + "/modules",
		base + "/tasks/" + sweptTask, base + "/tasks/" + sweptTask + "/runs/" + sweptRun} {
		if err := w.tab.open(path); err != nil {
			return err
		}
		if err := record(path); err != nil {
			return err
		}
	}
	return w.noScriptErrors()
}

var (
	sweptVarUse = regexp.MustCompile(`var\((--[\w-]+)\)`)
	sweptVarDef = regexp.MustCompile(`(--[\w-]+)\s*:`)
)

func (w *sweptWorld) stylingKept() error {
	if len(w.pages) == 0 {
		return fmt.Errorf("no page was viewed")
	}
	if len(w.unmatched) > 0 {
		return fmt.Errorf("removed rules match elements: %v", w.unmatched)
	}
	// A removed custom property would restyle whatever still reads it.
	_, css, _, err := w.send("GET", "/static/style.css", "", "")
	if err != nil {
		return err
	}
	defined := map[string]bool{}
	for _, m := range sweptVarDef.FindAllStringSubmatch(css, -1) {
		defined[m[1]] = true
	}
	for _, m := range sweptVarUse.FindAllStringSubmatch(css, -1) {
		// No page defined the --dag-* colours before the sweep either.
		if !defined[m[1]] && !strings.HasPrefix(m[1], "--dag-") {
			return fmt.Errorf("style.css reads %s, which it no longer defines", m[1])
		}
	}
	return nil
}

var (
	sweptListedRequest = regexp.MustCompile(`\b(GET|POST|PUT|DELETE)\s+((?:\.\.\.)?/[^\s` + "`" + `)]*)`)
	sweptListedPage    = regexp.MustCompile("`(/[^`\\s?]*)`")
)

func (w *sweptWorld) addressesServed(document string) error {
	files, err := sweptTracked(document)
	if err != nil {
		return err
	}
	text := strings.Join(strings.Fields(files[document]), " ")
	listed := map[[2]string]bool{}
	for _, m := range sweptListedRequest.FindAllStringSubmatch(text, -1) {
		path := m[2]
		if rest, ok := strings.CutPrefix(path, ".../"); ok {
			path = "/api/projects/{name}/" + rest
		}
		listed[[2]string{m[1], path}] = true
	}
	for _, m := range sweptListedPage.FindAllStringSubmatch(text, -1) {
		if m[1] == "/acme--trends" { // an example slug, not a project of this dashboard
			continue
		}
		// "[...]" is an optional part: both forms are listed.
		optional := regexp.MustCompile(`\[(/[^\]]*)\]`)
		listed[[2]string{"GET", optional.ReplaceAllString(m[1], "")}] = true
		listed[[2]string{"GET", optional.ReplaceAllString(m[1], "$1")}] = true
	}
	if len(listed) < 20 {
		return fmt.Errorf("found only %d addresses in %s", len(listed), document)
	}

	values := strings.NewReplacer("{name}", w.project, "{slug}", w.project, "{project}", w.project, "{project-slug}", w.project,
		"{taskId}", sweptTask, "{task-id}", sweptTask, "{task}", sweptTask, "{repo}", "all", "{run}", sweptRun,
		"{step}", "main", "{workflow}", "main", "{container}", "no-such-container")
	ids := func(path string) string {
		id := sweptRun
		if strings.HasPrefix(path, "/api/attempts/") {
			id = "swept-att-1"
		} else if strings.HasPrefix(path, "/tasks/") {
			id = sweptTask
		}
		return values.Replace(strings.ReplaceAll(path, "{id}", id))
	}
	// What an address nothing serves answers, for each method.
	unserved := map[string]string{}
	answer := func(method, path string) (int, string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, method, w.server.URL+path, nil)
		if err != nil {
			return 0, "", err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		// A stream stays open: its status is what matters.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return resp.StatusCode, string(body), nil
	}
	var missing []string
	// Reads first: removing the project would take the others' data with it.
	requests := make([][2]string, 0, len(listed))
	for r := range listed {
		requests = append(requests, r)
	}
	slices.SortFunc(requests, func(a, b [2]string) int {
		return strings.Compare(fmt.Sprint(a[0] != "GET", a), fmt.Sprint(b[0] != "GET", b))
	})
	for _, r := range requests {
		method, path := r[0], ids(r[1])
		if _, ok := unserved[method]; !ok {
			status, body, err := answer(method, "/api/projects/"+w.project+"/no-such-address")
			if err != nil {
				return err
			}
			unserved[method] = fmt.Sprint(status, body)
		}
		status, body, err := answer(method, path)
		if err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}
		if status == http.StatusMethodNotAllowed || fmt.Sprint(status, body) == unserved[method] || strings.Contains(path, "{") {
			missing = append(missing, fmt.Sprintf("%s %s (%d)", method, r[1], status))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s lists addresses that are not served: %v", document, missing)
	}
	return nil
}
