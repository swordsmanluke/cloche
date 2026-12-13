package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func getTrends(t *testing.T, h *Handler, target string) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	require.Equal(t, http.StatusOK, w.Code)
	return html.UnescapeString(w.Body.String())
}

func TestTrends_SampleData(t *testing.T) {
	h, _ := setupHandler(t)
	body := getTrends(t, h, "/trends")

	assert.Contains(t, body, "<h1>Trends</h1>")
	assert.Contains(t, body, ">Sample data</span>")
	assert.Equal(t, 1, strings.Count(body, `aria-current=`))
	for _, want := range []string{
		`data-kpi="Pass rate"`, ">78%<", "up from 71% in the 30 days before",
		`data-kpi="Attempts per passed task"`, ">1.6<", "down from 1.9",
		`data-kpi="Median task duration"`, ">11m 20s<", "up from 10m 05s",
		`data-kpi="Tokens per passed task"`, ">84k<", "down from 97k",
	} {
		assert.Contains(t, body, want)
	}
}

func TestTrends_PickersAreTogglesAndKeepOtherChoices(t *testing.T) {
	h, _ := setupHandler(t)
	body := getTrends(t, h, "/trends?days=7&workflow=develop")

	assert.Contains(t, body, `name="days" value="7" aria-pressed="true">7 days`)
	assert.Contains(t, body, `name="days" value="30" aria-pressed="false">30 days`)
	assert.Contains(t, body, `name="workflow" value="develop" aria-pressed="true">develop`)
	assert.Contains(t, body, `aria-pressed="true">All projects`)
	// The days form carries the workflow choice; the workflow form carries the period.
	assert.Contains(t, body, `<input type="hidden" name="workflow" value="develop">`)
	assert.Contains(t, body, `<input type="hidden" name="days" value="7">`)
	assert.Contains(t, body, "up from 71% in the 7 days before")
	assert.Contains(t, body, "compared with the 7 days before")
	assert.Equal(t, 3, strings.Count(body, `role="group"`))
}

func TestTrends_InvalidQueryFallsBack(t *testing.T) {
	h, _ := setupHandler(t)
	body := getTrends(t, h, "/trends?days=5&project=nope&workflow=%3Cscript%3E")

	assert.Contains(t, body, `name="days" value="30" aria-pressed="true">`)
	assert.Contains(t, body, `aria-pressed="true">All projects`)
	assert.Contains(t, body, `aria-pressed="true">All workflows`)
	assert.NotContains(t, body, "<script>")
}

func TestTrends_ChartStatesTrendAndMarksEdits(t *testing.T) {
	h, _ := setupHandler(t)
	body := getTrends(t, h, "/trends")

	svg := regexp.MustCompile(`<svg class="trends-svg"[^>]*>`).FindString(body)
	assert.Contains(t, svg, `role="img"`)
	label := regexp.MustCompile(`aria-label="([^"]*)"`).FindStringSubmatch(svg)
	require.Len(t, label, 2)
	assert.Regexp(t, `^Pass rate by day, .*: rose from \d+% to \d+%\.`, label[1])
	assert.Contains(t, label[1], "implement.md edited")
	assert.Contains(t, label[1], "develop.cloche edited")

	assert.Equal(t, 2, strings.Count(body, `stroke-dasharray="5 4"`))
	assert.Contains(t, body, `<span class="marker-name">implement.md edited</span>`)
	assert.Contains(t, body, `<span class="marker-name">develop.cloche edited</span>`)
	assert.Contains(t, body, ">0%</text>")
	assert.Contains(t, body, ">100%</text>")
}

func TestTrends_ShortPeriodDropsEditsOutsideIt(t *testing.T) {
	h, _ := setupHandler(t)
	body := getTrends(t, h, "/trends?days=7")

	assert.NotContains(t, body, "marker-name")
}

type fakeTrends struct{ data TrendsData }

func (f fakeTrends) Trends(context.Context, TrendsQuery) TrendsData { return f.data }

func TestTrends_PillOnlyWhenSampleAndZeroPassesShowDashes(t *testing.T) {
	d := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	data := TrendsData{
		Projects: []string{"p"},
		KPIs:     TrendsKPIs{PassRate: 0, PassRatePrev: 0.5, HasPrev: true, AttemptsPerPassedPrev: 2, TokensPerPassedPrev: 1000},
		Days:     []TrendsDay{{Date: d.AddDate(0, 0, -1)}, {Date: d}},
	}
	h, _ := setupHandler(t)
	WithTrendsProvider(fakeTrends{data})(h)
	body := getTrends(t, h, "/trends")

	assert.NotContains(t, body, "Sample data")
	assert.Contains(t, body, ">0%<")
	assert.Contains(t, body, "down from 50% in the 30 days before")
	work := cardRe.FindAllString(body, -1)[:4]
	var values []string
	for _, c := range work {
		values = append(values, regexp.MustCompile(`kpi-value">([^<]*)<`).FindStringSubmatch(c)[1])
	}
	assert.Equal(t, []string{"0%", "—", "—", "—"}, values, "duration, attempts and tokens show a dash")
	assert.NotContains(t, body, "NaN")
	assert.NotContains(t, body, "Inf")
	assert.Contains(t, body, "stayed near 0%")
}

func TestTrendsFormatting(t *testing.T) {
	assert.Equal(t, "10m 05s", durText(10*time.Minute+5*time.Second))
	assert.Equal(t, "45s", durText(45*time.Second))
	assert.Equal(t, "1h 05m", durText(65*time.Minute))
	assert.Equal(t, "—", durText(0))
	assert.Equal(t, "84k", tokText(84000))
	assert.Equal(t, "950", tokText(950))
	assert.Equal(t, "1.2M", tokText(1_200_000))
}

func TestKPICard_DirectionAndGoodness(t *testing.T) {
	up := kpiCard("Pass rate", "78%", "71%", 0.78, 0.71, true, true, "in the 30 days before")
	assert.Equal(t, "up from 71% in the 30 days before", up.Compare)
	assert.Equal(t, "kpi-good", up.Class)

	slower := kpiCard("Median", "11m", "10m", 660, 600, false, false, "")
	assert.Equal(t, "up from 10m", slower.Compare)
	assert.Equal(t, "kpi-bad", slower.Class)

	same := kpiCard("Attempts", "1.6", "1.6", 1.6, 1.6, false, false, "")
	assert.Equal(t, "same as 1.6", same.Compare)
	assert.Equal(t, "kpi-flat", same.Class)
}

func TestSampleTrends_PeriodSizesChart(t *testing.T) {
	s := sampleTrends{now: func() time.Time { return time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC) }}
	for _, days := range []int{7, 30, 90} {
		d := s.Trends(context.Background(), TrendsQuery{Days: days})
		assert.Len(t, d.Days, days)
		assert.True(t, d.Sample)
		assert.Equal(t, "2026-12-09", d.Days[days-1].Date.Format("2006-01-02"))
		for _, p := range d.Days {
			assert.GreaterOrEqual(t, p.PassRate, 0.0)
			assert.LessOrEqual(t, p.PassRate, 1.0)
		}
	}
}

var (
	lowerSectionRe = func(name string) *regexp.Regexp {
		return regexp.MustCompile(`(?s)<section [^>]*data-section="` + name + `">(.*?)</section>`)
	}
	lowerStepRowRe = regexp.MustCompile(`(?s)<div class="row step-row" role="row" data-step="([^"]*)">(.*?)</div>`)
	lowerMetricRe  = regexp.MustCompile(`(?s)<article class="metric" data-metric="([^"]*)">(.*?)</article>`)
	lowerImageRe   = regexp.MustCompile(`<svg [^>]*role="img" aria-label="([^"]*)"`)
)
