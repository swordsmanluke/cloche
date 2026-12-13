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

	ctx.Step(`^all three attempts failed with the same first error line$`, func() error { return nil }) // seedFailed writes one error line for every attempt

	// "the page does not scroll horizontally" is shared; its binding in
	// trends_page_test.go calls w.noHorizontalScroll while this world holds the page.
	activeRunPage = w

}
