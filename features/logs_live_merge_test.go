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
	expectScripts := func(want []string) error {
		if got := w.resp.scripts(); !reflect.DeepEqual(got, want) {
			return fmt.Errorf("script lines = %v, want %v", got, want)
		}
		return nil
	}

	// Scenario 1: same-named step in a child run.

	// Scenario 2: refetch with from.

	// Scenario 3: trimmed history.

	// Scenario 4: re-run while live.

	// Scenario 5: empty step name.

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
