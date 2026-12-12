package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

func init() { registerScenarios(initLogsLiveMergeScenarios) }

const (
	lmAttempt = "lm01"
	lmTask    = "task-lm"
	lmHost    = "run-host"
	lmChild   = "run-child"
)

type logsResp struct {
	Lines []logstream.LogLine `json:"lines"`
	Total int                 `json:"total"`
	Start int                 `json:"start"`
	End   int                 `json:"end"`
}

// lmWorld is the state of one scenario: a real store, a real broadcaster and
// the real web handler serving /api/attempts/{id}/logs.
type lmWorld struct {
	dir      string
	store    *sqlite.Store
	bc       *logstream.Broadcaster
	h        *web.Handler
	archive  []string // raw full.log lines of the host run
	cap      int
	resp     logsResp
	first    logsResp
	repeated []logsResp
	status   int
	step     string
}

func (w *lmWorld) setup() error {
	if w.store != nil {
		return nil
	}
	dir, err := os.MkdirTemp("", "logs-live-merge")
	if err != nil {
		return err
	}
	w.dir = dir
	if w.store, err = sqlite.NewStore(":memory:"); err != nil {
		return err
	}
	if w.cap > 0 {
		w.bc = logstream.NewBroadcasterWithHistoryCap(w.cap)
	} else {
		w.bc = logstream.NewBroadcaster()
	}
	if w.h, err = web.NewHandler(w.store, w.store, web.WithLogBroadcaster(w.bc)); err != nil {
		return err
	}
	return w.addRun(lmHost, "")
}

func (w *lmWorld) addRun(id, parent string) error {
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.TaskID, r.AttemptID, r.ParentRunID = w.dir, lmTask, lmAttempt, parent
	r.Start()
	return w.store.CreateRun(context.Background(), r)
}

func (w *lmWorld) flushArchive() error {
	d := filepath.Join(w.dir, ".cloche", "logs", lmTask, lmAttempt)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "full.log"), []byte(strings.Join(w.archive, "\n")+"\n"), 0o644)
}

func archLine(typ, content string) string {
	return fmt.Sprintf("[2026-01-01T00:00:00Z] [%s] %s", typ, content)
}

// archiveStep appends a finished step (started, contents, completed) to full.log.
func (w *lmWorld) archiveStep(step string, contents ...string) error {
	w.archive = append(w.archive, archLine("status", "step_started: "+step))
	for _, c := range contents {
		w.archive = append(w.archive, archLine("script", c))
	}
	w.archive = append(w.archive, archLine("status", "step_completed: "+step+" -> success"))
	return w.flushArchive()
}

func (w *lmWorld) live(runID string) {
	w.bc.Start(runID)
}

func (w *lmWorld) pub(runID, typ, step, content string) {
	w.bc.Publish(runID, logstream.LogLine{Timestamp: "2026-01-01T00:00:00Z", Type: typ, Content: content, StepName: step, RunID: runID})
}

// pubStep publishes a step's start and output lines (and, if done, its completion).
func (w *lmWorld) pubStep(runID, step string, done bool, contents ...string) {
	w.pub(runID, "status", step, "step_started: "+step)
	for _, c := range contents {
		w.pub(runID, "script", step, c)
	}
	if done {
		w.pub(runID, "status", step, "step_completed: "+step+" -> success")
	}
}

func (w *lmWorld) get(query string) (logsResp, error) {
	var out logsResp
	if err := w.setup(); err != nil {
		return out, err
	}
	url := "/api/attempts/" + lmAttempt + "/logs"
	if query != "" {
		url += "?" + query
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	w.status = rec.Code
	if rec.Code != http.StatusOK {
		return out, fmt.Errorf("GET %s: status %d: %s", url, rec.Code, rec.Body.String())
	}
	err := json.Unmarshal(rec.Body.Bytes(), &out)
	return out, err
}

func (r logsResp) scripts() []string {
	var out []string
	for _, l := range r.Lines {
		if l.Type == "script" {
			out = append(out, l.Content)
		}
	}
	return out
}

func seq(prefix string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, fmt.Sprintf("%s-%d", prefix, i))
	}
	return out
}

func initLogsLiveMergeScenarios(ctx *godog.ScenarioContext) {
	w := &lmWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w = &lmWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.store != nil {
			w.store.Close()
			os.RemoveAll(w.dir)
		}
		return c, nil
	})
	fetch := func() error {
		var err error
		w.resp, err = w.get("")
		return err
	}
	expectScripts := func(want []string) error {
		if got := w.resp.scripts(); !reflect.DeepEqual(got, want) {
			return fmt.Errorf("script lines = %v, want %v", got, want)
		}
		return nil
	}

	// Scenario 1: same-named step in a child run.
	ctx.Step(`^an attempt whose host run has an archived step "build" with 2 lines$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		if err := w.archiveStep("build", seq("host", 2)...); err != nil {
			return err
		}
		// The host run is still live; its broadcaster history holds the same lines.
		w.live(lmHost)
		w.pubStep(lmHost, "build", true, seq("host", 2)...)
		return nil
	})
	ctx.Step(`^a child run of that attempt is live with its own step "build" emitting 3 lines$`, func() error {
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmChild)
		w.pubStep(lmChild, "build", false, seq("child", 3)...)
		return nil
	})
	ctx.Step(`^the client fetches the attempt logs$`, func() error {
		if err := fetch(); err != nil {
			return err
		}
		for i := 0; i < 3; i++ {
			r, err := w.get("")
			if err != nil {
				return err
			}
			w.repeated = append(w.repeated, r)
		}
		return nil
	})
	ctx.Step(`^the response contains the host's 2 archived lines and the child's 3 live lines exactly once each$`, func() error {
		return expectScripts(append(seq("host", 2), seq("child", 3)...))
	})
	ctx.Step(`^the lines of each run appear in a stable order across repeated fetches$`, func() error {
		for i, r := range w.repeated {
			if !reflect.DeepEqual(r.Lines, w.resp.Lines) {
				return fmt.Errorf("fetch %d differs from the first fetch", i+2)
			}
		}
		return nil
	})

	// Scenario 2: refetch with from.
	ctx.Step(`^an attempt with host and child runs that both have a step "build" and are live$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		if err := w.archiveStep("build", seq("host", 2)...); err != nil {
			return err
		}
		w.live(lmHost)
		w.pubStep(lmHost, "build", true, seq("host", 2)...)
		if err := w.addRun(lmChild, lmHost); err != nil {
			return err
		}
		w.live(lmChild)
		w.pubStep(lmChild, "build", false, seq("child", 3)...)
		return nil
	})
	ctx.Step(`^the client fetches the logs, then refetches with from set to the number of lines it already saw$`, func() error {
		var err error
		if w.first, err = w.get(""); err != nil {
			return err
		}
		// The run goes on: the child emits one more line, and the client
		// asks only for what follows what it saw.
		w.pub(lmChild, "script", "build", "child-4")
		w.resp, err = w.get(fmt.Sprintf("from=%d", len(w.first.Lines)))
		return err
	})
	ctx.Step(`^the refetch returns only lines not seen before and no line is missing$`, func() error {
		if err := expectScripts([]string{"child-4"}); err != nil {
			return err
		}
		all, err := w.get("")
		if err != nil {
			return err
		}
		joined := append(append([]logstream.LogLine{}, w.first.Lines...), w.resp.Lines...)
		if !reflect.DeepEqual(joined, all.Lines) {
			return fmt.Errorf("first fetch + refetch (%d lines) != a full fetch (%d lines)", len(joined), len(all.Lines))
		}
		return nil
	})

	// Scenario 3: trimmed history.
	ctx.Step(`^the live history for a step is capped and has dropped its oldest lines$`, func() error {
		w.cap = 4
		if err := w.setup(); err != nil {
			return err
		}
		w.live(lmHost)
		w.pubStep(lmHost, "build", false, seq("out", 8)...) // 9 lines published, 4 retained
		if got := len(w.bc.GetHistory(lmHost)); got != 4 {
			return fmt.Errorf("history holds %d lines, want 4 (cap not applied)", got)
		}
		return nil
	})
	ctx.Step(`^the archive holds the full log for that step$`, func() error {
		// The archive has caught up with the first six output lines only.
		w.archive = append(w.archive, archLine("status", "step_started: build"))
		for _, c := range seq("out", 6) {
			w.archive = append(w.archive, archLine("script", c))
		}
		return w.flushArchive()
	})
	ctx.Step(`^every archived line appears once and only genuinely newer live lines are appended$`, func() error {
		return expectScripts(seq("out", 8))
	})

	// Scenario 4: re-run while live.
	ctx.Step(`^a step finished and was archived with 2 lines$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		if err := w.archiveStep("build", "out-1", "out-2"); err != nil {
			return err
		}
		w.live(lmHost)
		w.pubStep(lmHost, "build", true, "out-1", "out-2")
		return nil
	})
	ctx.Step(`^the same step runs again and emits 2 new live lines$`, func() error {
		w.pubStep(lmHost, "build", false, "out-1", "out-2") // identical text on purpose
		return nil
	})
	ctx.Step(`^the response contains the archived lines followed by the new live lines with none dropped$`, func() error {
		want := []string{"step_started: build", "out-1", "out-2", "step_completed: build -> success", "step_started: build", "out-1", "out-2"}
		var got []string
		for _, l := range w.resp.Lines {
			got = append(got, l.Content)
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("lines = %v, want %v", got, want)
		}
		return nil
	})

	// Scenario 5: empty step name.
	ctx.Step(`^live lines with an empty step name and a live step "test" with 2 lines$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		w.live(lmHost)
		w.pub(lmHost, "script", "", "stray-1")
		w.pub(lmHost, "script", "", "stray-2")
		w.pubStep(lmHost, "test", false, "t-1", "t-2")
		return nil
	})
	ctx.Step(`^the archive holds 2 lines for step "test"$`, func() error {
		w.archive = []string{
			archLine("status", "step_started: test"),
			archLine("script", "t-1"),
			archLine("script", "t-2"),
		}
		return w.flushArchive()
	})
	ctx.Step(`^the empty-name lines do not cause "test" lines to be dropped or duplicated$`, func() error {
		if err := expectScripts([]string{"t-1", "t-2", "stray-1", "stray-2"}); err != nil {
			return err
		}
		starts := 0
		for _, l := range w.resp.Lines {
			if l.Content == "step_started: test" {
				starts++
			}
		}
		if starts != 1 {
			return fmt.Errorf("step_started: test appears %d times, want 1", starts)
		}
		return nil
	})

	// Scenarios 6 and 7: from/limit/end on an archived log of 10 lines.
	ctx.Step(`^an attempt log with 10 lines in total$`, func() error {
		if err := w.setup(); err != nil {
			return err
		}
		for _, c := range seq("line", 10) {
			w.archive = append(w.archive, archLine("script", c))
		}
		return w.flushArchive()
	})
	ctx.Step(`^the client fetches the logs with from set to 50$`, func() error {
		var err error
		w.resp, err = w.get("from=50")
		return err
	})
	ctx.Step(`^the response is successful and contains no lines$`, func() error {
		if w.status != http.StatusOK {
			return fmt.Errorf("status %d", w.status)
		}
		if len(w.resp.Lines) != 0 {
			return fmt.Errorf("got %d lines, want none", len(w.resp.Lines))
		}
		return nil
	})
	ctx.Step(`^the reported total is 10$`, func() error {
		if w.resp.Total != 10 {
			return fmt.Errorf("total = %d, want 10", w.resp.Total)
		}
		return nil
	})
	ctx.Step(`^the client fetches the logs with from (\d+), limit (\d+) and end (\d+)$`, func(from, limit, end int) error {
		var err error
		w.resp, err = w.get(fmt.Sprintf("from=%d&limit=%d&end=%d", from, limit, end))
		return err
	})
	ctx.Step(`^the response contains lines (\d+) through (\d+)$`, func(first, last int) error {
		var want []string
		for i := first; i <= last; i++ {
			want = append(want, fmt.Sprintf("line-%d", i+1)) // lines are numbered from 0; line-N is index N-1
		}
		return expectScripts(want)
	})
}
