package web

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/promptrev"
)

var trendsNow = time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

func day(daysAgo int, hour int) time.Time {
	return startOfDay(trendsNow).AddDate(0, 0, -daysAgo).Add(time.Duration(hour) * time.Hour)
}

func tr(id, task string, daysAgo int, passed bool) trendRun {
	return trendRun{ID: id, Task: task, Attempt: id, Done: day(daysAgo, 10), Duration: time.Minute, Passed: passed}
}

func TestComputeTrends_NoData(t *testing.T) {
	d := computeTrends(trendsInput{Now: trendsNow, Days: 7})
	assert.Len(t, d.Days, 7)
	for _, p := range d.Days {
		assert.True(t, p.NoData)
	}
	assert.Zero(t, d.KPIs.PassRate)
	assert.Zero(t, d.KPIs.MedianDuration)
	assert.Empty(t, d.Changes)
}

func TestComputeTrends_ZeroPasses(t *testing.T) {
	d := computeTrends(trendsInput{Now: trendsNow, Days: 7, Runs: []trendRun{tr("a", "t1", 1, false), tr("b", "t2", 2, false)}})
	assert.Zero(t, d.KPIs.PassRate)
	assert.Zero(t, d.KPIs.AttemptsPerPassed)
	assert.Zero(t, d.KPIs.TokensPerPassed)
	assert.Equal(t, time.Minute, d.KPIs.MedianDuration)
}

func TestComputeTrends_HasPrev(t *testing.T) {
	cur := []trendRun{tr("a", "t1", 1, true), tr("b", "t2", 2, true)}
	d := computeTrends(trendsInput{Now: trendsNow, Days: 7, Runs: cur})
	assert.False(t, d.KPIs.HasPrev, "every run is in the current period")

	d = computeTrends(trendsInput{Now: trendsNow, Days: 7, Runs: append(cur, tr("c", "t3", 9, false))})
	assert.True(t, d.KPIs.HasPrev)
}

func TestComputeTrends_PeriodBoundaries(t *testing.T) {
	runs := []trendRun{
		tr("today", "t1", 0, true),   // in the period
		tr("first", "t2", 6, true),   // oldest day of a 7-day period
		tr("prev", "t3", 7, false),   // newest day of the previous period
		tr("oldest", "t4", 13, true), // oldest day of the previous period
		tr("old", "t5", 14, false),   // outside both
	}
	runs[0].Done = trendsNow.Add(time.Hour) // later today still counts
	d := computeTrends(trendsInput{Now: trendsNow, Days: 7, Runs: runs})
	assert.Equal(t, 1.0, d.KPIs.PassRate)
	assert.Equal(t, 0.5, d.KPIs.PassRatePrev)
	assert.False(t, d.Days[6].NoData)
	assert.False(t, d.Days[0].NoData)
	assert.Equal(t, day(6, 0), d.Days[0].Date)
}

func TestComputeTrends_AttemptsAndTokensPerPassedTask(t *testing.T) {
	a1, a2, b := tr("a1", "A", 3, false), tr("a2", "A", 2, true), tr("b1", "B", 2, true)
	a2.Tokens, b.Tokens = 100000, 50000
	d := computeTrends(trendsInput{Now: trendsNow, Days: 30, Runs: []trendRun{a1, a2, b}})
	assert.InDelta(t, 2.0/3, d.KPIs.PassRate, 1e-9)
	assert.Equal(t, 1.5, d.KPIs.AttemptsPerPassed) // A took 2 attempts, B 1
	assert.Equal(t, 75000, d.KPIs.TokensPerPassed)
}

func TestComputeTrends_ChangeBeforeAfter(t *testing.T) {
	var runs []trendRun
	// 7 days before the edit (10 days ago): 1 of 4 pass; after: 3 of 3.
	for i, p := range []bool{false, false, false, true} {
		runs = append(runs, tr("b"+string(rune('0'+i)), "tb"+string(rune('0'+i)), 12, p))
	}
	for i := 0; i < 3; i++ {
		runs = append(runs, tr("a"+string(rune('0'+i)), "ta"+string(rune('0'+i)), 8, true))
	}
	edits := []trendEdit{
		{File: "implement.md", OldRev: "aaa", NewRev: "bbb", At: day(10, 0)},
		{File: "old.md", At: day(40, 0)}, // outside the period
	}
	d := computeTrends(trendsInput{Now: trendsNow, Days: 30, Runs: runs, Edits: edits})
	require.Len(t, d.Changes, 1)
	c := d.Changes[0]
	assert.Equal(t, 0.25, c.PassBefore)
	assert.Equal(t, 1.0, c.PassAfter)
	assert.Equal(t, 4, c.TasksBefore)
	assert.Equal(t, 3, c.TasksAfter)
	assert.Equal(t, 1.0, c.AttemptsAfter)
	assert.Equal(t, VerdictBetter, c.Verdict)
}

func TestComputeTrends_ChangeWithoutRunsAfterIsNotBetter(t *testing.T) {
	runs := []trendRun{tr("a", "t", 12, false)}
	d := computeTrends(trendsInput{Now: trendsNow, Days: 30, Runs: runs, Edits: []trendEdit{{File: "x", At: day(5, 0)}}})
	require.Len(t, d.Changes, 1)
	assert.Equal(t, VerdictNoClearChange, d.Changes[0].Verdict)
	assert.Zero(t, d.Changes[0].TasksAfter)
}

func TestFileEdits_FirstCommitIsNotAnEdit(t *testing.T) {
	commits := []promptrev.Commit{
		{SHA: "ccccccc111", Date: "2026-12-01"}, {SHA: "bbbbbbb222", Date: "2026-11-20"}, {SHA: "aaaaaaa333", Date: "2026-11-01"},
	}
	e := fileEdits(commits, ".cloche/prompts/implement.md", time.UTC)
	require.Len(t, e, 2)
	assert.Equal(t, trendEdit{File: "implement.md", OldRev: "bbbbbbb", NewRev: "ccccccc", At: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, e[0])
	assert.Equal(t, "aaaaaaa", e[1].OldRev)
	assert.Empty(t, fileEdits(commits[:1], "a.md", time.UTC))
}

// ---- handler with stored history ----

func seedFinished(t *testing.T, store *sqlite.Store, id, wf, dir, task string, state domain.RunState, daysAgo int) {
	t.Helper()
	r := domain.NewRun(id, wf)
	r.ProjectDir, r.TaskID = dir, task
	r.State = state
	r.StartedAt = time.Now().AddDate(0, 0, -daysAgo).Add(-10 * time.Minute)
	r.CompletedAt = r.StartedAt.Add(10 * time.Minute)
	require.NoError(t, store.CreateRun(context.Background(), r))
}

func TestTrends_RealHistoryHidesSamplePill(t *testing.T) {
	h, store := setupHandler(t)
	seedFinished(t, store, "r1", "develop", "/work/cloche", "T-1", domain.RunStateSucceeded, 2)
	seedFinished(t, store, "r2", "develop", "/work/cloche", "T-2", domain.RunStateFailed, 3)
	seedFinished(t, store, "r3", "vertical", "/work/weave", "T-3", domain.RunStateSucceeded, 40)

	body := getTrends(t, h, "/trends")
	assert.NotContains(t, body, "Sample data")
	assert.NotContains(t, body, "examples")
	assert.Contains(t, body, `<span class="tcard-value kpi-value">50%</span>`)
	assert.Contains(t, body, "10m 00s")
	assert.Contains(t, body, `name="project" value="cloche"`)
	assert.Contains(t, body, `name="workflow" value="vertical"`)

	// Filtering by project keeps only that project's runs.
	body = getTrends(t, h, "/trends?project=weave&days=90")
	assert.Contains(t, body, `<span class="tcard-value kpi-value">100%</span>`)
	assert.False(t, strings.Contains(body, "Sample data"))
}

func TestTrends_EmptyHistoryShowsSampleWithNextAction(t *testing.T) {
	h, _ := setupHandler(t)
	body := getTrends(t, h, "/trends")
	assert.Contains(t, body, ">Sample data</span>")
	assert.Contains(t, body, `href="/system">Review project loops to start some`)
}

// ---- step performance and tokens by agent ----

func capture(step, result, agent string, took time.Duration, tokens int64) *domain.StepExecution {
	c := &domain.StepExecution{StepName: step, Result: result, StartedAt: trendsNow, CompletedAt: trendsNow.Add(took)}
	if tokens > 0 {
		c.Usage = &domain.TokenUsage{InputTokens: tokens, AgentName: agent}
	}
	return c
}

func TestTrendRunAddCaptures(t *testing.T) {
	captures := []*domain.StepExecution{
		{StepName: "implement", StartedAt: trendsNow}, // the start half is not an execution
		capture("implement", "success", "claude", time.Minute, 100),
		{StepName: "lint", Result: "success", CompletedAt: trendsNow}, // skipped: never started
		capture("test", "timeout", domain.UnattributedAgent, time.Second, 5),
		capture("review", "needs_work", "", time.Second, 2),
	}
	r := trendRun{Passed: true}
	r.addCaptures(captures)
	assert.Equal(t, []trendStepExec{
		{Name: "implement", Duration: time.Minute, Tokens: 100},
		{Name: "test", Duration: time.Second, Failed: true, Tokens: 5},
		{Name: "review", Duration: time.Second, Tokens: 2},
	}, r.Steps)
	assert.Equal(t, map[string]int64{"claude": 100, unknownAgent: 7}, r.AgentTokens)
	assert.EqualValues(t, 107, r.Tokens)

	failed := trendRun{}
	failed.addCaptures(captures)
	assert.Len(t, failed.Steps, 3)
	assert.Empty(t, failed.AgentTokens, "tokens per passed task leave failed runs out")
}

func TestComputeSteps(t *testing.T) {
	run := func(wf string, daysAgo int, steps ...trendStepExec) trendRun {
		return trendRun{Workflow: wf, Done: day(daysAgo, 10), Steps: steps}
	}
	got := computeSteps([]trendRun{
		run("release", 1, trendStepExec{Name: "publish", Duration: time.Second}),
		run("develop", 0, trendStepExec{Name: "test", Duration: 3 * time.Minute, Failed: true, Tokens: 10}),
		run("develop", 2, trendStepExec{Name: "implement", Duration: 4 * time.Minute},
			trendStepExec{Name: "test", Duration: time.Minute, Tokens: 20}),
		run("develop", 9, trendStepExec{Name: "implement", Duration: time.Minute},
			trendStepExec{Name: "test", Duration: 5 * time.Minute, Failed: true, Tokens: 99},
			trendStepExec{Name: "gone", Duration: time.Minute}),
	}, trendsNow, 7)

	require.Len(t, got, 3, "a step that only ran in the period before is not listed")
	assert.Equal(t, []string{"implement", "test", "publish"}, []string{got[0].Name, got[1].Name, got[2].Name})
	test := got[1]
	assert.Equal(t, 2*time.Minute, test.Median)
	assert.Equal(t, 5*time.Minute, test.MedianPrev)
	assert.Equal(t, 0.5, test.FailureRate)
	assert.Equal(t, 30, test.Tokens)
	require.Len(t, test.Trend, 7)
	assert.Equal(t, TrendsPoint{Value: 180}, test.Trend[6])
	assert.Equal(t, TrendsPoint{Value: 60}, test.Trend[4])
	assert.True(t, test.Trend[0].NoData)
}

func TestLiveTrends_ByStep(t *testing.T) {
	run := func(project string, daysAgo int, steps ...trendStepExec) trendRun {
		return trendRun{Project: project, Workflow: "develop", Done: day(daysAgo, 10), Steps: steps}
	}
	exec := func(name string) trendStepExec { return trendStepExec{Name: name, Duration: time.Minute} }
	got := computeSteps([]trendRun{
		// fix runs twice in the first run and three times in the second: 3 repeats.
		run("cloche", 1, exec("implement"), exec("test"), exec("fix"), exec("test"), exec("fix")),
		run("cloche", 2, exec("implement"), exec("test"), exec("fix"), exec("fix"), exec("fix")),
		run("weave", 3, exec("implement")),
		run("cloche", 9, exec("implement"), exec("implement")), // the period before: not counted
	}, trendsNow, 7)

	by := map[string]TrendsStep{}
	for _, s := range got {
		by[s.Project+"/"+s.Name] = s
	}
	require.Len(t, by, 4)
	assert.Equal(t, 2, by["cloche/implement"].Attempts)
	assert.Equal(t, 0, by["cloche/implement"].Retries)
	assert.Equal(t, 5, by["cloche/fix"].Attempts, "every execution in the period")
	assert.Equal(t, 3, by["cloche/fix"].Retries, "executions after the first of a run")
	assert.Equal(t, 1, by["cloche/test"].Retries)
	assert.Equal(t, 1, by["weave/implement"].Attempts, "the same workflow name in another project is its own row")
}

func TestLiveTrends_ByWorkflow(t *testing.T) {
	run := func(project, wf, id, task string, daysAgo int, passed bool, dur time.Duration, tokens int64) trendRun {
		return trendRun{Project: project, Workflow: wf, ID: id, Task: task, Attempt: id, Done: day(daysAgo, 10),
			Duration: dur, Passed: passed, Tokens: tokens}
	}
	min := time.Minute
	got := computeWorkflows([]trendRun{
		run("cloche", "develop", "a1", "T1", 1, false, 10*min, 0),
		run("cloche", "develop", "a2", "T1", 1, true, 20*min, 3000), // T1 passed on its second attempt
		run("cloche", "develop", "b1", "T2", 2, true, 30*min, 1000),
		run("cloche", "develop", "p1", "T0", 9, true, 5*min, 500), // the period before
		run("cloche", "develop", "p2", "T0b", 9, false, 7*min, 0),
		run("weave", "develop", "w1", "W1", 3, true, min, 10),
		run("cloche", "document", "d1", "D1", 4, false, 3*min, 0),
	}, trendsNow, 7)

	require.Len(t, got, 3)
	dev := got[0]
	assert.Equal(t, []string{"cloche/develop", "cloche/document", "weave/develop"},
		[]string{got[0].Project + "/" + got[0].Name, got[1].Project + "/" + got[1].Name, got[2].Project + "/" + got[2].Name})
	assert.Equal(t, 3, dev.Runs)
	assert.Equal(t, 2, dev.Tasks)
	assert.InDelta(t, 2.0/3, dev.PassRate, 1e-9)
	assert.InDelta(t, 0.5, dev.PassRatePrev, 1e-9)
	assert.Equal(t, 20*min, dev.Median)
	assert.Equal(t, 6*min, dev.MedianPrev)
	assert.InDelta(t, 1.5, dev.AttemptsPerPassed, 1e-9)
	assert.Equal(t, 2000, dev.TokensPerPassed)
	assert.Equal(t, 500, dev.TokensPerPassedPrev)
	assert.Equal(t, 0.0, got[1].PassRate)
	assert.Zero(t, got[1].AttemptsPerPassed, "nothing passed")
}

func TestComputeAgents_PerPassedTaskThatUsedTheAgent(t *testing.T) {
	run := func(task string, daysAgo int, tokens map[string]int64) trendRun {
		return trendRun{Task: task, Done: day(daysAgo, 10), AgentTokens: tokens}
	}
	got := computeAgents([]trendRun{
		run("a", 1, map[string]int64{"claude": 30}),
		run("a", 1, map[string]int64{"claude": 10}), // same task: counted once
		run("b", 1, map[string]int64{"claude": 20, "codex": 8}),
		run("c", 8, map[string]int64{"gemini": 5}), // before the period
	}, trendsNow, 7)

	require.Len(t, got, 2)
	assert.Equal(t, "claude", got[0].Name)
	assert.Equal(t, TrendsPoint{Value: 30}, got[0].Tokens[5])
	assert.Equal(t, TrendsPoint{Value: 8}, got[1].Tokens[5])
	assert.True(t, got[0].Tokens[6].NoData)
}

// ---- engine capacity and host ----

// fakeHistoryStore is a ports.HistoryStore holding fixed samples.
type fakeHistoryStore struct {
	samples []domain.HistorySample
	err     error
}

func (f fakeHistoryStore) Samples(_ context.Context, from, to time.Time) ([]domain.HistorySample, error) {
	var out []domain.HistorySample
	for _, s := range f.samples {
		if !s.At.Before(from) && s.At.Before(to) {
			out = append(out, s)
		}
	}
	return out, f.err
}

func (fakeHistoryStore) CollectingSince(context.Context) (time.Time, error) { return time.Time{}, nil }

func historySamples() []domain.HistorySample {
	return []domain.HistorySample{
		{At: day(2, 9), Host: domain.HostSample{DiskPercent: 60, CPUPercent: 90, MemoryPercent: 40, Load: 1},
			Projects: []domain.ProjectSample{
				{ProjectDir: "/a", SlotsBusy: 2, SlotLimit: 2, Queued: 3, Waits: []time.Duration{time.Minute, 5 * time.Minute}},
				{ProjectDir: "/b", SlotsBusy: 1, SlotLimit: 3},
			}},
		{At: day(0, 9), Host: domain.HostSample{DiskPercent: 70, CPUPercent: 10, MemoryPercent: 50, Load: 4},
			Projects: []domain.ProjectSample{
				{ProjectDir: "/a", SlotsBusy: 0, SlotLimit: 2, Queued: 1, Waits: []time.Duration{3 * time.Minute}},
				{ProjectDir: "/b", SlotsBusy: 3, SlotLimit: 3},
			}},
	}
}

func TestComputeCapacity(t *testing.T) {
	all := computeCapacity(historySamples(), "", trendsNow, 7)
	require.NotNil(t, all)
	assert.Equal(t, 5, all.SlotLimit, "all projects add their limits")
	assert.Equal(t, 3.0, all.SlotsAverage)
	assert.Zero(t, all.SlotsAtLimit)
	assert.Equal(t, 3, all.QueuePeak)
	assert.Equal(t, 2.0, all.QueueAverage)
	assert.Equal(t, 3*time.Minute, all.WaitMedian)
	assert.Equal(t, 5*time.Minute, all.WaitLongest)
	assert.Equal(t, TrendsPoint{Value: 3}, all.SlotsBusy[4])
	assert.True(t, all.SlotsBusy[5].NoData)

	a := computeCapacity(historySamples(), "/a", trendsNow, 7)
	require.NotNil(t, a)
	assert.Equal(t, 2, a.SlotLimit)
	assert.Equal(t, 1.0, a.SlotsAverage)
	assert.Equal(t, 0.5, a.SlotsAtLimit)

	assert.Nil(t, computeCapacity(historySamples(), "/other", trendsNow, 7))
	assert.Nil(t, computeCapacity(nil, "", trendsNow, 7))
}

func TestComputeHost(t *testing.T) {
	h := computeHost(historySamples(), defaultHostThresholds(80, 8), trendsNow, 7)
	require.NotNil(t, h)
	assert.Equal(t, 70, h.DiskNow)
	assert.Equal(t, 50, h.MemoryNow)
	assert.Equal(t, 50, h.CPUAverage)
	assert.Equal(t, 90, h.CPUPeak)
	assert.Equal(t, 2.5, h.LoadAverage)
	assert.Equal(t, 4.0, h.LoadMax)
	assert.Equal(t, 80, h.DiskAlert)
	assert.Equal(t, 8.0, h.LoadAlert)
	assert.Nil(t, computeHost(nil, hostThresholds{}, trendsNow, 7))
}

func TestTrends_HistorySectionsWithRealRuns(t *testing.T) {
	now := time.Now()
	samples := []domain.HistorySample{{At: now, Host: domain.HostSample{DiskPercent: 42},
		Projects: []domain.ProjectSample{{ProjectDir: "/work/cloche", SlotsBusy: 1, SlotLimit: 4}}}}
	page := func(history fakeHistoryStore) string {
		h, store := setupHandler(t)
		if history.samples != nil {
			WithHistoryStore(history)(h)
		}
		seedFinished(t, store, "r1", "develop", "/work/cloche", "T-1", domain.RunStateSucceeded, 1)
		return getTrends(t, h, "/trends?workflow=develop")
	}

	body := page(fakeHistoryStore{samples: samples})
	assert.Contains(t, body, "1.0 of 4 slots")
	assert.Contains(t, body, "at the limit 0% of the time")
	assert.Contains(t, body, `<span class="tcard-value kpi-value">42%</span>`)

	// The default store has no samples; a failing one is an error, not "empty".
	body = page(fakeHistoryStore{})
	assert.Contains(t, body, "History is still being collected")
	body = page(fakeHistoryStore{samples: samples, err: errors.New("boom")})
	assert.Contains(t, body, "Could not load")
}

func TestThresholdsFromConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	// load_alert as an integer must not stop the daemon config from loading.
	require.NoError(t, os.WriteFile(path, []byte("[daemon]\nslots_alert = 4\nqueue_alert = 6\nload_alert = 12\nwait_alert = \"soon\"\n"), 0o644))
	cfg, err := config.LoadGlobalFrom(path)
	require.NoError(t, err)
	limits := ThresholdsFromConfig(cfg.Daemon)

	assert.Equal(t, hostThresholds{Disk: 90, CPU: 90, Memory: 90, Load: 12}, limits.host(0, 8))
	c := &TrendsCapacity{SlotLimit: 5}
	limits.capacity(c)
	assert.Equal(t, defaultWaitAlert, c.WaitAlert)
	assert.Equal(t, 4, c.SlotsAlert)
	assert.Equal(t, 6, c.QueueAlert)

	TrendsThresholds{}.capacity(c)
	assert.Zero(t, c.SlotsAlert, "no threshold set: the cards use the slot limit")
}

// One project's emergency slot does not make up for another's free one.
func TestComputeCapacity_AllProjectsAtLimitOnlyWhenEachIs(t *testing.T) {
	c := computeCapacity([]domain.HistorySample{{At: day(0, 9), Projects: []domain.ProjectSample{
		{ProjectDir: "/a", SlotsBusy: 3, SlotLimit: 2},
		{ProjectDir: "/b", SlotsBusy: 0, SlotLimit: 1},
	}}}, "", trendsNow, 7)
	require.NotNil(t, c)
	assert.Zero(t, c.SlotsAtLimit)
}

func TestComputeTrends_DailySeries(t *testing.T) {
	run := func(id, task string, daysAgo int, passed bool, dur time.Duration, tokens int64) trendRun {
		r := tr(id, task, daysAgo, passed)
		r.Duration, r.Tokens = dur, tokens
		return r
	}
	runs := []trendRun{
		// Two days ago: task A fails once, then passes on a second attempt.
		run("a1", "A", 2, false, 4*time.Minute, 0),
		run("a2", "A", 2, true, 6*time.Minute, 3000),
		// Today: task B passes at once, task C fails.
		run("b1", "B", 0, true, 10*time.Minute, 5000),
		run("c1", "C", 0, false, 20*time.Minute, 0),
		// Yesterday: nothing passed.
		run("d1", "D", 1, false, 2*time.Minute, 0),
		// The period before: not in the series.
		run("old", "E", 8, true, time.Hour, 99000),
	}
	d := computeTrends(trendsInput{Now: trendsNow, Days: 7, Runs: runs})

	require.Len(t, d.DurationSeries, len(d.Days))
	require.Len(t, d.AttemptsSeries, len(d.Days))
	require.Len(t, d.TokensSeries, len(d.Days))

	// Index 6 is today, 5 yesterday, 4 two days ago.
	assert.Equal(t, TrendsPoint{Value: (4*time.Minute + 6*time.Minute).Seconds() / 2}, d.DurationSeries[4])
	assert.Equal(t, TrendsPoint{Value: (10*time.Minute + 20*time.Minute).Seconds() / 2}, d.DurationSeries[6])
	assert.Equal(t, TrendsPoint{Value: 2}, d.AttemptsSeries[4])
	assert.Equal(t, TrendsPoint{Value: 1}, d.AttemptsSeries[6])
	assert.Equal(t, TrendsPoint{Value: 3000}, d.TokensSeries[4])
	assert.Equal(t, TrendsPoint{Value: 5000}, d.TokensSeries[6])

	// A day with runs but no passed task has a duration and no attempts or tokens.
	assert.Equal(t, TrendsPoint{Value: 120}, d.DurationSeries[5])
	assert.True(t, d.AttemptsSeries[5].NoData)
	assert.True(t, d.TokensSeries[5].NoData)
	// A day with no run at all has no data in any series.
	for _, s := range [][]TrendsPoint{d.DurationSeries, d.AttemptsSeries, d.TokensSeries} {
		assert.True(t, s[0].NoData)
	}
}

func TestComputeWorkflows_HasPrev(t *testing.T) {
	run := func(wf, id string, daysAgo int) trendRun {
		return trendRun{Project: "cloche", Workflow: wf, ID: id, Task: id, Attempt: id,
			Done: day(daysAgo, 10), Passed: true}
	}
	got := computeWorkflows([]trendRun{
		run("fresh", "f1", 1),
		run("fresh", "f2", 2),
		run("steady", "s1", 1),
		run("steady", "s0", 9), // the period before
	}, trendsNow, 7)
	require.Len(t, got, 2)
	byName := map[string]TrendsWorkflow{}
	for _, w := range got {
		byName[w.Name] = w
	}
	assert.False(t, byName["fresh"].HasPrev, "all runs in the current period")
	assert.True(t, byName["steady"].HasPrev)
}

func TestFileEdits_CarryCommitTitle(t *testing.T) {
	commits := []promptrev.Commit{{SHA: "bbbbbbbbbb", Date: "2026-12-01", Message: "Tighten prompt"}, {SHA: "aaaaaaaaaa", Date: "2026-11-01", Message: "First"}}
	e := fileEdits(commits, "x/implement.md", time.UTC)
	require.Len(t, e, 1)
	assert.Equal(t, "Tighten prompt", e[0].Title)
}
