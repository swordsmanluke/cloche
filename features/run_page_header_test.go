package features_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initRunPageHeaderScenarios) }

// Step definitions for run_page_header.feature. Each scenario seeds a real
// in-memory store (runs, captures, step output files, prompt context keys),
// then opens the Run page through the real handler. Layout at 375px is
// measured in a browser; here the markup and stylesheet are checked for the
// panel that scrolls its own table.

const runPageErrLine = "FAIL internal/queue TestRetryBudget: expected 3 retries, got 0"

type runPageWorld struct {
	store  *sqlite.Store
	server *httptest.Server
	dir    string
	runIDs []string // attempt order
	page   string
	css    string
	loaded bool
	opts   []web.HandlerOption // extra handler options (e.g. a stubbed file revision)
}

func (w *runPageWorld) close() {
	if w.server != nil {
		w.server.Close()
	}
	if w.store != nil {
		w.store.Close()
	}
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
	*w = runPageWorld{}
}

func (w *runPageWorld) init() error {
	if w.store != nil {
		return nil
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	w.dir, err = os.MkdirTemp("", "runpage")
	return err
}

// seed adds the next attempt of task ck-42.
func (w *runPageWorld) seed(state domain.RunState, withErrLine bool) (*domain.Run, error) {
	if err := w.init(); err != nil {
		return nil, err
	}
	ctx := context.Background()
	n := len(w.runIDs)
	id := fmt.Sprintf("r-%d", n+1)
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.TaskID, r.TaskTitle, r.AttemptID = w.dir, "ck-42", "Add retry budget", "att-"+id
	r.State = state
	r.ContainerID, r.ContainerKept = "c-83f1d2", true
	r.StartedAt = time.Date(2026, 11, 19, 9+n, 0, 0, 0, time.UTC)
	if state != domain.RunStateRunning {
		r.CompletedAt = r.StartedAt.Add(10 * time.Minute)
	}
	if err := w.store.CreateRun(ctx, r); err != nil {
		return nil, err
	}
	if err := w.store.UpdateRun(ctx, r); err != nil {
		return nil, err
	}
	if state != domain.RunStateRunning {
		result := "success"
		if state == domain.RunStateFailed {
			result = "fail"
		}
		if err := w.store.SaveCapture(ctx, id, &domain.StepExecution{
			StepName: "test", Result: result, StartedAt: r.StartedAt, CompletedAt: r.CompletedAt,
			Usage: &domain.TokenUsage{InputTokens: 40000, OutputTokens: 21000, AgentName: "claude"},
		}); err != nil {
			return nil, err
		}
	}
	if withErrLine {
		out := filepath.Join(w.dir, ".cloche", id, "output")
		if err := os.MkdirAll(out, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(out, "test.log"), []byte("=== RUN\n"+runPageErrLine+"\nexit 1\n"), 0o644); err != nil {
			return nil, err
		}
	}
	w.runIDs = append(w.runIDs, id)
	return r, nil
}

func (w *runPageWorld) seedFailed(n int) error {
	for i := 0; i < n; i++ {
		if _, err := w.seed(domain.RunStateFailed, true); err != nil {
			return err
		}
	}
	return nil
}

func (w *runPageWorld) setPrompt(file, rev string) error {
	for _, id := range w.runIDs {
		for k, v := range map[string]string{"develop:test:prompt_file": file, "develop:test:prompt_rev": rev} {
			if err := w.store.SetContextKey(context.Background(), "ck-42", "att-"+id, id, k, v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *runPageWorld) get(path string) (string, error) {
	if w.server == nil {
		h, err := web.NewHandler(w.store, w.store, w.opts...)
		if err != nil {
			return "", err
		}
		w.server = httptest.NewServer(h)
	}
	resp, err := http.Get(w.server.URL + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	return string(b), nil
}

func (w *runPageWorld) openAttempt(n int) error {
	if n < 1 || n > len(w.runIDs) {
		return fmt.Errorf("no attempt %d seeded", n)
	}
	var err error
	w.page, err = w.get("/" + filepath.Base(w.dir) + "/tasks/ck-42/runs/" + w.runIDs[n-1])
	w.loaded = err == nil
	if err == nil && w.css == "" {
		w.css, err = w.get("/static/style.css")
	}
	return err
}

func (w *runPageWorld) contains(parts ...string) error {
	for _, p := range parts {
		if !strings.Contains(w.page, p) {
			return fmt.Errorf("page does not contain %q", p)
		}
	}
	return nil
}

// activeRunPage is the world of the running scenario, for the shared step.
var activeRunPage *runPageWorld

func (w *runPageWorld) noHorizontalScroll() error {
	// The row grid sets a minimum width; the panel around it must scroll.
	return w.contains(`class="panel" role="region" aria-label="Attempts"`)
}

func (w *runPageWorld) rows() []string {
	return regexp.MustCompile(`(?s)<div class="row run-att[^"]*" data-attempt=.*?\n\s*</div>`).FindAllString(w.page, -1)
}

func initRunPageHeaderScenarios(ctx *godog.ScenarioContext) {
	w := &runPageWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^a task with three failed attempts that each stopped at "([^"]*)"$`, func(string) error { return w.seedFailed(3) })
	ctx.Step(`^all three attempts failed with the same first error line$`, func() error { return nil }) // seedFailed writes one error line for every attempt
	ctx.Step(`^a task whose attempts ran with prompt "([^"]*)" at revision "([^"]*)"$`, func(f, r string) error {
		if err := w.seedFailed(3); err != nil {
			return err
		}
		return w.setPrompt(f, r)
	})
	ctx.Step(`^the user opens the run page for attempt (\d+)$`, func(n int) error { return w.openAttempt(n) })
	ctx.Step(`^the user opens the run page for the latest attempt$`, func() error { return w.openAttempt(len(w.runIDs)) })
	ctx.Step(`^the user opens the run page at a (\d+)px wide screen$`, func(int) error { return w.openAttempt(3) })

	ctx.Step(`^the breadcrumb ends with "([^"]*)"$`, func(s string) error {
		return w.contains(`aria-current="page">` + s + `<`)
	})
	ctx.Step(`^the page shows the task title and its actions$`, func() error {
		return w.contains(`<h1>Add retry budget</h1>`, `class="task-actions"`, `>Open task<`)
	})
	ctx.Step(`^the outcome banner shows a "([^"]*)" pill and a sentence naming the stopped step "([^"]*)"$`, func(pill, step string) error {
		return w.contains(`p-bad">`+pill+`<`, "Stopped at "+strings.ReplaceAll(step, ">", "&gt;"))
	})
	ctx.Step(`^the facts row shows workflow, run id, started, duration, tokens with agent, container and base revision$`, func() error {
		return w.contains("<dt>Workflow</dt>", "<dt>Run id</dt>", "<dt>Started</dt>", "<dt>Duration</dt>",
			"<dt>Tokens</dt>", "· claude", "<dt>Container</dt>", "kept", "<dt>Base revision</dt>")
	})
	ctx.Step(`^the attempts table has columns Attempt, Stopped at, First error, Duration, Tokens and Prompt used$`, func() error {
		return w.contains(`<span>Attempt</span><span>Stopped at</span><span>First error</span><span>Duration</span><span class="num">Tokens</span><span>Prompt used</span>`)
	})
	ctx.Step(`^the attempts table has three rows, each showing its run id$`, func() error {
		rows := w.rows()
		if len(rows) != 3 {
			return fmt.Errorf("want 3 attempt rows, got %d", len(rows))
		}
		for i, r := range rows {
			if !strings.Contains(r, w.runIDs[i]) {
				return fmt.Errorf("row %d lacks run id %s", i+1, w.runIDs[i])
			}
		}
		return nil
	})
	ctx.Step(`^each row shows the stopped step beside a result pill$`, func() error {
		for i, r := range w.rows() {
			if !strings.Contains(r, `p-bad">Failed</span> <span class="mono">develop &gt; test`) {
				return fmt.Errorf("row %d lacks pill and stopped step", i+1)
			}
		}
		return nil
	})
	ctx.Step(`^only the row for attempt (\d+) is highlighted as selected$`, func(n int) error {
		for i, r := range w.rows() {
			sel := strings.Contains(r, "row-sel") && strings.Contains(r, `aria-current="true"`)
			if sel != (i+1 == n) {
				return fmt.Errorf("row %d selected=%v, want attempt %d only", i+1, sel, n)
			}
		}
		return nil
	})
	ctx.Step(`^the first error line appears in monospace on all three rows$`, func() error {
		for i, r := range w.rows() {
			if !strings.Contains(r, `class="mono run-err`) || !strings.Contains(r, runPageErrLine) {
				return fmt.Errorf("row %d lacks the monospace first error", i+1)
			}
		}
		return nil
	})
	ctx.Step(`^the Prompt used cell reads "([^"]*)"$`, func(s string) error {
		return w.contains(`<span class="mono">` + s + `</span>`)
	})
	// "the page does not scroll horizontally" is shared; its binding in
	// trends_page_test.go calls w.noHorizontalScroll while this world holds the page.
	activeRunPage = w
	ctx.Step(`^the attempts table scrolls inside its own panel$`, func() error {
		if !regexp.MustCompile(`\.rd \.panel \{[^}]*overflow-x: auto`).MatchString(w.css) {
			return fmt.Errorf("stylesheet: .rd .panel does not scroll horizontally")
		}
		if !strings.Contains(w.css, ".rd .run-att {") {
			return fmt.Errorf("stylesheet: no .run-att row layout")
		}
		return nil
	})

	ctx.Step(`^its text matches the first error line of the failing step's output$`, func() error {
		data, err := os.ReadFile(filepath.Join(w.dir, ".cloche", w.runIDs[0], "output", "test.log"))
		if err != nil {
			return err
		}
		want := ""
		for _, l := range strings.Split(string(data), "\n") {
			if strings.Contains(l, "FAIL") {
				want = l
				break
			}
		}
		if want == "" {
			return fmt.Errorf("no error line in the step output")
		}
		for i, r := range w.rows() {
			if !strings.Contains(r, ">"+want+"<") {
				return fmt.Errorf("row %d first error is not %q", i+1, want)
			}
		}
		return nil
	})
	ctx.Step(`^a task with a single successful attempt$`, func() error {
		_, err := w.seed(domain.RunStateSucceeded, false)
		return err
	})
	ctx.Step(`^the outcome banner shows a success pill and no stopped\-at step$`, func() error {
		if err := w.contains(`p-ok">Passed<`); err != nil {
			return err
		}
		if strings.Contains(w.page, "Stopped at develop") {
			return fmt.Errorf("banner names a stopped step")
		}
		return nil
	})
	ctx.Step(`^the attempts table has one row, highlighted as selected$`, func() error {
		rows := w.rows()
		if len(rows) != 1 || !strings.Contains(rows[0], "row-sel") {
			return fmt.Errorf("want one selected row, got %d rows", len(rows))
		}
		return nil
	})
	ctx.Step(`^a run whose container size and prompt revision are not recorded$`, func() error {
		_, err := w.seed(domain.RunStateFailed, true)
		return err // seed already records a kept container without a size
	})
	ctx.Step(`^the user opens the run page$`, func() error { return w.openAttempt(len(w.runIDs)) })
	ctx.Step(`^the page loads without an error$`, func() error {
		if !w.loaded {
			return fmt.Errorf("the page did not load")
		}
		return nil
	})
	ctx.Step(`^the container size and the prompt revision show "([^"]*)"$`, func(s string) error {
		return w.contains("c-83f1d2 · kept · "+s, `<span class="mono">`+s+`</span>`)
	})
	ctx.Step(`^a task with two attempts where the second is still running$`, func() error {
		if _, err := w.seed(domain.RunStateFailed, true); err != nil {
			return err
		}
		_, err := w.seed(domain.RunStateRunning, false)
		return err
	})
	ctx.Step(`^the outcome banner says the run is still running$`, func() error {
		return w.contains(`p-info">Running<`, "still running")
	})
	ctx.Step(`^the attempts table shows both attempts with attempt (\d+) highlighted$`, func(n int) error {
		rows := w.rows()
		if len(rows) != 2 {
			return fmt.Errorf("want 2 rows, got %d", len(rows))
		}
		for i, r := range rows {
			if strings.Contains(r, "row-sel") != (i+1 == n) {
				return fmt.Errorf("row %d selection wrong", i+1)
			}
		}
		return nil
	})
}
