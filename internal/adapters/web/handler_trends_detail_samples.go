package web

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// The detail pages /trends/capacity and /trends/{disk,cpu,memory,load}. Which
// measures have a page is the set of Measure constants (handler_trends_cards.go),
// the same ones the overview cards link with.

// WithTrendsClock sets the clock of the Trends detail pages.
func WithTrendsClock(now func() time.Time) HandlerOption {
	return func(h *Handler) { h.clock = now }
}

func (h *Handler) trendsNow() time.Time {
	if h.clock != nil {
		return h.clock()
	}
	return time.Now()
}

// detailMeasure reports whether m has a detail page built from history samples.
func detailMeasure(m Measure) bool { return m == MeasureCapacity || m.isHost() }

// detailTitle is the heading and breadcrumb of a measure's page.
func detailTitle(m Measure) string {
	switch m {
	case MeasureCapacity:
		return "Engine capacity"
	case MeasureDisk:
		return "Disk used"
	case MeasureCPU:
		return "CPU"
	case MeasureMemory:
		return "Memory used"
	case MeasureLoad:
		return "Load average"
	}
	return string(m)
}

type detailPanel struct {
	Key, Title, Sub string
	Chart           detailChart
	Note            string
}

type detailRow struct {
	Name, Slots, AtLimit, Polls, Wait string
}

type detailBreakdownRow struct{ Label, Size string }

type samplesDetailView struct {
	Title         string // "Trends", for the nav
	HeaderPickers bool   // the Status header's pickers; never set here
	Heading       string
	Measure       Measure
	State         string // ok, empty or error
	Message       string // the empty and error text
	ActionLabel   string
	ActionHref    string
	Action        string // the pickers' form action
	Pickers       []trendsPicker
	PeriodLabel   string
	TrendsHref    string

	Changes *changesView  // the Show changes toggle; nil on Host pages
	Panels  []detailPanel // the charts, in order
	// Capacity.
	Rows     []detailRow
	ShowRows bool
	// Host: the Now panel.
	Now, NowNote string
	AvgPeak      string
	// Disk breakdown.
	Breakdown      []detailBreakdownRow
	BreakdownError string
	ShowBreakdown  bool
	RetainedHref   string
}

// handleSamplesDetail renders the page of a measure read from history samples.
func (h *Handler) handleSamplesDetail(w http.ResponseWriter, r *http.Request, m Measure) {
	q := parseTrendsQuery(r.URL.Query())
	v := samplesDetailView{Title: "Trends", Measure: m, Heading: detailTitle(m), Action: "/trends/" + string(m),
		TrendsHref: "/trends?" + url.Values{"days": {strconv.Itoa(q.Days)}}.Encode()}
	h.fillTrendsDetail(r.Context(), &v, m, q)
	if m == MeasureCapacity && v.State == "ok" && len(v.Panels) > 0 {
		var cs []TrendsChange
		if q.Changes {
			_, data := h.loadTrends(r)
			cs = data.Changes
		}
		first := startOfDay(h.trendsNow()).AddDate(0, 0, -(q.Days - 1))
		q.Workflow = "" // capacity has no workflow picker
		var marks []changeMark
		v.Changes, marks = buildChanges(q, cs, first, q.Days, dL, dR)
		v.Panels[0].Chart.Changes = marks
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.pages["trends_detail_samples"].ExecuteTemplate(w, "layout", v); err != nil {
		log.Printf("web: trends detail: %v", err)
	}
}

// fillTrendsDetail reads the samples and fills the page for m.
func (h *Handler) fillTrendsDetail(ctx context.Context, v *samplesDetailView, m Measure, q TrendsQuery) {
	now := h.trendsNow()
	var samples []domain.HistorySample
	if h.samples != nil {
		end := startOfDay(now).AddDate(0, 0, 1)
		var err error
		// Twice the period: the poll line's change is against the period before.
		samples, err = h.samples.Samples(ctx, end.AddDate(0, 0, -2*q.Days), end)
		if err != nil {
			log.Printf("web: trends detail %s: reading history samples: %v", m, err)
			v.State, v.Message = "error", "Could not load this measure."
			v.ActionLabel, v.ActionHref = "Try again", cardHref(q, m)
			h.detailPickers(v, m, q, nil)
			return
		}
	}

	var dirs []string
	seen := map[string]bool{}
	for _, s := range samples {
		for _, p := range s.Projects {
			if !seen[p.ProjectDir] {
				seen[p.ProjectDir] = true
				dirs = append(dirs, p.ProjectDir)
			}
		}
	}
	sort.Strings(dirs)
	slugs := projectSlugs(dirs)
	dirOf := map[string]string{}
	var projects []string
	for _, d := range dirs {
		dirOf[slugs[d]] = d
		projects = append(projects, slugs[d])
	}
	sort.Strings(projects)
	if m != MeasureCapacity || dirOf[q.Project] == "" {
		q.Project = "" // an unknown project means all, as on the overview
	}
	h.detailPickers(v, m, q, projects)
	v.PeriodLabel = fmt.Sprintf("Last %d days, compared with the %d days before", q.Days, q.Days)
	if m.isHost() {
		v.PeriodLabel = fmt.Sprintf("Last %d days", q.Days)
	}
	first := startOfDay(now).AddDate(0, 0, -(q.Days - 1))

	switch {
	case m == MeasureCapacity:
		c := computeCapacityDetail(samples, dirOf[q.Project], now, q.Days)
		if c == nil {
			h.detailEmpty(ctx, v, m)
			return
		}
		h.thresholds.capacity(c.TrendsCapacity)
		h.buildCapacityView(v, c, q, first, slugs)
	default:
		d := computeHostDetail(samples, m, h.thresholds.host(h.engineCfg.DiskAlertPercent, 0), now, q.Days)
		if d == nil {
			h.detailEmpty(ctx, v, m)
			return
		}
		buildHostView(v, d, q, first)
		if m == MeasureDisk {
			h.fillBreakdown(ctx, v)
		}
	}
	v.State = "ok"
}

func (h *Handler) detailEmpty(ctx context.Context, v *samplesDetailView, m Measure) {
	v.State = "empty"
	v.Message = "History is still being collected"
	if h.samples != nil {
		if since, err := h.samples.CollectingSince(ctx); err == nil && !since.IsZero() {
			v.Message += ", since " + since.Format("Jan 2, 2006 at 15:04")
		}
	}
	v.Message += "."
	v.ActionLabel, v.ActionHref = "See what is running now", "/"
	if m.isHost() {
		v.ActionLabel, v.ActionHref = "See current host readings", "/system"
	}
}

// detailPickers builds the pickers: Project (capacity only) and Period. Host
// measures have only the period.
func (h *Handler) detailPickers(v *samplesDetailView, m Measure, q TrendsQuery, projects []string) {
	hidden := func(skip string) [][2]string {
		var out [][2]string
		if skip != "project" && q.Project != "" && m == MeasureCapacity {
			out = append(out, [2]string{"project", q.Project})
		}
		if skip != "days" {
			out = append(out, [2]string{"days", strconv.Itoa(q.Days)})
		}
		if q.Changes && m == MeasureCapacity {
			out = append(out, [2]string{"changes", "1"})
		}
		return out
	}
	if m == MeasureCapacity {
		proj := trendsPicker{Name: "project", Label: "Project", Hidden: hidden("project"),
			Options: []trendsPick{{Label: "All projects", Pressed: q.Project == ""}}}
		for _, n := range projects {
			proj.Options = append(proj.Options, trendsPick{Label: n, Value: n, Pressed: q.Project == n})
		}
		v.Pickers = append(v.Pickers, proj)
	}
	per := trendsPicker{Name: "days", Label: "Period", Hidden: hidden("days")}
	for _, n := range trendsPeriods() {
		per.Options = append(per.Options, trendsPick{Label: fmt.Sprintf("%d days", n), Value: strconv.Itoa(n), Pressed: q.Days == n})
	}
	v.Pickers = append(v.Pickers, per)
}

// change says how now compares with an earlier value: "up from 78% on Nov 14".
func change(now, then float64, format func(float64) string, when string) string {
	switch {
	case format(now) == format(then):
		return "same as " + format(then) + " " + when
	case now > then:
		return "up from " + format(then) + " " + when
	}
	return "down from " + format(then) + " " + when
}

func fmtOne(v float64) string { return fmt.Sprintf("%.1f", v) }

func (h *Handler) buildCapacityView(v *samplesDetailView, c *capacityDetail, q TrendsQuery, first time.Time, slugs map[string]string) {
	period := fmt.Sprintf("in the %d days before", q.Days)
	pollChange := "no earlier value to compare"
	if c.PollPrevKnown {
		pollChange = change(c.PollAverage, c.PollPrevAverage, fmtOne, period)
	}
	limit := float64(c.SlotLimit)
	slotsAlert := limit
	slotText := fmt.Sprintf("Slot limit %d", c.SlotLimit)
	if c.SlotsAlert > 0 {
		slotsAlert, slotText = float64(c.SlotsAlert), fmt.Sprintf("Slots alert at %d", c.SlotsAlert)
	}
	label := fmt.Sprintf("Slots busy averaged %.1f of %d, at the limit %s of the time. Runs waiting at a poll step, the dashed line, averaged %.1f, peak %d, %s.",
		c.SlotsAverage, c.SlotLimit, pct(c.SlotsAtLimit), c.PollAverage, c.PollPeak, pollChange)
	top := math.Max(slotsAlert, math.Max(maxValue(c.SlotsBusy), maxValue(c.Polls)))
	main := buildDetailChart([]chartSeries{
		{Name: "Slots busy", Class: "a", Points: c.SlotsBusy},
		{Name: "Waiting at a poll step", Class: "b", Dash: dashPoll, Points: c.Polls},
	}, first, &slotsAlert, slotText, chartAxis{Top: niceTop(top), Format: fmtCount}, label)
	v.Panels = append(v.Panels, detailPanel{Key: "slots-polls", Title: "Slots busy and polls", Sub: "daily average", Chart: main,
		Note: fmt.Sprintf("Waiting at a poll step: average %.1f, peak %d (%s). A run at a poll step holds no slot, so these runs are not counted in slots busy.",
			c.PollAverage, c.PollPeak, pollChange)})

	queueAlert := limit
	if c.QueueAlert > 0 {
		queueAlert = float64(c.QueueAlert)
	}
	queueLabel := fmt.Sprintf("Queue depth, daily peak %d, average %.1f", c.QueuePeak, c.QueueAverage)
	v.Panels = append(v.Panels, detailPanel{Key: "queue", Title: "Queue depth",
		Sub: fmt.Sprintf("daily peak %d, average %.1f", c.QueuePeak, c.QueueAverage),
		Chart: buildDetailChart([]chartSeries{{Name: "Queue depth", Class: "a", Points: c.QueuePeaks}}, first, &queueAlert,
			fmt.Sprintf("Queue alert at %s", fmtCount(queueAlert)), chartAxis{Top: niceTop(math.Max(queueAlert, maxValue(c.QueuePeaks))), Format: fmtCount}, queueLabel)})

	wait := c.WaitAlert.Seconds()
	waitLabel := fmt.Sprintf("Wait for a slot, median %s, longest %s, alert at %s", shortWait(c.WaitMedian), shortWait(c.WaitLongest), shortWait(c.WaitAlert))
	v.Panels = append(v.Panels, detailPanel{Key: "wait", Title: "Wait for a slot",
		Sub: fmt.Sprintf("median %s, longest %s", shortWait(c.WaitMedian), shortWait(c.WaitLongest)),
		Chart: buildDetailChart([]chartSeries{{Name: "Median wait", Class: "a", Points: c.Waits}}, first, &wait,
			"Alert at "+shortWait(c.WaitAlert), chartAxis{Top: niceTop(math.Max(wait, maxValue(c.Waits))), Format: fmtSeconds}, waitLabel)})

	v.ShowRows = true
	for _, p := range c.Projects {
		v.Rows = append(v.Rows, detailRow{Name: slugs[p.Dir],
			Slots:   fmt.Sprintf("%.1f of %d", p.SlotsAverage, p.SlotLimit),
			AtLimit: pct(p.AtLimit),
			Polls:   fmt.Sprintf("%.1f / %d", p.PollAverage, p.PollPeak),
			Wait:    shortWait(p.WaitMedian)})
	}
}

func buildHostView(v *samplesDetailView, d *hostDetail, q TrendsQuery, first time.Time) {
	format := fmtPercent
	if d.Measure == MeasureLoad {
		format = fmtOne
	}
	axis := chartAxis{Format: format}
	if d.Measure != MeasureLoad {
		axis.Top = 100
	} else {
		axis.Top = niceTop(math.Max(d.Alert, maxValue(d.Series)))
	}
	title := detailTitle(d.Measure)
	var thr *float64
	thrText := ""
	if d.HasAlert {
		thr = &d.Alert
		thrText = "Alert at " + format(d.Alert)
		if d.Measure == MeasureLoad {
			thrText = "Alert at " + format(d.Alert) + " (CPU cores)"
		}
	}
	if !d.Known {
		v.Now, v.NowNote = "unknown", "The host cannot read disk usage."
		v.Panels = append(v.Panels, detailPanel{Key: "now", Title: "Now",
			Chart: buildDetailChart([]chartSeries{{Name: title, Class: "a", Points: d.Series}}, first, thr, thrText, axis,
				title+": the host cannot read disk usage")})
		return
	}
	v.Now = format(d.Now)
	alertText := ""
	if d.HasAlert {
		alertText = against(d.Now, d.Alert) + " the " + format(d.Alert) + " alert"
	}
	since := change(d.Now, d.First, format, "on "+shortDate(d.FirstDay))
	if daysWithData(d.Series) < 2 {
		since = "no earlier day to compare"
	}
	v.NowNote = since
	if alertText != "" {
		v.NowNote = alertText + " · " + since
	}
	v.AvgPeak = fmt.Sprintf("Daily average %s, peak %s", format(d.Average), format(d.Peak))
	label := fmt.Sprintf("%s %s", title, v.Now)
	if d.HasAlert {
		label += ", " + against(d.Now, d.Alert) + " the alert threshold"
	}
	label += ", " + since
	v.Panels = append(v.Panels, detailPanel{Key: "now", Title: "Now",
		Chart: buildDetailChart([]chartSeries{{Name: title, Class: "a", Points: d.Series}}, first, thr, thrText, axis, label)})
}

// fillBreakdown lists what the disk is used for, from the same source as the
// System page's Host panel.
func (h *Handler) fillBreakdown(ctx context.Context, v *samplesDetailView) {
	v.ShowBreakdown = true
	v.RetainedHref = "/system#retained"
	res, err := h.hostResources.HostResources(ctx)
	if err != nil {
		log.Printf("web: trends detail: reading host resources: %v", err)
		v.BreakdownError = "Could not read what the disk is used for."
		return
	}
	v.Breakdown = []detailBreakdownRow{
		{"Docker images", formatSize(res.ImagesBytes)},
		{"Retained containers", formatSize(res.ContainersBytes)},
		{"Run logs", formatSize(res.RunLogsBytes)},
		{"cloche.db", formatSize(res.DatabaseBytes)},
	}
}

func daysWithData(series []TrendsPoint) int {
	n := 0
	for _, p := range series {
		if !p.NoData {
			n++
		}
	}
	return n
}
