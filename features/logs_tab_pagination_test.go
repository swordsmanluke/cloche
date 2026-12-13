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

	"github.com/swordsmanluke/cloche/internal/domain"
)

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
