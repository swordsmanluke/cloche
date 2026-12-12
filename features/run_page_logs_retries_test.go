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

func init() { registerScenarios(initRunPageLogsRetriesScenarios) }

// Step definitions for run_page_logs_retries.feature. A run is seeded with
// several executions of the same step (captures plus the attempt's full.log),
// the real Run page and logs API are served, and the page's real scripts run
// in jsdom with fetch pointed at that server.

const retriesDriver = `
const { JSDOM } = require('jsdom');
const fs = require('fs');
const [htmlPath, scripts, actionsJSON] = process.argv.slice(1);
const base = process.env.BASE;
const dom = new JSDOM(fs.readFileSync(htmlPath, 'utf8'), { url: process.env.URL, runScripts: 'outside-only', pretendToBeVisual: true });
const w = dom.window;
const scrolled = [];
w.Element.prototype.scrollIntoView = function () { scrolled.push({ step: this.getAttribute('data-step'), nth: this.getAttribute('data-nth') }); };
w.fetch = (u, o) => fetch(new URL(u, base), o);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
(async () => {
  for (const s of scripts.split(',')) w.eval(fs.readFileSync(s, 'utf8'));
  await sleep(200);
  for (const a of JSON.parse(actionsJSON)) {
    const btns = [...w.document.querySelectorAll('[data-log-step]')].filter((b) => b.getAttribute('data-name') === a.step);
    btns[a.index].click();
    await sleep(100);
  }
  const d = w.document, $$ = (s) => [...d.querySelectorAll(s)];
  const note = d.querySelector('[data-jump-note]');
  console.log(JSON.stringify({
    dividers: $$('.log-divider').map((x) => ({ step: x.getAttribute('data-step'), nth: x.getAttribute('data-nth') })),
    buttons: $$('[data-log-step]').map((b) => ({ name: b.getAttribute('data-name'), nth: b.getAttribute('data-nth'), id: b.getAttribute('data-log-step'), current: b.getAttribute('aria-current') })),
    scrolled,
    note: note && !note.hidden ? note.textContent.trim() : '',
  }));
  w.close();
})();
`

type retriesSnap struct {
	Dividers []struct{ Step, Nth string }
	Buttons  []struct{ Name, Nth, ID, Current string }
	Scrolled []struct{ Step, Nth string }
	Note     string
}

type retriesWorld struct {
	l       *logsTabWorld
	actions []map[string]any
	snap    *retriesSnap
	query   string
	opened  bool
}

// seed writes an attempt running the given steps in order, each with a start
// line, output and a result line, then a trailing filler of extra lines for
// the last step when pad > 0.
func (r *retriesWorld) seed(pad int, steps ...string) error {
	l := r.l
	l.reset()
	run, err := l.createRun(domain.RunStateSucceeded)
	if err != nil {
		return err
	}
	var out []string
	n := 0
	add := func(typ, content string) {
		ts := logsTabStart.Add(time.Duration(n) * time.Second)
		n++
		out = append(out, fmt.Sprintf("[%s] [%s] %s", ts.Format(time.RFC3339), typ, content))
	}
	for i, step := range steps {
		started := logsTabStart.Add(time.Duration(n) * time.Second)
		add("status", "step_started: "+step)
		count := 3
		if i == len(steps)-1 {
			count += pad
		}
		for j := 0; j < count; j++ {
			add("script", fmt.Sprintf("%s try %d output %d", step, i+1, j))
		}
		add("status", "step_completed: "+step+" -> success")
		done := domain.StepExecution{StepName: step, Result: "success", StartedAt: started, CompletedAt: logsTabStart.Add(time.Duration(n) * time.Second)}
		if err := l.w.store.SaveCapture(context.Background(), run.ID, &done); err != nil {
			return err
		}
	}
	p, err := l.logPath(run)
	if err != nil {
		return err
	}
	return os.WriteFile(p, []byte(strings.Join(out, "\n")+"\n"), 0o644)
}

func (r *retriesWorld) run() error {
	dir, err := os.MkdirTemp("", "logsretries")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	htmlPath := filepath.Join(dir, "page.html")
	if err := os.WriteFile(htmlPath, []byte(r.l.w.page), 0o644); err != nil {
		return err
	}
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	scripts := filepath.Join(abs, "static/run-page.js") + "," + filepath.Join(abs, "static/run-logs.js")
	acts, err := json.Marshal(append([]map[string]any{}, r.actions...))
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", retriesDriver, htmlPath, scripts, string(acts))
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"),
		"BASE="+r.l.w.server.URL, "URL=http://localhost"+r.l.pageURL(r.query))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom): %v\n%s", err, out)
	}
	r.snap = &retriesSnap{}
	return json.Unmarshal(out, r.snap)
}

func (r *retriesWorld) state() (*retriesSnap, error) {
	if !r.opened {
		return nil, fmt.Errorf("no run page is open")
	}
	if r.snap == nil {
		if err := r.run(); err != nil {
			return nil, err
		}
	}
	return r.snap, nil
}

func (r *retriesWorld) open(query string) error {
	if len(r.l.w.runIDs) == 0 {
		return fmt.Errorf("no attempt is seeded")
	}
	q := strings.SplitN(query, "#", 2)[0]
	page, err := r.l.w.get(r.l.pageURL(q))
	if err != nil {
		return err
	}
	r.l.w.page, r.query, r.actions, r.snap, r.opened = page, query, nil, nil, true
	_, err = r.state()
	return err
}

// sidebarID is the step id the sidebar gives try nth of step name, read from
// the served page.
func (r *retriesWorld) sidebarID(name string, nth int) (string, error) {
	page, err := r.l.w.get(r.l.pageURL("?tab=logs"))
	if err != nil {
		return "", err
	}
	re := regexp.MustCompile(`data-log-step="([^"]*)" data-name="` + regexp.QuoteMeta(name) + `" data-nth="(\d+)"`)
	for _, m := range re.FindAllStringSubmatch(page, -1) {
		if m[2] == fmt.Sprint(nth) {
			return m[1], nil
		}
	}
	return "", fmt.Errorf("the sidebar has no try %d of %q", nth, name)
}

func (r *retriesWorld) dividersOf(name string) []string {
	var got []string
	for _, d := range r.snap.Dividers {
		if d.Step == name {
			got = append(got, d.Nth)
		}
	}
	return got
}

func (r *retriesWorld) scrolledTo(name, nth string) error {
	s, err := r.state()
	if err != nil {
		return err
	}
	if len(s.Scrolled) == 0 {
		return fmt.Errorf("the log well did not scroll (dividers %v)", s.Dividers)
	}
	last := s.Scrolled[len(s.Scrolled)-1]
	if last.Step != name || last.Nth != nth {
		return fmt.Errorf("the log well scrolled to %s try %s, want %s try %s", last.Step, last.Nth, name, nth)
	}
	return nil
}

func initRunPageLogsRetriesScenarios(ctx *godog.ScenarioContext) {
	r := &retriesWorld{l: &logsTabWorld{}}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		r.l.reset()
		*r = retriesWorld{l: r.l}
		return c, nil
	})
	ctx.Step(`^a finished attempt where step "test" ran twice in a row, with output from each try$`, func() error { return r.seed(0, "test", "test") })
	ctx.Step(`^a finished attempt where step "test" ran, then "fix", then "test" again$`, func() error { return r.seed(0, "test", "fix", "test") })
	ctx.Step(`^a finished attempt whose second try of "test" has no lines in the loaded window$`, func() error {
		// Both tries of "test" come before 150 lines of "fix": the last 100 lines hold only "fix".
		return r.seed(150, "test", "test", "fix")
	})
	ctx.Step(`^the retry viewer opens the logs tab of that attempt$`, func() error { return r.open("?tab=logs") })
	ctx.Step(`^the retry viewer opens the logs tab with the step link of try 2 of "([^"]*)"$`, func(name string) error {
		id, err := r.sidebarID(name, 2)
		if err != nil {
			return err
		}
		return r.open("?tab=logs#step=" + id)
	})
	ctx.Step(`^the retry viewer clicks the second "([^"]*)" button in the sidebar$`, func(name string) error {
		if _, err := r.state(); err != nil {
			return err
		}
		r.actions = append(r.actions, map[string]any{"step": name, "index": 1})
		r.snap = nil
		_, err := r.state()
		return err
	})
	ctx.Step(`^the log well has two dividers for "([^"]*)", numbered try 1 and try 2$`, func(name string) error {
		s, err := r.state()
		if err != nil {
			return err
		}
		if got := r.dividersOf(name); strings.Join(got, ",") != "1,2" {
			return fmt.Errorf("dividers for %q are numbered %v, want [1 2] (all: %v)", name, got, s.Dividers)
		}
		return nil
	})
	ctx.Step(`^the retry sidebar lists "([^"]*)" twice, as try 1 and try 2$`, func(name string) error {
		s, err := r.state()
		if err != nil {
			return err
		}
		var got []string
		for _, b := range s.Buttons {
			if b.Name == name {
				got = append(got, b.Nth)
			}
		}
		if strings.Join(got, ",") != "1,2" {
			return fmt.Errorf("the sidebar lists %q as tries %v, want [1 2]", name, got)
		}
		return nil
	})
	ctx.Step(`^the log well scrolls to the divider of try 2 of "([^"]*)"$`, func(name string) error { return r.scrolledTo(name, "2") })
	ctx.Step(`^the log well is scrolled to the divider of try 2 of "([^"]*)"$`, func(name string) error { return r.scrolledTo(name, "2") })
	ctx.Step(`^the second "([^"]*)" sidebar button has aria-current set$`, func(name string) error {
		s, err := r.state()
		if err != nil {
			return err
		}
		var same []int
		for i, b := range s.Buttons {
			if b.Name == name {
				same = append(same, i)
			}
		}
		if len(same) < 2 {
			return fmt.Errorf("the sidebar has %d buttons for %q", len(same), name)
		}
		for k, i := range same {
			if has := s.Buttons[i].Current != ""; has != (k == 1) {
				return fmt.Errorf("button %d of %q has aria-current=%q", k+1, name, s.Buttons[i].Current)
			}
		}
		return nil
	})
	ctx.Step(`^the log well has dividers for "([^"]*)", "([^"]*)" and "([^"]*)" in that order$`, func(a, b, c string) error {
		s, err := r.state()
		if err != nil {
			return err
		}
		var got []string
		for _, d := range s.Dividers {
			got = append(got, d.Step+"#"+d.Nth)
		}
		want := []string{a + "#1", b + "#1", c + "#2"}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			return fmt.Errorf("dividers are %v, want %v", got, want)
		}
		return nil
	})
	ctx.Step(`^the retry viewer sees a message that the try is not in the loaded lines$`, func() error {
		s, err := r.state()
		if err != nil {
			return err
		}
		if !strings.Contains(s.Note, "not in the loaded lines") {
			return fmt.Errorf("no message about the missing try; the page says %q", s.Note)
		}
		return nil
	})
	ctx.Step(`^the log well does not move$`, func() error {
		s, err := r.state()
		if err != nil {
			return err
		}
		if len(s.Scrolled) != 0 {
			return fmt.Errorf("the log well scrolled: %v", s.Scrolled)
		}
		for _, b := range s.Buttons {
			if b.Current != "" {
				return fmt.Errorf("sidebar button %s try %s was marked current", b.Name, b.Nth)
			}
		}
		return nil
	})
}
