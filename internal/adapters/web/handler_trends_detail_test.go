package web

import (
	"bytes"
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var workMeasures = []Measure{MeasurePassRate, MeasureDuration, MeasureAttempts, MeasureTokens}

// detailTrends is cardsTrends plus the breakdown rows.
func detailTrends() TrendsData {
	d := cardsTrends()
	d.ByWorkflow = []TrendsWorkflow{
		{Project: "cloche", Name: "develop", Runs: 40, Tasks: 31, PassRate: 0.8, PassRatePrev: 0.7, HasPrev: true,
			Median: 14 * time.Minute, MedianPrev: 12 * time.Minute, AttemptsPerPassed: 1.7, AttemptsPerPassedPrev: 1.7,
			TokensPerPassed: 90000, TokensPerPassedPrev: 80000},
		{Project: "cloche", Name: "doc & more", Runs: 8, Tasks: 8, PassRate: 0.5, PassRatePrev: 0.75, HasPrev: true,
			Median: 3 * time.Minute, MedianPrev: 4 * time.Minute, AttemptsPerPassed: 1.2, AttemptsPerPassedPrev: 1.0,
			TokensPerPassed: 10000, TokensPerPassedPrev: 0},
	}
	d.Steps = []TrendsStep{
		{Project: "cloche", Workflow: "develop", Name: "implement", Median: 6 * time.Minute, MedianPrev: 4*time.Minute + 20*time.Second,
			Trend: d.DurationSeries, FailureRate: 0.04, Tokens: 52000, Attempts: 30, Retries: 2},
		{Project: "cloche", Workflow: "develop", Name: "test run", Median: 2 * time.Minute, MedianPrev: 2 * time.Minute,
			Trend: d.DurationSeries, FailureRate: 0.22, Tokens: 0, Attempts: 40, Retries: 9},
	}
	d.Agents = []TrendsAgent{{Name: "claude", Tokens: d.TokensSeries}, {Name: "codex", Tokens: d.TokensSeries}}
	return d
}

type recordingTrends struct {
	data TrendsData
	got  *[]TrendsQuery
}

func (r recordingTrends) Trends(_ context.Context, q TrendsQuery) TrendsData {
	*r.got = append(*r.got, q)
	return r.data
}

func detailGet(t *testing.T, d TrendsData, target string) (int, string) {
	t.Helper()
	h, _ := setupHandler(t)
	WithTrendsProvider(fakeTrends{d})(h)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	return w.Code, html.UnescapeString(w.Body.String())
}

func detailPage(t *testing.T, d TrendsData, target string) string {
	t.Helper()
	code, body := detailGet(t, d, target)
	require.Equal(t, http.StatusOK, code, target)
	return body
}

// panelOf returns the markup of the panel with the given data-panel.
func panelOf(t *testing.T, body, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<section class="tdetail-panel" data-panel="` + name + `".*?</section>`).FindString(body)
	require.NotEmpty(t, m, "panel %s", name)
	return m
}

func TestParseMeasure(t *testing.T) {
	for _, m := range workMeasures {
		got, ok := ParseMeasure(string(m))
		assert.True(t, ok)
		assert.Equal(t, m, got)
	}
	_, ok := ParseMeasure("bogus")
	assert.False(t, ok)
}

func TestTrendsDetail_RoutePerMeasure(t *testing.T) {
	label := map[Measure]string{MeasurePassRate: "Pass rate", MeasureDuration: "Median task duration",
		MeasureAttempts: "Attempts per passed task", MeasureTokens: "Tokens per passed task"}
	for _, m := range workMeasures {
		body := detailPage(t, detailTrends(), "/trends/"+string(m))
		assert.Contains(t, body, `<h1>`+label[m], string(m))
		assert.Contains(t, body, `data-measure="`+string(m)+`"`)
	}
}

func TestTrendsDetail_UnknownMeasure(t *testing.T) {
	code, body := detailGet(t, detailTrends(), "/trends/bogus?days=7")
	assert.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, body, "No such measure")
	assert.Contains(t, body, `href="/trends?days=7">Back to Trends</a>`)
	assert.NotContains(t, body, "tdetail-panel")

	// Engine and Host measures have their own page.
	code, body = detailGet(t, detailTrends(), "/trends/disk")
	assert.Equal(t, http.StatusOK, code)
	assert.NotContains(t, body, "No such measure")
	assert.Contains(t, body, "<h1>Disk used</h1>")
}

func TestTrendsDetail_Breadcrumb(t *testing.T) {
	for _, m := range workMeasures {
		body := detailPage(t, detailTrends(), "/trends/"+string(m)+"?project=cloche&days=7")
		nav := regexp.MustCompile(`(?s)<nav class="crumbs" aria-label="Breadcrumb">.*?</nav>`).FindString(body)
		require.NotEmpty(t, nav, string(m))
		assert.Contains(t, nav, `<a href="/trends?`)
		assert.Contains(t, nav, `project=cloche`)
		assert.Regexp(t, `aria-current="page"[^>]*>`+regexp.QuoteMeta(buildCard(TrendsQuery{Days: 7}, detailTrends(), m).Label)+`<`, nav)
	}
}

func TestTrendsDetail_NowPanel(t *testing.T) {
	d := detailTrends()
	for _, m := range workMeasures {
		body := detailPage(t, d, "/trends/"+string(m))
		card := workCard(TrendsQuery{Days: 30}, d, m)
		now := panelOf(t, body, "now")
		assert.Contains(t, now, ">"+card.Value+"<", string(m))
		assert.Contains(t, now, ">"+card.Compare+"<", string(m))
		assert.Contains(t, now, `<svg class="tcard-chart tdetail-chart"`)
		assert.Contains(t, now, `aria-label="`+card.AriaLabel+`"`)
		assert.Contains(t, now, "<polyline")
	}
}

func TestTrendsDetail_QueryCarriesOver(t *testing.T) {
	var got []TrendsQuery
	h, _ := setupHandler(t)
	d := detailTrends()
	WithTrendsProvider(recordingTrends{d, &got})(h)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/trends/tokens?project=cloche&workflow=develop&days=90", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotEmpty(t, got)
	assert.Equal(t, TrendsQuery{Project: "cloche", Workflow: "develop", Days: 90}, got[0])
	body := html.UnescapeString(w.Body.String())

	// The pickers submit to this page and keep the other choices.
	assert.Contains(t, body, `action="/trends/tokens"`)
	assert.NotContains(t, body, `action="/trends"`)
	assert.Contains(t, body, `<input type="hidden" name="project" value="cloche">`)
	assert.Contains(t, body, `<input type="hidden" name="days" value="90">`)

	// The overview card link is what the detail page was opened with.
	assert.Equal(t, "/trends/tokens?days=90&project=cloche&workflow=develop", cardHref(got[0], MeasureTokens))
}

func TestTrendsDetail_ByWorkflow(t *testing.T) {
	want := map[Measure][]string{ // header, then values of "develop" and "doc & more"
		MeasurePassRate: {"Pass rate", "80%", "50%"},
		MeasureDuration: {"Median", "14m 00s", "3m 00s"},
		MeasureAttempts: {"Attempts per passed task", "1.7", "1.2"},
		MeasureTokens:   {"Tokens per passed task", "90k", "10k"},
	}
	for _, m := range workMeasures {
		p := panelOf(t, detailPage(t, detailTrends(), "/trends/"+string(m)), "workflows")
		w := want[m]
		assert.Contains(t, p, ">"+w[0]+"<", string(m))
		assert.Contains(t, p, ">"+w[1]+"<", string(m))
		assert.Contains(t, p, ">"+w[2]+"<", string(m))
		assert.Equal(t, 2, strings.Count(p, `data-row="workflow"`), "one row per workflow")
	}
	p := panelOf(t, detailPage(t, detailTrends(), "/trends/duration"), "workflows")
	assert.Contains(t, p, "+17% slower", "14m against 12m")
	assert.Contains(t, p, "-25%", "3m against 4m")
	p = panelOf(t, detailPage(t, detailTrends(), "/trends/pass-rate"), "workflows")
	assert.Contains(t, p, "+10 pts")
	assert.Contains(t, p, "-25 pts")
	p = panelOf(t, detailPage(t, detailTrends(), "/trends/attempts"), "workflows")
	assert.Contains(t, p, "no change")
	assert.Contains(t, p, "+20% more")
}

func TestTrendsDetail_ByStep(t *testing.T) {
	cases := map[Measure]struct {
		head  string
		cells []string
	}{
		MeasurePassRate: {"Failure rate", []string{"4%", "22%"}},
		MeasureDuration: {"Median", []string{"6m 00s", "2m 00s", "+38% slower", "no change"}},
		MeasureAttempts: {"Retries started", []string{"2 of 30", "9 of 40"}},
		MeasureTokens:   {"Tokens", []string{"52k", "—"}},
	}
	for m, c := range cases {
		p := panelOf(t, detailPage(t, detailTrends(), "/trends/"+string(m)), "steps")
		assert.Contains(t, p, ">"+c.head+"<", string(m))
		for _, cell := range c.cells {
			assert.Contains(t, p, ">"+cell+"<", "%s %s", m, cell)
		}
		assert.Equal(t, 2, strings.Count(p, `data-row="step"`))
		if m == MeasureDuration {
			assert.Equal(t, 2, strings.Count(p, `<svg class="tdetail-spark"`), "a sparkline per step")
			assert.Contains(t, p, `class="pill p-warn"`, "slower is warned")
		} else {
			assert.NotContains(t, p, "tdetail-spark")
		}
	}
}

func TestTrendsDetail_ByAgentOnlyForTokens(t *testing.T) {
	body := detailPage(t, detailTrends(), "/trends/tokens")
	p := panelOf(t, body, "agents")
	assert.Contains(t, p, ">claude<")
	assert.Contains(t, p, ">codex<")
	assert.Equal(t, 2, strings.Count(p, `data-row="agent"`))
	for _, m := range []Measure{MeasurePassRate, MeasureDuration, MeasureAttempts} {
		b := detailPage(t, detailTrends(), "/trends/"+string(m))
		assert.NotContains(t, b, `data-panel="agents"`, string(m))
		assert.NotContains(t, b, "By agent")
	}
}

func TestTrendsDetail_WorkflowAndStepLinks(t *testing.T) {
	assert.Equal(t, "/cloche/workflows?workflow=develop", workflowHref("cloche", "develop", ""))
	assert.Equal(t, "/cloche/workflows?step=test+run&workflow=develop", workflowHref("cloche", "develop", "test run"))
	assert.Equal(t, "/my%2Fproj/workflows?workflow=a%26b%3Dc", workflowHref("my/proj", "a&b=c", ""))
	assert.Empty(t, workflowHref("", "develop", ""), "no project, no link")

	body := detailPage(t, detailTrends(), "/trends/duration")
	assert.Contains(t, body, `href="/cloche/workflows?workflow=develop">develop</a>`)
	assert.Contains(t, body, `href="/cloche/workflows?workflow=doc+%26+more">doc & more</a>`)
	assert.Contains(t, body, `href="/cloche/workflows?step=implement&workflow=develop">implement</a>`)
	assert.Contains(t, body, `href="/cloche/workflows?step=test+run&workflow=develop">test run</a>`)

	// A row without a project falls back to the picked one, and with neither is plain text.
	d := detailTrends()
	d.ByWorkflow[0].Project = ""
	assert.Contains(t, detailPage(t, d, "/trends/duration?project=cloche"), `href="/cloche/workflows?workflow=develop">develop</a>`)
	assert.NotContains(t, detailPage(t, d, "/trends/duration"), `workflow=develop">develop</a>`)
}

func TestTrendsDetail_Loading(t *testing.T) {
	h, _ := setupHandler(t)
	var b bytes.Buffer
	require.NoError(t, h.pages["trends_detail"].ExecuteTemplate(&b, "trends-detail-skeleton", nil))
	s := b.String()
	assert.Contains(t, s, `aria-busy="true"`)
	assert.Equal(t, 1, strings.Count(s, "skel-chart"), "a grey chart")
	assert.Equal(t, 3, strings.Count(s, "skeleton-row"), "three rows")
	assert.NotRegexp(t, `>[^<\s]`, s, "no text, so no value")
}

func emptyDetail() TrendsData {
	d := TrendsData{Projects: []string{"cloche"}, Workflows: []string{"develop"}}
	for i := 0; i < 30; i++ {
		d.Days = append(d.Days, TrendsDay{Date: time.Date(2026, 11, 10+i, 0, 0, 0, 0, time.UTC), NoData: true})
	}
	return d
}

func TestTrendsDetail_Empty(t *testing.T) {
	for _, m := range workMeasures {
		body := detailPage(t, emptyDetail(), "/trends/"+string(m)+"?project=cloche&workflow=develop")
		assert.Contains(t, body, "No finished runs in this period")
		assert.Contains(t, body, `data-state="empty"`)
		u := regexp.MustCompile(`href="(/trends/[^"]+)">Show 90 days</a>`).FindStringSubmatch(body)
		require.NotNil(t, u, string(m))
		parsed, _ := url.Parse(u[1])
		assert.Equal(t, "/trends/"+string(m), parsed.Path)
		assert.Equal(t, url.Values{"project": {"cloche"}, "workflow": {"develop"}, "days": {"90"}}, parsed.Query())
		assert.Contains(t, panelOf(t, body, "workflows"), "No data for this filter")
		assert.Contains(t, panelOf(t, body, "steps"), "No data for this filter")
		assert.Contains(t, body, `aria-label="Breadcrumb"`)
		assert.Contains(t, body, `class="picker"`)
	}
	assert.Contains(t, panelOf(t, detailPage(t, emptyDetail(), "/trends/tokens"), "agents"), "No data for this filter")
	assert.NotContains(t, detailPage(t, emptyDetail(), "/trends/tokens?days=90"), "Show 90 days")
}

func TestTrendsDetail_Error(t *testing.T) {
	d := detailTrends()
	d.WorkFailed = true
	body := detailPage(t, d, "/trends/attempts?project=cloche&days=7")
	assert.Contains(t, body, "Could not load this measure")
	assert.Contains(t, body, `data-state="error"`)
	assert.Contains(t, body, `href="/trends/attempts?days=7&project=cloche">Try again</a>`)
	assert.NotContains(t, body, "tdetail-panel")
	assert.Contains(t, body, `aria-label="Breadcrumb"`)
}

func TestTrendsDetail_Aria(t *testing.T) {
	for _, m := range workMeasures {
		body := detailPage(t, detailTrends(), "/trends/"+string(m))
		for _, svg := range regexp.MustCompile(`<svg [^>]*>`).FindAllString(body, -1) {
			assert.Contains(t, svg, `role="img"`, svg)
			assert.Regexp(t, `aria-label="[^"]+"`, svg)
		}
		now := workCard(TrendsQuery{Days: 30}, detailTrends(), m)
		assert.Contains(t, panelOf(t, body, "now"), `aria-label="`+now.AriaLabel+`"`, "value and change")
		for _, name := range []string{"workflows", "steps"} {
			p := panelOf(t, body, name)
			assert.Contains(t, p, `role="table"`)
			assert.Regexp(t, `role="table" aria-label="[^"]+"`, p)
			assert.Contains(t, p, `class="panel tdetail-scroll"`, "scrolls inside its panel")
		}
		assert.Contains(t, body, `class="btn"`, "pickers are 44px buttons")
	}
	css := readStatic(t, "style.css")
	assert.Regexp(t, `(?s)\.rd \.btn, \.rd \.lnk \{.*?min-height: 44px`, css)
	assert.Regexp(t, `\.rd \.tdetail-panel`, css)
}

func changesDetailTrends() TrendsData {
	d := detailTrends()
	first := d.Days[0].Date
	d.Changes = []TrendsChange{
		{File: "implement.md", NewRev: "e0ad5d4", Title: "Tighten the implement prompt", Project: "cloche", At: first.AddDate(0, 0, 3)},
		{File: "develop.cloche", NewRev: "4b1c9aa", Project: "cloche", At: first.AddDate(0, 0, 8)},
		{File: "old.md", NewRev: "1111111", At: first.AddDate(0, 0, -5)},
	}
	return d
}

var toggleRE = regexp.MustCompile(`<button[^>]*aria-pressed="(true|false)">Show changes</button>`)

func TestTrendsDetail_ShowChangesOffByDefault(t *testing.T) {
	for _, m := range workMeasures {
		body := detailPage(t, changesDetailTrends(), "/trends/"+string(m))
		got := toggleRE.FindStringSubmatch(body)
		require.NotNil(t, got, string(m))
		assert.Equal(t, "false", got[1], string(m))
		assert.NotContains(t, body, "change-marker", string(m))
		assert.NotContains(t, body, "See what changed", string(m))
	}
}

func TestTrendsDetail_ShowChangesOnDrawsMarkersAndList(t *testing.T) {
	for _, m := range workMeasures {
		body := detailPage(t, changesDetailTrends(), "/trends/"+string(m)+"?changes=1")
		got := toggleRE.FindStringSubmatch(body)
		require.NotNil(t, got, string(m))
		assert.Equal(t, "true", got[1], string(m))
		assert.Equal(t, 2, strings.Count(body, `<line class="change-marker"`), "commits outside the period get none: %s", m)
		assert.Contains(t, body, `stroke-dasharray="4 3"`)
		assert.Contains(t, body, `<li data-change="4b1c9aa"><span class="mono">4b1c9aa</span> develop.cloche (`)
		assert.Contains(t, body, `<span class="mono">e0ad5d4</span> Tighten the implement prompt (`)
		assert.Equal(t, 2, strings.Count(body, `<a class="lnk" href="/cloche/trends">See what changed</a>`))
		assert.Less(t, strings.Index(body, "4b1c9aa</span>"), strings.Index(body, "e0ad5d4</span>"), "newest first")
	}
}

func TestTrendsDetail_ShowChangesEmptyPeriod(t *testing.T) {
	d := detailTrends()
	d.Changes = nil
	body := detailPage(t, d, "/trends/pass-rate?changes=1")
	assert.Contains(t, body, "No changes in this period.")
	assert.NotContains(t, body, "change-marker")
}

func TestTrendsDetail_ShowChangesAndPickersCarryOver(t *testing.T) {
	body := detailPage(t, changesDetailTrends(), "/trends/pass-rate?project=cloche&workflow=develop&days=7&changes=1")
	// Every picker button keeps changes=1.
	assert.Equal(t, 3, strings.Count(body, `<input type="hidden" name="changes" value="1">`))
	// The toggle keeps the pickers and turns changes off.
	form := regexp.MustCompile(`(?s)<form class="picker changes-toggle".*?</form>`).FindString(body)
	require.NotEmpty(t, form)
	assert.Contains(t, form, `name="project" value="cloche"`)
	assert.Contains(t, form, `name="workflow" value="develop"`)
	assert.Contains(t, form, `name="days" value="7"`)
	assert.NotContains(t, form, `name="changes"`)
	// Off, the toggle turns it on.
	off := detailPage(t, changesDetailTrends(), "/trends/pass-rate?days=7")
	assert.Contains(t, regexp.MustCompile(`(?s)<form class="picker changes-toggle".*?</form>`).FindString(off), `name="changes" value="1"`)
}

func TestTrendsDetail_OverviewLinksOpenIt(t *testing.T) {
	// Every Work card of the overview links to a page that exists.
	body := detailPage(t, detailTrends(), "/trends?project=cloche")
	for _, m := range workMeasures {
		assert.Contains(t, body, `href="/trends/`+string(m)+`?`)
	}
}

func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("static/" + name)
	require.NoError(t, err)
	return string(b)
}

func TestTrendsDetail_PassRateChangeIsNewWithoutPreviousRuns(t *testing.T) {
	d := detailTrends()
	d.ByWorkflow = []TrendsWorkflow{
		{Project: "cloche", Name: "fresh", Runs: 9, Tasks: 9, PassRate: 0.78},
		{Project: "cloche", Name: "old", Runs: 9, Tasks: 9, PassRate: 0.8, PassRatePrev: 0.7, HasPrev: true},
	}
	p := panelOf(t, detailPage(t, d, "/trends/pass-rate"), "workflows")
	assert.Contains(t, p, ">new<", "a workflow with no previous runs is new")
	assert.NotContains(t, p, "+78 pts")
	assert.Contains(t, p, "+10 pts", "a workflow with previous runs keeps its delta")
}

func TestSampleWorkflows_HaveHasPrev(t *testing.T) {
	for _, w := range sampleWorkflows2() {
		assert.True(t, w.HasPrev, w.Name)
	}
}
