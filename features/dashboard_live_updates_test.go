package features_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initDashboardLiveUpdatesScenarios) }

// pollWait is longer than the page's refresh interval (3s), so one wait lets
// the page fetch once.
const pollWait = 3500

type dluRunning struct {
	Key, Title, Step, InStep, Elapsed string
	Cancel                            bool
}

type dluRecent struct{ ID, Outcome, Title string }

type dluState struct {
	Marker           string
	Running          []dluRunning
	Queued           []string
	Attention        []string
	Recent           []dluRecent
	FocusedMarked    bool
	MarkedNodeSame   bool
	ScrollTo         int
	ScrollTopWrites  int
	ScrollTop        int
	Reloads          int
	Requests         int
	Inflight         int
	Streams          int
	PendingTimers    int
	Hidden           bool
	Errors           []string
	RunningHeading   string
	AttentionPresent bool
}

// dluWorld serves the real handler over an in-memory store and a mutable
// status snapshot, and drives the real page in jsdom (the driver script).
type dluWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	root   string
	dir    string
	slug   string

	mu    sync.Mutex
	snap  web.StatusSnapshot
	items []attention.Item

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	state  dluState
	before dluState // the state recorded by a step, for before/after checks
	doc    string
}

func (w *dluWorld) StatusRuns(context.Context) web.StatusSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.snap
	s.Running = append([]web.StatusRunningRun(nil), w.snap.Running...)
	s.Queued = append([]web.StatusQueuedRun(nil), w.snap.Queued...)
	return s
}

func (w *dluWorld) AttentionSnapshot(string) attention.Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	return attention.Snapshot{Items: append([]attention.Item(nil), w.items...)}
}

func (w *dluWorld) close() {
	if w.cmd != nil {
		fmt.Fprintln(w.stdin, `{"cmd":"quit"}`)
		w.stdin.Close()
		w.cmd.Wait()
	}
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

func (w *dluWorld) setup() error {
	if w.server != nil {
		return nil
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store, w.slug = store, "demo"
	if w.root, err = os.MkdirTemp("", "dlu"); err != nil {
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
	h, err := web.NewHandler(store, store, web.WithTaskStore(store), web.WithStatusRuns(w), web.WithAttentionProvider(w),
		web.WithLoopStatusFunc(func(string) bool { return true }), web.WithTasksLoadBudget(2*time.Second))
	if err != nil {
		return err
	}
	w.server = httptest.NewServer(h)
	return nil
}

// finishedRun stores a finished run of task id, with the task and its attempt.
func (w *dluWorld) finishedRun(id string, state domain.RunState) error {
	ctx := context.Background()
	end := time.Now()
	task := &domain.Task{ID: id, Title: "Title of " + id, Source: domain.TaskSourceExternal, ProjectDir: w.dir, CreatedAt: end.Add(-time.Hour)}
	if err := w.store.SaveTask(ctx, task); err != nil {
		return err
	}
	result := domain.AttemptResultSucceeded
	if state != domain.RunStateSucceeded {
		result = domain.AttemptResultFailed
	}
	att := &domain.Attempt{ID: id + "-att", TaskID: id, StartedAt: end.Add(-10 * time.Minute), Result: result}
	if err := w.store.SaveAttempt(ctx, att); err != nil {
		return err
	}
	run := domain.NewRun(id+"-run", "develop")
	run.ProjectDir, run.TaskID, run.TaskTitle, run.AttemptID, run.State = w.dir, id, task.Title, att.ID, state
	run.StartedAt, run.CompletedAt = end.Add(-10*time.Minute), end
	return w.store.CreateRun(ctx, run)
}

func (w *dluWorld) running(id, step string, elapsed time.Duration) web.StatusRunningRun {
	return web.StatusRunningRun{RunID: id + "-run", TaskTitle: "Title of " + id, TaskID: id, Project: w.slug, Workflow: "develop",
		CurrentStep: step, InStep: 30 * time.Second, Elapsed: elapsed, Attempt: 1}
}

func (w *dluWorld) addRunning(id, step string, elapsed time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.snap.Slots = 4
	w.snap.Running = append(w.snap.Running, w.running(id, step, elapsed))
}

func (w *dluWorld) removeRunning(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, r := range w.snap.Running {
		if r.TaskID == id {
			w.snap.Running = append(w.snap.Running[:i], w.snap.Running[i+1:]...)
			return
		}
	}
}

func (w *dluWorld) setStep(id, step string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.snap.Running {
		if w.snap.Running[i].TaskID == id {
			w.snap.Running[i].CurrentStep = step
		}
	}
}

// ---- driver ----

type dluReply struct {
	OK    bool     `json:"ok"`
	Error string   `json:"error"`
	State *dluWire `json:"state"`
}

type dluWire struct {
	Marker  string `json:"marker"`
	Running []struct {
		Key     string `json:"key"`
		Title   string `json:"title"`
		Step    string `json:"step"`
		InStep  string `json:"inStep"`
		Elapsed string `json:"elapsed"`
		Cancel  bool   `json:"cancel"`
	} `json:"running"`
	Queued    []string `json:"queued"`
	Attention []string `json:"attention"`
	Recent    []struct {
		ID      string `json:"id"`
		Outcome string `json:"outcome"`
		Title   string `json:"title"`
	} `json:"recent"`
	FocusedMarked    bool     `json:"focusedMarked"`
	MarkedNodeSame   bool     `json:"markedNodeSame"`
	ScrollTo         int      `json:"scrollTo"`
	ScrollTopWrites  int      `json:"scrollTopWrites"`
	ScrollTop        int      `json:"scrollTop"`
	Reloads          int      `json:"reloads"`
	Requests         int      `json:"requests"`
	Inflight         int      `json:"inflight"`
	Streams          int      `json:"streams"`
	PendingTimers    int      `json:"pendingTimers"`
	Hidden           bool     `json:"hidden"`
	Errors           []string `json:"errors"`
	RunningHeading   string   `json:"runningHeading"`
	AttentionPresent bool     `json:"attentionPresent"`
}

func (w *dluWorld) start() error {
	node, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("node is not installed: install Node.js 18+ to run the live updates driver: %w", err)
	}
	dir, err := filepath.Abs("../internal/adapters/web")
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "jsdom")); err != nil {
		return fmt.Errorf("jsdom is missing: run `npm install` in internal/adapters/web: %w", err)
	}
	w.cmd = exec.Command(node, "live-updates-scenario-driver.js")
	w.cmd.Dir = dir
	w.cmd.Env = append(os.Environ(), "TZ=UTC")
	w.cmd.Stderr = os.Stderr
	if w.stdin, err = w.cmd.StdinPipe(); err != nil {
		return err
	}
	out, err := w.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	w.stdout = bufio.NewReaderSize(out, 1<<20)
	return w.cmd.Start()
}

func (w *dluWorld) send(cmd map[string]any) error {
	line, _ := json.Marshal(cmd)
	if _, err := fmt.Fprintln(w.stdin, string(line)); err != nil {
		return err
	}
	raw, err := w.stdout.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("driver: %w", err)
	}
	var rep dluReply
	if err := json.Unmarshal(raw, &rep); err != nil {
		return fmt.Errorf("driver reply %q: %w", raw, err)
	}
	if !rep.OK {
		return fmt.Errorf("driver: %s", rep.Error)
	}
	if rep.State != nil {
		w.state = convertDluState(rep.State)
	}
	return nil
}

func convertDluState(in *dluWire) dluState {
	s := dluState{Marker: in.Marker, Queued: in.Queued, Attention: in.Attention, FocusedMarked: in.FocusedMarked,
		MarkedNodeSame: in.MarkedNodeSame, ScrollTo: in.ScrollTo, ScrollTopWrites: in.ScrollTopWrites, ScrollTop: in.ScrollTop,
		Reloads: in.Reloads, Requests: in.Requests, Inflight: in.Inflight, Streams: in.Streams, PendingTimers: in.PendingTimers,
		Hidden: in.Hidden, Errors: in.Errors, RunningHeading: in.RunningHeading, AttentionPresent: in.AttentionPresent}
	for _, r := range in.Running {
		s.Running = append(s.Running, dluRunning{Key: r.Key, Title: r.Title, Step: r.Step, InStep: r.InStep, Elapsed: r.Elapsed, Cancel: r.Cancel})
	}
	for _, r := range in.Recent {
		s.Recent = append(s.Recent, dluRecent{ID: r.ID, Outcome: r.Outcome, Title: r.Title})
	}
	return s
}

// openPage opens path in the browser and lets the page settle.
func (w *dluWorld) openPage(path string) error {
	if err := w.setup(); err != nil {
		return err
	}
	if w.cmd == nil {
		if err := w.start(); err != nil {
			return err
		}
	}
	if err := w.send(map[string]any{"cmd": "open", "url": w.server.URL + path}); err != nil {
		return err
	}
	if len(w.state.Errors) > 0 {
		return fmt.Errorf("the page raised errors: %v", w.state.Errors)
	}
	return nil
}

func (w *dluWorld) wait(ms int) error { return w.send(map[string]any{"cmd": "advance", "ms": ms}) }

func (w *dluWorld) findRunning(id string) *dluRunning {
	for i := range w.state.Running {
		if w.state.Running[i].Key == "run:"+id {
			return &w.state.Running[i]
		}
	}
	return nil
}

func (w *dluWorld) inRecent(id string) bool {
	for _, r := range w.state.Recent {
		if r.ID == id {
			return true
		}
	}
	return false
}

func (w *dluWorld) notReloaded() error {
	if w.state.Marker != "same-page" || w.state.Reloads != 0 {
		return fmt.Errorf("the page was reloaded (marker %q, %d reloads)", w.state.Marker, w.state.Reloads)
	}
	return nil
}

// ---- steps ----

func (w *dluWorld) statusOpenEmpty() error { return w.openPage("/") }

func (w *dluWorld) aTaskStarts() error {
	w.addRunning("t1", "implement", 5*time.Minute)
	return w.wait(pollWait)
}

func (w *dluWorld) runningShowsRow() error {
	if r := w.findRunning("t1"); r == nil || r.Title != "Title of t1" {
		return fmt.Errorf("the Running table has no row for t1: %+v", w.state.Running)
	}
	return nil
}

func (w *dluWorld) statusOpenStep() error {
	if err := w.setup(); err != nil {
		return err
	}
	w.addRunning("t1", "implement", 5*time.Minute)
	w.addRunning("t2", "test", 6*time.Minute)
	if err := w.openPage("/"); err != nil {
		return err
	}
	if r := w.findRunning("t1"); r == nil || r.Step != "implement" {
		return fmt.Errorf("t1 is not shown on step implement: %+v", w.state.Running)
	}
	return nil
}

func (w *dluWorld) scrollAndFocus() error {
	if err := w.send(map[string]any{"cmd": "mark"}); err != nil {
		return err
	}
	if !w.state.FocusedMarked || w.state.ScrollTop != 420 {
		return fmt.Errorf("could not focus a link and scroll (focused=%v scrollTop=%d)", w.state.FocusedMarked, w.state.ScrollTop)
	}
	return nil
}

func (w *dluWorld) taskMovesToReview() error {
	w.setStep("t1", "review")
	return w.wait(pollWait)
}

func (w *dluWorld) rowShowsReview() error {
	if r := w.findRunning("t1"); r == nil || r.Step != "review" {
		return fmt.Errorf("t1's row does not show step review: %+v", w.state.Running)
	}
	return nil
}

func (w *dluWorld) scrollAndFocusUnchanged() error {
	s := w.state
	if !s.FocusedMarked || !s.MarkedNodeSame {
		return fmt.Errorf("the focused link was replaced or lost its focus (focused=%v same node=%v)", s.FocusedMarked, s.MarkedNodeSame)
	}
	if s.ScrollTo != 0 || s.ScrollTopWrites != 0 || s.ScrollTop != 420 {
		return fmt.Errorf("the scroll position changed (scrollTo=%d writes=%d top=%d)", s.ScrollTo, s.ScrollTopWrites, s.ScrollTop)
	}
	return w.notReloaded()
}

func (w *dluWorld) statusOpenRunning() error {
	if err := w.setup(); err != nil {
		return err
	}
	w.addRunning("t1", "implement", 5*time.Minute)
	if err := w.openPage("/"); err != nil {
		return err
	}
	if w.findRunning("t1") == nil {
		return fmt.Errorf("t1 is not in the Running table: %+v", w.state.Running)
	}
	return nil
}

func (w *dluWorld) finishTask(state domain.RunState) error {
	w.removeRunning("t1")
	if err := w.finishedRun("t1", state); err != nil {
		return err
	}
	return w.wait(pollWait)
}

func (w *dluWorld) taskFinishes() error  { return w.finishTask(domain.RunStateSucceeded) }
func (w *dluWorld) taskCancelled() error { return w.finishTask(domain.RunStateCancelled) }

func (w *dluWorld) notRunning() error {
	if w.findRunning("t1") != nil {
		return fmt.Errorf("t1 is still in the Running table: %+v", w.state.Running)
	}
	return w.notReloaded()
}

func (w *dluWorld) inRecentList() error {
	if !w.inRecent("t1") {
		return fmt.Errorf("t1 is not in Recent: %+v", w.state.Recent)
	}
	return nil
}

func (w *dluWorld) emptyAttention() error {
	if err := w.openPage("/"); err != nil {
		return err
	}
	if len(w.state.Attention) != 0 {
		return fmt.Errorf("Needs attention is not empty: %v", w.state.Attention)
	}
	return nil
}

func (w *dluWorld) taskNeedsAttention() error {
	if err := w.finishedRun("broken", domain.RunStateFailed); err != nil {
		return err
	}
	w.mu.Lock()
	w.items = append(w.items, attention.Item{Kind: attention.KindRepeatFailure, ProjectDir: w.dir, TaskID: "broken", RunID: "broken-run",
		Reason: "3 consecutive failed attempts, task still open in tracker", Since: time.Now().Add(-5 * time.Minute),
		Actions: []string{"release"}, Key: "repeat-failure:broken"})
	w.mu.Unlock()
	return w.wait(pollWait)
}

func (w *dluWorld) attentionLists() error {
	for _, a := range w.state.Attention {
		if strings.Contains(a, "Title of broken") {
			return w.notReloaded()
		}
	}
	return fmt.Errorf("Needs attention does not list the task: %v", w.state.Attention)
}

func (w *dluWorld) tabOpen() error {
	if err := w.setup(); err != nil {
		return err
	}
	w.mu.Lock()
	w.snap.Slots = 4
	w.snap.Queued = append(w.snap.Queued, web.StatusQueuedRun{TaskID: "q1", TaskTitle: "Title of q1", Project: w.slug, ProjectSlug: w.slug})
	w.mu.Unlock()
	w.addRunning("r1", "implement", 5*time.Minute)
	if err := w.openPage("/" + w.slug); err != nil {
		return err
	}
	if len(w.state.Queued) != 1 || w.findRunning("r1") == nil {
		return fmt.Errorf("the tab does not show one queued and one running task: queued=%v running=%+v", w.state.Queued, w.state.Running)
	}
	return nil
}

func (w *dluWorld) queuedStartsRunningFinishes() error {
	w.mu.Lock()
	w.snap.Queued = nil
	w.mu.Unlock()
	w.addRunning("q1", "implement", 0)
	w.removeRunning("r1")
	if err := w.finishedRun("r1", domain.RunStateSucceeded); err != nil {
		return err
	}
	return w.wait(pollWait)
}

func (w *dluWorld) queuedGone() error {
	if len(w.state.Queued) != 0 {
		return fmt.Errorf("the queued list still shows: %v", w.state.Queued)
	}
	return nil
}

func (w *dluWorld) runningShowsStarted() error {
	if w.findRunning("q1") == nil {
		return fmt.Errorf("Running does not show q1: %+v", w.state.Running)
	}
	if w.findRunning("r1") != nil {
		return fmt.Errorf("Running still shows r1: %+v", w.state.Running)
	}
	return nil
}

func (w *dluWorld) finishedUnderRecent() error {
	if !w.inRecent("r1") {
		return fmt.Errorf("r1 is not under Recent: %+v", w.state.Recent)
	}
	return nil
}

func (w *dluWorld) statusElapsed2m() error {
	if err := w.setup(); err != nil {
		return err
	}
	w.addRunning("t1", "implement", 2*time.Minute)
	if err := w.openPage("/"); err != nil {
		return err
	}
	if r := w.findRunning("t1"); r == nil || r.Elapsed != "2m 00s" {
		return fmt.Errorf("elapsed is not 2m 00s: %+v", w.state.Running)
	}
	return nil
}

func (w *dluWorld) fiveSecondsPass() error { return w.wait(5000) }

func (w *dluWorld) elapsedAdvanced() error {
	r := w.findRunning("t1")
	if r == nil {
		return fmt.Errorf("t1 is not running")
	}
	m := regexp.MustCompile(`^(\d+)m (\d+)s$`).FindStringSubmatch(r.Elapsed)
	if m == nil {
		return fmt.Errorf("elapsed %q is not in m ss form", r.Elapsed)
	}
	min, _ := strconv.Atoi(m[1])
	sec, _ := strconv.Atoi(m[2])
	if got := min*60 + sec - 120; got < 4 || got > 6 {
		return fmt.Errorf("elapsed advanced by %ds (%s), want about 5", got, r.Elapsed)
	}
	return nil
}

func (w *dluWorld) receivingUpdates() error {
	if err := w.statusOpenStep(); err != nil {
		return err
	}
	before := w.state.Requests
	w.setStep("t1", "test")
	if err := w.wait(pollWait); err != nil {
		return err
	}
	if r := w.findRunning("t1"); w.state.Requests <= before || r == nil || r.Step != "test" {
		return fmt.Errorf("the page is not receiving updates (requests %d -> %d): %+v", before, w.state.Requests, w.state.Running)
	}
	return nil
}

func (w *dluWorld) tabHidden() error { return w.send(map[string]any{"cmd": "visible", "value": false}) }

func (w *dluWorld) noPollingWhileHidden() error {
	if !w.state.Hidden {
		return fmt.Errorf("the tab is not hidden")
	}
	w.before = w.state
	w.setStep("t1", "never-shown")
	if err := w.wait(60000); err != nil {
		return err
	}
	if w.state.Requests != w.before.Requests {
		return fmt.Errorf("the hidden page made %d requests", w.state.Requests-w.before.Requests)
	}
	if w.state.Inflight != 0 || w.state.Streams != 0 || w.state.PendingTimers != 0 {
		return fmt.Errorf("the hidden page holds work: inflight=%d streams=%d timers=%d", w.state.Inflight, w.state.Streams, w.state.PendingTimers)
	}
	if r := w.findRunning("t1"); r == nil || r.Step == "never-shown" {
		return fmt.Errorf("the hidden page changed anyway: %+v", w.state.Running)
	}
	return nil
}

func (w *dluWorld) tabVisible() error { return w.send(map[string]any{"cmd": "visible", "value": true}) }

func (w *dluWorld) fetchesAndResumes() error {
	// Straight away, without waiting out a refresh interval.
	if r := w.findRunning("t1"); w.state.Requests <= w.before.Requests || r == nil || r.Step != "never-shown" {
		return fmt.Errorf("the page did not fetch the current state when shown (requests %d -> %d): %+v", w.before.Requests, w.state.Requests, w.state.Running)
	}
	w.setStep("t1", "after-resume")
	if err := w.wait(pollWait); err != nil {
		return err
	}
	if r := w.findRunning("t1"); r == nil || r.Step != "after-resume" {
		return fmt.Errorf("live updates did not resume: %+v", w.state.Running)
	}
	return nil
}

// ---- code and docs inspection ----

func (w *dluWorld) readTracked(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join("..", rel))
	return string(b), err
}

var dluScripts = map[string]string{}

func (w *dluWorld) inspectionSetup() error {
	for _, rel := range []string{"internal/adapters/web/templates/status.html", "internal/adapters/web/templates/project_tasks.html",
		"internal/adapters/web/static/project-tasks.js", "internal/adapters/web/handler_status_live.go"} {
		s, err := w.readTracked(rel)
		if err != nil {
			return err
		}
		dluScripts[rel] = s
	}
	return nil
}

func (w *dluWorld) inspect() error { return w.inspectionSetup() }

func (w *dluWorld) reusesExisting() error {
	web := "internal/adapters/web/"
	for _, tpl := range []string{"templates/status.html", "templates/project_tasks.html"} {
		if !strings.Contains(dluScripts[web+tpl], `/static/project-tasks.js`) {
			return fmt.Errorf("%s does not load static/project-tasks.js", tpl)
		}
	}
	js := dluScripts[web+"static/project-tasks.js"]
	for _, want := range []string{"tasks-live", "win.location.pathname", "visibilitychange", "live-ticks"} {
		if !strings.Contains(js, want) {
			return fmt.Errorf("project-tasks.js does not contain %q", want)
		}
	}
	if !strings.Contains(dluScripts[web+"handler_status_live.go"], "func (h *Handler) liveStatusRuns") {
		return fmt.Errorf("the Status live data builder is gone")
	}
	// The Status page's data still comes from it, not from a new source.
	out, err := exec.Command("git", "-C", "..", "grep", "-n", "liveStatusRuns", "--", "internal/adapters/web/handler_status.go").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "liveStatusRuns") {
		return fmt.Errorf("handler_status.go no longer reads liveStatusRuns: %s", out)
	}
	return nil
}

func (w *dluWorld) noThirdMechanism() error {
	// No stream, socket or interval in the scripts, templates and handlers of the two pages.
	for _, pat := range []string{`EventSource|WebSocket|text/event-stream|setInterval\(`} {
		out, err := exec.Command("git", "-C", "..", "grep", "-nE", pat, "--", "internal/adapters/web/static/project-tasks.js", "internal/adapters/web/static/status.js", "internal/adapters/web/static/status-recent.js", "internal/adapters/web/static/status-recent-boot.js", "internal/adapters/web/templates/status.html", "internal/adapters/web/templates/project_tasks.html", "internal/adapters/web/templates/task_sections.html", "internal/adapters/web/handler_status.go", "internal/adapters/web/handler_status_live.go", "internal/adapters/web/handler_project_tasks.go").CombinedOutput()
		if err == nil {
			return fmt.Errorf("found a streaming or interval mechanism:\n%s", out)
		}
	}
	// The scripts that poll the page's own HTML: only project-tasks.js.
	out, err := exec.Command("git", "-C", "..", "grep", "-l", "visibilitychange", "--", "internal/adapters/web/static", "internal/adapters/web/templates").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "internal/adapters/web/static/project-tasks.js" {
		return fmt.Errorf("visibility handling lives outside project-tasks.js: %s", out)
	}
	return nil
}

func (w *dluWorld) docOpen() error {
	var err error
	w.doc, err = w.readTracked("docs/web-dashboard.md")
	return err
}

func (w *dluWorld) docLookup() error {
	i := strings.Index(w.doc, "### Live updates")
	if i < 0 {
		return fmt.Errorf("docs/web-dashboard.md has no Live updates section")
	}
	sec := w.doc[i+len("### Live updates"):]
	if j := strings.Index(sec, "\n#"); j >= 0 {
		sec = sec[:j]
	}
	w.doc = sec
	return nil
}

func (w *dluWorld) docSays() error {
	d := strings.ToLower(w.doc)
	for _, want := range []string{"status page", "tasks tab", "update live", "hidden", "no manual reload"} {
		if !strings.Contains(d, want) {
			return fmt.Errorf("the Live updates section does not mention %q", want)
		}
	}
	return nil
}

func initDashboardLiveUpdatesScenarios(ctx *godog.ScenarioContext) {
	w := &dluWorld{}
	reset := func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.close()
		*w = dluWorld{}
		return c, nil
	}
	ctx.Before(reset)
	ctx.After(func(c context.Context, s *godog.Scenario, _ error) (context.Context, error) { return reset(c, s) })

	ctx.Step(`^the\ Status\ page\ is\ open\ in\ a\ browser\ with\ no\ task\ running$`, w.statusOpenEmpty)
	ctx.Step(`^a\ task\ starts\ running$`, w.aTaskStarts)
	ctx.Step(`^the\ Running\ table\ shows\ a\ row\ for\ that\ task$`, w.runningShowsRow)
	ctx.Step(`^the\ page\ was\ not\ reloaded$`, w.notReloaded)
	ctx.Step(`^the\ Status\ page\ is\ open\ showing\ a\ running\ task\ on\ step\ "implement"$`, w.statusOpenStep)
	ctx.Step(`^the\ user\ has\ scrolled\ down\ and\ focused\ a\ link\ in\ another\ row$`, w.scrollAndFocus)
	ctx.Step(`^the\ task\ moves\ to\ step\ "review"$`, w.taskMovesToReview)
	ctx.Step(`^the\ task's\ row\ shows\ step\ "review"$`, w.rowShowsReview)
	ctx.Step(`^the\ scroll\ position\ and\ the\ focused\ element\ are\ unchanged$`, w.scrollAndFocusUnchanged)
	ctx.Step(`^the\ Status\ page\ is\ open\ showing\ a\ running\ task$`, w.statusOpenRunning)
	ctx.Step(`^the\ task\ finishes$`, w.taskFinishes)
	ctx.Step(`^the\ task\ is\ no\ longer\ in\ the\ Running\ table$`, w.notRunning)
	ctx.Step(`^the\ task\ appears\ in\ the\ Recent\ list$`, w.inRecentList)
	ctx.Step(`^the\ task\ is\ cancelled$`, w.taskCancelled)
	ctx.Step(`^the\ Status\ page\ is\ open\ with\ an\ empty\ Needs\ attention\ section$`, w.emptyAttention)
	ctx.Step(`^a\ task\ fails\ and\ needs\ attention$`, w.taskNeedsAttention)
	ctx.Step(`^the\ Needs\ attention\ section\ lists\ that\ task$`, w.attentionLists)
	ctx.Step(`^a\ project's\ Tasks\ tab\ is\ open\ showing\ a\ queued\ task\ and\ a\ running\ task$`, w.tabOpen)
	ctx.Step(`^the\ queued\ task\ starts\ and\ the\ running\ task\ finishes$`, w.queuedStartsRunningFinishes)
	ctx.Step(`^the\ queued\ list\ no\ longer\ shows\ the\ started\ task$`, w.queuedGone)
	ctx.Step(`^the\ Running\ section\ shows\ the\ started\ task$`, w.runningShowsStarted)
	ctx.Step(`^the\ finished\ task\ is\ shown\ under\ Recent$`, w.finishedUnderRecent)
	ctx.Step(`^the\ Status\ page\ is\ open\ showing\ a\ running\ task\ with\ elapsed\ time\ "2m\ 00s"$`, w.statusElapsed2m)
	ctx.Step(`^5\ seconds\ pass\ with\ no\ change\ on\ the\ server$`, w.fiveSecondsPass)
	ctx.Step(`^the\ task's\ elapsed\ time\ has\ advanced\ by\ about\ 5\ seconds$`, w.elapsedAdvanced)
	ctx.Step(`^the\ Status\ page\ is\ open\ and\ receiving\ live\ updates$`, w.receivingUpdates)
	ctx.Step(`^the\ browser\ tab\ becomes\ hidden$`, w.tabHidden)
	ctx.Step(`^the\ page\ makes\ no\ further\ polling\ requests\ and\ holds\ no\ open\ stream$`, w.noPollingWhileHidden)
	ctx.Step(`^the\ browser\ tab\ becomes\ visible\ again$`, w.tabVisible)
	ctx.Step(`^the\ page\ fetches\ the\ current\ state\ and\ live\ updates\ resume$`, w.fetchesAndResumes)
	ctx.Step(`^the\ dashboard's\ static\ scripts\ and\ handlers$`, w.inspect)
	ctx.Step(`^the\ live\ update\ code\ for\ both\ pages\ is\ inspected$`, w.inspectionSetup)
	ctx.Step(`^the\ Tasks\ tab\ reuses\ the\ existing\ project\-tasks\ polling\ and\ the\ Status\ live\ endpoint$`, w.reusesExisting)
	ctx.Step(`^no\ third\ update\ mechanism\ is\ added$`, w.noThirdMechanism)
	ctx.Step(`^docs/web\-dashboard\.md$`, w.docOpen)
	ctx.Step(`^a\ reader\ looks\ for\ how\ the\ Status\ page\ and\ Tasks\ tab\ refresh$`, w.docLookup)
	ctx.Step(`^it\ says\ both\ update\ live,\ pause\ while\ the\ tab\ is\ hidden,\ and\ need\ no\ manual\ reload$`, w.docSays)
}
