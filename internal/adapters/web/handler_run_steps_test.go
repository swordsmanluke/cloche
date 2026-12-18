package web

import (
	"context"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/stepinput"
)

var viewStart = time.Date(2026, 11, 19, 9, 15, 0, 0, time.UTC)

func at(off time.Duration) time.Time { return viewStart.Add(off) }

// viewSteps is a hand-built run: develop failing at test with both fix tries
// used up and review never reached. Pure input for buildRunStepsView.
func viewSteps() []runStep {
	s := time.Second
	return []runStep{
		{ID: "develop", Name: "develop", Kind: "workflow", Result: "fail", Start: at(0), End: at(292 * s), Tokens: 101400},
		{ID: "implement", Name: "implement", Depth: 1, Kind: "agent", Agent: "claude", Result: "success", Start: at(2 * s), End: at(133 * s), Tokens: 61000},
		{ID: "test", Name: "test", Depth: 1, Kind: "script", Result: "fail", Start: at(139 * s), End: at(187 * s), ExitCode: 1, HasExit: true, Next: "fix"},
		{ID: "fix-1", Name: "fix", Depth: 1, Kind: "agent", Agent: "claude", Result: "success", Try: 1, Of: 2, Start: at(187 * s), End: at(245 * s)},
		{ID: "fix-2", Name: "fix", Depth: 1, Kind: "agent", Result: "give-up", Try: 2, Of: 2, Start: at(245 * s), End: at(292 * s)},
		{ID: "review", Name: "review", Depth: 1, Kind: "agent"},
	}
}

func viewInfo(id string) stepInfo {
	if id == "test" {
		return stepInfo{Command: "make test", EnvNames: []string{"A", "B"}, PromptFile: "develop.cloche", RanRev: "e0ad5d4", CurrentRev: "4b1c9aa",
			Output: []outLine{{Text: "ok"}, {Text: "FAIL", Failed: true}}}
	}
	return stepInfo{}
}

func viewLog() []daemonLine {
	return []daemonLine{
		{Time: at(0), Source: "engine", Text: "run started"},
		{Time: at(150 * time.Second), Source: "engine", Text: "inside test"},
		{Time: at(250 * time.Second), Source: "engine", Text: "after test"},
	}
}

func buildView(selected string) runStepsView {
	return buildRunStepsView(viewSteps(), viewInfo, viewLog(), "/p/tasks/t/runs/r", selected, "/p/trends")
}

func rowByID(t *testing.T, v runStepsView, id string) runStepRow {
	for _, r := range v.Rows {
		if r.ID == id {
			return r
		}
	}
	require.Failf(t, "no row", id)
	return runStepRow{}
}

func detailByID(t *testing.T, v runStepsView, id string) runStepDetail {
	for _, d := range v.Details {
		if d.ID == id {
			return d
		}
	}
	require.Failf(t, "no detail", id)
	return runStepDetail{}
}

func TestRunSteps_RowsIndentNameAndBar(t *testing.T) {
	v := buildView("")
	assert.Equal(t, 0, rowByID(t, v, "develop").IndentPx)
	assert.Equal(t, 20, rowByID(t, v, "test").IndentPx)
	assert.Equal(t, "fix · try 1 of 2", rowByID(t, v, "fix-1").Name)
	assert.Equal(t, "agent · claude", rowByID(t, v, "implement").Type)
	assert.Equal(t, 100, rowByID(t, v, "develop").BarPct)
	assert.Equal(t, 0, rowByID(t, v, "review").BarPct)
	assert.Equal(t, "not run", rowByID(t, v, "review").Result)
	assert.Equal(t, "give-up", rowByID(t, v, "fix-2").Result)
	assert.Equal(t, "—", rowByID(t, v, "review").Started)
	assert.Equal(t, "61.0k", rowByID(t, v, "implement").Tokens)
}

func TestRunSteps_SelectionDefaultsToFirstFailedAndFlagsUnknownIDs(t *testing.T) {
	v := buildView("")
	assert.True(t, rowByID(t, v, "test").Selected)
	assert.Empty(t, v.Missing)
	assert.True(t, rowByID(t, buildView("implement"), "implement").Selected)

	v = buildView("nope")
	assert.Equal(t, "nope", v.Missing)
	assert.Equal(t, "/p/tasks/t/runs/r", v.Default)
	for _, r := range v.Rows {
		assert.False(t, r.Selected, r.ID)
	}
	for _, d := range v.Details {
		assert.True(t, d.Hidden, d.ID)
	}
}

func TestRunSteps_DetailSummaryNoteAndLogWindow(t *testing.T) {
	v := buildView("")
	d := detailByID(t, v, "test")
	assert.Equal(t, "Script step · 09:17:19 to 09:18:07 · 48.0s · exit code 1 · next: fix", d.Summary)
	assert.Equal(t, "develop > test", d.Path)
	assert.Equal(t, "Ran with develop.cloche @ e0ad5d4. The current version is 4b1c9aa.", d.RanNote)
	assert.Equal(t, "2 variables, show names", d.EnvSummary)
	assert.True(t, d.HasFailure)
	require.Len(t, d.Log, 1)
	assert.Equal(t, "inside test", d.Log[0].Text)
	assert.Equal(t, "develop > fix (try 2)", detailByID(t, v, "fix-2").Path)
	assert.Empty(t, detailByID(t, v, "review").Log)
	assert.Contains(t, detailByID(t, v, "review").Summary, "did not run")
}

func TestRunSteps_SameRevisionNoteHasNoChangesLink(t *testing.T) {
	info := func(string) stepInfo { return stepInfo{PromptFile: "f.md", RanRev: "abc1234", CurrentRev: "abc1234"} }
	v := buildRunStepsView(viewSteps()[:1], info, nil, "/u", "", "/p/trends")
	assert.Equal(t, "Ran with f.md @ abc1234, which is still the current version.", v.Details[0].RanNote)
	assert.Empty(t, v.Details[0].ChangesURL)
}

func TestMarkFailures_FlagsFromFirstFailureOn(t *testing.T) {
	out := markFailures([]string{"ok a", "running", "--- FAIL: TestX", "trailing"}, true)
	assert.Equal(t, []bool{false, false, true, true}, []bool{out[0].Failed, out[1].Failed, out[2].Failed, out[3].Failed})
	// no recognisable failure line: the last line is flagged
	out = markFailures([]string{"a", "b"}, true)
	assert.False(t, out[0].Failed)
	assert.True(t, out[1].Failed)
	// a step that succeeded never shows failures, whatever its text says
	for _, l := range markFailures([]string{"0 errors"}, false) {
		assert.False(t, l.Failed)
	}
}

func TestExitCodeOf(t *testing.T) {
	n, ok := exitCodeOf([]string{"x", "make: *** Error 1", "exit status 2"})
	assert.True(t, ok)
	assert.Equal(t, 2, n)
	_, ok = exitCodeOf([]string{"nothing here"})
	assert.False(t, ok)
}

func TestParseScriptInput_RoundTripsStepinputScript(t *testing.T) {
	in := stepinput.Script("make test\n./x.sh", []string{"CLOCHE_RUN_ID=r1", "HOME=/h", "TOKEN=secret"}, []string{"k"})
	cmd, env := parseScriptInput(in)
	assert.Equal(t, "make test\n./x.sh", cmd)
	assert.ElementsMatch(t, []string{"CLOCHE_RUN_ID", "HOME", "TOKEN"}, env)
}

func TestReadDaemonLog_ParsesLinesAndRefusesSymlinks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "full.log")
	require.NoError(t, os.WriteFile(p, []byte("[2026-11-19T09:15:01Z] [status] step_started: test\ngarbage\n[2026-11-19T09:15:02Z] [script] hello\n"), 0o644))
	lines := readDaemonLog(p)
	require.Len(t, lines, 2)
	assert.Equal(t, "status", lines[0].Source)
	assert.Equal(t, "hello", lines[1].Text)

	link := filepath.Join(dir, "link.log")
	require.NoError(t, os.Symlink(p, link))
	assert.Empty(t, readDaemonLog(link))
	assert.Empty(t, readDaemonLog(filepath.Join(dir, "missing.log")))
}

// --- the page over real stores ---

const stepsWorkflow = `workflow develop {
  step test {
    run = "make test"
    results = [success, fail]
  }
  step fix {
    run = "make fix"
    results = [success, fail]
  }
  step review {
    run = "make review"
    results = [success, fail]
  }
  test:success -> review
  test:fail -> fix
  fix:success -> test
  fix:fail -> abort
  review:success -> done
  review:fail -> abort
}
`

// seedStepsRun saves failed run r2 of task ck-42: test failed, fix succeeded,
// review never ran.
func seedStepsRun(t *testing.T, e *runPageEnv) {
	ctx := context.Background()
	r := domain.NewRun("r2", "develop")
	r.ProjectDir, r.TaskID, r.TaskTitle, r.AttemptID = e.dir, "ck-42", "Add retry budget", "att-r2"
	r.State = domain.RunStateFailed
	r.StartedAt = t0
	r.CompletedAt = t0.Add(100 * time.Second)
	require.NoError(t, e.store.CreateRun(ctx, r))
	require.NoError(t, e.store.UpdateRun(ctx, r))
	require.NoError(t, os.MkdirAll(filepath.Join(e.dir, ".cloche"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(e.dir, ".cloche", "develop.cloche"), []byte(stepsWorkflow), 0o644))
	s := r.StartedAt
	for _, c := range []domain.StepExecution{
		{StepName: "test", Result: "fail", StartedAt: s.Add(10 * time.Second), CompletedAt: s.Add(50 * time.Second)},
		{StepName: "fix", Result: "success", StartedAt: s.Add(50 * time.Second), CompletedAt: s.Add(90 * time.Second), Usage: &domain.TokenUsage{InputTokens: 700, OutputTokens: 300, AgentName: "claude"}},
	} {
		c := c
		require.NoError(t, e.store.SaveCapture(ctx, "r2", &c))
	}
	out := filepath.Join(e.dir, ".cloche", "r2", "output")
	require.NoError(t, os.MkdirAll(out, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(out, "test.log"), []byte("go test\nok pkg/a\n--- FAIL: TestX\nexit status 1\n"), 0o644))
	require.NoError(t, e.store.SaveStepInput(ctx, &domain.StepInput{RunID: "r2", StepName: "fix", Kind: domain.StepInputPrompt, Content: "Fix it please"}))
	require.NoError(t, e.store.SaveStepInput(ctx, &domain.StepInput{RunID: "r2", StepName: "test", Kind: domain.StepInputScript,
		Content: stepinput.Script("make test", []string{"CLOCHE_RUN_ID=r2", "PATH=/bin"}, nil)}))
}

func TestRunPage_StepsFromRunStore(t *testing.T) {
	e := newRunPageEnv(t)
	seedStepsRun(t, e)
	code, body := e.get(e.runURL("r2"))
	require.Equal(t, http.StatusOK, code)

	for _, want := range []string{
		`data-step="develop"`, `data-step="test"`, `data-step="fix"`,
		`data-step="review"`, // defined in the workflow, never ran
		"1.0k",               // fix's tokens, summed onto the workflow row
		"Script step · 09:00:10 to 09:00:50 · 40.0s · exit code 1 · next: fix",
		"make test", "2 variables, show names", "fail -&gt; fix",
		"Fix it please", "--- FAIL: TestX", "4 lines", "Jump to first failure",
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, "Step not found")
	assert.Contains(t, body, `data-step="test" aria-current="step"`, "first failed step is selected by default")
}

func TestRunPage_StepQuerySelectsAndUnknownStepExplains(t *testing.T) {
	e := newRunPageEnv(t)
	seedStepsRun(t, e)
	_, body := e.get(e.runURL("r2") + "?step=fix")
	assert.Contains(t, body, `data-step="fix" aria-current="step"`)
	assert.NotContains(t, body, "Step not found")

	code, body := e.get(e.runURL("r2") + "?step=nope")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "Step not found")
	assert.Contains(t, body, "Select a step from the table")
	assert.NotContains(t, body, `aria-current="step"`)
	assert.False(t, strings.Contains(body, "<section class=\"run-detail-pane panel\" data-step=\"test\" aria-label=\"Step test\">"), "no pane is visible")
}

func TestRunPage_SystemLogIsFilteredToStepWindow(t *testing.T) {
	e := newRunPageEnv(t)
	seedStepsRun(t, e)
	logDir := filepath.Join(e.dir, ".cloche", "logs", "ck-42", "att-r2")
	require.NoError(t, os.MkdirAll(logDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(logDir, "full.log"), []byte(
		"[2026-11-19T09:00:05Z] [status] before-the-test-step\n"+
			"[2026-11-19T09:00:30Z] [script] inside-the-test-step\n"+
			"[2026-11-19T09:01:10Z] [status] during-the-fix-step\n"), 0o644))
	_, body := e.get(e.runURL("r2"))
	assert.Contains(t, body, "inside-the-test-step")
	// each line appears only in the pane of the step whose window holds it
	assert.Equal(t, 1, strings.Count(body, "before-the-test-step"), "only the workflow row's window")
	assert.Equal(t, 2, strings.Count(body, "inside-the-test-step"), "workflow row and test")
	assert.Equal(t, 2, strings.Count(body, "during-the-fix-step"), "workflow row and fix")
}

func TestRunPage_StepWithoutOutputShowsActionableEmptyState(t *testing.T) {
	e := newRunPageEnv(t)
	seedStepsRun(t, e)
	_, body := e.get(e.runURL("r2") + "?step=fix")
	assert.Contains(t, body, "Nothing was recorded for this step. Check that")
	assert.Contains(t, body, "Nothing was recorded in the system log for this window. Check")
}

func TestRunPage_RevisionNoteUsesFileRevisionOption(t *testing.T) {
	e := newRunPageEnv(t)
	seedStepsRun(t, e)
	ctx := context.Background()
	require.NoError(t, e.store.SetContextKey(ctx, "ck-42", "att-r2", "r2", "develop:test:prompt_file", "develop.cloche"))
	require.NoError(t, e.store.SetContextKey(ctx, "ck-42", "att-r2", "r2", "develop:test:prompt_rev", "e0ad5d4aaaa"))
	e.opts = []HandlerOption{WithFileRevision(func(_, rel string) string {
		if rel == "develop.cloche" {
			return "4b1c9aa1111"
		}
		return ""
	})}
	_, body := e.get(e.runURL("r2"))
	assert.Contains(t, body, "Ran with develop.cloche @ e0ad5d4. The current version is 4b1c9aa.")
	assert.Contains(t, body, "See what changed")
}

func TestRunStepsLogSidebarFields(t *testing.T) {
	at := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	steps := []runStep{
		{ID: "develop", Name: "develop", Kind: "workflow", Result: "success", Start: at, End: at.Add(time.Minute)},
		{ID: "fix-1", Name: "fix", Depth: 1, Kind: "script", Result: "fail", Start: at, End: at.Add(time.Second), Try: 1, Of: 2},
		{ID: "fix-2", Name: "fix", Depth: 1, Kind: "script", Result: "success", Start: at, End: at.Add(time.Second), Try: 2, Of: 2},
		{ID: "review", Name: "review", Depth: 1, Kind: "script"},
	}
	v := buildRunStepsView(steps, func(string) stepInfo { return stepInfo{} }, nil, "/u", "", "/t")
	type f struct {
		base     string
		nth, hue int
		ran      bool
	}
	var got []f
	for _, r := range v.Rows {
		got = append(got, f{r.Base, r.Nth, r.Hue, r.Ran})
	}
	want := []f{{"develop", 1, 0, false}, {"fix", 1, 1, true}, {"fix", 2, 1, true}, {"review", 1, 2, false}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// liveRun seeds a running attempt the way the daemon fills the store and the
// broadcaster while it runs; e serves pages from the same broadcaster.
type liveRun struct {
	e   *runPageEnv
	bc  *logstream.Broadcaster
	run *domain.Run
}

func newLiveRun(t *testing.T) *liveRun {
	e := newRunPageEnv(t)
	bc := logstream.NewBroadcaster()
	e.opts = []HandlerOption{WithLogBroadcaster(bc)}
	r := domain.NewRun("r-1", "develop")
	r.ProjectDir, r.TaskID, r.TaskTitle, r.AttemptID = e.dir, "ck-42", "Add retry budget", "att-r-1"
	r.State, r.StartedAt = domain.RunStateRunning, t0
	ctx := context.Background()
	require.NoError(t, e.store.CreateRun(ctx, r))
	require.NoError(t, e.store.UpdateRun(ctx, r))
	bc.Start(r.ID)
	return &liveRun{e: e, bc: bc, run: r}
}

func (l *liveRun) capture(runID, step string, done bool) {
	ex := &domain.StepExecution{StepName: step, StartedAt: t0.Add(time.Minute)}
	if done {
		ex.Result, ex.CompletedAt = "success", ex.StartedAt.Add(time.Minute)
	}
	require.NoError(l.e.t, l.e.store.SaveCapture(context.Background(), runID, ex))
}

func (l *liveRun) publish(runID, step, typ, line string) {
	l.bc.Publish(runID, logstream.LogLine{Timestamp: time.Now().Format(time.RFC3339), Type: typ, Content: line, StepName: step, RunID: runID})
}

// output is the text of the Output pane of the step detail whose row, after
// the optional parent row, has the given data-step; "" parent is a top-level row.
func (l *liveRun) output(parent, leaf string) string {
	_, body := l.e.get(l.e.runURL(l.run.ID))
	seen := parent == ""
	for _, m := range regexp.MustCompile(`(?s)<a class="row run-step[^"]*" href="([^"]*)" data-step="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		if m[2] == parent {
			seen = true
		} else if seen && m[2] == leaf {
			_, body = l.e.get(html.UnescapeString(m[1]))
			pane := regexp.MustCompile(`(?s)<section class="run-detail-pane[^"]*" data-step="` + regexp.QuoteMeta(leaf) + `"[^>]*>.*?data-pane="output"(.*?)data-pane="log"`).FindStringSubmatch(body)
			require.NotNil(l.e.t, pane, "no step detail for %s", leaf)
			return html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(pane[1], " "))
		}
	}
	require.Failf(l.e.t, "no row", "%s/%s", parent, leaf)
	return ""
}

// Lines published under a host run and under the workflow run it called show
// parent-first, however often the page is opened.
func TestRunPage_LiveOutputUnderHostAndCalledRunIsParentFirst(t *testing.T) {
	l := newLiveRun(t)
	l.capture(l.run.ID, "called", false)
	child := domain.NewRun("r-child", "called")
	child.ProjectDir, child.TaskID, child.AttemptID = l.run.ProjectDir, l.run.TaskID, l.run.AttemptID
	child.ParentRunID, child.ParentStepName, child.State, child.StartedAt = l.run.ID, "called", domain.RunStateRunning, l.run.StartedAt
	require.NoError(t, l.e.store.CreateRun(context.Background(), child))
	require.NoError(t, l.e.store.UpdateRun(context.Background(), child))
	l.bc.Start(child.ID)
	l.capture(child.ID, "test", true)
	l.publish(l.run.ID, "test", "llm", "from host run")
	l.publish(child.ID, "test", "llm", "from called run")

	for i := 0; i < 20; i++ {
		out := l.output("called", "test")
		hostAt, calledAt := strings.Index(out, "from host run"), strings.Index(out, "from called run")
		require.True(t, hostAt >= 0 && calledAt > hostAt, "open %d: %s", i+1, strings.Join(strings.Fields(out), " "))
	}
}

// Each try of a step that ran twice shows only its own output.
func TestRunPage_LiveOutputSeparatesTriesOfARetriedStep(t *testing.T) {
	l := newLiveRun(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 19, 9, 1, 0, 0, time.UTC)
	require.NoError(t, l.e.store.SaveCapture(ctx, l.run.ID, &domain.StepExecution{StepName: "test", StartedAt: at}))
	require.NoError(t, l.e.store.SaveCapture(ctx, l.run.ID, &domain.StepExecution{StepName: "test", Result: "fail", StartedAt: at, CompletedAt: at.Add(time.Minute)}))
	l.capture(l.run.ID, "test", false)
	started := func() { l.publish(l.run.ID, "test", "status", "step_started: test") }
	started()
	l.publish(l.run.ID, "test", "llm", "try one output")
	started()
	l.publish(l.run.ID, "test", "llm", "try two output")

	for _, tc := range []struct{ id, shows, hides string }{
		{"test-2", "try two output", "try one output"},
		{"test-1", "try one output", "try two output"},
	} {
		out := l.output("", tc.id)
		assert.Contains(t, out, tc.shows, tc.id)
		assert.NotContains(t, out, tc.hides, tc.id)
	}
}

// stepOutputPane is the Output pane of the step detail the page renders for id.
func stepOutputPane(t *testing.T, body, id string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<section class="run-detail-pane[^"]*" data-step="` + regexp.QuoteMeta(id) + `"[^>]*>.*?data-pane="output"(.*?)data-pane="log"`).FindStringSubmatch(body)
	require.NotNil(t, m, "no step detail for %q", id)
	return m[1]
}

// While an attempt runs, the Run page shows every step's output: a container
// step's lines only exist in the log broadcaster until the run ends, a host
// step's in its log file, and the step in progress shows what it printed so far.
func TestRunPage_RunningAttemptShowsStepOutput(t *testing.T) {
	cases := []struct {
		name   string
		step   string // the step selected on the page
		seed   func(t *testing.T, e *runPageEnv, bc *logstream.Broadcaster)
		output string
	}{
		{"completed container step", "build", func(t *testing.T, e *runPageEnv, bc *logstream.Broadcaster) {
			e.runningCapture(t, "r1", "build", true)
			e.stream(bc, "r1", "build", "compiled 42 packages")
		}, "compiled 42 packages"},
		{"completed host step", "prepare", func(t *testing.T, e *runPageEnv, bc *logstream.Broadcaster) {
			e.runningCapture(t, "r1", "prepare", true)
			dir := filepath.Join(e.dir, ".cloche", "logs", "ck-42", "att-r1")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "prepare.log"), []byte("checked out main"), 0o644))
		}, "checked out main"},
		{"completed step of a called workflow", "test", func(t *testing.T, e *runPageEnv, bc *logstream.Broadcaster) {
			e.runningCapture(t, "r1", "develop", false)
			child := domain.NewRun("r-child", "develop")
			child.ProjectDir, child.TaskID, child.AttemptID = e.dir, "ck-42", "att-r1"
			child.ParentRunID, child.ParentStepName = "r1", "develop"
			child.State, child.StartedAt = domain.RunStateRunning, t0
			require.NoError(t, e.store.CreateRun(context.Background(), child))
			require.NoError(t, e.store.UpdateRun(context.Background(), child))
			bc.Start("r-child")
			e.runningCapture(t, "r-child", "test", true)
			e.stream(bc, "r-child", "test", "ok 17 tests")
		}, "ok 17 tests"},
		{"step in progress", "test", func(t *testing.T, e *runPageEnv, bc *logstream.Broadcaster) {
			e.runningCapture(t, "r1", "test", false)
			e.stream(bc, "r1", "test", "running test 1 of 3")
		}, "running test 1 of 3"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newRunPageEnv(t)
			bc := logstream.NewBroadcaster()
			e.opts = []HandlerOption{WithLogBroadcaster(bc)}
			e.addRun("r1", 1, domain.RunStateRunning, "")
			bc.Start("r1")
			c.seed(t, e, bc)

			code, body := e.get(e.runURL("r1") + "?step=" + c.step)
			require.Equal(t, http.StatusOK, code)
			assert.Contains(t, body, `data-step="`+c.step+`" aria-current="step"`)
			assert.Contains(t, stepOutputPane(t, body, c.step), c.output)
		})
	}
}

func (e *runPageEnv) runningCapture(t *testing.T, runID, step string, done bool) {
	ex := &domain.StepExecution{StepName: step, StartedAt: t0.Add(time.Minute)}
	if done {
		ex.Result, ex.CompletedAt = "success", ex.StartedAt.Add(time.Minute)
	}
	require.NoError(t, e.store.SaveCapture(context.Background(), runID, ex))
}

func (e *runPageEnv) stream(bc *logstream.Broadcaster, runID, step, line string) {
	bc.Publish(runID, logstream.LogLine{Type: "llm", Content: line, StepName: step, RunID: runID})
}

// The Run page's tab row, panels and log well carry the roles assistive
// technology relies on; ?tab=logs opens on the Logs tab.
func TestRunPage_LogsTabAccessibilityRoles(t *testing.T) {
	e := newRunPageEnv(t)
	seedStepsRun(t, e)
	_, body := e.get(e.runURL("r2") + "?tab=logs")

	assert.Equal(t, 1, strings.Count(body, `role="tablist"`))
	assert.Equal(t, 2, strings.Count(body, `role="tab"`))
	assert.Equal(t, 2, strings.Count(body, `role="tabpanel"`))
	assert.Regexp(t, `id="tab-logs"[^>]*aria-selected="true"`, body)
	assert.Regexp(t, `id="tab-steps"[^>]*aria-selected="false"`, body)
	assert.Regexp(t, `id="panel-steps"[^>]* hidden>`, body)
	assert.NotRegexp(t, `id="panel-logs"[^>]* hidden>`, body)
	assert.Regexp(t, `role="log" aria-live="off"[^>]*tabindex="0" data-well`, body)
	for _, toggle := range []string{"data-follow", "data-errors"} {
		assert.Regexp(t, toggle+` aria-pressed="false"`, body)
	}
}

func TestLoadWorkflowDef_UserDirReplacesProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".cloche"), 0o755))
	user := filepath.Join(home, ".config", "cloche", config.UserDirName(project))
	require.NoError(t, os.MkdirAll(user, 0o755))
	src := func(step string) string {
		return "workflow w {\n  step " + step + " {\n    run = \"true\"\n    results = [success]\n  }\n  " + step + ":success -> done\n}\n"
	}
	require.NoError(t, os.WriteFile(filepath.Join(project, ".cloche", "w.cloche"), []byte(src("fromproject")), 0o644))
	h := &Handler{}

	// project only
	wf := h.loadWorkflowDef(project, "w")
	require.NotNil(t, wf)
	assert.Contains(t, wf.Steps, "fromproject")

	// user replaces project; the project's definition does not leak through
	require.NoError(t, os.WriteFile(filepath.Join(user, "w.cloche"), []byte(src("fromuser")), 0o644))
	wf = h.loadWorkflowDef(project, "w")
	require.NotNil(t, wf)
	assert.Contains(t, wf.Steps, "fromuser")
	assert.NotContains(t, wf.Steps, "fromproject")

	// user-only workflow
	require.NoError(t, os.WriteFile(filepath.Join(user, "only.cloche"), []byte(strings.Replace(src("u2"), "workflow w", "workflow only", 1)), 0o644))
	wf = h.loadWorkflowDef(project, "only")
	require.NotNil(t, wf)
	assert.Contains(t, wf.Steps, "u2")
}
