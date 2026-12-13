package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// detailHandler is a handler whose clock is detailNow and whose history is samples.
func detailHandler(t *testing.T, samples []domain.HistorySample, opts ...HandlerOption) *Handler {
	t.Helper()
	h, _ := setupHandler(t)
	WithTrendsClock(func() time.Time { return detailNow })(h)
	WithHistoryStore(fakeHistoryStore{samples: samples})(h)
	for _, o := range opts {
		o(h)
	}
	return h
}

func detailGet(t *testing.T, h *Handler, target string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	return w.Code, htmlUnescape(w.Body.String())
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&#34;", `"`, "&amp;", "&", "&#39;", "'").Replace(s)
}

// capacitySamples are two projects over three days; /a holds slots busy and has
// runs parked at a poll step on top of them.
func capacitySamples() []domain.HistorySample {
	mk := func(daysAgo, hour, busyA, pollsA, busyB, pollsB int, waits ...time.Duration) domain.HistorySample {
		return engineSample(daysAgoAt(daysAgo, hour),
			domain.ProjectSample{ProjectDir: "/work/alpha", SlotsBusy: busyA, SlotLimit: 3, Queued: 2, PollWaiting: pollsA, Waits: waits},
			domain.ProjectSample{ProjectDir: "/work/beta", SlotsBusy: busyB, SlotLimit: 2, PollWaiting: pollsB})
	}
	return []domain.HistorySample{
		mk(12, 9, 1, 1, 0, 0), // the period before (30 days: not this one for 7)
		mk(2, 9, 3, 1, 1, 0, 2*time.Minute),
		mk(1, 9, 3, 2, 2, 1),
		mk(0, 9, 2, 4, 1, 0, 6*time.Minute),
	}
}

func section(t *testing.T, body, key string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<section[^>]*data-panel="` + key + `".*?</section>`).FindString(body)
	require.NotEmpty(t, m, "panel %s in %s", key, body)
	return m
}

func attr(tag, name string) string {
	m := regexp.MustCompile(name + `="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return m[1]
}

func TestTrendsCapacityDetail_MainChartDrawsSlotsAndPollLineApart(t *testing.T) {
	code, body := detailGet(t, detailHandler(t, capacitySamples()), "/trends/capacity?days=7")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "<h1>Engine capacity</h1>")
	assert.Contains(t, body, `<nav class="crumb" aria-label="Breadcrumb"><a class="lnk" href="/trends?days=7">Trends</a> / Engine capacity</nav>`)

	main := section(t, body, "slots-polls")
	svg := regexp.MustCompile(`<svg class="trends-svg[^>]*>`).FindString(main)
	assert.Equal(t, "img", attr(svg, "role"))
	label := attr(svg, "aria-label")
	assert.Contains(t, label, "Slots busy averaged")
	assert.Contains(t, label, "Runs waiting at a poll step, the dashed line, averaged 2.7, peak 4")

	slots := regexp.MustCompile(`<polyline class="line line-a"[^>]*>`).FindString(main)
	polls := regexp.MustCompile(`<polyline class="line line-b"[^>]*>`).FindString(main)
	limit := regexp.MustCompile(`<line class="threshold"[^>]*>`).FindString(main)
	require.NotEmpty(t, slots)
	require.NotEmpty(t, polls)
	require.NotEmpty(t, limit)
	assert.Empty(t, attr(slots, "stroke-dasharray"), "slots busy is solid")
	assert.NotEmpty(t, attr(polls, "stroke-dasharray"), "poll waiting is dashed")
	assert.NotEqual(t, attr(polls, "stroke-dasharray"), attr(limit, "stroke-dasharray"), "dashed and dotted differ")
	assert.Contains(t, main, `data-series="Waiting at a poll step"`)

	assert.Contains(t, main, `data-legend="Slots busy"`)
	assert.Contains(t, main, `data-legend="Waiting at a poll step (dashed)"`)
	assert.Contains(t, main, `data-legend="Slot limit 5 (dotted)"`)
}

func TestTrendsCapacityDetail_NoteStatesPollAverageAndPeakAndChange(t *testing.T) {
	_, body := detailGet(t, detailHandler(t, capacitySamples()), "/trends/capacity?days=7")
	note := regexp.MustCompile(`data-note="slots-polls">([^<]*)<`).FindStringSubmatch(body)
	require.Len(t, note, 2)
	assert.Contains(t, note[1], "average 2.7, peak 4")
	// 8 to 14 days ago had one sample with 1 run waiting.
	assert.Contains(t, note[1], "up from 1.0 in the 7 days before")
	assert.Contains(t, note[1], "holds no slot", "how the line relates to slots busy")
	assert.Contains(t, note[1], "not counted in slots busy")
}

func TestTrendsCapacityDetail_NoEarlierPeriodToCompare(t *testing.T) {
	_, body := detailGet(t, detailHandler(t, capacitySamples()[1:]), "/trends/capacity?days=7")
	assert.Contains(t, body, "no earlier value to compare")
}

func TestTrendsCapacityDetail_QueueAndWaitPanels(t *testing.T) {
	h := detailHandler(t, capacitySamples(), WithTrendsThresholds(TrendsThresholds{Wait: 10 * time.Minute}))
	_, body := detailGet(t, h, "/trends/capacity?days=7")
	queue := section(t, body, "queue")
	assert.Contains(t, queue, "Queue depth")
	assert.Contains(t, queue, `role="img"`)
	wait := section(t, body, "wait")
	assert.Contains(t, wait, "Wait for a slot")
	assert.Contains(t, wait, `<line class="threshold"`)
	assert.Contains(t, wait, `data-legend="Alert at 10m (dotted)"`)
	assert.Contains(t, wait, "alert at 10m", "the label")

	_, body = detailGet(t, detailHandler(t, capacitySamples()), "/trends/capacity?days=7")
	assert.Contains(t, section(t, body, "wait"), `data-legend="Alert at 5m (dotted)"`, "the default")
}

func TestTrendsCapacityDetail_ByProjectTableAndProjectPicker(t *testing.T) {
	h := detailHandler(t, capacitySamples())
	_, body := detailGet(t, h, "/trends/capacity?days=7")
	table := section(t, body, "by-project")
	assert.Contains(t, table, "Waiting at poll (avg / peak)")
	rows := regexp.MustCompile(`(?s)<tr data-project="([^"]+)">(.*?)</tr>`).FindAllStringSubmatch(table, -1)
	require.Len(t, rows, 2)
	assert.Equal(t, "alpha", rows[0][1])
	assert.Contains(t, rows[0][2], "2.7 of 3") // (3+3+2)/3
	assert.Contains(t, rows[0][2], "2.3 / 4")  // (1+2+4)/3
	assert.Contains(t, rows[0][2], "4m")       // median of 2m and 6m
	assert.Equal(t, "beta", rows[1][1])
	assert.Contains(t, rows[1][2], "0.3 / 1")

	assert.Contains(t, body, `name="project" value="alpha" aria-pressed="false">alpha`)
	_, body = detailGet(t, h, "/trends/capacity?days=7&project=beta")
	assert.Contains(t, body, `name="project" value="beta" aria-pressed="true">beta`)
	table = section(t, body, "by-project")
	assert.NotContains(t, table, `data-project="alpha"`)
	assert.Contains(t, table, `data-project="beta"`)
	// The Period form carries the project on.
	assert.Contains(t, body, `<input type="hidden" name="project" value="beta">`)
	assert.Contains(t, body, `action="/trends/capacity"`)

	_, body = detailGet(t, h, "/trends/capacity?days=7&project=nope")
	assert.Contains(t, body, `aria-pressed="true">All projects`)
}

func TestTrendsCapacityDetail_States(t *testing.T) {
	t.Run("empty names when collecting started", func(t *testing.T) {
		h := detailHandler(t, nil)
		_, body := detailGet(t, h, "/trends/capacity")
		assert.Contains(t, body, `data-state="empty"`)
		assert.Contains(t, body, "History is still being collected")
		assert.NotContains(t, body, `data-panel="slots-polls"`)
	})
	t.Run("error offers to try again", func(t *testing.T) {
		h := detailHandler(t, nil, WithHistoryStore(failingHistory{fakeHistoryStore{err: errors.New("boom")}}))
		code, body := detailGet(t, h, "/trends/capacity?days=90")
		assert.Equal(t, http.StatusOK, code)
		assert.Contains(t, body, `data-state="error"`)
		assert.Contains(t, body, "Could not load this measure")
		assert.Contains(t, body, `href="/trends/capacity?days=90">Try again</a>`)
	})
}

func TestTrendsDetail_UnknownMeasures(t *testing.T) {
	h := detailHandler(t, capacitySamples())
	for _, slug := range []string{"bogus", "pass-rate", "duration", "attempts", "tokens"} {
		code, body := detailGet(t, h, "/trends/"+slug)
		assert.Equal(t, http.StatusNotFound, code, slug)
		assert.Contains(t, body, "No such measure", slug)
		assert.Contains(t, body, `href="/trends">Back to Trends</a>`, slug)
	}
}

func TestTrendsDetail_OverviewCardsLinkToBuiltPages(t *testing.T) {
	h := detailHandler(t, capacitySamples())
	for _, m := range []Measure{MeasureCapacity, MeasureDisk, MeasureCPU, MeasureMemory, MeasureLoad} {
		link := cardHref(TrendsQuery{Days: 7}, m)
		code, _ := detailGet(t, h, link)
		assert.Equal(t, http.StatusOK, code, link)
	}
}

// The overview is the grid of cards only: the old Engine capacity and Host
// sections (their charts and tables) live on the detail pages now.
func TestTrendsOverview_HasNoOldCapacityOrHostSections(t *testing.T) {
	body := cardsPage(t, cardsTrends(), "/trends")
	assert.Equal(t, 3, strings.Count(body, `data-group="`), "the Work, Engine and Host card groups")
	for _, gone := range []string{`data-panel=`, `data-section=`, "<table", "chart-legend", "Waiting at poll", "Queue depth", "Wait for a slot"} {
		assert.NotContains(t, body, gone)
	}
	assert.Equal(t, 9, strings.Count(body, `<article class="tcard"`))
}
