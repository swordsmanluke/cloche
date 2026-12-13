package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for run_page_logs_tab.feature. Each scenario seeds a real
// run (captures and the attempt's full.log, as the daemon writes them), serves
// the Run page and the logs API through the real handler, then runs the page's
// real static scripts in jsdom with fetch pointed at that server. The page's
// own requests to /api/attempts/{id}/logs are therefore answered by the real
// API, so lines, step_starts, a failing API and the 100-line window are not
// faked. Layout facts (220px sidebar, bars, backgrounds) are read from the
// real stylesheet, since jsdom does not lay out.

// logsDriver replays user actions on the page. Environment: BASE (server),
// URL (the page address the viewer opened), MODE ("hang" = the logs API never
// answers).
const logsDriver = `
const { JSDOM } = require('jsdom');
const fs = require('fs');
const [htmlPath, scripts, actionsJSON] = process.argv.slice(1);
const base = process.env.BASE;
const dom = new JSDOM(fs.readFileSync(htmlPath, 'utf8'), { url: process.env.URL, runScripts: 'outside-only', pretendToBeVisual: true });
const w = dom.window;
const scrolled = [];
const copied = [];
Object.defineProperty(w.navigator, 'clipboard', { value: { writeText: (u) => { copied.push(u); return Promise.resolve(); } } });
w.Element.prototype.scrollIntoView = function () { scrolled.push(this.textContent.trim()); };
w.fetch = process.env.MODE === 'hang' ? () => new Promise(() => {}) : (u, o) => fetch(new URL(u, base), o);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
(async () => {
  for (const s of scripts.split(',')) w.eval(fs.readFileSync(s, 'utf8'));
  await sleep(200);
  const tabEl = (label) => [...w.document.querySelectorAll('[role="tab"]')].find((t) => t.textContent.trim() === label);
  for (const a of JSON.parse(actionsJSON)) {
    if (a.tab) tabEl(a.tab).click();
    if (a.back) w.history.back();
    if (a.key) tabEl(a.key.tab).dispatchEvent(new w.KeyboardEvent('keydown', { key: a.key.key, bubbles: true, cancelable: true }));
    if (a.step) [...w.document.querySelectorAll('[data-log-step]')].find((b) => b.getAttribute('data-name') === a.step).click();
    await sleep(200);
  }
  const d = w.document, $ = (s) => d.querySelector(s), $$ = (s) => [...d.querySelectorAll(s)];
  const txt = (e) => (e ? e.textContent.replace(/\s+/g, ' ').trim() : '');
  const well = $('[data-well]');
  const side = $('.logs-side');
  console.log(JSON.stringify({
    href: w.location.href,
    tablist: $('[role="tablist"]') ? { n: $$('[role="tablist"] [role="tab"]').length } : null,
    tabs: $$('[role="tab"]').map((t) => ({ label: txt(t), selected: t.getAttribute('aria-selected') })),
    panels: $$('[role="tabpanel"]').map((p) => ({ id: p.id, hidden: p.hidden })),
    well: { role: well.getAttribute('role'), live: well.getAttribute('aria-live'), tabindex: well.getAttribute('tabindex'), hidden: well.hidden },
    lines: $$('.log-line').map((l) => {
      const tag = l.querySelector('.log-tag');
      const time = l.querySelector('.log-ts');
      return { cls: l.className, text: txt(l.querySelector('.log-text')), time: txt(time), timeTag: time ? time.tagName : '', datetime: time ? time.getAttribute('datetime') : '',
        tag: txt(l.querySelector('.log-tag-text')), title: tag ? tag.title : '', sr: txt(tag ? tag.querySelector('.sr-only') : null) };
    }),
    dividers: $$('.log-divider').map((x) => ({ text: txt(x), cls: x.className })),
    scrolled,
    side: side ? { sameRow: side.parentElement === well.closest('.logs-cols'), before: !!(side.compareDocumentPosition(well) & 4) } : null,
    buttons: $$('[data-log-step]').map((b) => ({ tag: b.tagName, name: b.getAttribute('data-name'), cls: b.className, current: b.getAttribute('aria-current'),
      pill: txt(b.querySelector('.pill')), dur: txt(b.querySelector('.mono')) })),
    header: txt($('.logs-head')),
    toggles: $$('.logs-head button').map((b) => ({ text: txt(b), pressed: b.getAttribute('aria-pressed') })),
    state: { hidden: $('[data-state]').hidden, text: txt($('[data-state]')), buttons: $$('[data-state] button').map(txt), skeleton: $$('[data-state] .logs-skel').length, role: $('[data-state]').getAttribute('role') },
    copied,
  }));
  w.close();
})();
`

type logsLine struct {
	Cls, Text, Time, TimeTag, Datetime, Tag, Title, SR string
}

type logsSnap struct {
	Href    string
	Tablist *struct{ N int }
	Tabs    []struct {
		Label    string
		Selected string
	}
	Panels []struct {
		ID     string
		Hidden bool
	}
	Well struct {
		Role, Live, Tabindex string
		Hidden               bool
	}
	Lines    []logsLine
	Dividers []struct{ Text, Cls string }
	Scrolled []string
	Side     *struct{ SameRow, Before bool }
	Buttons  []struct{ Tag, Name, Cls, Current, Pill, Dur string }
	Header   string
	Toggles  []struct{ Text, Pressed string }
	State    struct {
		Hidden   bool
		Text     string
		Buttons  []string
		Skeleton int
		Role     string
	}
}

// logsExpect is what the seeded log should render as, per line.
type logsExpect struct {
	step, text string
	system     bool
	ts         time.Time
}

type logsTabWorld struct {
	w       *runPageWorld
	expect  []logsExpect
	startOf map[string]time.Time
	actions []map[string]any
	query   string
	mode    string
	snap    *logsSnap
	opened  bool
	docText string
}

var logsTabStart = time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)

func (l *logsTabWorld) reset() {
	if l.w != nil {
		l.w.close()
	}
	*l = logsTabWorld{w: &runPageWorld{}}
}

func (l *logsTabWorld) createRun(state domain.RunState) (*domain.Run, error) {
	w := l.w
	if err := w.init(); err != nil {
		return nil, err
	}
	ctx := context.Background()
	r := domain.NewRun("r-1", "develop")
	r.ProjectDir, r.TaskID, r.TaskTitle, r.AttemptID = w.dir, "ck-42", "Add retry budget", "att-r-1"
	r.State = state
	r.StartedAt = logsTabStart
	if state == domain.RunStateSucceeded {
		r.CompletedAt = logsTabStart.Add(5 * time.Minute)
	}
	if err := w.store.CreateRun(ctx, r); err != nil {
		return nil, err
	}
	if err := w.store.UpdateRun(ctx, r); err != nil {
		return nil, err
	}
	w.runIDs = append(w.runIDs, r.ID)
	return r, nil
}

func (l *logsTabWorld) logPath(r *domain.Run) (string, error) {
	dir := filepath.Join(l.w.dir, ".cloche", "logs", r.TaskID, r.AttemptID)
	return filepath.Join(dir, "full.log"), os.MkdirAll(dir, 0o755)
}

// seedSteps writes a finished attempt that ran the given steps in order with
// n output lines each plus start/result status lines, and a heartbeat system
// line every 10th line, all one second apart. The last step gets the
// remaining lines up to total.
func (l *logsTabWorld) seedSteps(total int, steps ...string) error {
	l.reset()
	r, err := l.createRun(domain.RunStateSucceeded)
	if err != nil {
		return err
	}
	l.startOf = map[string]time.Time{}
	var out []string
	add := func(step, typ, content, shown string) {
		ts := logsTabStart.Add(time.Duration(len(l.expect)) * time.Second)
		out = append(out, fmt.Sprintf("[%s] [%s] %s", ts.Format(time.RFC3339), typ, content))
		l.expect = append(l.expect, logsExpect{step: step, text: shown, system: typ == "status", ts: ts})
	}
	// The first step takes all but the last 70 lines, so the last 100 lines
	// hold the end of it and all of the next steps.
	sizes := []int{total}
	if len(steps) > 1 {
		sizes = []int{total - 70}
		for range steps[1:] {
			sizes = append(sizes, 70/(len(steps)-1))
		}
	}
	for si, step := range steps {
		l.startOf[step] = logsTabStart.Add(time.Duration(len(l.expect)) * time.Second)
		first := len(l.expect)
		add(step, "status", "step_started: "+step, "step "+step+" started")
		for len(l.expect)-first < sizes[si]-1 {
			i := len(l.expect)
			if i%10 == 0 {
				add(step, "status", fmt.Sprintf("heartbeat %03d", i), fmt.Sprintf("heartbeat %03d", i))
			} else {
				add(step, "script", fmt.Sprintf("%s output line %03d", step, i), fmt.Sprintf("%s output line %03d", step, i))
			}
		}
		add(step, "status", "step_completed: "+step+" -> success", "step_completed: "+step+" -> success")
		done := domain.StepExecution{StepName: step, Result: "success", StartedAt: l.startOf[step], CompletedAt: l.expect[len(l.expect)-1].ts}
		if err := l.w.store.SaveCapture(context.Background(), r.ID, &done); err != nil {
			return err
		}
	}
	p, err := l.logPath(r)
	if err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strings.Join(out, "\n")+"\n"), 0o644)
}

func (l *logsTabWorld) pageURL(path string) string {
	return "/" + filepath.Base(l.w.dir) + "/tasks/ck-42/runs/" + l.w.runIDs[0] + path
}

// open opens the Run page with query ("?tab=logs#step=test"), then settles.
func (l *logsTabWorld) open(query string) error {
	if len(l.w.runIDs) == 0 {
		return fmt.Errorf("no attempt is seeded")
	}
	l.query, l.actions, l.snap = query, nil, nil
	q := strings.SplitN(query, "#", 2)[0]
	page, err := l.w.get(l.pageURL(q))
	if err != nil {
		return err
	}
	l.w.page = page
	if l.w.css == "" {
		if l.w.css, err = l.w.get("/static/style.css"); err != nil {
			return err
		}
	}
	l.opened = true
	_, err = l.state()
	return err
}

func (l *logsTabWorld) run() error {
	dir, err := os.MkdirTemp("", "logstab")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	htmlPath := filepath.Join(dir, "page.html")
	if err := os.WriteFile(htmlPath, []byte(l.w.page), 0o644); err != nil {
		return err
	}
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	scripts := filepath.Join(abs, "static/run-page.js") + "," + filepath.Join(abs, "static/run-logs.js")
	acts, err := json.Marshal(append([]map[string]any{}, l.actions...))
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", logsDriver, htmlPath, scripts, string(acts))
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"),
		"BASE="+l.w.server.URL, "URL=http://localhost"+l.pageURL(l.query), "MODE="+l.mode)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, out)
	}
	l.snap = &logsSnap{}
	return json.Unmarshal(out, l.snap)
}

func (l *logsTabWorld) state() (*logsSnap, error) {
	if !l.opened {
		return nil, fmt.Errorf("no run page is open")
	}
	if l.snap == nil {
		if err := l.run(); err != nil {
			return nil, err
		}
	}
	return l.snap, nil
}

func (l *logsTabWorld) act(a map[string]any) error {
	if _, err := l.state(); err != nil {
		return err
	}
	l.actions = append(l.actions, a)
	l.snap = nil
	_, err := l.state()
	return err
}

func (l *logsTabWorld) tabState(label, panel string, wantHidden string) error {
	s, err := l.state()
	if err != nil {
		return err
	}
	found := false
	for _, t := range s.Tabs {
		if t.Label == label {
			found = true
			if t.Selected != "true" {
				return fmt.Errorf("tab %q is not selected (aria-selected=%q)", label, t.Selected)
			}
		} else if t.Selected == "true" {
			return fmt.Errorf("tab %q is selected as well", t.Label)
		}
	}
	if !found {
		return fmt.Errorf("no tab %q", label)
	}
	for _, p := range s.Panels {
		if p.ID == "panel-"+panel && p.Hidden {
			return fmt.Errorf("the %s panel is hidden", panel)
		}
		if p.ID == wantHidden && !p.Hidden {
			return fmt.Errorf("the %s is still shown", p.ID)
		}
	}
	return nil
}

// window is the last 100 expected lines.
func (l *logsTabWorld) window() []logsExpect {
	if len(l.expect) > 100 {
		return l.expect[len(l.expect)-100:]
	}
	return l.expect
}

func (l *logsTabWorld) panelText(want ...string) error {
	s, err := l.state()
	if err != nil {
		return err
	}
	if s.State.Hidden {
		return fmt.Errorf("the logs panel shows no state message")
	}
	for _, w := range want {
		if !strings.Contains(s.State.Text, w) {
			return fmt.Errorf("the logs panel says %q, want %q", s.State.Text, w)
		}
	}
	return nil
}
