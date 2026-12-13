package web

import (
	"context"
	"github.com/swordsmanluke/cloche/internal/host"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

const taskPageDir = "/work/rocket"

type taskPageSetup struct {
	runs  []*domain.Run
	tasks []TaskEntry
	items []attention.Item
}

func (s taskPageSetup) get(t *testing.T, path string) (int, string) {
	t.Helper()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	// A run for another task makes the project known even when this task has no runs.
	other := domain.NewRun("other-run", "develop")
	other.ProjectDir, other.TaskID = taskPageDir, "other"
	require.NoError(t, store.CreateRun(context.Background(), other))
	for _, r := range s.runs {
		r.ProjectDir = taskPageDir
		require.NoError(t, store.CreateRun(context.Background(), r))
		require.NoError(t, store.UpdateRun(context.Background(), r))
	}
	tp := &mockTaskProvider{tasks: map[string][]TaskEntry{taskPageDir: s.tasks}}
	opts := []HandlerOption{WithTaskProvider(tp)}
	if s.items != nil {
		opts = append(opts, WithAttentionProvider(&mockAttentionProvider{items: map[string][]attention.Item{taskPageDir: s.items}}))
	}
	h, err := NewHandler(store, store, opts...)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func taskRun(id string, state domain.RunState, start time.Time, mins int) *domain.Run {
	r := domain.NewRun(id, "develop")
	r.TaskID, r.State, r.StartedAt = "ck-42", state, start
	if state != domain.RunStateRunning && state != domain.RunStatePending {
		r.CompletedAt = start.Add(time.Duration(mins) * time.Minute)
	}
	return r
}

var t0 = time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)

func TestTaskPage_BannerStates(t *testing.T) {
	claimed := []TaskEntry{{ID: "ck-42", Title: "Add retry budget", Status: "in-progress", Assigned: true}}
	failed := func(id string, n int) *domain.Run {
		return taskRun(id, domain.RunStateFailed, t0.Add(time.Duration(n)*time.Hour), 10)
	}
	cases := []struct {
		name  string
		setup taskPageSetup
		pill  string
		text  string
	}{
		{"needs you from the attention cache", taskPageSetup{runs: []*domain.Run{failed("r1", 0)}, tasks: claimed,
			items: []attention.Item{{Kind: attention.KindStaleClaim, TaskID: "ck-42", Reason: "Claim is stale", Since: t0}}},
			"Needs you", "Claim is stale. Cloche still holds the claim."},
		{"needs you from repeated failures", taskPageSetup{runs: []*domain.Run{failed("r1", 0), failed("r2", 1), failed("r3", 2)}, tasks: claimed},
			"Needs you", "Failed 3 times"},
		{"one failure is only failed", taskPageSetup{runs: []*domain.Run{failed("r1", 0)}, tasks: claimed},
			"Failed", "Attempt 1 failed"},
		{"running", taskPageSetup{runs: []*domain.Run{taskRun("r1", domain.RunStateRunning, t0, 0)}, tasks: claimed}, "Running", "Attempt 1 is running"},
		{"waiting with no attempts", taskPageSetup{tasks: []TaskEntry{{ID: "ck-42", Status: "open"}}}, "Waiting", "Queued behind other tasks"},
		{"done", taskPageSetup{runs: []*domain.Run{taskRun("r1", domain.RunStateSucceeded, t0, 5)}}, "Done", "Attempt 1 passed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, body := c.setup.get(t, "/rocket/tasks/ck-42")
			require.Equal(t, http.StatusOK, code)
			assert.Regexp(t, `<div class="task-banner" role="status"><span class="pill p-[a-z]+">`+c.pill+`</span> <span>[^<]*`+c.text, body)
		})
	}
}

func TestTaskPage_RealData(t *testing.T) {
	f1 := taskRun("run-a", domain.RunStateFailed, t0, 12)
	f2 := taskRun("run-b", domain.RunStateSucceeded, t0.Add(time.Hour), 5)
	tasks := []TaskEntry{
		{ID: "ck-42", Title: "Add retry budget", Status: "in-progress", Assigned: true, Description: "First paragraph.\n\nSecond paragraph.",
			Metadata: map[string]string{"parent": "ck-40", "blocks": "ck-52", "url": "https://tracker.example/ck-42"}},
		{ID: "ck-40", Title: "Make workflows resilient", Status: "open"},
		{ID: "ck-52", Title: "Surface budget", Status: "open"},
		{ID: "ck-41", Title: "Classify errors", Status: "in-progress", Assigned: true, Metadata: map[string]string{"parent": "ck-40"}},
		{ID: "ck-44", Title: "Keep containers", Status: "closed", Metadata: map[string]string{"parent": "ck-40"}},
	}
	tasks[0].Metadata["parent"] = "ck-40"
	code, body := taskPageSetup{runs: []*domain.Run{f1, f2}, tasks: tasks}.get(t, "/rocket/tasks/ck-42")
	require.Equal(t, http.StatusOK, code)
	for _, want := range []string{
		"Add retry budget", "<p>First paragraph.</p>", "<p>Second paragraph.</p>",
		`href="https://tracker.example/ck-42">open in tracker`, "in-progress · ",
		"2 attempts", "Nov 19, 09:00", `href="/rocket/tasks/ck-42/runs/run-a"`, `href="/rocket/tasks/ck-42/runs/run-b"`,
		`>Failed</span>`, `>Passed</span>`,
		">Parent<", ">Blocks<", ">Same parent<", "1 of 3 done", "12m", `href="/rocket/tasks/ck-52"`, "Classify errors",
		"Attempt 2 passed", "Attempt 1 started",
		`<a class="btn" href="/rocket/ck-42">Compare attempts</a>`,
		`<a class="btn task-logs-link" href="/rocket/tasks/ck-42/runs/run-b?tab=logs">Logs</a>`, // the latest attempt
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, "sample", "no sample text")
	assert.NotContains(t, body, "disabled aria-disabled=\"true\" title=\"Cloche does not hold")
	// Newest first: attempt 2's pass precedes attempt 1's start.
	assert.Less(t, indexFrom(body, "Attempt 2 passed", 0), indexFrom(body, "Attempt 1 started", 0))
}

func TestTaskPage_EmptyRelatedAndHistory(t *testing.T) {
	code, body := taskPageSetup{tasks: []TaskEntry{{ID: "ck-42", Title: "Lonely", Status: "open"}}}.get(t, "/rocket/tasks/ck-42")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "No related tasks.")
	assert.Contains(t, body, "No history yet.")
	assert.Contains(t, body, "No attempts yet.")
	assert.NotContains(t, body, "task-logs-link", "a task with no attempt has no Logs link")
	assert.Contains(t, body, "The tracker has no description")
	for _, section := range []string{"Description", "Attempts", "Related tasks", "History"} {
		assert.Contains(t, body, ">"+section)
	}
	// One attempt is not enough to compare.
	assert.Contains(t, body, "Compare needs at least two attempts.")
}

func TestTaskPage_ActionsReflectClaimAndProvider(t *testing.T) {
	_, held := taskPageSetup{tasks: []TaskEntry{{ID: "ck-42", Status: "in-progress", Assigned: true}}}.get(t, "/rocket/tasks/ck-42")
	assert.Equal(t, 0, countOf(held, `data-note="Cloche does not hold`))
	assert.Contains(t, held, `data-action="release" data-confirm=`)
	assert.Contains(t, held, `data-action="close" data-confirm=`)
	assert.NotContains(t, held, `data-action="run-once" data-confirm`)

	_, free := taskPageSetup{tasks: []TaskEntry{{ID: "ck-42", Status: "open"}}}.get(t, "/rocket/tasks/ck-42")
	assert.Contains(t, free, "Cloche does not hold a claim on this task.")
}

// The explanatory notes on Release and Close follow the action key, not the
// button's position, so they survive a Stop button in front of them.
func TestTaskPage_ActionNotesFollowActionKey(t *testing.T) {
	btnRe := regexp.MustCompile(`(?s)<button[^>]*data-action="([^"]+)"([^>]*)>`)
	cases := []struct {
		name     string
		state    domain.RunState
		wantKeys string
	}{
		{"active run puts Stop first", domain.RunStateRunning, "stop,run-once,release,close"},
		{"no active run has no Stop", domain.RunStateFailed, "run-once,release,close"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A provider with no entry for the task: Release and Close both carry notes.
			_, body := taskPageSetup{runs: []*domain.Run{taskRun("r1", c.state, t0, 5)}}.get(t, "/rocket/tasks/ck-42")
			var keys []string
			for _, m := range btnRe.FindAllStringSubmatch(body, -1) {
				keys = append(keys, m[1])
				wantNote := m[1] == "release" || m[1] == "close"
				assert.Equal(t, wantNote, strings.Contains(m[2], "data-note="), "note on %q", m[1])
			}
			assert.Equal(t, c.wantKeys, strings.Join(keys, ","))
		})
	}
}

func TestTaskPage_UnknownTaskAndProjectAre404Pages(t *testing.T) {
	for _, path := range []string{"/rocket/tasks/no-such-task", "/nope/tasks/ck-42"} {
		code, body := taskPageSetup{}.get(t, path)
		assert.Equal(t, http.StatusNotFound, code, path)
		assert.Contains(t, body, "Task not found")
		assert.Contains(t, body, `href="/"`, "links back to Status")
	}
}

func TestTaskPage_EscapesPathValues(t *testing.T) {
	_, body := taskPageSetup{}.get(t, "/rocket/tasks/%3Cb%3E")
	assert.NotContains(t, body, "<b>")
}

type recordingHistory struct{ ev []taskHistoryEvent }

func (r recordingHistory) ClaimEvents(context.Context, string, string) []taskHistoryEvent {
	return r.ev
}

func TestTaskHistory_MergesSourceEventsNewestFirst(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	h, err := NewHandler(store, store)
	require.NoError(t, err)
	h.historySource = recordingHistory{ev: []taskHistoryEvent{
		{At: t0.Add(time.Hour), Time: taskTime(t0.Add(time.Hour)), Text: "Released"},
		{At: t0.Add(-time.Hour), Time: taskTime(t0.Add(-time.Hour)), Text: "Claimed"},
	}}
	r := taskRun("r1", domain.RunStateSucceeded, t0, 5)
	ev := h.taskHistory(context.Background(), "d", "ck-42", nil, nil, []apiAttempt{{AttemptNum: 1, Outcome: "succeeded"}}, []*domain.Run{r})
	var texts []string
	for _, e := range ev {
		texts = append(texts, e.Text)
	}
	assert.Equal(t, []string{"Released", "Attempt 1 passed", "Attempt 1 started", "Claimed"}, texts)
}

func countOf(s, sub string) int {
	n := 0
	for i := 0; ; {
		j := indexFrom(s, sub, i)
		if j < 0 {
			return n
		}
		n++
		i = j + len(sub)
	}
}

func indexFrom(s, sub string, from int) int {
	for i := from; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestTaskHistory_LogSourceShowsClaimReleaseClose(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	h, err := NewHandler(store, store)
	require.NoError(t, err)
	dir := t.TempDir()
	for i, k := range []string{host.TaskEventClaimed, host.TaskEventReleased, host.TaskEventClaimed, host.TaskEventClosed} {
		require.NoError(t, host.RecordTaskEvent(dir, host.TaskEvent{At: t0.Add(time.Duration(i) * time.Hour), TaskID: "ck-42", Kind: k, Source: host.TaskEventSourceLoop}))
	}
	r := taskRun("r1", domain.RunStateSucceeded, t0.Add(150*time.Minute), 5)
	ev := h.taskHistory(context.Background(), dir, "ck-42", nil, nil, []apiAttempt{{AttemptNum: 1, Outcome: "succeeded"}}, []*domain.Run{r})
	var texts []string
	for _, e := range ev {
		texts = append(texts, e.Text)
	}
	assert.Equal(t, []string{"Closed in tracker", "Attempt 1 passed", "Attempt 1 started", "Claimed by the cloche loop", "Claim released", "Claimed by the cloche loop"}, texts)
}

// Stop appears only while an attempt is active, targets the run stop
// endpoint the Tasks table Cancel uses, and does not shift the claim-based
// notes of Release claim / Close in tracker.
func TestTaskPage_StopButtonOnlyForActiveAttempt(t *testing.T) {
	entry := TaskEntry{ID: "ck-42", Status: "open"}
	_, active := taskPageSetup{
		runs:  []*domain.Run{taskRun("done-1", domain.RunStateFailed, t0, 5), taskRun("live-2", domain.RunStateRunning, t0.Add(time.Hour), 0)},
		tasks: []TaskEntry{entry},
	}.get(t, "/rocket/tasks/ck-42")
	assert.Contains(t, active, `data-action="stop"`)
	assert.Contains(t, active, `data-stop-url="/api/runs/live-2/stop"`)
	assert.Contains(t, active, "Cloche does not hold a claim on this task.")

	_, idle := taskPageSetup{
		runs:  []*domain.Run{taskRun("done-1", domain.RunStateFailed, t0, 5)},
		tasks: []TaskEntry{entry},
	}.get(t, "/rocket/tasks/ck-42")
	assert.NotContains(t, idle, `data-action="stop"`)
}

func TestTaskPage_TrackerFactWithoutURLIsPlainState(t *testing.T) {
	code, body := taskPageSetup{tasks: []TaskEntry{{ID: "ck-42", Title: "No link", Status: "in-progress", Metadata: map[string]string{"parent": "ck-40"}}}}.get(t, "/rocket/tasks/ck-42")
	require.Equal(t, http.StatusOK, code)
	i := indexFrom(body, ">Tracker<", 0)
	require.GreaterOrEqual(t, i, 0, "Tracker fact is rendered")
	fact := body[i:]
	if j := indexFrom(fact, ">Workflow<", 0); j > 0 {
		fact = fact[:j]
	}
	assert.Contains(t, fact, "in-progress")
	assert.NotContains(t, fact, " · ", "no dangling separator")
	assert.NotContains(t, fact, "<a ", "no link")
	assert.NotContains(t, body, "open in console")
	assert.NotContains(t, body, "open in tracker")
}

func TestTaskPage_AttemptsTableHasStatusColumn(t *testing.T) {
	claimed := []TaskEntry{{ID: "ck-42", Title: "Add retry budget", Status: "in-progress", Assigned: true}}
	code, body := taskPageSetup{runs: []*domain.Run{taskRun("r1", domain.RunStateFailed, t0, 10)}, tasks: claimed}.get(t, "/rocket/tasks/ck-42")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, `<div class="row task-att task-att-head" role="presentation"><span>Attempt</span><span>Run</span><span>Started</span><span>Status</span><span>Duration</span><span class="num">Tokens</span></div>`)
	assert.Contains(t, body, `<span class="pill p-bad">Failed</span> <span class="task-note mono">`)
}
