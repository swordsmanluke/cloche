package web

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
)

// The detail page of a Work measure, /trends/{measure}: a "Now" panel and one
// panel per breakdown (by workflow, by step, and for tokens by agent).
// buildTrendsDetail is a pure function of the query and the data, so every
// state, row and link is testable without an engine.

// ParseMeasure turns the {measure} of an address into a Measure.
func ParseMeasure(slug string) (Measure, bool) {
	for _, g := range trendsGroups {
		for _, m := range g.Measures {
			if string(m) == slug {
				return m, true
			}
		}
	}
	return "", false
}

func (m Measure) isWork() bool {
	return m == MeasurePassRate || m == MeasureDuration || m == MeasureAttempts || m == MeasureTokens
}

// TrendsDetailState is what a detail page shows.
type TrendsDetailState string

const (
	DetailOK      TrendsDetailState = "ok"
	DetailLoading TrendsDetailState = "loading"
	DetailEmpty   TrendsDetailState = "empty"   // no finished runs in the period
	DetailError   TrendsDetailState = "error"   // the runs could not be read
	DetailUnknown TrendsDetailState = "unknown" // no such measure
)

type trendsCell struct {
	Text, Sub, Href string
	Warn            bool // the text is a warning pill
	Spark           *trendsCardChart
	Aria            string // the sparkline's text alternative
}

type trendsTable struct {
	Label string // the table's accessible name
	Cols  int    // number of columns; the stylesheet sizes the grid by it
	Head  []string
	Rows  [][]trendsCell
	Kind  string // data-row of each row: workflow, step or agent
}

type trendsPanel struct {
	Key, Title, Sub string
	Table           trendsTable
	Empty           string // shown instead of the table when it has no rows
}

type trendsDetailView struct {
	Title         string // the main nav's current page: always Trends
	Heading       string
	Measure       Measure
	State         TrendsDetailState
	Sample        bool
	HeaderPickers bool // never set here
	Pickers       []trendsPicker
	PeriodLabel   string
	CrumbHref     string
	Now           trendsCardView
	Panels        []trendsPanel
	Changes       *changesView // the Show changes toggle
	Marks         []changeMark // its markers on the Now chart
	Message       string       // the text of every state but ok
	ActionLabel   string
	ActionHref    string
}

func detailHref(m Measure, q TrendsQuery) string {
	return "/trends/" + string(m) + "?" + trendsValues(q).Encode()
}

// buildTrendsUnavailable is the page of an unknown address.
func buildTrendsUnavailable(q TrendsQuery) trendsDetailView {
	return trendsDetailView{Title: "Trends", Heading: "No such measure", State: DetailUnknown,
		CrumbHref: "/trends?" + trendsValues(q).Encode(), Message: "No such measure",
		ActionLabel: "Back to Trends", ActionHref: "/trends?" + trendsValues(q).Encode()}
}

func buildTrendsDetail(q TrendsQuery, d TrendsData, m Measure) trendsDetailView {
	now := workCard(q, d, m)
	v := trendsDetailView{Title: "Trends", Heading: now.Label, Measure: m, State: DetailOK, Sample: d.Sample,
		Pickers:     buildTrendsPickers(q, d, "/trends/"+string(m)),
		PeriodLabel: trendsPeriodLabel(q, d), CrumbHref: "/trends?" + trendsValues(q).Encode(), Now: now}
	switch {
	case d.WorkFailed:
		v.State, v.Message = DetailError, "Could not load this measure"
		v.ActionLabel, v.ActionHref = "Try again", detailHref(m, q)
		return v
	case !hasData(d.Days):
		v.State, v.Message = DetailEmpty, "No finished runs in this period"
		if q.Days < 90 {
			nq := q
			nq.Days = 90
			v.ActionLabel, v.ActionHref = "Show 90 days", detailHref(m, nq)
		}
	}
	if len(d.Days) > 0 {
		v.Changes, v.Marks = buildChanges(q, d.Changes, d.Days[0].Date, len(d.Days), cardPad, cardW-cardPad)
	}
	v.Panels = []trendsPanel{
		{Key: "workflows", Title: "By workflow", Sub: compared(q), Table: workflowTable(q, d, m)},
		{Key: "steps", Title: "By step", Sub: compared(q), Table: stepTable(q, d, m)},
	}
	if m == MeasureTokens {
		v.Panels = append(v.Panels, trendsPanel{Key: "agents", Title: "By agent", Sub: "tokens per passed task, by day", Table: agentTable(q, d)})
	}
	for i := range v.Panels {
		v.Panels[i].Empty = "Nothing recorded in this period."
		if v.State == DetailEmpty {
			v.Panels[i].Empty = "No data for this filter."
			v.Panels[i].Table.Rows = nil
		}
	}
	return v
}

func compared(q TrendsQuery) string {
	return fmt.Sprintf("last %d days against the %d before", q.Days, q.Days)
}

// workflowHref opens a project's Workflows tab on a workflow, and on one of its
// steps when step is not empty. Empty when the project is not known.
func workflowHref(project, workflow, step string) string {
	if project == "" {
		return ""
	}
	v := url.Values{"workflow": {workflow}}
	if step != "" {
		v.Set("step", step)
	}
	return "/" + url.PathEscape(project) + "/workflows?" + v.Encode()
}

// changeText compares a value with the one before it. worse says which way
// is worse; a worsening of 10% or more, or a pass-rate drop of 5 points or
// more, is a warning.
func changeText(now, prev float64, m Measure) (string, bool) {
	if m == MeasurePassRate {
		pts := int(math.Round((now - prev) * 100))
		switch {
		case pts == 0:
			return "no change", false
		case pts > 0:
			return fmt.Sprintf("+%d pts", pts), false
		}
		return fmt.Sprintf("%d pts", pts), pts <= -5
	}
	if prev <= 0 || now <= 0 {
		if now > 0 {
			return "new", false
		}
		return "—", false
	}
	pct := int(math.Round((now - prev) / prev * 100))
	switch {
	case pct == 0:
		return "no change", false
	case pct < 0:
		return fmt.Sprintf("%d%%", pct), false
	case pct >= 10 && m == MeasureDuration:
		return fmt.Sprintf("+%d%% slower", pct), true
	case pct >= 10:
		return fmt.Sprintf("+%d%% more", pct), true
	}
	return fmt.Sprintf("+%d%%", pct), false
}

func workflowTable(q TrendsQuery, d TrendsData, m Measure) trendsTable {
	t := trendsTable{Label: "By workflow", Cols: 4, Kind: "workflow"}
	var value func(w TrendsWorkflow) (string, float64, float64)
	switch m {
	case MeasurePassRate:
		t.Head = []string{"Workflow", "Pass rate", "Change", "Tasks"}
		value = func(w TrendsWorkflow) (string, float64, float64) { return pct(w.PassRate), w.PassRate, w.PassRatePrev }
	case MeasureDuration:
		t.Head = []string{"Workflow", "Median", "Change", "Tasks"}
		value = func(w TrendsWorkflow) (string, float64, float64) {
			return durText(w.Median), w.Median.Seconds(), w.MedianPrev.Seconds()
		}
	case MeasureAttempts:
		t.Head = []string{"Workflow", "Attempts per passed task", "Change", "Tasks"}
		value = func(w TrendsWorkflow) (string, float64, float64) {
			return dashZero(w.AttemptsPerPassed, fmt.Sprintf("%.1f", w.AttemptsPerPassed)), w.AttemptsPerPassed, w.AttemptsPerPassedPrev
		}
	default:
		t.Head = []string{"Workflow", "Tokens per passed task", "Change", "Tasks"}
		value = func(w TrendsWorkflow) (string, float64, float64) {
			return tokText(w.TokensPerPassed), float64(w.TokensPerPassed), float64(w.TokensPerPassedPrev)
		}
	}
	for _, w := range d.ByWorkflow {
		text, now, prev := value(w)
		change, warn := changeText(now, prev, m)
		if m == MeasurePassRate && !w.HasPrev {
			change, warn = "new", false
		}
		t.Rows = append(t.Rows, []trendsCell{
			{Text: w.Name, Href: workflowHref(firstNonEmpty(w.Project, q.Project), w.Name, "")},
			{Text: text}, {Text: change, Warn: warn}, {Text: strconv.Itoa(w.Tasks)}})
	}
	return t
}

func stepTable(q TrendsQuery, d TrendsData, m Measure) trendsTable {
	t := trendsTable{Label: "By step", Kind: "step", Cols: 2}
	switch m {
	case MeasurePassRate:
		t.Head = []string{"Step", "Failure rate"}
	case MeasureDuration:
		t.Head, t.Cols = []string{"Step", "Median", fmt.Sprintf("%d-day trend", q.Days), "Change"}, 4
	case MeasureAttempts:
		t.Head = []string{"Step", "Retries started"}
	default:
		t.Head = []string{"Step", "Tokens"}
	}
	for _, s := range d.Steps {
		row := []trendsCell{{Text: s.Name, Sub: s.Workflow, Href: workflowHref(firstNonEmpty(s.Project, q.Project), s.Workflow, s.Name)}}
		switch m {
		case MeasurePassRate:
			row = append(row, trendsCell{Text: pct(s.FailureRate)})
		case MeasureDuration:
			change, warn := changeText(s.Median.Seconds(), s.MedianPrev.Seconds(), m)
			lo, hi := rangeOf(s.Trend)
			row = append(row, trendsCell{Text: durText(s.Median)},
				trendsCell{Spark: spark(s.Trend, lo, hi), Aria: fmt.Sprintf("%s median time by day, now %s", s.Name, durText(s.Median))},
				trendsCell{Text: change, Warn: warn})
		case MeasureAttempts:
			row = append(row, trendsCell{Text: fmt.Sprintf("%d of %d", s.Retries, s.Attempts)})
		default:
			row = append(row, trendsCell{Text: tokText(s.Tokens)})
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func agentTable(q TrendsQuery, d TrendsData) trendsTable {
	t := trendsTable{Label: "By agent", Kind: "agent", Cols: 3, Head: []string{"Agent", "Tokens per passed task", fmt.Sprintf("%d-day trend", q.Days)}}
	for _, a := range d.Agents {
		var sum float64
		var n int
		for _, p := range a.Tokens {
			if !p.NoData {
				sum += p.Value
				n++
			}
		}
		avg := 0
		if n > 0 {
			avg = int(sum / float64(n))
		}
		lo, hi := rangeOf(a.Tokens)
		t.Rows = append(t.Rows, []trendsCell{{Text: a.Name}, {Text: tokText(avg)},
			{Spark: spark(a.Tokens, lo, hi), Aria: fmt.Sprintf("%s tokens per passed task by day, average %s", a.Name, tokText(avg))}})
	}
	return t
}

func rangeOf(series []TrendsPoint) (lo, hi float64) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, p := range series {
		if !p.NoData {
			lo, hi = math.Min(lo, p.Value), math.Max(hi, p.Value)
		}
	}
	return lo, hi
}

func spark(series []TrendsPoint, lo, hi float64) *trendsCardChart {
	c := cardChart(series, lo, hi, nil)
	return &c
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (h *Handler) handleTrendsDetail(w http.ResponseWriter, r *http.Request) {
	m, known := ParseMeasure(r.PathValue("measure"))
	if known && detailMeasure(m) {
		h.handleSamplesDetail(w, r, m)
		return
	}
	var v trendsDetailView
	code := http.StatusOK
	if !known {
		v = buildTrendsUnavailable(parseTrendsQuery(r.URL.Query()))
		code = http.StatusNotFound
	} else {
		q, data := h.loadTrends(r)
		v = buildTrendsDetail(q, data, m)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := h.page(r, "trends_detail").ExecuteTemplate(w, "layout", v); err != nil {
		// The status line is already sent; the error text lands in the body.
		fmt.Fprint(w, err.Error())
	}
}
