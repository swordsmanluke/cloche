package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/cucumber/godog"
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

func initRunPageStepsScenarios(ctx *godog.ScenarioContext) {
	s := &runStepsWorld{}

	ctx.Step(`^a finished run where the fix step ran twice$`, s.seedFailedRun) // the seeded run's fix step has two tries
	ctx.Step(`^a finished run with a failed step$`, s.seedFailedRun)
	ctx.Step(`^the user opens the run page at 375px wide$`, s.open)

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
}
