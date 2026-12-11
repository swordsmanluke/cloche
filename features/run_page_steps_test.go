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
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/stepinput"
)

func init() { registerScenarios(initRunPageStepsScenarios) }

// Step definitions for run_page_steps.feature. Scenarios seed a real run (steps,
// step inputs, output files, the attempt's full.log and the workflow file) and
// open the real Run page through the world
// of run_page_header_test.go. Clicks and tab presses run the page's real
// static/run-page.js in jsdom (node, from internal/adapters/web/node_modules),
// so the interaction is exercised, not just the markup. Shared steps ("the user
// opens the run page", "the page does not scroll horizontally") are bound in
// run_page_header_test.go and trends_page_test.go.

const webDir = "../internal/adapters/web"

// pageDriver replays user actions against the rendered page in jsdom.
const pageDriver = `
const { JSDOM } = require('jsdom');
const fs = require('fs');
const [htmlPath, jsPath, actionsJSON] = process.argv.slice(1);
const dom = new JSDOM(fs.readFileSync(htmlPath, 'utf8'), { url: 'http://localhost/p/tasks/t/runs/r', runScripts: 'outside-only' });
const w = dom.window;
const scrolled = [];
const copied = [];
Object.defineProperty(w.navigator, 'clipboard', { value: { writeText: (u) => { copied.push(u); return Promise.resolve(); } } });
w.Element.prototype.scrollIntoView = function () { scrolled.push(this.textContent.trim()); };
w.eval(fs.readFileSync(jsPath, 'utf8'));
const visible = () => [...w.document.querySelectorAll('.run-detail-pane')].find((p) => !p.hidden) || w.document.createElement('section');
for (const a of JSON.parse(actionsJSON)) {
  if (a.row) w.document.querySelector('.run-step[data-step="' + a.row + '"]').click();
  if (a.tab) [...visible().querySelectorAll('[data-tab]')].find((b) => b.textContent.trim() === a.tab).click();
  if (a.jump) visible().querySelector('[data-jump]').click();
  if (a.copy) visible().querySelector('[data-copy]').click();
}
const p = visible();
const E = { textContent: '', dataset: {}, querySelector: () => null, querySelectorAll: () => [] };
const shown = [...p.querySelectorAll('[data-pane]')].find((x) => !x.hidden) || E;
const out = p.querySelector('[data-pane="output"]') || E;
console.log(JSON.stringify({
  rows: [...w.document.querySelectorAll('.run-step[data-step]')].map((r) => ({ id: r.dataset.step, selected: r.classList.contains('row-sel') && r.getAttribute('aria-current') === 'step' })),
  detail: p.dataset.step,
  heading: (p.querySelector('h3') || E).textContent.trim(),
  pill: (p.querySelector('.pill') || E).textContent.trim(),
  tabs: [...p.querySelectorAll('[data-tab]')].map((b) => ({ label: b.textContent.trim(), pressed: b.getAttribute('aria-pressed') })),
  pane: shown.dataset.pane,
  text: (shown.textContent || '').replace(/\s+/g, ' ').trim(),
  count: (out.querySelector('.run-count') || {}).textContent || '',
  failed: out.querySelectorAll('.run-line-fail').length,
  scrolled,
  copied,
  missing: !!w.document.getElementById('step-missing') && !w.document.getElementById('step-missing').hidden,
}));
`

type pageState struct {
	Rows []struct {
		ID       string
		Selected bool
	}
	Detail, Heading, Pill string
	Tabs                  []struct {
		Label   string
		Pressed string
	}
	Pane, Text, Count string
	Failed            int
	Scrolled          []string
	Copied            []string
	Missing           bool
}

type runStepsWorld struct {
	actions []map[string]any
	state   *pageState
	seen    []pageState // states after each tab the scenario viewed
}

func (s *runStepsWorld) world() (*runPageWorld, error) {
	if activeRunPage == nil || activeRunPage.page == "" {
		return nil, fmt.Errorf("no run page is open")
	}
	return activeRunPage, nil
}

// act records a user action and replays all actions on the page.
func (s *runStepsWorld) act(a map[string]any) error {
	w, err := s.world()
	if err != nil {
		return err
	}
	s.actions = append(s.actions, a)
	dir, err := os.MkdirTemp("", "runsteps")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	htmlPath := filepath.Join(dir, "page.html")
	if err := os.WriteFile(htmlPath, []byte(w.page), 0o644); err != nil {
		return err
	}
	abs, _ := filepath.Abs(webDir)
	acts, _ := json.Marshal(s.actions)
	cmd := exec.Command("node", "-e", pageDriver, htmlPath, filepath.Join(abs, "static/run-page.js"), string(acts))
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, out)
	}
	s.state = &pageState{}
	return json.Unmarshal(out, s.state)
}

func (s *runStepsWorld) need() (*pageState, error) {
	if s.state == nil {
		if err := s.act(map[string]any{}); err != nil {
			return nil, err
		}
	}
	return s.state, nil
}

// realWorkflow is the project's develop workflow as the seeded run executed it.
const realWorkflow = `workflow develop {
  step implement {
    prompt = file("implement.md")
    results = [success, fail]
  }
  step verify-changes {
    run = "scripts/verify-changes.sh"
    results = [success, fail]
  }
  step test {
    run = "make test 2>&1"
    results = [success, fail]
  }
  step fix {
    prompt = file("fix.md")
    results = [success, fail, give-up]
  }
  step review {
    prompt = file("review.md")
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
  fix:give-up -> abort
  review:success -> done
  review:fail -> abort
}
`

// seedFailedRun saves a real failed develop run: implement, verify-changes,
// test (exit 1), fix twice (the second gives up); review never ran. Step
// inputs, output files, the workflow file and the attempt's full.log are
// written the way the daemon writes them.
func (s *runStepsWorld) seedFailedRun() error {
	if activeRunPage == nil {
		return fmt.Errorf("run page world missing")
	}
	w := activeRunPage
	if err := w.init(); err != nil {
		return err
	}
	ctx := context.Background()
	id := fmt.Sprintf("r-%d", len(w.runIDs)+1)
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.TaskID, r.TaskTitle, r.AttemptID = w.dir, "ck-42", "Add retry budget", "att-"+id
	r.State = domain.RunStateFailed
	r.ContainerID, r.ContainerKept = "c-83f1d2", true
	r.StartedAt = time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	r.CompletedAt = r.StartedAt.Add(4*time.Minute + 52*time.Second)
	if err := w.store.CreateRun(ctx, r); err != nil {
		return err
	}
	if err := w.store.UpdateRun(ctx, r); err != nil {
		return err
	}
	at := func(m, sec int) time.Time {
		return r.StartedAt.Add(time.Duration(m)*time.Minute + time.Duration(sec)*time.Second)
	}
	claude := func(in, out int64) *domain.TokenUsage {
		return &domain.TokenUsage{InputTokens: in, OutputTokens: out, AgentName: "claude"}
	}
	caps := []domain.StepExecution{
		{StepName: "implement", Result: "success", StartedAt: at(0, 2), CompletedAt: at(2, 13), Usage: claude(50000, 11000)},
		{StepName: "verify-changes", Result: "success", StartedAt: at(2, 13), CompletedAt: at(2, 19)},
		{StepName: "test", Result: "fail", StartedAt: at(2, 19), CompletedAt: at(3, 7)},
		{StepName: "fix", Result: "success", StartedAt: at(3, 7), CompletedAt: at(4, 5), Usage: claude(20000, 4300)},
		{StepName: "fix", Result: "give-up", StartedAt: at(4, 5), CompletedAt: at(4, 52), Usage: claude(12000, 4100)},
	}
	for i := range caps {
		if err := w.store.SaveCapture(ctx, id, &caps[i]); err != nil {
			return err
		}
	}
	env := []string{"CLOCHE_RUN_ID=" + id, "CLOCHE_TASK_ID=ck-42", "CLOCHE_ATTEMPT_ID=att-" + id, "CLOCHE_PROJECT=p"}
	for _, n := range []string{"GOFLAGS", "GOPATH", "HOME", "PATH", "TERM", "TZ", "LANG", "CI"} {
		env = append(env, n+"=x")
	}
	inputs := []*domain.StepInput{
		{RunID: id, StepName: "implement", Kind: domain.StepInputPrompt, Content: "You are implementing task ck-42: Add retry budget.\n\nRead the task description, make the change in small commits, and run `make test` before you finish.\nDo not edit files under docs/ in this step."},
		{RunID: id, StepName: "verify-changes", Kind: domain.StepInputScript, Content: stepinput.Script("scripts/verify-changes.sh", env, nil)},
		{RunID: id, StepName: "test", Kind: domain.StepInputScript, Content: stepinput.Script("make test 2>&1", env, nil)},
		{RunID: id, StepName: "fix", Kind: domain.StepInputPrompt, Content: "The test step failed with exit code 1.\n\nFix the code so that the test passes."},
		{RunID: id, StepName: "fix", Kind: domain.StepInputPrompt, Content: "The test step failed again."},
	}
	for _, in := range inputs {
		if err := w.store.SaveStepInput(ctx, in); err != nil {
			return err
		}
	}
	// Output files (legacy layout .cloche/<run>/output/<step>.log) and the workflow file.
	out := filepath.Join(w.dir, ".cloche", id, "output")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	logs := map[string]string{
		"implement": "Reading internal/queue/retry.go\nAdded RetryBudget to Queue\n",
		"test": "go test ./...\nok  \tgithub.com/example/app/internal/config\t0.412s\nrunning TestRetryBudget\n" +
			"    retry_test.go:41: error: expected 3 retries, got 0\n--- FAIL: TestRetryBudget (0.01s)\n" +
			"FAIL\tgithub.com/example/app/internal/queue\t12.208s (a deliberately long line to show that it wraps instead of scrolling the panel sideways: /workspace/internal/queue/retry_test.go:41 retry budget exhausted before the first attempt)\n" +
			"exit status 1\n",
		"fix": "Reading internal/queue/retry_test.go\nEditing internal/queue/retry.go\n",
	}
	for step, text := range logs {
		if err := os.WriteFile(filepath.Join(out, step+".log"), []byte(text), 0o644); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.dir, ".cloche", "develop.cloche"), []byte(realWorkflow), 0o644); err != nil {
		return err
	}
	// The attempt's full.log. Nothing is logged while verify-changes runs.
	logDir := filepath.Join(w.dir, ".cloche", "logs", "ck-42", "att-"+id)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	ts := func(m, sec int) string { return at(m, sec).Format(time.RFC3339) }
	fullLog := "[" + ts(0, 0) + "] [status] run started workflow=develop\n" +
		"[" + ts(0, 2) + "] [status] step develop.implement started\n" +
		"[" + ts(2, 12) + "] [status] step develop.implement result=success  wire implement:success -> verify-changes\n" +
		"[" + ts(2, 25) + "] [script] exec c-83f1d2: make test 2>&1\n" +
		"[" + ts(3, 7) + "] [status] step develop.test result=fail  wire test:fail -> fix\n" +
		"[" + ts(4, 52) + "] [status] run failed at develop > test\n"
	if err := os.WriteFile(filepath.Join(logDir, "full.log"), []byte(fullLog), 0o644); err != nil {
		return err
	}
	w.runIDs = append(w.runIDs, id)
	return nil
}

// openAt opens the latest run's page with a query string such as "?step=fix-1".
func (s *runStepsWorld) openAt(query string) error {
	w, err := s.world0()
	if err != nil {
		return err
	}
	s.actions, s.state = nil, nil
	w.page, err = w.get("/" + filepath.Base(w.dir) + "/tasks/ck-42/runs/" + w.runIDs[len(w.runIDs)-1] + query)
	w.loaded = err == nil
	if err == nil && w.css == "" {
		w.css, err = w.get("/static/style.css")
	}
	return err
}

func (s *runStepsWorld) world0() (*runPageWorld, error) {
	if activeRunPage == nil || len(activeRunPage.runIDs) == 0 {
		return nil, fmt.Errorf("no run is seeded")
	}
	return activeRunPage, nil
}

func (s *runStepsWorld) open() error {
	return activeRunPage.openAttempt(len(activeRunPage.runIDs))
}

func (s *runStepsWorld) seedAndOpen() error {
	if err := s.seedFailedRun(); err != nil {
		return err
	}
	return s.open()
}

func (s *runStepsWorld) selectStep(id string) error {
	if err := s.seedAndOpen(); err != nil {
		return err
	}
	return s.act(map[string]any{"row": id})
}

func (s *runStepsWorld) rowHTML(id string) (string, error) {
	w, err := s.world()
	if err != nil {
		return "", err
	}
	re := regexp.MustCompile(`(?s)<a class="row run-step[^"]*" href="[^"]*" data-step="` + regexp.QuoteMeta(id) + `".*?</a>`)
	m := re.FindString(w.page)
	if m == "" {
		return "", fmt.Errorf("no steps-table row for %q", id)
	}
	return m, nil
}

func (s *runStepsWorld) allRows() []string {
	return regexp.MustCompile(`(?s)<a class="row run-step[^"]*" href="[^"]*" data-step=.*?</a>`).FindAllString(activeRunPage.page, -1)
}

func (s *runStepsWorld) tabPressed(label, want string) error {
	st, err := s.need()
	if err != nil {
		return err
	}
	for _, t := range st.Tabs {
		if t.Label == label && t.Pressed != want {
			return fmt.Errorf("tab %q has aria-pressed %q, want %q", t.Label, t.Pressed, want)
		}
	}
	return nil
}

func initRunPageStepsScenarios(ctx *godog.ScenarioContext) {
	s := &runStepsWorld{}

	ctx.Step(`^a finished run whose develop workflow failed at the test step$`, s.seedFailedRun)
	ctx.Step(`^a finished run where the fix step ran twice$`, s.seedFailedRun) // the seeded run's fix step has two tries
	ctx.Step(`^a finished run with a failed step$`, s.seedFailedRun)
	ctx.Step(`^a run where step "([^"]*)" ran with develop\.cloche at revision "([^"]*)" and the current revision is "([^"]*)"$`, func(step, ran, cur string) error {
		if err := s.seedFailedRun(); err != nil {
			return err
		}
		w := activeRunPage
		id := w.runIDs[len(w.runIDs)-1]
		for k, v := range map[string]string{"develop:" + step + ":prompt_file": "develop.cloche", "develop:" + step + ":prompt_rev": ran} {
			if err := w.store.SetContextKey(context.Background(), "ck-42", "att-"+id, id, k, v); err != nil {
				return err
			}
		}
		// The current revision is read from git; the scenario names one, so stub the lookup.
		w.opts = []web.HandlerOption{web.WithFileRevision(func(_, rel string) string {
			if rel == "develop.cloche" {
				return cur
			}
			return ""
		})}
		return s.open()
	})
	ctx.Step(`^the user has selected the "([^"]*)" step on the run page$`, s.selectStep)
	ctx.Step(`^the user has selected the failed "([^"]*)" step on the run page$`, s.selectStep)
	ctx.Step(`^the user has selected an agent step on the run page$`, func() error { return s.selectStep("implement") })
	ctx.Step(`^the user opens the run page at 375px wide$`, s.open)

	ctx.Step(`^the steps table has the columns Step, Type, Started, Duration, Result and Tokens$`, func() error {
		return activeRunPage.contains(`<span>Step</span><span>Type</span><span>Started</span><span>Duration</span><span>Result</span><span class="num">Tokens</span>`)
	})
	ctx.Step(`^child steps are indented under their parent step$`, func() error {
		parent, err := s.rowHTML("develop")
		if err != nil {
			return err
		}
		child, err := s.rowHTML("test")
		if err != nil {
			return err
		}
		if !strings.Contains(parent, "padding-left: 0px") || !strings.Contains(child, "padding-left: 20px") {
			return fmt.Errorf("child is not indented 20px under its parent")
		}
		return nil
	})
	ctx.Step(`^each step's result is shown as a word: success, fail, give-up or not run$`, func() error {
		seen := map[string]bool{}
		for _, r := range s.allRows() {
			m := regexp.MustCompile(`<span class="pill p-[a-z]+">([^<]*)</span>`).FindStringSubmatch(r)
			if m == nil {
				return fmt.Errorf("row has no result pill: %s", r)
			}
			seen[m[1]] = true
		}
		for _, w := range []string{"success", "fail", "give-up", "not run"} {
			if !seen[w] {
				return fmt.Errorf("no row shows %q (saw %v)", w, seen)
			}
		}
		return nil
	})
	ctx.Step(`^each step's duration has a bar proportional to the longest step$`, func() error {
		widths := map[string]bool{}
		for _, r := range s.allRows() {
			m := regexp.MustCompile(`<span style="width: (\d+)%">`).FindStringSubmatch(r)
			if m == nil {
				return fmt.Errorf("row has no duration bar")
			}
			widths[m[1]] = true
		}
		if !widths["100"] || len(widths) < 3 {
			return fmt.Errorf("bar widths are not proportional, with one at 100%%: %v", widths)
		}
		return nil
	})
	ctx.Step(`^the steps table shows "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		return activeRunPage.contains(`class="run-step-name" style="padding-left: 20px">`+a+`<`, `>`+b+`<`)
	})

	ctx.Step(`^the user clicks the "([^"]*)" row in the steps table$`, func(id string) error { return s.act(map[string]any{"row": id}) })
	ctx.Step(`^the "([^"]*)" row is marked as selected$`, func(id string) error {
		st, err := s.need()
		if err != nil {
			return err
		}
		for _, r := range st.Rows {
			if (r.ID == id) != r.Selected {
				return fmt.Errorf("row %q selected=%v", r.ID, r.Selected)
			}
		}
		return nil
	})
	ctx.Step(`^the step detail shows the name "([^"]*)" with a "([^"]*)" result$`, func(name, pill string) error {
		st, err := s.need()
		if err != nil {
			return err
		}
		if st.Heading != name || st.Pill != pill {
			return fmt.Errorf("detail shows %q with %q, want %q with %q", st.Heading, st.Pill, name, pill)
		}
		return nil
	})
	ctx.Step(`^the step detail has a one-line summary with type, start and end times, duration, exit code and next step$`, func() error {
		return activeRunPage.contains(`Script step · 09:02:19 to 09:03:07 · 48.0s · exit code 1 · next: fix`)
	})
	ctx.Step(`^the step detail shows the step path$`, func() error {
		return activeRunPage.contains(`<p class="mono run-path">develop &gt; test</p>`)
	})
	ctx.Step(`^the step detail has a Copy link button$`, func() error {
		return activeRunPage.contains(`data-copy>Copy link</button>`)
	})
	ctx.Step(`^the user selects the "([^"]*)" step$`, func(id string) error { return s.act(map[string]any{"row": id}) })
	ctx.Step(`^the step detail says "([^"]*)"$`, func(text string) error {
		st, err := s.need()
		if err != nil {
			return err
		}
		_ = st
		return activeRunPage.contains(text)
	})
	ctx.Step(`^the note has a "([^"]*)" link$`, func(text string) error {
		return activeRunPage.contains(`<a class="lnk" href="/` + filepath.Base(activeRunPage.dir) + `/trends">` + text + `</a>`)
	})

	ctx.Step(`^the user presses the "([^"]*)" tab$`, func(label string) error { return s.act(map[string]any{"tab": label}) })
	ctx.Step(`^the user views the Output tab$`, func() error { return s.act(map[string]any{"tab": "Output"}) })
	ctx.Step(`^the "([^"]*)" tab has aria-pressed "([^"]*)" and the other tabs have aria-pressed "([^"]*)"$`, func(label, want, other string) error {
		st, err := s.need()
		if err != nil {
			return err
		}
		for _, t := range st.Tabs {
			w := other
			if t.Label == label {
				w = want
			}
			if t.Pressed != w {
				return fmt.Errorf("tab %q has aria-pressed %q, want %q", t.Label, t.Pressed, w)
			}
		}
		return nil
	})
	ctx.Step(`^the "([^"]*)" tab has aria-pressed "([^"]*)"$`, s.tabPressed)
	ctx.Step(`^the input shows the command, working directory, container, environment variable count and wires$`, func() error {
		st, err := s.need()
		if err != nil {
			return err
		}
		for _, want := range []string{"make test 2>&1", "/workspace", "c-83f1d2", "12 variables", "success -> review, fail -> fix"} {
			if st.Pane != "input" || !strings.Contains(st.Text, want) {
				return fmt.Errorf("input pane (%s) lacks %q: %s", st.Pane, want, st.Text)
			}
		}
		return nil
	})
	ctx.Step(`^the system log shows the daemon's lines for the step's start-to-end window$`, func() error {
		st, err := s.need()
		if err != nil {
			return err
		}
		if st.Pane != "log" || !strings.Contains(st.Text, "from 09:02:19 to 09:03:07") || !strings.Contains(st.Text, "step develop.test result=fail") {
			return fmt.Errorf("system log pane wrong (%s): %s", st.Pane, st.Text)
		}
		if strings.Contains(st.Text, "run started workflow=develop") {
			return fmt.Errorf("system log shows a line outside the step window")
		}
		return nil
	})

	ctx.Step(`^the output shows a line count$`, func() error {
		st, err := s.need()
		if err != nil {
			return err
		}
		if !regexp.MustCompile(`^\d+ lines?$`).MatchString(st.Count) {
			return fmt.Errorf("line count is %q", st.Count)
		}
		return nil
	})
	ctx.Step(`^lines from the failure are highlighted as failed$`, func() error {
		st, err := s.need()
		if err != nil {
			return err
		}
		if st.Failed == 0 {
			return fmt.Errorf("no output line is highlighted as failed")
		}
		return nil
	})
	ctx.Step(`^long output lines wrap instead of scrolling sideways$`, func() error {
		w, err := s.world()
		if err != nil {
			return err
		}
		if !regexp.MustCompile(`\.rd \.run-text \{[^}]*overflow-wrap: anywhere`).MatchString(w.css) ||
			!regexp.MustCompile(`\.rd \.run-line \{[^}]*grid-template-columns: 96px`).MatchString(w.css) {
			return fmt.Errorf("stylesheet: output lines do not wrap in a 96px-timestamp grid")
		}
		return nil
	})
	ctx.Step(`^the user clicks "Jump to first failure"$`, func() error { return s.act(map[string]any{"jump": true}) })
	ctx.Step(`^the first failed line is scrolled into view$`, func() error {
		st, err := s.need()
		if err != nil {
			return err
		}
		if len(st.Scrolled) != 1 || !strings.Contains(st.Scrolled[0], "retry_test.go:41") {
			return fmt.Errorf("scrolled to %q, want the first failed line", st.Scrolled)
		}
		return nil
	})
	ctx.Step(`^the full prompt sent to the agent is shown$`, func() error {
		st, err := s.need()
		if err != nil {
			return err
		}
		if st.Pane != "input" || !strings.Contains(st.Text, "You are implementing task ck-42") || !strings.Contains(st.Text, "Do not edit files under docs/ in this step.") {
			return fmt.Errorf("prompt not shown in full: %s", st.Text)
		}
		return nil
	})
	ctx.Step(`^the steps table and step detail are stacked one above the other$`, func() error {
		w, err := s.world()
		if err != nil {
			return err
		}
		for _, re := range []string{`\.rd \.run-cols \{[^}]*flex-wrap: wrap`, `\.rd \.run-steps \{[^}]*flex: 1 1 600px[^}]*min-width: 0`, `\.rd \.run-detail \{[^}]*min-width: 0`} {
			if !regexp.MustCompile(re).MatchString(w.css) {
				return fmt.Errorf("stylesheet lacks %s", re)
			}
		}
		return nil
	})
	ctx.Step(`^a real finished run whose test step exited with code 1$`, s.seedFailedRun)
	ctx.Step(`^the user opens the run page and selects the "([^"]*)" step$`, func(id string) error {
		if err := s.open(); err != nil {
			return err
		}
		return s.act(map[string]any{"row": id})
	})
	ctx.Step(`^the steps table lists the steps the run actually executed with their recorded durations, results and tokens$`, func() error {
		want := map[string][]string{
			"develop":        {">develop<", "workflow", "4m52s", "fail", "101.4k"},
			"implement":      {">implement<", "agent · claude", "09:00:02", "2m11s", "success", "61.0k"},
			"verify-changes": {"script", "09:02:13", "6.0s", "success"},
			"test":           {"09:02:19", "48.0s", "fail"},
			"fix-1":          {"fix · try 1 of 2", "58.0s", "success", "24.3k"},
			"fix-2":          {"fix · try 2 of 2", "47.0s", "give-up", "16.1k"},
			"review":         {"not run"},
		}
		rows := s.allRows()
		if len(rows) != len(want) {
			return fmt.Errorf("steps table has %d rows, want the %d steps the run has", len(rows), len(want))
		}
		for id, parts := range want {
			row, err := s.rowHTML(id)
			if err != nil {
				return err
			}
			for _, p := range parts {
				if !strings.Contains(row, p) {
					return fmt.Errorf("row %q lacks %q: %s", id, p, row)
				}
			}
		}
		return nil
	})
	ctx.Step(`^the Output tab shows that step's log with the first failure marked$`, func() error {
		if err := s.act(map[string]any{"tab": "Output"}); err != nil {
			return err
		}
		st := s.state
		if st.Pane != "output" || !strings.Contains(st.Text, "go test ./...") || st.Failed != 4 || !strings.HasPrefix(st.Count, "7 lines") {
			return fmt.Errorf("output pane (%s, %d failed, %q) does not show the test log: %s", st.Pane, st.Failed, st.Count, st.Text)
		}
		if err := s.act(map[string]any{"jump": true}); err != nil {
			return err
		}
		if sc := s.state.Scrolled; len(sc) != 1 || !strings.Contains(sc[0], "retry_test.go:41") {
			return fmt.Errorf("first failure is %q, want the retry_test.go:41 line", sc)
		}
		return nil
	})
	ctx.Step(`^the System log tab shows only daemon lines inside the step's time window$`, func() error {
		if err := s.act(map[string]any{"tab": "System log"}); err != nil {
			return err
		}
		st := s.state
		if st.Pane != "log" || !strings.Contains(st.Text, "step develop.test result=fail") || !strings.Contains(st.Text, "exec c-83f1d2") {
			return fmt.Errorf("system log pane lacks the step's lines (%s): %s", st.Pane, st.Text)
		}
		for _, outside := range []string{"run started", "step develop.implement", "run failed at"} {
			if strings.Contains(st.Text, outside) {
				return fmt.Errorf("system log shows %q from outside the window: %s", outside, st.Text)
			}
		}
		return nil
	})
	ctx.Step(`^a real finished run$`, s.seedFailedRun)
	ctx.Step(`^the user opens the run page with a step chosen in the URL$`, func() error { return s.openAt("?step=fix-2") })
	ctx.Step(`^that step is selected and its detail is shown$`, func() error {
		st, err := s.need()
		if err != nil {
			return err
		}
		if st.Detail != "fix-2" || st.Heading != "fix · try 2 of 2" || st.Pill != "give-up" || st.Missing {
			return fmt.Errorf("detail is %q (%q, %q), want the fix-2 step", st.Detail, st.Heading, st.Pill)
		}
		for _, r := range st.Rows {
			if (r.ID == "fix-2") != r.Selected {
				return fmt.Errorf("row %q selected=%v", r.ID, r.Selected)
			}
		}
		return nil
	})
	ctx.Step(`^"([^"]*)" copies a URL that selects the same step$`, func(button string) error {
		if err := s.act(map[string]any{"copy": true}); err != nil {
			return err
		}
		c := s.state.Copied
		w, _ := s.world()
		if len(c) != 1 || !strings.HasSuffix(c[0], "/tasks/ck-42/runs/"+w.runIDs[len(w.runIDs)-1]+"?step=fix-2") {
			return fmt.Errorf("%s copied %q", button, c)
		}
		return nil
	})
	ctx.Step(`^the user opens the run page with a step id that does not exist$`, func() error { return s.openAt("?step=no-such-step") })
	ctx.Step(`^the step detail shows a clear "([^"]*)" error$`, func(msg string) error {
		st, err := s.need()
		if err != nil {
			return err
		}
		w, _ := s.world()
		if !st.Missing || !strings.Contains(strings.ToLower(w.page), msg) || !strings.Contains(w.page, "no-such-step") {
			return fmt.Errorf("no %q error naming the step id is visible", msg)
		}
		if st.Detail != "" {
			return fmt.Errorf("step %q is still shown beside the error", st.Detail)
		}
		return nil
	})
	ctx.Step(`^the error offers a next action, such as selecting a step from the table$`, func() error {
		return activeRunPage.contains("Select a step from the table", `open the default step</a>`)
	})
	ctx.Step(`^a real run whose selected step has no output or system log lines$`, func() error {
		if err := s.seedFailedRun(); err != nil {
			return err
		}
		return s.openAt("?step=verify-changes")
	})
	ctx.Step(`^the user views the Output and System log tabs$`, func() error {
		for _, tab := range []string{"Output", "System log"} {
			if err := s.act(map[string]any{"tab": tab}); err != nil {
				return err
			}
			s.seen = append(s.seen, *s.state)
		}
		return nil
	})
	ctx.Step(`^each tab says nothing was recorded and suggests what to check next$`, func() error {
		if len(s.seen) != 2 {
			return fmt.Errorf("viewed %d tabs", len(s.seen))
		}
		for i, st := range s.seen {
			if !strings.Contains(st.Text, "Nothing was recorded") || !strings.Contains(st.Text, "Check ") {
				return fmt.Errorf("tab %d (%s) has no actionable empty state: %s", i, st.Pane, st.Text)
			}
		}
		return nil
	})
}
