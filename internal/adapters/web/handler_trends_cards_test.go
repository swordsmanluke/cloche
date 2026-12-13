package web

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// cardsTrends is a full set of data: every card has a reading.
func cardsTrends() TrendsData {
	start := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	series := func(from, to float64) []TrendsPoint {
		out := make([]TrendsPoint, 30)
		for i := range out {
			out[i] = TrendsPoint{Value: from + (to-from)*float64(i)/29}
		}
		return out
	}
	d := TrendsData{
		Projects: []string{"cloche"}, Workflows: []string{"develop"},
		KPIs: TrendsKPIs{PassRate: 0.78, PassRatePrev: 0.71, HasPrev: true, AttemptsPerPassed: 1.6, AttemptsPerPassedPrev: 1.9,
			MedianDuration: 11*time.Minute + 20*time.Second, MedianDurationPrev: 10*time.Minute + 5*time.Second,
			TokensPerPassed: 84000, TokensPerPassedPrev: 97000},
		DurationSeries: series(600, 680), AttemptsSeries: series(1.9, 1.6), TokensSeries: series(97000, 84000),
		Capacity: &TrendsCapacity{SlotLimit: 5, SlotsBusy: series(3.6, 4.4), SlotsAverage: 4.2, SlotsAtLimit: 0.61},
		Host: &TrendsHost{Disk: series(78, 91), DiskNow: 91, CPU: series(30, 37), CPUAverage: 34, CPUPeak: 96,
			Memory: series(57, 61), MemoryNow: 61, Load: series(2.1, 2.6), LoadAverage: 2.4, LoadMax: 7.8,
			DiskAlert: 90, CPUAlert: 90, MemoryAlert: 90, LoadAlert: 8},
		// Sections that are no longer on the overview.
		Changes: []TrendsChange{{File: "implement.md", OldRev: "aaa", NewRev: "bbb", At: start.AddDate(0, 0, 10), Verdict: VerdictBetter}},
		Steps:   []TrendsStep{{Workflow: "develop", Name: "implement-step", Median: time.Minute}},
		Agents:  []TrendsAgent{{Name: "claude", Tokens: series(1000, 2000)}},
	}
	for i := 0; i < 30; i++ {
		d.Days = append(d.Days, TrendsDay{Date: start.AddDate(0, 0, i), PassRate: 0.5 + float64(i%5)/10})
	}
	return d
}

func cardsPage(t *testing.T, d TrendsData, target string) string {
	t.Helper()
	h, _ := setupHandler(t)
	WithTrendsProvider(fakeTrends{d})(h)
	return getTrends(t, h, target)
}

var cardRe = regexp.MustCompile(`(?s)<article class="tcard" data-measure="([^"]+)".*?</article>`)

func TestTrendsOverview_NineCards(t *testing.T) {
	body := cardsPage(t, cardsTrends(), "/trends")

	cards := cardRe.FindAllString(body, -1)
	require.Len(t, cards, 9)
	for _, c := range cards {
		assert.Contains(t, c, `class="tcard-label"`)
		assert.Contains(t, c, `class="tcard-value kpi-value"`)
		assert.Contains(t, c, `class="tcard-compare`)
		assert.Contains(t, c, `<svg class="tcard-chart"`)
	}

	// Headings in order, with 4, 1 and 4 cards.
	groups := regexp.MustCompile(`(?s)data-group="(\w+)"(.*?)</section>`).FindAllStringSubmatch(body, -1)
	require.Len(t, groups, 3)
	for i, want := range []struct {
		heading string
		n       int
	}{{"Work", 4}, {"Engine", 1}, {"Host", 4}} {
		assert.Equal(t, want.heading, groups[i][1])
		assert.Len(t, cardRe.FindAllString(groups[i][2], -1), want.n, want.heading)
	}
	assert.Equal(t, 1, strings.Count(body, ">Work</h2>"))
}

func TestTrendsOverview_CardValuesAndComparisons(t *testing.T) {
	q := TrendsQuery{Days: 30}
	want := map[Measure][3]string{ // label, value, comparison
		MeasurePassRate: {"Pass rate", "78%", "up from 71% in the 30 days before"},
		MeasureDuration: {"Median task duration", "11m 20s", "up from 10m 05s"},
		MeasureAttempts: {"Attempts per passed task", "1.6", "down from 1.9"},
		MeasureTokens:   {"Tokens per passed task", "84k", "down from 97k"},
		MeasureCapacity: {"Engine capacity", "4.2 of 5 slots", "at the limit 61% of the time"},
		MeasureDisk:     {"Disk used", "91%", "above the 90% alert"},
		MeasureCPU:      {"CPU", "34%", "daily average, peak 96%"},
		MeasureMemory:   {"Memory used", "61%", "below the 90% alert"},
		MeasureLoad:     {"Load average", "2.4", "daily average, peak 7.8"},
	}
	n := 0
	for _, g := range buildTrendsCards(q, cardsTrends()) {
		for _, c := range g.Cards {
			n++
			w, ok := want[c.Measure]
			require.True(t, ok, c.Measure)
			assert.Equal(t, w, [3]string{c.Label, c.Value, c.Compare}, string(c.Measure))
			assert.Equal(t, CardOK, c.State)
			assert.NotEmpty(t, c.Chart.Points, "%s has a line", c.Measure)
		}
	}
	assert.Equal(t, len(want), n)
}

func TestTrendsOverview_CardLinks(t *testing.T) {
	body := cardsPage(t, cardsTrends(), "/trends?project=cloche&workflow=develop&days=7")
	var slugs []string
	for _, c := range cardRe.FindAllStringSubmatch(body, -1) {
		hrefs := regexp.MustCompile(`<a class="tcard-link" href="([^"]+)"`).FindAllStringSubmatch(c[0], -1)
		require.Len(t, hrefs, 1, "each card is one link: %s", c[1])
		u, err := url.Parse(hrefs[0][1])
		require.NoError(t, err)
		assert.Equal(t, "/trends/"+c[1], u.Path)
		slugs = append(slugs, c[1])
		if Measure(c[1]).isHost() {
			assert.Equal(t, url.Values{"days": {"7"}}, u.Query(), "host cards carry only the period")
		} else {
			assert.Equal(t, url.Values{"project": {"cloche"}, "workflow": {"develop"}, "days": {"7"}}, u.Query(), c[1])
		}
	}
	assert.Equal(t, []string{"pass-rate", "duration", "attempts", "tokens", "capacity", "disk", "cpu", "memory", "load"}, slugs)
}

func TestTrendsOverview_AriaLabels(t *testing.T) {
	body := cardsPage(t, cardsTrends(), "/trends")
	for _, c := range cardRe.FindAllString(body, -1) {
		label := regexp.MustCompile(`class="tcard-label">([^<]+)<`).FindStringSubmatch(c)[1]
		assert.Contains(t, c, `aria-label="See breakdown of `+label+`"`)
		svg := regexp.MustCompile(`<svg class="tcard-chart"[^>]*>`).FindString(c)
		assert.Contains(t, svg, `role="img"`)
		assert.Contains(t, svg, `aria-label="`)
	}
	for _, want := range []string{
		`aria-label="Disk 91% used, above the alert threshold"`,
		`aria-label="Pass rate 78%, up from 71% in the 30 days before"`,
		`aria-label="CPU 34% daily average, peak 96%"`,
		`aria-label="Engine capacity 4.2 of 5 slots busy, at the limit 61% of the time"`,
	} {
		assert.Contains(t, body, want)
	}
}

func TestTrendsOverview_ThresholdsComeFromData(t *testing.T) {
	d := cardsTrends()
	d.Host.DiskNow, d.Host.DiskAlert = 82, 80
	body := cardsPage(t, d, "/trends")
	assert.Contains(t, body, "above the 80% alert")
}

func TestTrendsOverview_LoadingSkeleton(t *testing.T) {
	h, _ := setupHandler(t)
	var b bytes.Buffer
	require.NoError(t, h.pages["trends"].ExecuteTemplate(&b, "trends-card-skeleton", nil))
	s := b.String()
	assert.Contains(t, s, `aria-busy="true"`)
	assert.Equal(t, 3, strings.Count(s, "skel-line"), "three lines")
	assert.Equal(t, 1, strings.Count(s, "skel-chart"), "a grey chart")
	assert.NotRegexp(t, `>[^<\s]`, s, "no text at all, so no value")
}

func TestTrendsOverview_Empty(t *testing.T) {
	d := TrendsData{Projects: []string{"p"}, CollectingSince: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	for i := 0; i < 30; i++ {
		d.Days = append(d.Days, TrendsDay{Date: time.Date(2026, 11, 10+i, 0, 0, 0, 0, time.UTC), NoData: true})
	}
	body := cardsPage(t, d, "/trends")
	cards := cardRe.FindAllString(body, -1)
	require.Len(t, cards, 9)
	for _, c := range cards[:4] {
		assert.Contains(t, c, "No finished runs in this period")
		assert.Contains(t, c, `>Show 90 days</a>`)
		assert.Contains(t, c, `data-state="empty"`)
	}
	for _, c := range cards[4:] {
		assert.Contains(t, c, "History is still being collected, since Dec 2, 2026 at 10:00")
		assert.Contains(t, c, `data-state="empty"`)
	}

	// At 90 days there is nothing longer to offer.
	assert.NotContains(t, cardsPage(t, d, "/trends?days=90"), "Show 90 days")
}

func TestTrendsOverview_NoPassedTasks(t *testing.T) {
	d := cardsTrends()
	d.KPIs.PassRate, d.KPIs.AttemptsPerPassed, d.KPIs.TokensPerPassed = 0, 0, 0
	d.AttemptsSeries = make([]TrendsPoint, 30)
	d.TokensSeries = make([]TrendsPoint, 30)
	for i := range d.AttemptsSeries {
		d.AttemptsSeries[i].NoData = true
		d.TokensSeries[i].NoData = true
	}
	for i := range d.Days {
		d.Days[i].PassRate = 0
	}
	cards := cardRe.FindAllString(cardsPage(t, d, "/trends"), -1)
	require.Len(t, cards, 9)
	for _, c := range cards[2:4] {
		assert.Contains(t, c, `data-state="empty"`)
		assert.Contains(t, c, "No passed tasks in this period")
		assert.Contains(t, c, "no passed tasks in this period")
		assert.Contains(t, c, `>Show 90 days</a>`)
	}
	for _, c := range cards[:2] {
		assert.Contains(t, c, `data-state="ok"`)
	}
	for _, c := range cardRe.FindAllString(cardsPage(t, d, "/trends?days=90"), -1)[2:4] {
		assert.NotContains(t, c, "Show 90 days")
	}
}

// failingHistory fails every read.
type failingHistory struct{ fakeHistoryStore }

func (failingHistory) Samples(context.Context, time.Time, time.Time) ([]domain.HistorySample, error) {
	return nil, errors.New("boom")
}

func TestTrendsOverview_CardError(t *testing.T) {
	h, store := setupHandler(t)
	WithHistoryStore(failingHistory{})(h)
	seedFinished(t, store, "r1", "develop", "/work/cloche", "T-1", domain.RunStateSucceeded, 1)
	body := getTrends(t, h, "/trends")

	cards := cardRe.FindAllString(body, -1)
	require.Len(t, cards, 9)
	for _, c := range cards[:4] {
		assert.NotContains(t, c, "Could not load")
		assert.Contains(t, c, `data-state="ok"`)
	}
	assert.Contains(t, cards[0], ">100%<")
	for _, c := range cards[4:] {
		assert.Contains(t, c, "Could not load")
		assert.Contains(t, c, `>Try again</a>`)
		assert.Contains(t, c, `data-state="error"`)
	}
}

func TestTrendsOverview_WorkflowPickerHint(t *testing.T) {
	body := cardsPage(t, cardsTrends(), "/trends")
	assert.Contains(t, body, "Engine and Host ignore it")

	// Engine and Host read the same samples whatever workflow is picked.
	h, store := setupHandler(t)
	WithHistoryStore(fakeHistoryStore{samples: []domain.HistorySample{{At: time.Now(), Host: domain.HostSample{DiskPercent: 42},
		Projects: []domain.ProjectSample{{ProjectDir: "/work/cloche", SlotsBusy: 1, SlotLimit: 4}}}}})(h)
	seedFinished(t, store, "r1", "develop", "/work/cloche", "T-1", domain.RunStateSucceeded, 1)
	seedFinished(t, store, "r2", "other", "/work/cloche", "T-2", domain.RunStateFailed, 1)
	engineAndHost := func(target string) []string {
		// The link carries the pickers' choices on; the card's data is the rest.
		cards := cardRe.FindAllString(getTrends(t, h, target), -1)[4:]
		for i := range cards {
			cards[i] = regexp.MustCompile(`href="[^"]*"`).ReplaceAllString(cards[i], "")
		}
		return cards
	}
	assert.Equal(t, engineAndHost("/trends"), engineAndHost("/trends?workflow=develop"))
	assert.Contains(t, engineAndHost("/trends?workflow=develop")[0], "1.0 of 4 slots")
}

func TestTrendsOverview_NoChangesStepsOrAgents(t *testing.T) {
	body := cardsPage(t, cardsTrends(), "/trends")
	for _, gone := range []string{"Changes</h2>", "Step performance", "Agent tokens", "by agent", "implement-step", "trends-changes", `data-section="steps"`} {
		assert.NotContains(t, body, gone)
	}
}

func passRateCard(t *testing.T, k TrendsKPIs) string {
	t.Helper()
	d := cardsTrends()
	d.KPIs = k
	for _, c := range cardRe.FindAllString(cardsPage(t, d, "/trends"), -1) {
		if strings.Contains(c, `data-measure="pass-rate"`) {
			return c
		}
	}
	t.Fatal("no pass-rate card")
	return ""
}

func TestPassRateCard_NoPreviousPeriod(t *testing.T) {
	c := passRateCard(t, TrendsKPIs{PassRate: 0.8, PassRatePrev: 0, HasPrev: false})
	assert.Contains(t, c, "no earlier value to compare")
	assert.NotContains(t, c, "up from 0%")
}

func TestPassRateCard_WithPreviousPeriod(t *testing.T) {
	assert.Contains(t, passRateCard(t, TrendsKPIs{PassRate: 0.78, PassRatePrev: 0.71, HasPrev: true}), "up from 71%")
	assert.Contains(t, passRateCard(t, TrendsKPIs{PassRate: 0.5, PassRatePrev: 0, HasPrev: true}), "up from 0%", "a real 0% is kept")
}

func TestSampleTrends_KPIsHavePrev(t *testing.T) {
	d := sampleTrends{}.Trends(context.Background(), TrendsQuery{Days: 30})
	assert.True(t, d.KPIs.HasPrev)
}
