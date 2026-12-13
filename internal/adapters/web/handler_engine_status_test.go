package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/attention"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// fakeHostProbe stands in for /proc and statfs, which a test cannot seed.
type fakeHostProbe struct {
	st      HostStats
	dataDir string
}

func (p *fakeHostProbe) HostStats(dir string) HostStats { p.dataDir = dir; return p.st }

type fakeAttention map[string]int

func (a fakeAttention) AttentionSnapshot(dir string) attention.Snapshot {
	return attention.Snapshot{Items: make([]attention.Item, a[dir])}
}

// engineWorld seeds the stores the strip reads: runs, captures, loop
// occupancy, loop state, attention items.
type engineWorld struct {
	t       *testing.T
	store   *sqlite.Store
	occ     map[string]LoopOccupancy
	loops   map[string]bool
	attn    fakeAttention
	probe   *fakeHostProbe
	disk    int
	alert   int
	now     time.Time
	dirs    []string
	runSeq  int
	handler *Handler
}

func newEngineWorld(t *testing.T) *engineWorld {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	return &engineWorld{t: t, store: store, occ: map[string]LoopOccupancy{}, loops: map[string]bool{},
		attn: fakeAttention{}, probe: &fakeHostProbe{}, alert: 90, now: noonToday()}
}

func (w *engineWorld) project(dir string, running bool, slots, busy, queued, warnings int) {
	occ := LoopOccupancy{MaxConcurrency: slots}
	for i := 0; i < busy; i++ {
		occ.Slots = append(occ.Slots, OccupancySlot{Index: i, RunID: "busy"})
	}
	for i := 0; i < queued; i++ {
		occ.Queued = append(occ.Queued, QueuedItem{TaskID: "q", Reason: "capacity"})
	}
	w.occ[dir], w.loops[dir], w.attn[dir] = occ, running, warnings
	w.dirs = append(w.dirs, dir)
}

// finished stores a top-level run that ended at completedAt, with one agent step
// that used tokens and ended at stepEnd.
func (w *engineWorld) finished(dir string, state domain.RunState, completedAt time.Time, tokens int64, stepEnd time.Time) {
	w.runSeq++
	id := "r" + string(rune('a'+w.runSeq))
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.State = dir, state
	r.StartedAt, r.CompletedAt = completedAt.Add(-10*time.Minute), completedAt
	ctx := context.Background()
	require.NoError(w.t, w.store.CreateRun(ctx, r))
	if tokens > 0 {
		require.NoError(w.t, w.store.SaveCapture(ctx, id, &domain.StepExecution{StepName: "code", Result: "success",
			StartedAt: stepEnd.Add(-time.Minute), CompletedAt: stepEnd,
			Usage: &domain.TokenUsage{InputTokens: tokens - 10, OutputTokens: 10, AgentName: "claude"}}))
	}
}

func (w *engineWorld) status(project string) EngineStatus {
	w.probe.st = HostStats{DiskPercent: w.disk}
	h, err := NewHandler(w.store, w.store,
		WithOccupancyProvider(stubOccupancy{snaps: w.occ}),
		WithAttentionProvider(w.attn),
		WithLoopStatusFunc(func(d string) bool { return w.loops[d] }),
		WithHostProbe(w.probe),
		WithEngineStatusConfig(EngineStatusConfig{DataDir: "/data", DiskAlertPercent: w.alert}))
	require.NoError(w.t, err)
	w.handler = h
	// Serve pages from the same pinned clock, not the wall clock.
	live := liveEngineStatus{h: h, now: func() time.Time { return w.now }}
	h.engineStatus = live
	return live.EngineStatus(context.Background(), project)
}

func (w *engineWorld) page(target string) (map[string]renderedWidget, string) {
	w.status("")
	return statusStrip(w.t, w.handler, target)
}

var stripWidgetRe = regexp.MustCompile(`<a class="strip-w ([^"]*)" data-widget="([^"]*)" href="([^"]*)" aria-label="([^"]*)"`)

type renderedWidget struct{ class, href, label string }

func (w renderedWidget) warn() bool { return slices.Contains(strings.Fields(w.class), "warn") }

func statusStrip(t *testing.T, h *Handler, target string) (map[string]renderedWidget, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	out := map[string]renderedWidget{}
	for _, m := range stripWidgetRe.FindAllStringSubmatch(body, -1) {
		out[m[2]] = renderedWidget{class: m[1], href: m[3], label: m[4]}
	}
	return out, body
}

func TestEngineStatus_SeededState(t *testing.T) {
	w := newEngineWorld(t)
	w.project("/work/cloche", true, 3, 2, 1, 2)
	w.project("/work/weave", false, 2, 0, 0, 1)
	w.disk = 40
	now := w.now
	w.finished("/work/cloche", domain.RunStateSucceeded, now.Add(-30*time.Minute), 1000, now.Add(-20*time.Minute))
	w.finished("/work/weave", domain.RunStateFailed, now.Add(-20*time.Minute), 500, now.Add(-90*time.Minute))
	w.finished("/work/cloche", domain.RunStateCancelled, now.Add(-10*time.Minute), 0, now)

	st := w.status("")
	assert.Equal(t, 3, st.Warnings, "sum of attention items over all projects")
	assert.Equal(t, 1, st.LoopsRunning)
	assert.Equal(t, 2, st.LoopsTotal)
	assert.Equal(t, 2, st.SlotsBusy)
	assert.Equal(t, 5, st.SlotsTotal)
	assert.Equal(t, 1, st.Queued)
	assert.Equal(t, 1, st.TodayPassed)
	assert.Equal(t, 1, st.TodayFailed, "a cancelled run is not a finished run")
	assert.Equal(t, []string{"cloche", "weave"}, st.Projects)
	assert.Equal(t, 1000, st.BurnNow, "only tokens from the last 60 minutes")
	assert.Len(t, st.BurnPerHour, burnBuckets)
	assert.Equal(t, 500, st.BurnPerHour[burnBuckets-2], "90 minutes ago is the previous bucket")
	assert.Equal(t, 90, st.DiskAlertAbove)
	assert.Equal(t, "/data", w.probe.dataDir)
}

func TestEngineStatus_ProjectPickerNarrows(t *testing.T) {
	w := newEngineWorld(t)
	w.project("/work/cloche", true, 3, 2, 1, 2)
	w.project("/work/weave", true, 2, 1, 0, 1)
	w.finished("/work/cloche", domain.RunStateSucceeded, w.now.Add(-time.Minute), 100, w.now.Add(-time.Minute))
	w.finished("/work/weave", domain.RunStateFailed, w.now.Add(-time.Minute), 7, w.now.Add(-time.Minute))

	st := w.status("weave")
	assert.Equal(t, 1, st.LoopsTotal)
	assert.Equal(t, 1, st.LoopsRunning)
	assert.Equal(t, 2, st.SlotsTotal)
	assert.Equal(t, 1, st.SlotsBusy)
	assert.Equal(t, 0, st.Queued)
	assert.Equal(t, 1, st.Warnings)
	assert.Equal(t, 0, st.TodayPassed)
	assert.Equal(t, 1, st.TodayFailed)
	assert.Equal(t, 7, st.BurnNow)
	assert.Equal(t, []string{"cloche", "weave"}, st.Projects, "the picker still lists every project")
}

func TestEngineStatus_EmptyState(t *testing.T) {
	w := newEngineWorld(t)
	ws, body := w.page("/")
	assert.Equal(t, "No engine warnings", ws["warnings"].label)
	assert.Equal(t, "0 of 0 loops running", ws["loops"].label)
	assert.Equal(t, "0 of 0 slots busy", ws["slots"].label)
	assert.Equal(t, "0 of 0 runs passed", ws["today"].label)
	assert.Equal(t, "Token burn 0 tokens an hour", ws["burn"].label)
	assert.NotContains(t, body, "%!")
	assert.NotContains(t, body, "NaN")
	assert.NotContains(t, body, "118.8k")
}

func TestEngineStatus_RenderedLabels(t *testing.T) {
	w := newEngineWorld(t)
	w.project("/work/cloche", true, 5, 5, 1, 1)
	w.project("/work/weave", true, 0, 0, 0, 0)
	w.disk = 91
	w.finished("/work/cloche", domain.RunStateSucceeded, w.now.Add(-time.Minute), 118800, w.now.Add(-time.Minute))
	ws, body := w.page("/")
	assert.Equal(t, "1 engine warning", ws["warnings"].label)
	assert.Equal(t, "2 of 2 loops running", ws["loops"].label)
	assert.Equal(t, "5 of 5 slots busy, 1 queued", ws["slots"].label)
	assert.Equal(t, "Token burn 118.8k tokens an hour", ws["burn"].label)
	assert.Equal(t, "1 of 1 runs passed", ws["today"].label)
	assert.Equal(t, "Disk 91% used, above the alert threshold", ws["disk"].label)
	assert.Equal(t, "/trends", ws["burn"].href)
	assert.Equal(t, "/trends", ws["today"].href)
	assert.Contains(t, body, ">118.8k/h<")
	assert.Contains(t, body, `aria-label="Daemon version `)
}

func TestEngineStatus_DiskWarnAboveThresholdOnly(t *testing.T) {
	for _, tc := range []struct {
		disk, alert int
		warn        bool
		label       string
	}{
		{91, 90, true, "Disk 91% used, above the alert threshold"},
		{90, 90, false, "Disk 90% used"},
		{60, 90, false, "Disk 60% used"},
		{75, 70, true, "Disk 75% used, above the alert threshold"},
		{91, 0, true, "Disk 91% used, above the alert threshold"}, // unset: default 90
	} {
		w := newEngineWorld(t)
		w.disk, w.alert = tc.disk, tc.alert
		ws, _ := w.page("/")
		assert.Equal(t, tc.warn, ws["disk"].warn(), "%+v", tc)
		assert.Equal(t, tc.label, ws["disk"].label)
		assert.False(t, ws["cpu"].warn())
		assert.False(t, ws["mem"].warn())
	}
}

func TestStatusPage_PickersFilterAndGroup(t *testing.T) {
	w := newEngineWorld(t)
	w.project("/work/cloche", true, 3, 2, 0, 0)
	w.project("/work/weave", true, 2, 0, 0, 0)
	w.status("")
	h := w.handler
	_ = h

	snap := StatusSnapshot{Slots: 5, ProjectSlots: map[string]int{"cloche": 3, "weave": 2},
		Running: []StatusRunningRun{
			{TaskTitle: "A", TaskID: "a-1", Project: "cloche", Workflow: "develop", Attempt: 1},
			{TaskTitle: "B", TaskID: "b-1", Project: "weave", Workflow: "vertical", Attempt: 1},
			{TaskTitle: "C", TaskID: "c-1", Project: "cloche", Workflow: "vertical", Attempt: 1},
		},
		Queued: []StatusQueuedRun{{TaskID: "q-w", Project: "weave"}, {TaskID: "q-c", Project: "cloche"}}}
	h2, err := NewHandler(w.store, w.store, WithStatusRuns(stubStatusRuns(snap)),
		WithOccupancyProvider(stubOccupancy{snaps: w.occ}), WithLoopStatusFunc(func(string) bool { return true }),
		WithHostProbe(w.probe))
	require.NoError(t, err)

	ws, body := statusStrip(t, h2, "/?project=weave&group=workflow")
	assert.Equal(t, "1 of 1 loops running", ws["loops"].label)
	assert.Equal(t, "0 of 2 slots busy", ws["slots"].label)
	assert.Contains(t, body, `<option value="weave" selected>`)
	assert.Contains(t, body, `<option value="workflow" selected>`)
	assert.Contains(t, body, "1 of 2 slots")
	assert.Contains(t, body, "b-1")
	assert.NotContains(t, body, "a-1")
	assert.Contains(t, body, "q-w")
	assert.NotContains(t, body, "q-c")

	// Grouped by project: a heading per project, sorted.
	_, body = statusStrip(t, h2, "/?group=project")
	ci, wi := strings.Index(body, `href="/cloche">cloche</a></span></div>`), strings.Index(body, `href="/weave">weave</a></span></div>`)
	require.True(t, ci >= 0 && wi > ci, "group headings in order")
	// Default: no group headings.
	_, body = statusStrip(t, h2, "/")
	assert.NotContains(t, body, "status-group")
	_, body = statusStrip(t, h2, "/trends")
	assert.NotContains(t, body, `name="group"`, "the Group-by picker is Status-only")
}

func TestParseHostFigures(t *testing.T) {
	idle, all, ok := parseCPULine("cpu  100 0 100 700 100 0 0 0 0 0")
	require.True(t, ok)
	assert.Equal(t, uint64(800), idle)
	assert.Equal(t, uint64(1000), all)
	_, _, ok = parseCPULine("intr 1 2 3")
	assert.False(t, ok)

	assert.Equal(t, 75, parseMemPercent("MemTotal: 1000 kB\nMemFree: 10 kB\nMemAvailable: 250 kB\n"))
	assert.Equal(t, 0, parseMemPercent("nothing"))
	assert.Equal(t, 0, parseMemPercent("MemTotal: 0 kB\n"))
	assert.GreaterOrEqual(t, diskPercent(t.TempDir()), 0)
}

func TestBuildStrip_UnknownDiskIsNotZeroPercent(t *testing.T) {
	v := buildStrip(EngineStatus{DiskPercent: DiskUnknown, DiskAlertAbove: 90})
	for _, w := range v.Widgets {
		if w.Key != "disk" {
			continue
		}
		assert.Equal(t, "Disk usage unknown", w.Label)
		assert.NotContains(t, w.Text, "0%")
		assert.False(t, w.Warn)
		return
	}
	t.Fatal("no disk widget")
}

// noonToday is the only wall-clock read in this file. It pins the fake clock to midday so "N minutes ago" fixtures never
// cross midnight and fall out of "today".
func noonToday() time.Time {
	n := time.Now()
	return time.Date(n.Year(), n.Month(), n.Day(), 12, 0, 0, 0, n.Location())
}

func TestBuildStrip_TodayBarsAreCappedToTheNewestRuns(t *testing.T) {
	today := make([]bool, 236)
	for i := range today {
		today[i] = i >= 100 // the oldest 100 failed, the newest 136 passed
	}
	v := buildStrip(EngineStatus{Today: today, TodayPassed: 136, TodayFailed: 100, DiskPercent: 10})
	for _, w := range v.Widgets {
		if w.Key != "today" {
			continue
		}
		require.Len(t, w.Bars, maxTodayBars)
		assert.True(t, w.Bars[len(w.Bars)-1].On, "newest run is the last bar")
		assert.Equal(t, "136/236", w.Text)
		assert.Equal(t, "136 of 236 runs passed", w.Label)
		for _, b := range w.Bars {
			assert.True(t, b.On, "the failed runs are the oldest and are dropped")
		}
		return
	}
	t.Fatal("no today widget")
}

func TestBuildStrip_FewRunsKeepOneBarEach(t *testing.T) {
	v := buildStrip(EngineStatus{Today: []bool{true, false, true}, TodayPassed: 2, TodayFailed: 1})
	for _, w := range v.Widgets {
		if w.Key == "today" {
			assert.Len(t, w.Bars, 3)
			return
		}
	}
	t.Fatal("no today widget")
}

func TestStatusPage_TodayStripDrawsCappedBarsWithFullTotals(t *testing.T) {
	w := newEngineWorld(t)
	w.project("/work/cloche", true, 3, 0, 0, 0)
	w.seedTodayRuns("/work/cloche", 236, 58)
	widgets, body := w.page("/")
	assert.Equal(t, "178 of 236 runs passed", widgets["today"].label)
	assert.Contains(t, body, ">178/236<")
	i := strings.Index(body, `data-widget="today"`)
	end := strings.Index(body[i:], "</a>")
	bars := regexp.MustCompile(`<i class="bar (on|fail)">`).FindAllStringSubmatch(body[i:i+end], -1)
	require.Len(t, bars, maxTodayBars)
	assert.Equal(t, "on", bars[len(bars)-1][1], "newest run passed")
}
