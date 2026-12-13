package features_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initLogsTabFollowTailScenarios) }

// Step definitions for logs_tab_follow_tail.feature. Each scenario seeds a
// running attempt in a real store (full.log as the daemon writes it, step
// captures), serves the Run page and the logs API through the real handler,
// and runs the page's real scripts in one long-lived jsdom process whose fetch
// goes to that server. jsdom has no EventSource and no layout, so the driver
// supplies both: a fake EventSource the scenario controls (it replays the
// history it was given on connect, as the real stream does, then delivers what
// the scenario emits, drops or ends), and the same row model as the
// pagination scenarios (20px rows, a 300px viewport). Stop's POST is recorded
// and answered by the driver; window.confirm records its message.
//
// window.confirm answers synchronously, before the scenario's later "viewer
// confirms" step, so "activates Stop" clicks with the dialog dismissed and
// "confirms" clicks again with it accepted; "cancels the confirm" has nothing
// left to do because the dismissed click already was the cancel.

const followDriver = `
const { JSDOM } = require('jsdom');
const fs = require('fs');
const readline = require('readline');
const [htmlPath, scripts] = process.argv.slice(1);
const base = process.env.BASE;
const dom = new JSDOM(fs.readFileSync(htmlPath, 'utf8'), { url: process.env.URL, runScripts: 'outside-only', pretendToBeVisual: true });
const w = dom.window, d = w.document;
const H = 20, VIEW = 300;
const reqs = [], posts = [], confirms = [], sources = [];
let history = (JSON.parse(process.env.HISTORY || '[]') || []), answer = false, top = 0, failPage = 0, skip = null, cover = 0;
w.fetch = (u, o) => {
  const given = new URL(u, 'http://localhost');
  const url = new URL(given.pathname + given.search, base);
  if (o && o.method === 'POST') {
    posts.push(url.pathname);
    return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({}) });
  }
  reqs.push(url.pathname + url.search);
  if (failPage > 0 && !url.pathname.startsWith('/api/')) { failPage--; return Promise.reject(new Error('network down')); }
  return fetch(url, o);
};
w.confirm = (m) => { confirms.push(m); return answer; };
class FakeES {
  constructor(url) {
    this.url = url; this.closed = false; this.l = {};
    sources.push(this);
    setTimeout(() => {
      if (this.closed) return;
      // skip is set: the replay is tail-limited and announced by a meta event.
      if (skip !== null && this.l.meta) this.l.meta({ data: JSON.stringify({ total_lines: history.length, skipped: skip }) });
      for (const h of (skip === null ? history : history.slice(skip))) this.msg(h);
      if (this.l.live) this.l.live({});
    }, 5);
  }
  addEventListener(t, f) { this.l[t] = f; }
  close() { this.closed = true; }
  msg(o) { if (!this.closed && this.onmessage) this.onmessage({ data: JSON.stringify(o) }); }
}
w.EventSource = FakeES;
const live = () => sources.filter((s) => !s.closed).pop();
const well = d.querySelector('[data-well]');
const visible = () => [...well.children].filter((c) => !c.hidden);
const offs = (el) => { let y = 0; for (const c of well.children) { if (c === el) return y; if (!c.hidden) y += H; } return 0; };
const maxTop = () => Math.max(0, visible().length * H - VIEW);
Object.defineProperty(w.HTMLElement.prototype, 'offsetTop', { configurable: true, get() { return this.parentElement === well ? offs(this) : 0; } });
Object.defineProperty(well, 'scrollHeight', { get: () => visible().length * H });
Object.defineProperty(well, 'clientHeight', { get: () => VIEW });
Object.defineProperty(well, 'scrollTop', {
  get: () => Math.min(top, maxTop()),
  set(v) { top = Math.max(0, Math.min(v, maxTop())); setTimeout(() => well.dispatchEvent(new w.Event('scroll')), 0); },
});
w.Element.prototype.scrollIntoView = function () { well.scrollTop = this.offsetTop; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const txt = (e) => (e ? e.textContent.replace(/\s+/g, ' ').trim() : '');
const shown = (e) => !e.closest('[hidden]');
const snap = () => {
  const pill = d.querySelector('[data-newpill]'), banner = d.querySelector('[data-banner]');
  return {
    reqs, posts, confirms, top: well.scrollTop, maxTop: maxTop(),
    sources: sources.map((s) => ({ url: s.url, closed: s.closed })),
    children: [...well.children].map((c) => ({ cls: c.className, text: txt(c), index: c.getAttribute('data-index') })),
    side: [...d.querySelectorAll('[data-log-step]')].map((b) => ({ name: b.getAttribute('data-name'), pills: [...b.querySelectorAll('.pill')].map(txt) })),
    toggles: [...d.querySelectorAll('.logs-head button')].map((b) => ({ text: txt(b), pressed: b.getAttribute('aria-pressed') })),
    pill: { shown: shown(pill), text: txt(pill), underWell: pill.previousElementSibling === well },
    banner: { shown: shown(banner), text: txt(banner.querySelector('span')), buttons: [...banner.querySelectorAll('button')].map(txt) },
    actions: [...d.querySelectorAll('.page-head .task-actions button')].map(txt),
  };
};
(async () => {
  for (const s of scripts.split(',')) w.eval(fs.readFileSync(s, 'utf8'));
  await sleep(300);
  console.log(JSON.stringify(snap()));
  const rl = readline.createInterface({ input: process.stdin });
  for await (const line of rl) {
    const c = JSON.parse(line);
    if (c.cover !== undefined) cover = c.cover;
    if (c.history) history = cover ? c.history.slice(-cover) : c.history;
    if (c.skip !== undefined) skip = c.skip;
    if (c.reset) { const s = live(); if (s && s.l.reset) s.l.reset({}); }
    if (c.answer !== undefined) answer = c.answer;
    if (c.failPage !== undefined) failPage = c.failPage;
    if (c.scroll !== undefined) well.scrollTop = c.scroll;
    if (c.emit) { const s = live(); if (!s) { console.log(JSON.stringify({ error: 'no open stream' })); continue; } c.emit.forEach((o) => s.msg(o)); }
    if (c.drop) { const s = live(); if (s && s.onerror) s.onerror({}); }
    if (c.done) { const s = live(); if (s && s.l.done) s.l.done({}); }
    if (c.click) {
      const sel = c.click.selector;
      const els = sel ? [...d.querySelectorAll(sel)] : [...d.querySelectorAll('button')].filter((b) => txt(b) === c.click.text && shown(b));
      if (!els.length) { console.log(JSON.stringify({ error: 'no button ' + JSON.stringify(c.click) })); continue; }
      els[0].click();
    }
    await sleep(c.wait || 30);
    console.log(JSON.stringify(snap()));
  }
})();
`

type followSnap struct {
	Error    string
	Reqs     []string
	Posts    []string
	Confirms []string
	Top      int
	MaxTop   int
	Sources  []struct {
		URL    string
		Closed bool
	}
	Children []struct {
		Cls, Text string
		Index     *string
	}
	Side []struct {
		Name  string
		Pills []string
	}
	Toggles []struct{ Text, Pressed string }
	Pill    struct {
		Shown     bool
		Text      string
		UnderWell bool
	}
	Banner struct {
		Shown   bool
		Text    string
		Buttons []string
	}
	Actions []string
}

type followWorld struct {
	l       *logsTabWorld
	run     *domain.Run
	lines   []string // full.log lines as written
	history []map[string]string
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *bufio.Reader
	snap    *followSnap
	topSeen int
}

func (f *followWorld) stop() {
	if f.cmd != nil {
		f.in.Close()
		f.cmd.Process.Kill()
		f.cmd.Wait()
	}
	if f.l != nil {
		f.l.reset()
		f.l.w.close()
	}
	*f = followWorld{}
}

func (f *followWorld) entry(i int, typ, content string) map[string]string {
	ts := logsTabStart.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
	return map[string]string{"timestamp": ts, "type": typ, "content": content}
}

func (f *followWorld) text(i int) string { return fmt.Sprintf("line %03d", i) }

// add writes lines to full.log and to the history the stream replays.
func (f *followWorld) add(e ...map[string]string) error {
	for _, x := range e {
		f.history = append(f.history, x)
		f.lines = append(f.lines, fmt.Sprintf("[%s] [%s] %s", x["timestamp"], x["type"], x["content"]))
	}
	p, err := f.l.logPath(f.run)
	if err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strings.Join(f.lines, "\n")+"\n"), 0o644)
}

// seed creates a running attempt (after `earlier` failed ones) holding n plain
// lines, or, when step is set, a step_started line and n-1 lines of that step.
func (f *followWorld) seed(earlier, n int, step string) error {
	f.stop()
	f.l = &logsTabWorld{w: &runPageWorld{}}
	if err := f.l.w.seedFailed(earlier); err != nil {
		return err
	}
	r, err := f.l.w.seed(domain.RunStateRunning, false)
	if err != nil {
		return err
	}
	f.run = r
	var es []map[string]string
	for i := 0; i < n; i++ {
		if step != "" && i == 0 {
			es = append(es, f.entry(i, "status", "step_started: "+step))
		} else {
			es = append(es, f.entry(i, "script", f.text(i)))
		}
	}
	if step != "" {
		if err := f.l.w.store.SaveCapture(context.Background(), r.ID, &domain.StepExecution{StepName: step, StartedAt: logsTabStart}); err != nil {
			return err
		}
	}
	return f.add(es...)
}

func (f *followWorld) send(c map[string]any) error {
	if f.history != nil {
		c["history"] = f.history
	}
	b, _ := json.Marshal(c)
	if _, err := fmt.Fprintf(f.in, "%s\n", b); err != nil {
		return err
	}
	return f.read()
}

func (f *followWorld) read() error {
	line, err := f.out.ReadString('\n')
	if err != nil {
		return fmt.Errorf("page driver stopped: %v", err)
	}
	s := &followSnap{}
	if err := json.Unmarshal([]byte(line), s); err != nil {
		return fmt.Errorf("page driver said %q: %v", line, err)
	}
	if s.Error != "" {
		return fmt.Errorf("%s", s.Error)
	}
	f.snap = s
	return nil
}

func (f *followWorld) open() error {
	if f.run == nil {
		return fmt.Errorf("no attempt is seeded")
	}
	w := f.l.w
	path := "/" + filepath.Base(w.dir) + "/tasks/ck-42/runs/" + f.run.ID + "?tab=logs"
	page, err := w.get(path)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "logsfollow")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	htmlPath := filepath.Join(dir, "page.html")
	if err := os.WriteFile(htmlPath, []byte(page), 0o644); err != nil {
		return err
	}
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	scripts := filepath.Join(abs, "static/run-page.js") + "," + filepath.Join(abs, "static/run-logs.js")
	// The real stream replays the whole log from its first line on connect.
	hist, err := json.Marshal(f.history)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", followDriver, htmlPath, scripts)
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"),
		"BASE="+w.server.URL, "URL=http://localhost"+path, "HISTORY="+string(hist))
	cmd.Stderr = os.Stderr
	if f.in, err = cmd.StdinPipe(); err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v", webDir, err)
	}
	f.cmd, f.out = cmd, bufio.NewReader(stdout)
	return f.read()
}

// deliver writes n new plain lines and has the open stream deliver them.
func (f *followWorld) deliver(n int, viaStream bool) error {
	f.topSeen = f.snap.Top
	var es []map[string]string
	start := len(f.lines)
	for i := 0; i < n; i++ {
		es = append(es, f.entry(start+i, "script", f.text(start+i)))
	}
	if err := f.add(es...); err != nil {
		return err
	}
	if !viaStream {
		return nil
	}
	return f.send(map[string]any{"emit": es})
}

func (f *followWorld) lineIndexes() (idx []int, texts []string) {
	for _, c := range f.snap.Children {
		if c.Index != nil {
			n, _ := strconv.Atoi(*c.Index)
			idx = append(idx, n)
			texts = append(texts, c.Text)
		}
	}
	return
}

func (f *followWorld) toggle(label string) (string, error) {
	for _, t := range f.snap.Toggles {
		if t.Text == label {
			return t.Pressed, nil
		}
	}
	return "", fmt.Errorf("no %q toggle", label)
}

func (f *followWorld) pinned() error {
	if f.snap.Top != f.snap.MaxTop {
		return fmt.Errorf("the well is at %dpx, the last line is at %dpx", f.snap.Top, f.snap.MaxTop)
	}
	return nil
}

func (f *followWorld) connected() error {
	want := "/api/attempts/" + f.run.AttemptID + "/stream"
	for _, s := range f.snap.Sources {
		if !s.Closed && s.URL == want {
			return nil
		}
	}
	return fmt.Errorf("no open stream to %s; streams: %+v", want, f.snap.Sources)
}

func (f *followWorld) click(text string) error {
	return f.send(map[string]any{"click": map[string]string{"text": text}, "wait": 250})
}

func (f *followWorld) openFollowing() error {
	if err := f.seed(0, 200, ""); err != nil {
		return err
	}
	return f.open()
}

func (f *followWorld) scrollUp() error {
	f.topSeen = f.snap.Top - 1000
	return f.send(map[string]any{"scroll": f.topSeen})
}

func (f *followWorld) pressed(label, want string) error {
	got, err := f.toggle(label)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%q has aria-pressed=%q, want %q", label, got, want)
	}
	return nil
}

func initLogsTabFollowTailScenarios(ctx *godog.ScenarioContext) {
	f := &followWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		f.stop()
		return c, nil
	})
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	const sfx = ` for the follow tail feature$`

	ctx.Step(`^a running attempt with 200 log lines`+sfx, func() error { return f.seed(0, 200, "") })
	ctx.Step(`^the viewer opens its Logs tab`+sfx, f.open)
	ctx.Step(`^the viewer has opened its Logs tab`+sfx, f.open)
	ctx.Step(`^the "Follow tail" toggle is pressed`+sfx, func() error { return f.pressed("Follow tail", "true") })
	ctx.Step(`^the "Follow tail" toggle is not pressed`+sfx, func() error { return f.pressed("Follow tail", "false") })
	ctx.Step(`^the log well is scrolled to the last line`+sfx, f.pinned)
	ctx.Step(`^the log well is still scrolled to the last line`+sfx, f.pinned)
	ctx.Step(`^the page is connected to the stream of that attempt`+sfx, f.connected)
	ctx.Step(`^the stream delivers (\d+) new lines`+sfx, func(n string) error { return f.deliver(atoi(n), true) })
	ctx.Step(`^the stream has delivered (\d+) new lines`+sfx, func(n string) error { return f.deliver(atoi(n), true) })
	ctx.Step(`^the (\d+) lines are appended after the last line in time order`+sfx, func(n string) error {
		idx, texts := f.lineIndexes()
		k, total := atoi(n), len(f.lines)
		if len(idx) < k+1 || idx[len(idx)-1] != total-1 {
			return fmt.Errorf("the well ends at line %v, want line %d", idx, total-1)
		}
		for i := total - k - 1; i < total; i++ {
			j := len(idx) - (total - i)
			if idx[j] != i || !strings.Contains(texts[j], f.text(i)) {
				return fmt.Errorf("row %d reads index %d %q, want line %d %q", j, idx[j], texts[j], i, f.text(i))
			}
		}
		return nil
	})

	ctx.Step(`^a running attempt shown in follow mode`+sfx, f.openFollowing)
	ctx.Step(`^a running attempt shown with Follow turned off by scrolling`+sfx, func() error {
		if err := f.openFollowing(); err != nil {
			return err
		}
		return f.scrollUp()
	})
	ctx.Step(`^the viewer scrolls up by hand`+sfx, f.scrollUp)
	ctx.Step(`^a pill reading "([^"]*)" shows at the bottom of the well`+sfx, func(text string) error {
		p := f.snap.Pill
		if !p.Shown || p.Text != text || !p.UnderWell {
			return fmt.Errorf("the pill is %+v, want %q shown under the well", p, text)
		}
		return nil
	})
	ctx.Step(`^the viewport has not moved`+sfx, func() error {
		if f.snap.Top != f.topSeen {
			return fmt.Errorf("the viewport moved from %d to %d", f.topSeen, f.snap.Top)
		}
		return nil
	})
	ctx.Step(`^the viewer clicks the new lines pill`+sfx, func() error {
		return f.send(map[string]any{"click": map[string]string{"selector": "[data-newpill]"}})
	})
	ctx.Step(`^the new lines pill is gone`+sfx, func() error {
		if f.snap.Pill.Shown {
			return fmt.Errorf("the pill still shows %q", f.snap.Pill.Text)
		}
		return nil
	})
	ctx.Step(`^the viewer activates "Follow tail"`+sfx, func() error { return f.click("Follow tail") })

	ctx.Step(`^a running attempt that has started the step "([^"]*)"`+sfx, func(step string) error { return f.seed(0, 4, step) })
	ctx.Step(`^the stream reports that the step "([^"]*)" started`+sfx, func(step string) error {
		e := f.entry(len(f.lines), "status", "step_started: "+step)
		if err := f.add(e); err != nil {
			return err
		}
		return f.send(map[string]any{"emit": []map[string]string{e}})
	})
	ctx.Step(`^the sidebar lists "([^"]*)" then "([^"]*)"`+sfx, func(a, b string) error {
		var got []string
		for _, s := range f.snap.Side {
			got = append(got, s.Name)
		}
		if strings.Join(got, ",") != a+","+b {
			return fmt.Errorf("the sidebar lists %v", got)
		}
		return nil
	})
	hasRunning := func(name string) (bool, error) {
		for _, s := range f.snap.Side {
			if s.Name == name {
				for _, p := range s.Pills {
					if p == "running" {
						return true, nil
					}
				}
				return false, nil
			}
		}
		return false, fmt.Errorf("no sidebar item %q", name)
	}
	ctx.Step(`^the sidebar item for "([^"]*)" has a "running" pill`+sfx, func(name string) error {
		if ok, err := hasRunning(name); err != nil || !ok {
			return fmt.Errorf("%q has no running pill (%v) %+v", name, err, f.snap.Side)
		}
		return nil
	})
	ctx.Step(`^the sidebar item for "([^"]*)" has no "running" pill`+sfx, func(name string) error {
		if ok, err := hasRunning(name); err != nil || ok {
			return fmt.Errorf("%q still has a running pill (%v)", name, err)
		}
		return nil
	})

	ctx.Step(`^a running attempt in follow mode at the step "([^"]*)" of "([^"]*)"`+sfx, func(step, _ string) error {
		if err := f.seed(0, 30, step); err != nil {
			return err
		}
		return f.open()
	})
	ctx.Step(`^the attempt fails at "([^"]*)" at (\d\d:\d\d:\d\d)`+sfx, func(where, at string) error {
		ctx := context.Background()
		step := strings.TrimSpace(where[strings.LastIndex(where, ">")+1:])
		t, err := time.Parse("2006-01-02 15:04:05", logsTabStart.Format("2006-01-02")+" "+at)
		if err != nil {
			return err
		}
		st := f.l.w.store
		r, err := st.GetRun(ctx, f.run.ID)
		if err != nil {
			return err
		}
		r.State, r.CompletedAt = domain.RunStateFailed, t
		if err := st.UpdateRun(ctx, r); err != nil {
			return err
		}
		if err := st.SaveCapture(ctx, r.ID, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: logsTabStart, CompletedAt: t}); err != nil {
			return err
		}
		return f.send(map[string]any{"done": true, "wait": 400})
	})
	ctx.Step(`^the stream is closed`+sfx, func() error {
		for _, s := range f.snap.Sources {
			if !s.Closed {
				return fmt.Errorf("the stream %s is still open", s.URL)
			}
		}
		if len(f.snap.Sources) == 0 {
			return fmt.Errorf("the page never opened a stream")
		}
		return nil
	})
	ctx.Step(`^the last row of the well reads "([^"]*)"`+sfx, func(text string) error {
		c := f.snap.Children
		if len(c) == 0 || c[len(c)-1].Text != text {
			last := ""
			if len(c) > 0 {
				last = c[len(c)-1].Text
			}
			return fmt.Errorf("the last row reads %q, want %q", last, text)
		}
		return nil
	})
	ctx.Step(`^the Stop control is gone from the page header`+sfx, func() error {
		for _, a := range f.snap.Actions {
			if a == "Stop" {
				return fmt.Errorf("the header still has Stop: %v", f.snap.Actions)
			}
		}
		return nil
	})

	ctx.Step(`^a running attempt in follow mode that has shown lines up to index 120`+sfx, func() error {
		if err := f.seed(0, 121, ""); err != nil {
			return err
		}
		return f.open()
	})
	ctx.Step(`^the stream drops`+sfx, func() error { return f.send(map[string]any{"drop": true}) })
	ctx.Step(`^a banner reading "([^"]*)" with a "([^"]*)" button shows`+sfx, func(text, btn string) error {
		b := f.snap.Banner
		if !b.Shown || b.Text != text || len(b.Buttons) != 1 || b.Buttons[0] != btn {
			return fmt.Errorf("the banner is %+v, want %q with %q", b, text, btn)
		}
		return nil
	})
	ctx.Step(`^(\d+) more lines are written while the stream is down`+sfx, func(n string) error { return f.deliver(atoi(n), false) })
	ctx.Step(`^the viewer activates "Reconnect"`+sfx, func() error { return f.click("Reconnect") })
	ctx.Step(`^the logs are refetched from index (\d+)`+sfx, func(n string) error {
		for _, r := range f.snap.Reqs {
			if strings.Contains(r, "from="+n) {
				return nil
			}
		}
		return fmt.Errorf("no request with from=%s: %v", n, f.snap.Reqs)
	})
	ctx.Step(`^the well shows each line exactly once, with the (\d+) new lines last,`+sfx, func(n string) error {
		idx, texts := f.lineIndexes()
		if len(idx) == 0 || idx[len(idx)-1] != len(f.lines)-1 {
			return fmt.Errorf("the well ends at %v, want line %d", idx, len(f.lines)-1)
		}
		for j := range idx {
			if j > 0 && idx[j] != idx[j-1]+1 {
				return fmt.Errorf("the lines jump from %d to %d", idx[j-1], idx[j])
			}
			if !strings.Contains(texts[j], f.text(idx[j])) {
				return fmt.Errorf("line %d reads %q", idx[j], texts[j])
			}
		}
		seen := map[string]bool{}
		for _, t := range texts {
			if seen[t] {
				return fmt.Errorf("%q is shown twice", t)
			}
			seen[t] = true
		}
		return nil
	})
	ctx.Step(`^the banner is gone`+sfx, func() error {
		if f.snap.Banner.Shown {
			return fmt.Errorf("the banner still shows")
		}
		return nil
	})

	ctx.Step(`^a running attempt "Attempt 3" of a task`+sfx, func() error { return f.seed(2, 10, "") })
	ctx.Step(`^the page header has a "Stop" button outside the Logs tab`+sfx, func() error {
		for _, a := range f.snap.Actions {
			if a == "Stop" {
				return nil
			}
		}
		return fmt.Errorf("the header has %v", f.snap.Actions)
	})
	stopClick := func(answer bool) error {
		return f.send(map[string]any{"answer": answer, "click": map[string]string{"selector": `.page-head .task-actions [data-action="stop"]`}, "wait": 250})
	}
	ctx.Step(`^the viewer activates "Stop"`+sfx, func() error { return stopClick(false) })
	ctx.Step(`^a confirm dialog names "([^"]*)" and uses the Task page Stop wording`+sfx, func(name string) error {
		if len(f.snap.Confirms) != 1 {
			return fmt.Errorf("%d confirm dialogs were shown", len(f.snap.Confirms))
		}
		m := f.snap.Confirms[0]
		if !strings.Contains(m, name) || !strings.Contains(m, "Stop the running attempt for this task?") {
			return fmt.Errorf("the confirm reads %q", m)
		}
		if len(f.snap.Posts) != 0 {
			return fmt.Errorf("a stop request was sent before the confirm: %v", f.snap.Posts)
		}
		return nil
	})
	ctx.Step(`^the viewer confirms`+sfx, func() error { return stopClick(true) })
	ctx.Step(`^a stop request is sent to the run stop endpoint for that run`+sfx, func() error {
		want := "/api/runs/" + f.run.ID + "/stop"
		if len(f.snap.Posts) != 1 || f.snap.Posts[0] != want {
			return fmt.Errorf("stop requests: %v, want one to %s", f.snap.Posts, want)
		}
		return nil
	})
	ctx.Step(`^the viewer cancels the confirm`+sfx, func() error {
		if len(f.snap.Confirms) == 0 {
			return fmt.Errorf("no confirm was shown to cancel")
		}
		return nil
	})
	ctx.Step(`^no stop request is sent`+sfx, func() error {
		if len(f.snap.Posts) != 0 {
			return fmt.Errorf("stop requests were sent: %v", f.snap.Posts)
		}
		return nil
	})
	ctx.Step(`^the attempt is still running`+sfx, func() error {
		r, err := f.l.w.store.GetRun(context.Background(), f.run.ID)
		if err != nil {
			return err
		}
		if r.State != domain.RunStateRunning {
			return fmt.Errorf("the attempt is %s", r.State)
		}
		for _, a := range f.snap.Actions {
			if a == "Stop" {
				return nil
			}
		}
		return fmt.Errorf("the header lost Stop: %v", f.snap.Actions)
	})
}
