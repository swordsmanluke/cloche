package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initRunPageLogsTabScenarios) }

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

// cssBlock is the declarations of the first rule whose selector ends with sel.
func cssBlock(css, sel string) (string, error) {
	re := regexp.MustCompile(`(?m)(?:^|[,}\s])` + regexp.QuoteMeta(sel) + `\s*\{([^}]*)\}`)
	m := re.FindStringSubmatch(css)
	if m == nil {
		return "", fmt.Errorf("the stylesheet has no rule for %s", sel)
	}
	return m[1], nil
}

// cssHue resolves hue class cls (e.g. "hue-0") to its colour.
func cssHue(css, cls string) (string, error) {
	b, err := cssBlock(css, ".rd ."+cls)
	if err != nil {
		return "", err
	}
	m := regexp.MustCompile(`--hue:\s*var\((--hue-\d+)\)`).FindStringSubmatch(b)
	if m == nil {
		return "", fmt.Errorf(".%s does not set --hue", cls)
	}
	panel, err := cssBlock(css, ".rd .logs-panel")
	if err != nil {
		return "", err
	}
	c := regexp.MustCompile(regexp.QuoteMeta(m[1]) + `:\s*(#[0-9a-fA-F]+)`).FindStringSubmatch(panel)
	if c == nil {
		return "", fmt.Errorf("%s has no colour", m[1])
	}
	return c[1], nil
}

func hueClass(cls string) string {
	m := regexp.MustCompile(`hue-\d+`).FindString(cls)
	return m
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

func initRunPageLogsTabScenarios(ctx *godog.ScenarioContext) {
	l := &logsTabWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		l.reset()
		return c, nil
	})

	ctx.Step(`^a finished attempt with 300 interleaved log lines across steps "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		return l.seedSteps(300, a, b)
	})
	ctx.Step(`^a finished attempt whose step is named "([^"]*)" and has log output$`, func(name string) error {
		return l.seedSteps(20, name)
	})
	ctx.Step(`^an attempt that has just been queued and has no log lines$`, func() error {
		l.reset()
		_, err := l.createRun(domain.RunStatePending)
		return err
	})
	ctx.Step(`^the logs API fails for the attempt$`, func() error {
		if err := l.seedSteps(20, "implement"); err != nil {
			return err
		}
		// A full.log that cannot be read: the API answers 500.
		p := filepath.Join(l.w.dir, ".cloche", "logs", "ck-42", "att-r-1", "full.log")
		if err := os.Remove(p); err != nil {
			return err
		}
		return os.Mkdir(p, 0o755)
	})
	ctx.Step(`^the logs API has not answered yet$`, func() error {
		if err := l.seedSteps(20, "implement"); err != nil {
			return err
		}
		l.mode = "hang"
		return nil
	})

	ctx.Step(`^the viewer opens the attempt's run page for the logs\-tab feature$`, func() error { return l.open("") })
	ctx.Step(`^the viewer opens the attempt's run page with the query "([^"]*)"$`, func(q string) error {
		mode := l.mode
		err := l.open(q)
		l.mode = mode
		return err
	})
	ctx.Step(`^the viewer activates the "([^"]*)" tab$`, func(tab string) error { return l.act(map[string]any{"tab": tab}) })
	ctx.Step(`^the viewer presses the browser Back button$`, func() error { return l.act(map[string]any{"back": true}) })
	ctx.Step(`^the viewer presses the Right arrow key on the "([^"]*)" tab$`, func(tab string) error {
		return l.act(map[string]any{"key": map[string]string{"tab": tab, "key": "ArrowRight"}})
	})
	ctx.Step(`^the viewer clicks the "([^"]*)" button in the step sidebar$`, func(step string) error {
		return l.act(map[string]any{"step": step})
	})

	ctx.Step(`^the page address ends with "([^"]*)"$`, func(suffix string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if !strings.HasSuffix(s.Href, suffix) {
			return fmt.Errorf("the page address is %s, want it to end with %s", s.Href, suffix)
		}
		return nil
	})
	ctx.Step(`^the page address has no "([^"]*)" parameter$`, func(p string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if strings.Contains(s.Href, p) {
			return fmt.Errorf("the page address %s still has %s", s.Href, p)
		}
		return nil
	})
	ctx.Step(`^the "([^"]*)" tab is the selected tab and the logs panel is shown$`, func(tab string) error {
		return l.tabState(tab, "logs", "panel-steps")
	})
	ctx.Step(`^the "([^"]*)" tab is the selected tab and the steps panel is shown$`, func(tab string) error {
		return l.tabState(tab, "steps", "panel-logs")
	})

	ctx.Step(`^the log well shows exactly the last 100 lines of the attempt$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		want := l.window()
		if len(want) != 100 || len(l.expect) != 300 {
			return fmt.Errorf("seeded %d lines, window %d", len(l.expect), len(want))
		}
		if len(s.Lines) != 100 {
			return fmt.Errorf("the log well shows %d lines, want 100", len(s.Lines))
		}
		for i, ln := range s.Lines {
			if ln.Text != want[i].text {
				return fmt.Errorf("line %d is %q, want %q", i, ln.Text, want[i].text)
			}
		}
		return nil
	})
	ctx.Step(`^the log header shows the line count and the toggles "([^"]*)", "([^"]*)" and "([^"]*)"$`, func(a, b, c string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if !strings.Contains(s.Header, "300 lines") {
			return fmt.Errorf("the log header %q does not show the 300-line count", s.Header)
		}
		var got []string
		for _, t := range s.Toggles {
			got = append(got, t.Text)
		}
		if strings.Join(got, "|") != a+"|"+b+"|"+c {
			return fmt.Errorf("the header toggles are %v", got)
		}
		return nil
	})
	ctx.Step(`^each loaded step has a divider row reading "([^"]*)"$`, func(format string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		loaded := map[string]bool{}
		for _, e := range l.window() {
			loaded[e.step] = true
		}
		var got []string
		for _, d := range s.Dividers {
			got = append(got, d.Text)
		}
		if len(got) != len(loaded) {
			return fmt.Errorf("%d loaded steps but dividers %q", len(loaded), got)
		}
		for step := range loaded {
			want := step + " · started " + l.startOf[step].Format("15:04:05")
			ok := false
			for _, g := range got {
				ok = ok || g == want
			}
			if !ok {
				return fmt.Errorf("no divider %q (format %s) among %q", want, format, got)
			}
		}
		return nil
	})
	ctx.Step(`^system lines and step output appear interleaved in timestamp order$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		var prev string
		switches, last := 0, ""
		for _, ln := range s.Lines {
			if ln.Datetime < prev {
				return fmt.Errorf("timestamp %s comes after %s", ln.Datetime, prev)
			}
			prev = ln.Datetime
			kind := "out"
			if strings.Contains(ln.Cls, "log-sys") {
				kind = "sys"
			}
			if last != "" && kind != last {
				switches++
			}
			last = kind
		}
		if switches < 4 {
			return fmt.Errorf("system lines and output are not interleaved (%d switches)", switches)
		}
		return nil
	})

	ctx.Step(`^system lines have a grey left bar, the grey "([^"]*)" background and the tag "([^"]*)"$`, func(bg, tag string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		n := 0
		for i, ln := range s.Lines {
			if !l.window()[i].system {
				continue
			}
			n++
			if !strings.Contains(ln.Cls, "log-sys") || ln.Tag != tag || ln.Title != tag {
				return fmt.Errorf("system line %q: class %q tag %q", ln.Text, ln.Cls, ln.Tag)
			}
		}
		if n == 0 {
			return fmt.Errorf("no system line in the well")
		}
		sys, err := cssBlock(l.w.css, ".rd .log-line.log-sys")
		if err != nil {
			return err
		}
		if !strings.Contains(sys, "border-left-color: var(--hue-sys)") || !strings.Contains(sys, "background: var(--pnl2)") {
			return fmt.Errorf("the system line rule is %q", sys)
		}
		root, err := cssBlock(l.w.css, ":root")
		if err != nil {
			return err
		}
		panel, err := cssBlock(l.w.css, ".rd .logs-panel")
		if err != nil {
			return err
		}
		if !regexp.MustCompile(`--pnl2:\s*#1b2320;\s*/\*\s*` + regexp.QuoteMeta(bg)).MatchString(root) {
			return fmt.Errorf("--pnl2 is not the %s background", bg)
		}
		if !strings.Contains(panel, "--hue-sys: #8a968f") {
			return fmt.Errorf("the system bar is not grey: %q", panel)
		}
		return nil
	})
	ctx.Step(`^output lines of each step have the step's own hue bar, the normal background and a tag with the step's name$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		hues := map[string]string{}
		for i, ln := range s.Lines {
			e := l.window()[i]
			if e.system {
				continue
			}
			h := hueClass(ln.Cls)
			if h == "" || strings.Contains(ln.Cls, "log-sys") || ln.Tag != e.step || ln.Title != e.step {
				return fmt.Errorf("output line %q of %s: class %q tag %q", ln.Text, e.step, ln.Cls, ln.Tag)
			}
			if old, ok := hues[e.step]; ok && old != h {
				return fmt.Errorf("step %s has two hues %s and %s", e.step, old, h)
			}
			hues[e.step] = h
		}
		if len(hues) == 0 {
			return fmt.Errorf("no output lines")
		}
		line, err := cssBlock(l.w.css, ".rd .log-line")
		if err != nil {
			return err
		}
		if !strings.Contains(line, "border-left: 3px solid var(--hue)") || !strings.Contains(line, "background: var(--bg)") {
			return fmt.Errorf("the line rule is %q", line)
		}
		return nil
	})
	ctx.Step(`^the two steps have different hues$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		colours := map[string]string{}
		for i, ln := range s.Lines {
			e := l.window()[i]
			if e.system {
				continue
			}
			c, err := cssHue(l.w.css, hueClass(ln.Cls))
			if err != nil {
				return err
			}
			colours[e.step] = c
		}
		seen := map[string]string{}
		for step, c := range colours {
			if other, ok := seen[c]; ok {
				return fmt.Errorf("steps %s and %s share the colour %s", step, other, c)
			}
			seen[c] = step
		}
		if len(colours) < 2 {
			return fmt.Errorf("only %d step(s) have output in the well", len(colours))
		}
		return nil
	})
	ctx.Step(`^the matching step in the sidebar carries the same hue bar$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		for i, ln := range s.Lines {
			e := l.window()[i]
			if e.system {
				continue
			}
			for _, b := range s.Buttons {
				if b.Name == e.step && hueClass(b.Cls) != hueClass(ln.Cls) {
					return fmt.Errorf("sidebar %s has %q, its lines have %q", e.step, b.Cls, ln.Cls)
				}
			}
		}
		side, err := cssBlock(l.w.css, ".rd .logs-step")
		if err != nil {
			return err
		}
		if !strings.Contains(side, "border-left: 3px solid var(--hue)") {
			return fmt.Errorf("the sidebar button rule is %q", side)
		}
		return nil
	})

	ctx.Step(`^that step's source tag text is "([^"]*)"$`, func(want string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		for i, ln := range s.Lines {
			if !l.window()[i].system {
				if ln.Tag != want {
					return fmt.Errorf("the source tag reads %q, want %q", ln.Tag, want)
				}
				return nil
			}
		}
		return fmt.Errorf("no output line in the well")
	})
	ctx.Step(`^the tag's title attribute is "([^"]*)"$`, func(want string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		for i, ln := range s.Lines {
			if !l.window()[i].system && ln.Title != want {
				return fmt.Errorf("the tag title is %q, want %q", ln.Title, want)
			}
		}
		return nil
	})
	ctx.Step(`^the tag has a visually hidden label with the full name "([^"]*)"$`, func(want string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		for i, ln := range s.Lines {
			if !l.window()[i].system && ln.SR != want {
				return fmt.Errorf("the hidden label is %q, want %q", ln.SR, want)
			}
		}
		if _, err := cssBlock(l.w.css, ".sr-only"); err != nil {
			return err
		}
		return nil
	})

	ctx.Step(`^the step sidebar is 220px wide, on the left of the log well$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if s.Side == nil || !s.Side.SameRow || !s.Side.Before {
			return fmt.Errorf("the sidebar is not before the log well in the same row: %+v", s.Side)
		}
		side, err := cssBlock(l.w.css, ".rd .logs-side")
		if err != nil {
			return err
		}
		cols, err := cssBlock(l.w.css, ".rd .logs-cols")
		if err != nil {
			return err
		}
		if !strings.Contains(side, "width: 220px") || !strings.Contains(side, "flex: none") || !strings.Contains(cols, "display: flex") {
			return fmt.Errorf("sidebar rule %q, row rule %q", side, cols)
		}
		return nil
	})
	ctx.Step(`^the sidebar lists "([^"]*)" and "([^"]*)" as buttons with a result pill and duration$`, func(a, b string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if len(s.Buttons) != 2 {
			return fmt.Errorf("the sidebar has %d buttons: %+v", len(s.Buttons), s.Buttons)
		}
		for i, want := range []string{a, b} {
			bt := s.Buttons[i]
			if bt.Tag != "BUTTON" || bt.Name != want || bt.Pill != "success" || !regexp.MustCompile(`\d`).MatchString(bt.Dur) {
				return fmt.Errorf("sidebar entry %d is %+v, want a %s button with pill and duration", i, bt, want)
			}
		}
		return nil
	})
	scrolledTo := func(step string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if len(s.Scrolled) == 0 || !strings.HasPrefix(s.Scrolled[len(s.Scrolled)-1], step+" · started") {
			return fmt.Errorf("the log well scrolled to %q, want the %s divider", s.Scrolled, step)
		}
		return nil
	}
	ctx.Step(`^the log well scrolls to the "([^"]*)" step divider$`, scrolledTo)
	ctx.Step(`^the log well is scrolled to the "([^"]*)" step divider$`, scrolledTo)
	ctx.Step(`^the "([^"]*)" sidebar button has aria\-current set$`, func(step string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		for _, b := range s.Buttons {
			if (b.Name == step) != (b.Current == "true") {
				return fmt.Errorf("sidebar %s has aria-current=%q", b.Name, b.Current)
			}
		}
		return nil
	})

	ctx.Step(`^the logs panel says "([^"]*)" and "([^"]*)"$`, func(a, b string) error { return l.panelText(a, b) })
	ctx.Step(`^the logs panel says "([^"]*)" and has a "([^"]*)" button$`, func(msg, btn string) error {
		if err := l.panelText(msg); err != nil {
			return err
		}
		if len(l.snap.State.Buttons) != 1 || l.snap.State.Buttons[0] != btn {
			return fmt.Errorf("the buttons are %v, want %q", l.snap.State.Buttons, btn)
		}
		return nil
	})
	ctx.Step(`^the logs panel shows 12 skeleton rows$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if s.State.Skeleton != 12 || s.State.Hidden {
			return fmt.Errorf("the logs panel shows %d skeleton rows", s.State.Skeleton)
		}
		return nil
	})

	ctx.Step(`^the tab row has role "([^"]*)" containing two elements with role "([^"]*)"$`, func(list, tab string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if list != "tablist" || tab != "tab" || s.Tablist == nil || s.Tablist.N != 2 {
			return fmt.Errorf("tablist: %+v", s.Tablist)
		}
		return nil
	})
	ctx.Step(`^the active panel has role "([^"]*)"$`, func(role string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if role != "tabpanel" || len(s.Panels) != 2 || s.Panels[1].Hidden {
			return fmt.Errorf("panels: %+v", s.Panels)
		}
		return nil
	})
	ctx.Step(`^the log well has role "([^"]*)" with aria\-live "([^"]*)" and is keyboard focusable$`, func(role, live string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if s.Well.Role != role || s.Well.Live != live || s.Well.Tabindex != "0" {
			return fmt.Errorf("the log well is %+v", s.Well)
		}
		return nil
	})
	ctx.Step(`^the "([^"]*)" and "([^"]*)" toggles have aria\-pressed$`, func(a, b string) error {
		s, err := l.state()
		if err != nil {
			return err
		}
		for _, name := range []string{a, b} {
			ok := false
			for _, t := range s.Toggles {
				if t.Text == name {
					ok = t.Pressed == "false" || t.Pressed == "true"
				}
			}
			if !ok {
				return fmt.Errorf("toggle %q has no aria-pressed", name)
			}
		}
		return nil
	})
	ctx.Step(`^every log timestamp is a time element$`, func() error {
		s, err := l.state()
		if err != nil {
			return err
		}
		if len(s.Lines) == 0 {
			return fmt.Errorf("no log lines")
		}
		for _, ln := range s.Lines {
			if ln.TimeTag != "TIME" || ln.Datetime == "" {
				return fmt.Errorf("the timestamp of %q is a %s", ln.Text, ln.TimeTag)
			}
		}
		return nil
	})

	ctx.Step(`^the dashboard documentation is read for the logs\-tab feature$`, func() error {
		b, err := os.ReadFile("../docs/web-dashboard.md")
		l.docText = string(b)
		return err
	})
	ctx.Step(`^it describes the Steps and Logs tabs and the "([^"]*)" URL$`, func(u string) error {
		for _, want := range []string{"**Steps**", "**Logs**", u, "#step="} {
			if !strings.Contains(l.docText, want) {
				return fmt.Errorf("docs/web-dashboard.md does not mention %s", want)
			}
		}
		return nil
	})
	ctx.Step(`^it describes the "([^"]*)" field of the logs API$`, func(f string) error {
		i := strings.Index(l.docText, "Logs tab")
		if i < 0 || !strings.Contains(l.docText[i:], f) {
			return fmt.Errorf("the Logs tab section does not describe %s", f)
		}
		return nil
	})
}
