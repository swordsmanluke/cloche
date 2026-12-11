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
	"strings"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/draauth"
	"github.com/swordsmanluke/cloche/internal/intent"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/mcpauth"
	"github.com/swordsmanluke/cloche/internal/signal"
)

// The L1 steps run the real handler over HTTP on a real daemon, with a stand-in
// Docker and tracker; pages run their real scripts in jsdom.

const (
	sweptTask      = "cloche-sw1"
	sweptTaskTitle = "Sweep the old console"
	sweptRun       = "swept-run-1"
	sweptLiveRun   = "swept-run-live" // active, for the DRA and MCP credentials
	sweptRequire   = "Swept requirements stay listed by the command line."
)

var sweptSecret = []byte("swept-secret")

// sweptTracker is the daemon's task provider with the tracker phases answered
// in memory.
type sweptTracker struct {
	*adaptgrpc.ClocheServer
	slots *[]string
}

func (t sweptTracker) RunTrackerPhase(_ context.Context, _, slot string, _ map[string]string) (map[string]string, error) {
	*t.slots = append(*t.slots, slot)
	return map[string]string{"new_task_id": "new-1", "task_found": "true", "question_ids": "Q1"}, nil
}

type sweptAnswer struct {
	request string
	status  int
	body    string
}

type sweptPage struct {
	name, path string
	view       sweptView
}

type sweptView struct {
	H1, Text   string
	Rows       []string
	GraphNodes int
	Errors     []string
	Missing    []string
}

type sweptWorld struct {
	d       *systemtest.Daemon
	docker  *systemtest.Docker
	server  *httptest.Server
	tokens  *signal.TokenStore
	slots   []string
	project string
	pages   []sweptPage
	answers []sweptAnswer
	kept    map[string]string // container id -> run id
	cliDir  string
	cliOut  string
	cliErr  error

	logs      *logstream.Broadcaster
	tab       *sweptBrowser // the open Tasks tab (L2)
	unmatched []string      // removed selectors that match something (L2)
}

func (w *sweptWorld) close() {
	if w.tab != nil {
		w.tab.close()
	}
	if w.server != nil {
		w.server.Close()
	}
	if w.d != nil {
		w.d.Close()
	}
	if w.cliDir != "" {
		os.RemoveAll(w.cliDir)
	}
	*w = sweptWorld{}
}

func initConsoleRemovalL1Scenarios(ctx *godog.ScenarioContext, w *sweptWorld) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^a swept dashboard with a project "([^"]*)" that has tasks, runs, workflows and modules$`, w.dashboard)
	ctx.Step(`^the operator visits each of these swept dashboard pages:$`, w.visit)
	ctx.Step(`^each swept dashboard page shows its own content with no script errors$`, w.pagesShowContent)
	ctx.Step(`^no swept dashboard page asks the daemon for anything that is not found$`, w.nothingMissing)
	ctx.Step(`^a swept dashboard with a project "([^"]*)" that has intent requirements, run history and a retained container$`, w.withHistory)
	ctx.Step(`^these requests are made to the swept dashboard:$`, w.request)
	ctx.Step(`^every swept dashboard request is answered as not found or not allowed, with no data$`, w.allRefused)
	ctx.Step(`^the swept dashboard's retained container still exists$`, w.containerStillExists)
	ctx.Step(`^a swept dashboard with retained containers "([^"]*)" and "([^"]*)"$`, w.withContainers)
	ctx.Step(`^the operator deletes "([^"]*)" from the swept System page$`, w.deleteFromSystem)
	ctx.Step(`^a client deletes the container of the run that kept "([^"]*)" by its run address$`, w.deleteByRun)
	ctx.Step(`^the swept dashboard has removed containers "([^"]*)"$`, w.removed)
	ctx.Step(`^the swept System page lists no retained containers$`, w.noneListed)
	ctx.Step(`^these old addresses on the swept dashboard still redirect to a page that loads:$`, w.redirects)
	ctx.Step(`^the swept dashboard still accepts these machine requests:$`, w.machineRequests)
	ctx.Step(`^a swept project with recorded intent requirements$`, w.intentProject)
	ctx.Step(`^the user runs "([^"]*)" in the swept project$`, w.runCLI)
	ctx.Step(`^the swept command succeeds and lists the recorded requirements$`, w.cliListed)
	ctx.Step(`^these tracked documents mention no address of the dropped views:$`, sweptDocumentsClean)
	ctx.Step(`^no tracked document says the dropped views' addresses remain$`, sweptNoDocumentSaysTheyRemain)
}

// start serves a daemon with one project, wired as cmd/cloched wires it.
func (w *sweptWorld) start(project string) error {
	var err error
	if w.d, err = systemtest.New(web.DaemonInfo{Version: "v0.0.0", Addr: "localhost:8080"}); err != nil {
		return err
	}
	w.project, w.docker, w.kept = project, systemtest.NewDocker(), map[string]string{}
	if err := w.d.AddProject(systemtest.Project{Name: project, Tasks: []string{"cloche-ready1"}}); err != nil {
		return err
	}
	srv, store := w.d.Server, w.d.Store
	w.logs = logstream.NewBroadcaster()
	w.tokens = signal.NewTokenStore(filepath.Join(w.d.Root, "tokens"))
	h, err := web.NewHandler(store, store,
		web.WithTaskProvider(sweptTracker{srv, &w.slots}),
		web.WithTaskStore(store),
		web.WithActivityStore(store),
		web.WithLogStore(store),
		web.WithLogBroadcaster(w.logs),
		web.WithContainerManager(w.docker),
		web.WithOccupancyProvider(srv),
		web.WithOrchestrateFunc(func(ctx context.Context, dir string) (int, error) {
			_, err := srv.EnableLoop(ctx, &pb.EnableLoopRequest{ProjectDir: dir})
			return 1, err
		}),
		web.WithLoopStatusFunc(srv.LoopRunning),
		web.WithStopLoopFunc(srv.StopLoop),
		web.WithSignalIntake(w.tokens, &signal.Dispatcher{Store: store,
			Handler: func(context.Context, string, signal.Signal, *signal.InFlight) error { return nil }}),
		web.WithDRAAccess(sweptSecret),
		web.WithHelpMCP(sweptSecret, func(context.Context, string, string, string, string, []string, string) (string, string, bool, error) {
			return "", "", false, nil
		}),
	)
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	return nil
}

// dashboard adds a finished task with its run, and an active run.
func (w *sweptWorld) dashboard(project string) error {
	if err := w.start(project); err != nil {
		return err
	}
	ctx, dir, end := context.Background(), w.d.Dir(project), time.Now().Add(-time.Minute)
	if err := w.d.Store.SaveTask(ctx, &domain.Task{ID: sweptTask, Title: sweptTaskTitle, Source: domain.TaskSourceExternal, ProjectDir: dir, CreatedAt: end}); err != nil {
		return err
	}
	if err := w.d.Store.SaveAttempt(ctx, &domain.Attempt{ID: "swept-att-1", TaskID: sweptTask, StartedAt: end.Add(-time.Minute), Result: domain.AttemptResultSucceeded}); err != nil {
		return err
	}
	run := domain.NewRun(sweptRun, "main")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.AttemptID = dir, sweptTask, sweptTaskTitle, "swept-att-1"
	run.IsHost, run.State = true, domain.RunStateSucceeded
	run.StartedAt, run.CompletedAt = end.Add(-time.Minute), end
	if err := w.d.Store.CreateRun(ctx, run); err != nil {
		return err
	}
	live := domain.NewRun(sweptLiveRun, "main")
	live.ProjectDir, live.State, live.StartedAt = dir, domain.RunStateRunning, time.Now()
	return w.d.Store.CreateRun(ctx, live)
}

func (w *sweptWorld) keep(container string) error {
	run := "kept-" + container
	w.docker.Add(container, 1<<30)
	w.kept[container] = run
	return systemtest.SeedRun(context.Background(), w.d.Store, systemtest.Run{ID: run, ProjectDir: w.d.Dir(w.project),
		TaskID: "task-" + container, Container: container, State: domain.RunStateFailed, Kept: true, Ended: time.Now()})
}

func (w *sweptWorld) withHistory(project string) error {
	if err := w.dashboard(project); err != nil {
		return err
	}
	if err := sweptSaveRequirement(w.d.Dir(project)); err != nil {
		return err
	}
	return w.keep("cl-kept")
}

func (w *sweptWorld) withContainers(first, second string) error {
	if err := w.start("cloche"); err != nil {
		return err
	}
	if err := w.keep(first); err != nil {
		return err
	}
	return w.keep(second)
}

func sweptSaveRequirement(dir string) error {
	now := time.Now().UTC()
	return intent.NewStore(dir).SaveRequirement(&intent.Requirement{ID: "req-5e9d", Status: intent.StatusActive,
		Scope: intent.Scope{Level: intent.ScopeLevelProject}, Confidence: intent.ConfidenceHigh,
		Provenance: intent.Provenance{Kind: intent.ProvenanceUser}, Body: sweptRequire, Created: now, Updated: now})
}

func (w *sweptWorld) send(method, path, token, body string) (int, string, string, error) {
	req, err := http.NewRequest(method, w.server.URL+path, strings.NewReader(body))
	if err != nil {
		return 0, "", "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return 0, "", "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Request.URL.Path, err
}

// sweptDriver loads a served page in jsdom with its real scripts and reports
// what it shows, any script error and any request answered 404 or 405.
const sweptDriver = `
const { JSDOM, VirtualConsole } = require('jsdom');
const [base, path] = process.argv.slice(1);
const errors = [], missing = [];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
process.on('unhandledRejection', (e) => errors.push(String((e && e.stack) || e)));
let pending = 0;
const ask = async (u, o) => {
  pending++;
  try {
    const r = await fetch(new URL(u, base), o);
    if (r.status === 404 || r.status === 405) missing.push(((o && o.method) || 'GET') + ' ' + u + ' ' + r.status);
    return r;
  } finally { pending--; }
};
const stream = (u) => {
  const stop = new AbortController();
  ask(u, { signal: stop.signal }).then(() => stop.abort(), () => {});
};
(async () => {
  const html = await (await ask(path)).text();
  const virtualConsole = new VirtualConsole();
  virtualConsole.on('jsdomError', (e) => errors.push(String((e.detail && e.detail.stack) || e.message)));
  virtualConsole.on('error', (...a) => errors.push(a.join(' ')));
  const dom = new JSDOM(html, { url: base + path, runScripts: 'dangerously', virtualConsole });
  const w = dom.window, doc = w.document;
  w.fetch = ask;
  w.EventSource = function (u) { stream(u); this.addEventListener = () => {}; this.close = () => {}; };
  w.HTMLElement.prototype.scrollIntoView = function () {};
  for (const l of doc.querySelectorAll('link[href]')) await ask(l.getAttribute('href'));
  for (const s of [...doc.querySelectorAll('script[src]')]) {
    const run = doc.createElement('script');
    for (const a of s.attributes) if (a.name !== 'src') run.setAttribute(a.name, a.value);
    run.textContent = await (await ask(s.getAttribute('src'))).text();
    doc.body.appendChild(run);
  }
  do { await sleep(150); } while (pending > 0);
  const text = (e) => (e ? e.textContent.replace(/\s+/g, ' ').trim() : '');
  const body = doc.body.cloneNode(true);
  body.querySelectorAll('script').forEach((e) => e.remove());
  console.log(JSON.stringify({
    h1: text(doc.querySelector('h1')), text: text(body),
    rows: [...doc.querySelectorAll('.console-stack-row')].map(text),
    graphNodes: doc.querySelectorAll('#pw-graph [data-node]').length,
    errors, missing,
  }));
  process.exit(0);
})().catch((e) => { console.error(e.stack || e); process.exit(1); });
`

// node runs a jsdom driver script with args and decodes what it prints.
func (w *sweptWorld) node(script string, into any, args ...string) error {
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", append([]string{"-e", script}, args...)...)
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, stderr.String())
	}
	return json.Unmarshal(out, into)
}

func (w *sweptWorld) visit(table *godog.Table) error {
	base := "/" + w.project
	paths := map[string]string{
		"Status": "/", "Trends": "/trends", "System": "/system",
		"Tasks": base, "Workflows": base + "/workflows", "Modules": base + "/modules",
		"Task": base + "/tasks/" + sweptTask, "Run": base + "/tasks/" + sweptTask + "/runs/" + sweptRun,
	}
	for _, row := range table.Rows[1:] {
		page := sweptPage{name: row.Cells[0].Value, path: paths[row.Cells[0].Value]}
		if page.path == "" {
			return fmt.Errorf("unknown page %q", page.name)
		}
		if err := w.node(sweptDriver, &page.view, w.server.URL, page.path); err != nil {
			return err
		}
		w.pages = append(w.pages, page)
	}
	return nil
}

func (w *sweptWorld) pagesShowContent() error {
	if len(w.pages) == 0 {
		return fmt.Errorf("no page was visited")
	}
	for _, p := range w.pages {
		v := p.view
		ok := false
		switch p.name {
		case "Status", "Trends", "System":
			ok = v.H1 == p.name
		case "Tasks":
			ok = slices.ContainsFunc(v.Rows, func(r string) bool { return strings.Contains(r, sweptTaskTitle) })
		case "Workflows":
			ok = v.H1 == w.project && v.GraphNodes > 0
		case "Modules":
			ok = v.H1 == w.project && strings.Contains(v.Text, "beads-tasks")
		case "Task":
			ok = v.H1 == sweptTaskTitle
		case "Run":
			ok = v.H1 == sweptTaskTitle && strings.Contains(v.Text, sweptRun)
		}
		if !ok {
			return fmt.Errorf("%s (%s) lacks its content: h1 %q, rows %v, text %.600s", p.name, p.path, v.H1, v.Rows, v.Text)
		}
		if len(v.Errors) > 0 {
			return fmt.Errorf("%s (%s) has script errors: %v", p.name, p.path, v.Errors)
		}
	}
	return nil
}

func (w *sweptWorld) nothingMissing() error {
	for _, p := range w.pages {
		if len(p.view.Missing) > 0 {
			return fmt.Errorf("%s (%s) asked for what is not there: %v", p.name, p.path, p.view.Missing)
		}
	}
	return nil
}

func (w *sweptWorld) request(table *godog.Table) error {
	for _, row := range table.Rows[1:] {
		method, path := row.Cells[0].Value, row.Cells[1].Value
		status, body, _, err := w.send(method, path, "", "")
		if err != nil {
			return err
		}
		w.answers = append(w.answers, sweptAnswer{method + " " + path, status, body})
	}
	return nil
}

// A removed GET under /api falls through to the page routes, which answer 404
// {"error": ...}: "no data" means a JSON body carries nothing but an error.
func (w *sweptWorld) allRefused() error {
	if len(w.answers) == 0 {
		return fmt.Errorf("no request was made")
	}
	for _, a := range w.answers {
		if a.status != http.StatusNotFound && a.status != http.StatusMethodNotAllowed {
			return fmt.Errorf("%s answered %d: %.200s", a.request, a.status, a.body)
		}
		var fields map[string]any
		isError := json.Unmarshal([]byte(a.body), &fields) == nil && len(fields) == 1 && fields["error"] != nil
		if json.Valid([]byte(a.body)) && !isError {
			return fmt.Errorf("%s answered with data: %.200s", a.request, a.body)
		}
	}
	return nil
}

func (w *sweptWorld) containerStillExists() error {
	if !w.docker.Exists("cl-kept") || len(w.docker.Removed()) > 0 {
		return fmt.Errorf("the retained container was removed: %v", w.docker.Removed())
	}
	return nil
}

func (w *sweptWorld) deleteFromSystem(container string) error {
	var click systemClick
	if err := w.node(systemDriver, &click, w.server.URL, `[data-delete="`+container+`"]`, "accept"); err != nil {
		return err
	}
	if click.Error != "" || len(click.Requests) != 1 {
		return fmt.Errorf("delete from System: requests %v, error %q", click.Requests, click.Error)
	}
	return nil
}

func (w *sweptWorld) deleteByRun(container string) error {
	status, body, _, err := w.send("DELETE", "/api/runs/"+w.kept[container]+"/container", "", "")
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("delete by run: %d %s", status, body)
	}
	return err
}

func (w *sweptWorld) removed(list string) error {
	want := strings.Split(list, ", ")
	slices.Sort(want)
	if got := w.docker.Removed(); !slices.Equal(got, want) {
		return fmt.Errorf("removed %v, want %v", got, want)
	}
	return nil
}

func (w *sweptWorld) noneListed() error {
	status, body, _, err := w.send("GET", "/system", "", "")
	if err != nil {
		return err
	}
	if status != http.StatusOK || !strings.Contains(body, `id="retained"`) || strings.Contains(body, "data-container=") {
		return fmt.Errorf("System (%d) still lists retained containers", status)
	}
	return nil
}

func (w *sweptWorld) redirects(table *godog.Table) error {
	ids := strings.NewReplacer("{run}", sweptRun, "{task}", sweptTask)
	for _, row := range table.Rows[1:] {
		old := ids.Replace(row.Cells[0].Value)
		status, _, landed, err := w.send("GET", old, "", "")
		if err != nil {
			return err
		}
		if status != http.StatusOK || landed == old {
			return fmt.Errorf("%s landed on %s with %d", old, landed, status)
		}
	}
	return nil
}

func (w *sweptWorld) machineRequests(table *godog.Table) error {
	dir := w.d.Dir(w.project)
	token, err := w.tokens.Get(dir)
	if err != nil {
		return err
	}
	base := "/api/projects/" + w.project
	requests := map[string]struct{ method, path, token, body, want string }{
		"DRA": {"GET", "/api/dra/runs", draauth.Token(sweptSecret, draauth.Claims{RunID: sweptLiveRun, Project: dir, DRA: "swept"}), "", sweptLiveRun},
		"signal": {"POST", base + "/signals", token,
			`{"source":"ci-main","key":"main-red","severity":"urgent","title":"main is red"}`, ""},
		"question":    {"POST", base + "/questions/ask", token, `{"file":{"title":"q"},"no_judge":true}`, "Q1"},
		"task create": {"POST", base + "/tasks/create", token, `{"inputs":{"title":"t"}}`, "new-1"},
		"task update": {"POST", base + "/tasks/update", token, `{"inputs":{"action":"update"}}`, "task_found"},
		"trigger":     {"POST", base + "/trigger", "", "", `"dispatched":1`},
		"MCP": {"POST", "/mcp?run_id=" + sweptLiveRun, mcpauth.Token(sweptSecret, sweptLiveRun),
			`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "ask_user"},
	}
	for _, row := range table.Rows[1:] {
		r, ok := requests[row.Cells[0].Value]
		if !ok {
			return fmt.Errorf("unknown machine request %q", row.Cells[0].Value)
		}
		status, body, _, err := w.send(r.method, r.path, r.token, r.body)
		if err != nil {
			return err
		}
		if status < 200 || status > 299 || !strings.Contains(body, r.want) {
			return fmt.Errorf("%s: %s %s answered %d: %s", row.Cells[0].Value, r.method, r.path, status, body)
		}
	}
	return nil
}

func (w *sweptWorld) intentProject() error {
	var err error
	if w.cliDir, err = os.MkdirTemp("", "cloche-swept-"); err != nil {
		return err
	}
	return sweptSaveRequirement(w.cliDir)
}

func (w *sweptWorld) runCLI(command string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, strings.Fields(command)[1:]...)
	cmd.Dir = w.cliDir
	cmd.Env = append(os.Environ(), "HOME="+filepath.Join(w.cliDir, "home"))
	out, err := cmd.CombinedOutput()
	w.cliOut, w.cliErr = string(out), err
	return nil
}

func (w *sweptWorld) cliListed() error {
	if w.cliErr != nil || !strings.Contains(w.cliOut, "req-5e9d") {
		return fmt.Errorf("cloche intent list: %v\n%s", w.cliErr, w.cliOut)
	}
	return nil
}

// sweptDroppedAddress matches an HTTP address of a dropped view, but not the
// .cloche/intent/ files or the /system container routes.
var sweptDroppedAddress = regexp.MustCompile(`(/api/projects/[^/\s` + "`" + `]+|\.\.\.)/(ledger|intent|containers)\b|/api/containers\b`)

// sweptTracked reads the tracked files matching the pathspecs.
func sweptTracked(pathspecs ...string) (map[string]string, error) {
	cmd := exec.Command("git", append([]string{"ls-files", "-z", "--"}, pathspecs...)...)
	cmd.Dir = ".."
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	files := map[string]string{}
	for _, path := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		b, err := os.ReadFile(filepath.Join("..", path))
		if err != nil {
			return nil, err
		}
		files[path] = string(b)
	}
	return files, nil
}

func sweptDocumentsClean(table *godog.Table) error {
	for _, row := range table.Rows[1:] {
		doc := row.Cells[0].Value
		files, err := sweptTracked(doc)
		if err != nil {
			return err
		}
		text, ok := files[doc]
		if !ok {
			return fmt.Errorf("%s is not tracked", doc)
		}
		if m := sweptDroppedAddress.FindString(text); m != "" {
			return fmt.Errorf("%s still mentions %s", doc, m)
		}
	}
	return nil
}

// Design records under docs/plans and the changelogs describe the past, so they
// are left alone.
func sweptNoDocumentSaysTheyRemain() error {
	files, err := sweptTracked("README.md", "docs/*.md", ":!docs/plans", ":!docs/CHANGELOG-DETAILED.md")
	if err != nil {
		return err
	}
	remain := regexp.MustCompile(`(Requirements|Ledger|Containers) (and \w+ )?views?[^.]*\.?[^.]*endpoints remain`)
	for path, text := range files {
		flat := strings.Join(strings.Fields(text), " ")
		if m := sweptDroppedAddress.FindString(flat); m != "" {
			return fmt.Errorf("%s still mentions %s", path, m)
		}
		if m := remain.FindString(flat); m != "" {
			return fmt.Errorf("%s says %q", path, m)
		}
	}
	return nil
}
