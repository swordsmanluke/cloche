package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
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
	assert.Contains(t, body, "<p class=\"kpi-value\">50%</p>")
	assert.Contains(t, body, "10m 00s")
	assert.Contains(t, body, `name="project" value="cloche"`)
	assert.Contains(t, body, `name="workflow" value="vertical"`)

	// Filtering by project keeps only that project's runs.
	body = getTrends(t, h, "/trends?project=weave&days=90")
	assert.Contains(t, body, "<p class=\"kpi-value\">100%</p>")
	assert.False(t, strings.Contains(body, "Sample data"))
}

func TestTrends_EmptyHistoryShowsSampleWithNextAction(t *testing.T) {
	h, _ := setupHandler(t)
	body := getTrends(t, h, "/trends")
	assert.Contains(t, body, ">Sample data</span>")
	assert.Contains(t, body, `href="/system">Review project loops to start some`)
}
