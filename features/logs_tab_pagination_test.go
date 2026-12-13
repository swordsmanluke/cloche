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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initLogsTabPaginationScenarios) }

// Step definitions for logs_tab_pagination.feature. Each scenario seeds a real
// attempt (a full.log and captures, as the daemon writes them), serves the Run
// page and the logs API through the real handler, and runs the page's real
// static scripts in one long-lived jsdom process whose fetch goes to that
// server, so every page request is answered by the real API. jsdom does not
// lay out, so the driver gives the well a simple model of layout: every row is
// 20px tall (hidden rows 0) and the viewport is 300px. scrollTop, scrollHeight
// and offsetTop follow from it, so the page's own scroll arithmetic is what
// keeps (or loses) the viewer's place.

const paginationDriver = `
const { JSDOM } = require('jsdom');
const fs = require('fs');
const readline = require('readline');
const [htmlPath, scripts] = process.argv.slice(1);
const base = process.env.BASE;
const dom = new JSDOM(fs.readFileSync(htmlPath, 'utf8'), { url: process.env.URL, runScripts: 'outside-only', pretendToBeVisual: true });
const w = dom.window, d = w.document;
const H = 20, VIEW = 300;
const reqs = [];
const queue = [];
let hold = false, fail = false, top = 0, inflight = 0;
w.fetch = (u, o) => {
  const url = new URL(u, base);
  const rec = { url: url.pathname + url.search, end: url.searchParams.get('end'), limit: url.searchParams.get('limit') };
  reqs.push(rec);
  const run0 = () => {
    if (fail && rec.end !== null) { rec.status = 500; return Promise.resolve({ ok: false, status: 500, json: () => Promise.reject(new Error('500')) }); }
    return fetch(url, o).then(async (r) => { const j = await r.clone().json(); rec.start = j.start; rec.rend = j.end; rec.status = r.status; return r; });
  };
  const run = () => { inflight++; return run0().finally(() => { inflight--; }); };
  if (hold && rec.end !== null) return new Promise((res) => queue.push(() => res(run())));
  return run();
};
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
const snap = () => ({
  reqs, top: well.scrollTop, scrollHeight: well.scrollHeight,
  children: [...well.children].map((c) => ({ cls: c.className, text: txt(c), index: c.getAttribute('data-index'), hidden: c.hidden, off: offs(c),
    buttons: [...c.querySelectorAll('button')].map(txt) })),
  side: [...d.querySelectorAll('[data-log-step]')].map((b) => ({ name: b.getAttribute('data-name'), current: b.getAttribute('aria-current'), spin: !!b.querySelector('.logs-spin'), busy: b.getAttribute('aria-busy') })),
  toggles: [...d.querySelectorAll('.logs-head button')].map((b) => ({ text: txt(b), pressed: b.getAttribute('aria-pressed') })),
  note: d.querySelector('[data-jump-note]') && !d.querySelector('[data-jump-note]').hidden ? txt(d.querySelector('[data-jump-note]')) : '', wellHidden: well.hidden, state: txt(d.querySelector('[data-state]')),
});
(async () => {
  for (const s of scripts.split(',')) w.eval(fs.readFileSync(s, 'utf8'));
  await sleep(300);
  console.log(JSON.stringify(snap()));
  const rl = readline.createInterface({ input: process.stdin });
  for await (const line of rl) {
    const c = JSON.parse(line);
    if (c.hold !== undefined) hold = c.hold;
    if (c.fail !== undefined) fail = c.fail;
    if (c.silentScroll !== undefined) { top = Math.max(0, Math.min(c.silentScroll, maxTop())); }
    if (c.scroll !== undefined) well.scrollTop = c.scroll;
    if (c.release) { hold = false; while (queue.length) queue.shift()(); }
    if (c.click) {
      const x = c.click;
      const els = x.side ? [...d.querySelectorAll('[data-log-step]')].filter((b) => b.getAttribute('data-name') === x.side)
        : [...d.querySelectorAll('button')].filter((b) => txt(b) === x.text && !b.hidden);
      if (!els.length) { console.log(JSON.stringify({ error: 'no button ' + JSON.stringify(x) })); continue; }
      els[0].click();
    }
    await sleep(c.wait || 20);
    if (c.release) { for (let quiet = 0, n = 0; quiet < 4 && n < 100; n++) { await sleep(25); quiet = inflight === 0 ? quiet + 1 : 0; } }
    console.log(JSON.stringify(snap()));
  }
})();
`

type pagChild struct {
	Cls, Text string
	Index     *string
	Hidden    bool
	Off       int
	Buttons   []string
}

type pagSnap struct {
	Error string
	Reqs  []struct {
		URL, End, Limit string
		Start, Rend     *int
		Status          int
	}
	Top, ScrollHeight int
	Children          []pagChild
	Side              []struct {
		Name          string
		Current, Busy *string
		Spin          bool
	}
	Toggles []struct {
		Text, Pressed string
	}
	WellHidden bool
	State      string
	Note       string
}

type pagWorld struct {
	l        *logsTabWorld
	total    int
	step     string
	stepAt   int
	failed   []int
	cmd      *exec.Cmd
	in       io.WriteCloser
	out      *bufio.Reader
	snap     *pagSnap
	mark     int // requests before this index were the initial load
	anchor   int // the line whose viewport position must not change
	anchorAt int
	held     bool
}

func (p *pagWorld) stop() {
	if p.cmd != nil {
		p.in.Close()
		p.cmd.Process.Kill()
		p.cmd.Wait()
	}
	if p.l != nil {
		p.l.reset()
		if p.l.w != nil {
			p.l.w.close()
		}
	}
	*p = pagWorld{}
}

func (p *pagWorld) lineText(i int) string { return fmt.Sprintf("line %03d", i) }

// seed writes the attempt: n lines, one second apart; failed lines at the
// given indexes; and, when step is set, a step_started line at stepAt that
// owns every line after it.
func (p *pagWorld) seed(n int, step string, at int, failed []int) error {
	p.stop()
	p.l = &logsTabWorld{w: &runPageWorld{}}
	p.total, p.step, p.stepAt, p.failed, p.anchor = n, step, at, failed, -1
	r, err := p.l.createRun(domain.RunStateSucceeded)
	if err != nil {
		return err
	}
	isFailed := map[int]bool{}
	for _, f := range failed {
		isFailed[f] = true
	}
	var out []string
	for i := 0; i < n; i++ {
		ts := logsTabStart.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		switch {
		case step != "" && i == at:
			out = append(out, fmt.Sprintf("[%s] [status] step_started: %s", ts, step))
		case isFailed[i]:
			out = append(out, fmt.Sprintf("[%s] [script] error: broken thing %03d", ts, i))
		default:
			out = append(out, fmt.Sprintf("[%s] [script] %s", ts, p.lineText(i)))
		}
	}
	if step != "" {
		started := logsTabStart.Add(time.Duration(at) * time.Second)
		done := domain.StepExecution{StepName: step, Result: "success", StartedAt: started, CompletedAt: logsTabStart.Add(time.Duration(n) * time.Second)}
		if err := p.l.w.store.SaveCapture(context.Background(), r.ID, &done); err != nil {
			return err
		}
	}
	path, err := p.l.logPath(r)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.Join(out, "\n")+"\n"), 0o644)
}

func (p *pagWorld) send(c map[string]any) error {
	b, _ := json.Marshal(c)
	if _, err := fmt.Fprintf(p.in, "%s\n", b); err != nil {
		return err
	}
	return p.read()
}

func (p *pagWorld) read() error {
	line, err := p.out.ReadString('\n')
	if err != nil {
		return fmt.Errorf("page driver stopped: %v", err)
	}
	s := &pagSnap{}
	if err := json.Unmarshal([]byte(line), s); err != nil {
		return fmt.Errorf("page driver said %q: %v", line, err)
	}
	if s.Error != "" {
		return fmt.Errorf("%s", s.Error)
	}
	p.snap = s
	return nil
}

func (p *pagWorld) open(first, last int) error {
	if p.l == nil || len(p.l.w.runIDs) == 0 {
		return fmt.Errorf("no attempt is seeded")
	}
	w := p.l.w
	page, err := w.get(p.l.pageURL("?tab=logs"))
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "logspag")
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
	cmd := exec.Command("node", "-e", paginationDriver, htmlPath, scripts)
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"),
		"BASE="+w.server.URL, "URL=http://localhost"+p.l.pageURL("?tab=logs"))
	cmd.Stderr = os.Stderr
	if p.in, err = cmd.StdinPipe(); err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v", webDir, err)
	}
	p.cmd, p.out = cmd, bufio.NewReader(stdout)
	// Not the "wait for the first line" the driver prints after settling.
	if err := p.read(); err != nil {
		return err
	}
	p.mark = len(p.snap.Reqs)
	idx := p.lineIndexes()
	if len(idx) == 0 || idx[0] != first || idx[len(idx)-1] != last {
		return fmt.Errorf("the Logs tab shows lines %v, want %d to %d", span(idx), first, last)
	}
	return nil
}

func span(idx []int) string {
	if len(idx) == 0 {
		return "none"
	}
	return fmt.Sprintf("%d to %d (%d lines)", idx[0], idx[len(idx)-1], len(idx))
}

// lineIndexes are the log indexes of the line rows in the well, in order.
func (p *pagWorld) lineIndexes() []int {
	var out []int
	for _, c := range p.snap.Children {
		if c.Index != nil {
			n, _ := strconv.Atoi(*c.Index)
			out = append(out, n)
		}
	}
	return out
}

func (p *pagWorld) child(index int) (*pagChild, error) {
	for i := range p.snap.Children {
		c := &p.snap.Children[i]
		if c.Index != nil && *c.Index == strconv.Itoa(index) {
			return c, nil
		}
	}
	return nil, fmt.Errorf("line %d is not in the well", index)
}

// settle lets held requests answer and the page finish with them.
func (p *pagWorld) settle() error {
	p.held = false
	return p.send(map[string]any{"release": true, "wait": 100})
}

// userAction runs c with the page's requests held, so the loading state can
// be seen before it is settled.
func (p *pagWorld) userAction(c map[string]any) error {
	if err := p.send(map[string]any{"hold": true}); err != nil {
		return err
	}
	p.held = true
	return p.send(c)
}

func (p *pagWorld) newReqs() []struct {
	URL, End, Limit string
	Start, Rend     *int
	Status          int
} {
	return p.snap.Reqs[p.mark:]
}

func (p *pagWorld) wellText() string {
	var t []string
	for _, c := range p.snap.Children {
		if !c.Hidden {
			t = append(t, c.Text)
		}
	}
	return strings.Join(t, " | ")
}

func initLogsTabPaginationScenarios(ctx *godog.ScenarioContext) {
	p := &pagWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		p.stop()
		return c, nil
	})
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }

	ctx.Step(`^a finished attempt with (\d+) log lines for the pagination feature$`, func(n string) error {
		return p.seed(atoi(n), "", 0, nil)
	})
	ctx.Step(`^a finished attempt with (\d+) log lines whose step "([^"]*)" starts at line (\d+) for the pagination feature$`, func(n, step, at string) error {
		return p.seed(atoi(n), step, atoi(at), nil)
	})
	ctx.Step(`^a finished attempt with (\d+) log lines of which (\d+) are failed lines for the pagination feature$`, func(n, k string) error {
		t := atoi(n)
		var failed []int
		for i := 0; i < atoi(k); i++ {
			failed = append(failed, t-10-40*i)
		}
		sort.Ints(failed)
		return p.seed(t, "", 0, failed)
	})
	ctx.Step(`^a finished attempt with (\d+) log lines of which none are failed lines for the pagination feature$`, func(n string) error {
		return p.seed(atoi(n), "", 0, nil)
	})
	ctx.Step(`^the viewer has opened its Logs tab showing lines (\d+) to (\d+)$`, func(a, b string) error {
		return p.open(atoi(a), atoi(b))
	})
	ctx.Step(`^the viewer has scrolled up so that line (\d+) is at the top of the well$`, func(n string) error {
		c, err := p.child(atoi(n))
		if err != nil {
			return err
		}
		p.anchor = atoi(n)
		return p.send(map[string]any{"silentScroll": c.Off})
	})
	ctx.Step(`^the viewer scrolls to within 300px of the top of the well$`, func() error {
		if p.anchor < 0 {
			// Keep an eye on the line that ends up at the top.
			if err := p.send(map[string]any{"silentScroll": 150}); err != nil {
				return err
			}
			for _, c := range p.snap.Children {
				if c.Index != nil && c.Off >= p.snap.Top {
					p.anchor = atoi(*c.Index)
					break
				}
			}
		}
		if err := p.userAction(map[string]any{"scroll": 150}); err != nil {
			return err
		}
		c, err := p.child(p.anchor)
		if err != nil {
			return err
		}
		p.anchorAt = c.Off - p.snap.Top
		return nil
	})
	ctx.Step(`^the logs are requested again with end (\d+) and limit (\d+)$`, func(end, limit string) error {
		for _, r := range p.newReqs() {
			if r.End == end && r.Limit == limit {
				return nil
			}
		}
		return fmt.Errorf("no request with end=%s&limit=%s; requests after the first page: %v", end, limit, p.newReqs())
	})
	ctx.Step(`^a "([^"]*)" row shows while the page is loading$`, func(text string) error {
		if !p.held {
			return fmt.Errorf("the page is not loading")
		}
		for _, c := range p.snap.Children {
			if c.Text == text && !c.Hidden {
				return nil
			}
		}
		return fmt.Errorf("no %q row while loading; the well reads %s", text, p.wellText())
	})
	ctx.Step(`^lines (\d+) to (\d+) are placed above line (\d+)$`, func(a, b, c string) error {
		if err := p.settle(); err != nil {
			return err
		}
		first, last, at := atoi(a), atoi(b), atoi(c)
		idx := p.lineIndexes()
		pos := -1
		for i, n := range idx {
			if n == at {
				pos = i
			}
		}
		if pos < 0 {
			return fmt.Errorf("line %d is not in the well (lines %s)", at, span(idx))
		}
		want := last - first + 1
		if pos < want {
			return fmt.Errorf("only %d lines sit above line %d, want %d to %d (lines %s)", pos, at, first, last, span(idx))
		}
		for k := 0; k < want; k++ {
			if idx[pos-want+k] != first+k {
				return fmt.Errorf("above line %d the lines read %v, want %d to %d", at, idx[pos-want:pos], first, last)
			}
		}
		for i := 1; i < len(idx); i++ {
			if idx[i] != idx[i-1]+1 {
				return fmt.Errorf("the lines jump from %d to %d", idx[i-1], idx[i])
			}
		}
		for _, ch := range p.snap.Children {
			if ch.Index != nil {
				n := atoi(*ch.Index)
				if n >= first && n <= last && n != p.stepAt && !strings.Contains(ch.Text, p.lineText(n)) {
					return fmt.Errorf("line %d reads %q", n, ch.Text)
				}
			}
		}
		return nil
	})
	ctx.Step(`^line (\d+) is still at the same position in the viewport$`, func(n string) error {
		c, err := p.child(atoi(n))
		if err != nil {
			return err
		}
		if got := c.Off - p.snap.Top; got != p.anchorAt {
			return fmt.Errorf("line %s is %dpx from the top of the viewport, was %dpx", n, got, p.anchorAt)
		}
		return nil
	})
	ctx.Step(`^the top row of the well reads "([^"]*)"$`, func(text string) error {
		if err := p.settle(); err != nil {
			return err
		}
		if len(p.snap.Children) == 0 {
			return fmt.Errorf("the well is empty, want a top row %q", text)
		}
		if p.snap.Children[0].Text != text {
			return fmt.Errorf("the top row reads %q, want %q", p.snap.Children[0].Text, text)
		}
		return nil
	})
	ctx.Step(`^scrolling to the top again sends no further log request$`, func() error {
		before := len(p.snap.Reqs)
		if err := p.send(map[string]any{"scroll": 0, "wait": 200}); err != nil {
			return err
		}
		if err := p.send(map[string]any{"scroll": 100, "wait": 100}); err != nil {
			return err
		}
		if err := p.send(map[string]any{"scroll": 0, "wait": 200}); err != nil {
			return err
		}
		if n := len(p.snap.Reqs); n != before {
			return fmt.Errorf("%d further log requests were sent: %v", n-before, p.snap.Reqs[before:])
		}
		return nil
	})
	ctx.Step(`^the request for the previous page will fail$`, func() error { return p.send(map[string]any{"fail": true}) })
	ctx.Step(`^the request for the previous page will succeed$`, func() error { return p.send(map[string]any{"fail": false}) })
	ctx.Step(`^an inline row with a "([^"]*)" button replaces the "([^"]*)" row$`, func(btn, gone string) error {
		if err := p.settle(); err != nil {
			return err
		}
		found := false
		for _, c := range p.snap.Children {
			if strings.Contains(c.Text, gone) {
				return fmt.Errorf("the %q row is still there", gone)
			}
			for _, b := range c.Buttons {
				if b == btn && c.Index == nil {
					found = true
				}
			}
		}
		if !found {
			return fmt.Errorf("no inline row with a %q button; the well reads %s", btn, p.wellText())
		}
		return nil
	})
	ctx.Step(`^the lines already loaded stay visible$`, func() error {
		n := 0
		for _, c := range p.snap.Children {
			if c.Index != nil && !c.Hidden {
				n++
			}
		}
		if n != 100 {
			return fmt.Errorf("%d lines are visible, want the 100 already loaded", n)
		}
		return nil
	})
	ctx.Step(`^the viewer activates "([^"]*)"$`, func(text string) error {
		return p.userAction(map[string]any{"click": map[string]string{"text": text}})
	})
	ctx.Step(`^the Retry row is gone$`, func() error {
		for _, c := range p.snap.Children {
			for _, b := range c.Buttons {
				if b == "Retry" {
					return fmt.Errorf("the Retry row is still there: %s", c.Text)
				}
			}
			if strings.Contains(c.Text, "Loading earlier lines") {
				return fmt.Errorf("the loading row is still there")
			}
		}
		return nil
	})
	ctx.Step(`^the viewer clicks the "([^"]*)" step in the sidebar$`, func(name string) error {
		return p.userAction(map[string]any{"click": map[string]string{"side": name}})
	})
	ctx.Step(`^the sidebar item for "([^"]*)" shows a spinner while loading$`, func(name string) error {
		for _, s := range p.snap.Side {
			if s.Name == name {
				if !s.Spin {
					return fmt.Errorf("the %q item shows no spinner (side %+v, reqs %d, state %q)", name, p.snap.Side, len(p.snap.Reqs), p.snap.State)
				}
				return nil
			}
		}
		return fmt.Errorf("no sidebar item %q", name)
	})
	ctx.Step(`^the log pages from line (\d+) up to line (\d+) are loaded using the step's start index$`, func(a, b string) error {
		if err := p.settle(); err != nil {
			return err
		}
		from, to := atoi(a), atoi(b)
		type page struct{ start, end int }
		var pages []page
		for _, r := range p.newReqs() {
			if r.Start == nil || r.Rend == nil || *r.Rend > to {
				continue
			}
			if *r.Rend <= from {
				continue // a prefetch past the step once it is on screen
			}
			pages = append(pages, page{*r.Start, *r.Rend})
		}
		if len(pages) < 2 {
			return fmt.Errorf("the jump loaded %d pages, want several: %v", len(pages), p.newReqs())
		}
		end := to
		for _, pg := range pages {
			if pg.end != end {
				return fmt.Errorf("pages %v are not contiguous back from line %d", pages, to)
			}
			end = pg.start
		}
		if end != from {
			return fmt.Errorf("the pages stop at line %d, want exactly line %d (pages %v, requests %+v)", end, from, pages, p.newReqs())
		}
		idx := p.lineIndexes()
		if len(idx) == 0 || idx[0] > from {
			return fmt.Errorf("the well starts at line %v, want line %d loaded", span(idx), from)
		}
		return nil
	})
	ctx.Step(`^the sidebar spinner is gone$`, func() error {
		for _, s := range p.snap.Side {
			if s.Spin || s.Busy != nil {
				return fmt.Errorf("the %q item still shows a spinner", s.Name)
			}
		}
		return nil
	})
	ctx.Step(`^the viewport lands on the divider row for "([^"]*)"$`, func(name string) error {
		if err := p.settle(); err != nil {
			return err
		}
		for _, c := range p.snap.Children {
			if strings.Contains(c.Cls, "log-divider") && strings.HasPrefix(c.Text, name+" ") {
				if c.Off != p.snap.Top {
					return fmt.Errorf("the %q divider is %dpx from the top of the viewport", name, c.Off-p.snap.Top)
				}
				return nil
			}
		}
		return fmt.Errorf("no divider row for %q; the well reads %s", name, p.wellText())
	})
	ctx.Step(`^the "([^"]*)" sidebar item is marked current$`, func(name string) error {
		for _, s := range p.snap.Side {
			if s.Name == name {
				if s.Current == nil || *s.Current != "true" {
					return fmt.Errorf("the %q item is not marked current", name)
				}
				return nil
			}
		}
		return fmt.Errorf("no sidebar item %q", name)
	})
	ctx.Step(`^no further log request is sent$`, func() error {
		if err := p.settle(); err != nil {
			return err
		}
		if n := p.newReqs(); len(n) != 0 {
			return fmt.Errorf("log requests were sent: %v", n)
		}
		return nil
	})
	toggle := func(label string) func(string) error {
		return func(string) error {
			return p.send(map[string]any{"click": map[string]string{"text": label}, "wait": 50})
		}
	}
	ctx.Step(`^the viewer turns on "([^"]*)"$`, func(l string) error { return toggle(l)(l) })
	ctx.Step(`^the viewer turns off "([^"]*)"$`, func(l string) error { return toggle(l)(l) })
	ctx.Step(`^the "([^"]*)" toggle is pressed$`, func(label string) error {
		for _, t := range p.snap.Toggles {
			if t.Text == label {
				if t.Pressed != "true" {
					return fmt.Errorf("%q has aria-pressed=%q", label, t.Pressed)
				}
				return nil
			}
		}
		return fmt.Errorf("no %q toggle", label)
	})
	ctx.Step(`^the log well shows only failed lines$`, func() error {
		var got []int
		for _, c := range p.snap.Children {
			if c.Index != nil && !c.Hidden {
				n, _ := strconv.Atoi(*c.Index)
				got = append(got, n)
				if !strings.Contains(c.Text, "error:") {
					return fmt.Errorf("line %d is shown and is not a failed line: %q", n, c.Text)
				}
			}
		}
		if len(got) != len(p.failed) {
			return fmt.Errorf("the well shows lines %v, want the failed lines %v", got, p.failed)
		}
		for i := range got {
			if got[i] != p.failed[i] {
				return fmt.Errorf("the well shows lines %v, want the failed lines %v", got, p.failed)
			}
		}
		return nil
	})
	ctx.Step(`^the log well shows the message "([^"]*)"$`, func(msg string) error {
		for _, c := range p.snap.Children {
			if c.Index != nil && !c.Hidden {
				return fmt.Errorf("line %s is still shown", *c.Index)
			}
		}
		for _, c := range p.snap.Children {
			if !c.Hidden && c.Text == msg {
				return nil
			}
		}
		return fmt.Errorf("the well does not say %q; it reads %s", msg, p.wellText())
	})
	ctx.Step(`^the log well shows the loaded lines again$`, func() error {
		idx := p.lineIndexes()
		shown := 0
		for _, c := range p.snap.Children {
			if c.Index != nil && !c.Hidden {
				shown++
			}
			if !c.Hidden && c.Text == "No failed lines" {
				return fmt.Errorf("the No failed lines message is still shown")
			}
		}
		if shown != 100 || len(idx) != 100 {
			return fmt.Errorf("%d of %d loaded lines are shown, want all 100", shown, len(idx))
		}
		return nil
	})
}
