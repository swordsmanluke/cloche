package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
)

// writeV2FullLog writes a full.log at the v2 path:
// <dir>/.cloche/logs/<taskID>/<attemptID>/full.log
func writeV2FullLog(t *testing.T, dir, taskID, attemptID, content string) {
	t.Helper()
	logDir := filepath.Join(dir, ".cloche", "logs", taskID, attemptID)
	require.NoError(t, os.MkdirAll(logDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(logDir, "full.log"), []byte(content), 0644))
}

func TestAttemptStream_NotFound(t *testing.T) {
	h, _, _ := setupHandlerWithBroadcaster(t)

	req := httptest.NewRequest("GET", "/api/attempts/xxxx/stream", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestAttemptStream_CompletedRun_V2LogPath(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store, WithLogBroadcaster(logstream.NewBroadcaster()))
	require.NoError(t, err)

	dir := t.TempDir()
	ctx := context.Background()

	run := domain.NewRun("main-ab12-implement", "main")
	run.ProjectDir = dir
	run.TaskID = "task-001"
	run.AttemptID = "ab12"
	run.Start()
	run.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(ctx, run))

	logContent := "[2026-03-03T10:15:00Z] [status] step_started: implement\n" +
		"[2026-03-03T10:15:01Z] [script] building...\n"
	writeV2FullLog(t, dir, "task-001", "ab12", logContent)

	req := httptest.NewRequest("GET", "/api/attempts/ab12/stream", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))

	body := w.Body.String()
	var events []logstream.LogLine
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "data: ") {
			data := strings.TrimPrefix(line, "data: ")
			var ll logstream.LogLine
			if json.Unmarshal([]byte(data), &ll) == nil {
				events = append(events, ll)
			}
		}
	}
	require.Len(t, events, 2)
	assert.Equal(t, "status", events[0].Type)
	assert.Equal(t, "step_started: implement", events[0].Content)
	assert.Equal(t, "script", events[1].Type)
	assert.Contains(t, body, "event: done")
}

// TestAttemptStream_ActiveRun_LineCarriesRunID exercises the host+child
// fan-in path (see handleAPIAttemptStream): a running attempt with a host
// run and a spawned child run picks the most-recently-active run to
// subscribe to, and the JSON payload for each line must carry that run's
// id so the client can match it against the step strip's (run_id,
// step_name) pairs — see the log scope filtering.
func TestAttemptStream_ActiveRun_LineCarriesRunID(t *testing.T) {
	h, store, b := setupHandlerWithBroadcaster(t)
	ctx := context.Background()

	host := domain.NewRun("host-run-1", "main")
	host.TaskID = "task-rid"
	host.AttemptID = "attempt-rid"
	host.Start()
	require.NoError(t, store.CreateRun(ctx, host))

	child := domain.NewRun("child-run-1", "develop")
	child.TaskID = "task-rid"
	child.AttemptID = "attempt-rid"
	child.ParentRunID = host.ID
	child.ParentStepName = "develop"
	child.Start()
	require.NoError(t, store.CreateRun(ctx, child))

	b.Subscribe("child-run-1")

	srv := httptest.NewServer(h)
	defer srv.Close()

	go func() {
		time.Sleep(50 * time.Millisecond)
		b.Publish("child-run-1", logstream.LogLine{
			Timestamp: "2026-03-03T10:15:00Z",
			Type:      "status",
			Content:   "step_started: implement",
			StepName:  "implement",
			RunID:     "child-run-1",
		})
		time.Sleep(50 * time.Millisecond)
		b.Finish("child-run-1")
	}()

	resp, err := http.Get(srv.URL + "/api/attempts/attempt-rid/stream")
	require.NoError(t, err)
	defer resp.Body.Close()

	var events []logstream.LogLine
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			data := strings.TrimPrefix(line, "data: ")
			var ll logstream.LogLine
			if json.Unmarshal([]byte(data), &ll) == nil {
				events = append(events, ll)
			}
		}
		if strings.HasPrefix(line, "event: done") {
			break
		}
	}

	require.Len(t, events, 1)
	assert.Equal(t, "child-run-1", events[0].RunID)
	assert.Equal(t, "implement", events[0].StepName)
}

func TestAttemptLogs_NotFound(t *testing.T) {
	h, _, _ := setupHandlerWithBroadcaster(t)

	req := httptest.NewRequest("GET", "/api/attempts/xxxx/logs", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestAttemptLogs_V2LogPath(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store)
	require.NoError(t, err)

	dir := t.TempDir()
	ctx := context.Background()

	run := domain.NewRun("main-cd34-implement", "main")
	run.ProjectDir = dir
	run.TaskID = "task-002"
	run.AttemptID = "cd34"
	run.Start()
	run.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(ctx, run))

	// Write 50 log lines at v2 path
	var sb strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&sb, "[2026-03-03T10:15:%02dZ] [script] line %d\n", i%60, i)
	}
	writeV2FullLog(t, dir, "task-002", "cd34", sb.String())

	req := httptest.NewRequest("GET", "/api/attempts/cd34/logs", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Lines []logstream.LogLine `json:"lines"`
		Total int                 `json:"total"`
		Start int                 `json:"start"`
		End   int                 `json:"end"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 50, resp.Total)
	assert.Len(t, resp.Lines, 50)
	assert.Equal(t, "line 0", resp.Lines[0].Content)
}

func TestAttemptLogs_NoLogFile(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store)
	require.NoError(t, err)

	ctx := context.Background()
	run := domain.NewRun("main-ef56-implement", "main")
	run.ProjectDir = t.TempDir()
	run.TaskID = "task-003"
	run.AttemptID = "ef56"
	run.Start()
	run.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(ctx, run))

	req := httptest.NewRequest("GET", "/api/attempts/ef56/logs", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Lines []logstream.LogLine `json:"lines"`
		Total int                 `json:"total"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 0, resp.Total)
	assert.Empty(t, resp.Lines)
}

func TestTaskDetail_NotFound(t *testing.T) {
	h, _ := setupHandler(t)

	req := httptest.NewRequest("GET", "/tasks/nonexistent-task", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestTaskDetail_RedirectsToConsoleShell verifies the legacy /tasks/{id}
// route resolves the task's project and redirects into the new
// /{slug}/{task-id} console shell scheme rather than rendering a page.
func TestTaskDetail_RedirectsToConsoleShell(t *testing.T) {
	h, store := setupHandler(t)

	ctx := context.Background()
	run1 := domain.NewRun("main-aa11-implement", "main")
	run1.TaskID = "task-det-1"
	run1.TaskTitle = "My Task"
	run1.AttemptID = "aa11"
	run1.ProjectDir = "/home/user/myproj"
	run1.Start()
	run1.Complete(domain.RunStateFailed)
	require.NoError(t, store.CreateRun(ctx, run1))

	req := httptest.NewRequest("GET", "/tasks/task-det-1", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/myproj/task-det-1", w.Header().Get("Location"))
}

func TestFullLogPath_V2(t *testing.T) {
	run := &domain.Run{
		ID:         "main-ab12-implement",
		ProjectDir: "/project",
		TaskID:     "task-001",
		AttemptID:  "ab12",
	}
	path := fullLogPath(run)
	assert.Equal(t, "/project/.cloche/logs/task-001/ab12/full.log", path)
}

func TestFullLogPath_Legacy(t *testing.T) {
	run := &domain.Run{
		ID:         "main-bold-fox",
		ProjectDir: "/project",
	}
	path := fullLogPath(run)
	assert.Equal(t, "/project/.cloche/main-bold-fox/output/full.log", path)
}

func TestAttemptLogs_LimitReturnsTheLastLines(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	h, err := NewHandler(store, store)
	require.NoError(t, err)

	dir := t.TempDir()
	run := domain.NewRun("main-ab12-implement", "main")
	run.ProjectDir, run.TaskID, run.AttemptID = dir, "task-004", "ab12"
	run.Start()
	run.Complete(domain.RunStateSucceeded)
	require.NoError(t, store.CreateRun(context.Background(), run))

	var sb strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&sb, "[2026-03-03T10:15:00Z] [script] line %d\n", i)
	}
	writeV2FullLog(t, dir, "task-004", "ab12", sb.String())

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/attempts/ab12/logs?limit=100", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Lines []logstream.LogLine `json:"lines"`
		Total int                 `json:"total"`
		Start int                 `json:"start"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, 300, resp.Total)
	assert.Equal(t, 200, resp.Start)
	require.Len(t, resp.Lines, 100)
	assert.Equal(t, "line 200", resp.Lines[0].Content)
	assert.Equal(t, "line 299", resp.Lines[99].Content)
}

type attemptLogsResp struct {
	Lines []logstream.LogLine `json:"lines"`
	Total int                 `json:"total"`
	Start int                 `json:"start"`
	End   int                 `json:"end"`
	Steps []struct {
		Name  string `json:"name"`
		Index int    `json:"index"`
	} `json:"step_starts"`
}

// attemptLogsEnv serves attempt "lapi1" of one run whose full.log holds
// archive; a running attempt also has a live broadcaster.
type attemptLogsEnv struct {
	t     *testing.T
	h     *Handler
	b     *logstream.Broadcaster
	runID string
}

func newAttemptLogsEnv(t *testing.T, running bool, archive []string) *attemptLogsEnv {
	h, store, b := setupHandlerWithBroadcaster(t)
	dir := t.TempDir()
	run := domain.NewRun("main-lapi1", "main")
	run.ProjectDir, run.TaskID, run.AttemptID = dir, "task-lapi", "lapi1"
	run.Start()
	if running {
		b.Start(run.ID)
	} else {
		run.Complete(domain.RunStateSucceeded)
	}
	require.NoError(t, store.CreateRun(context.Background(), run))
	if archive != nil {
		writeV2FullLog(t, dir, "task-lapi", "lapi1", strings.Join(archive, "\n")+"\n")
	}
	return &attemptLogsEnv{t: t, h: h, b: b, runID: run.ID}
}

func archLine(typ, content string) string {
	return fmt.Sprintf("[2026-03-03T10:15:00Z] [%s] %s", typ, content)
}

func (e *attemptLogsEnv) live(typ, content, step string) {
	e.b.Publish(e.runID, logstream.LogLine{Timestamp: "2026-03-03T10:15:01Z", Type: typ, Content: content, StepName: step, RunID: e.runID})
}

func (e *attemptLogsEnv) get(query string) attemptLogsResp {
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("GET", "/api/attempts/lapi1/logs"+query, nil))
	require.Equal(e.t, http.StatusOK, w.Code)
	var r attemptLogsResp
	require.NoError(e.t, json.NewDecoder(w.Body).Decode(&r))
	return r
}

func (r attemptLogsResp) contents() []string {
	var out []string
	for _, l := range r.Lines {
		out = append(out, l.Content)
	}
	return out
}

func TestAttemptLogs_StepStartsOfFinishedAttempt(t *testing.T) {
	var archive []string
	for _, s := range []string{"implement", "test", "review"} {
		archive = append(archive, archLine("status", "step_started: "+s),
			archLine("script", s+" output 0"), archLine("script", s+" output 1"),
			archLine("status", "step_completed: "+s+" -> success"))
	}
	r := newAttemptLogsEnv(t, false, archive).get("")
	require.Len(t, r.Steps, 3)
	for i, name := range []string{"implement", "test", "review"} {
		assert.Equal(t, name, r.Steps[i].Name)
		assert.Equal(t, "step_started: "+name, r.Lines[r.Steps[i].Index].Content)
	}
}

func TestAttemptLogs_StepStartsSurvivePaging(t *testing.T) {
	var archive []string
	for len(archive) < 179 {
		archive = append(archive, archLine("script", fmt.Sprintf("line %d", len(archive))))
	}
	archive = append(archive, archLine("status", "step_completed: implement -> success"), archLine("status", "step_started: test"))
	for len(archive) < 250 {
		archive = append(archive, archLine("script", fmt.Sprintf("line %d", len(archive))))
	}
	r := newAttemptLogsEnv(t, false, archive).get("?limit=100")
	assert.Len(t, r.Lines, 100)
	assert.Equal(t, []int{150, 250, 250}, []int{r.Start, r.End, r.Total})
	assert.Equal(t, "line 249", r.Lines[99].Content)
	require.Len(t, r.Steps, 1)
	assert.Equal(t, "test", r.Steps[0].Name)
	assert.Equal(t, 180, r.Steps[0].Index)
}

func TestAttemptLogs_LiveOutputOfRunningStep(t *testing.T) {
	e := newAttemptLogsEnv(t, true, nil)
	e.live("status", "step_started: test", "test")
	e.live("script", "compiling package A", "test")
	e.live("script", "running 12 tests", "test")
	r := e.get("")
	assert.Equal(t, 3, r.Total)
	assert.Equal(t, []string{"step_started: test", "compiling package A", "running 12 tests"}, r.contents())
	for _, l := range r.Lines {
		assert.Equal(t, "test", l.StepName)
	}
}

func TestAttemptLogs_RefetchFromLastSeenIndexHasNoDuplicates(t *testing.T) {
	var archive []string
	for len(archive) < 118 {
		archive = append(archive, archLine("script", fmt.Sprintf("old %d", len(archive))))
	}
	archive = append(archive, archLine("status", "step_completed: implement -> success"), archLine("status", "step_started: test"))
	e := newAttemptLogsEnv(t, true, archive)
	e.live("status", "step_started: test", "test")
	require.Equal(t, 120, e.get("").Total)
	for i := 0; i < 5; i++ {
		e.live("script", fmt.Sprintf("new %d", i), "test")
	}
	r := e.get("?from=120")
	assert.Equal(t, []string{"new 0", "new 1", "new 2", "new 3", "new 4"}, r.contents())
	assert.Equal(t, []int{120, 125}, []int{r.Start, r.Total})
}

func TestAttemptLogs_FromLimitAndEnd(t *testing.T) {
	var archive []string
	for i := 0; i < 10; i++ {
		archive = append(archive, archLine("script", fmt.Sprintf("line-%d", i)))
	}
	env := newAttemptLogsEnv(t, false, archive)
	for _, c := range []struct {
		query       string
		first, last int // indexes of the lines returned; last < first means none
	}{
		{"?from=50", 10, 9},
		{"?from=4&limit=3&end=10", 4, 9},  // from overrides limit
		{"?from=4&limit=100&end=8", 4, 7}, // end still caps
		{"?from=8&limit=5&end=10", 8, 9},
	} {
		r := env.get(c.query)
		assert.Equal(t, 10, r.Total, c.query)
		var want []string
		for i := c.first; i <= c.last; i++ {
			want = append(want, fmt.Sprintf("line-%d", i))
		}
		assert.Equal(t, want, r.contents(), c.query)
	}
}
