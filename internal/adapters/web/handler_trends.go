package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// Verdicts of a change's before/after comparison.
const (
	VerdictBetter        = "better"
	VerdictNoClearChange = "no clear change yet"
)

// TrendsQuery is what the pickers select. Project and Workflow are empty for
// "all"; Days is 7, 30 or 90.
type TrendsQuery struct {
	Project  string
	Workflow string
	Days     int
	Changes  bool // the detail pages' Show changes toggle (changes=1)
}

// TrendsKPIs holds each KPI for the period and for the period before it.
type TrendsKPIs struct {
	PassRate, PassRatePrev                   float64 // 0..1
	HasPrev                                  bool    // the previous period had runs; false means PassRatePrev is not a real 0
	AttemptsPerPassed, AttemptsPerPassedPrev float64 // 0 when nothing passed
	MedianDuration, MedianDurationPrev       time.Duration
	TokensPerPassed, TokensPerPassedPrev     int // 0 when nothing passed
}

// TrendsDay is the pass rate of one day (0..1).
type TrendsDay struct {
	Date     time.Time
	PassRate float64
	NoData   bool // no run finished that day; the chart leaves the day out of the line
}

// TrendsChange is one edit of a prompt, script or workflow file and how the
// seven days before and after it compare.
type TrendsChange struct {
	File, OldRev, NewRev          string
	Title                         string // the commit's title; empty when not known
	Project                       string // console slug of the project; empty when not known
	At                            time.Time
	PassBefore, PassAfter         float64 // 0..1
	AttemptsBefore, AttemptsAfter float64
	TasksBefore, TasksAfter       int
	Verdict                       string // VerdictBetter or VerdictNoClearChange
}

// TrendsData is everything the Trends page draws.
type TrendsData struct {
	// Sample is true while the numbers are not from real runs; the page then
	// shows the "Sample data" pill.
	Sample    bool
	Projects  []string // picker options besides "All projects"
	Workflows []string // picker options besides "All workflows"
	KPIs      TrendsKPIs
	Days      []TrendsDay // oldest first, one per day of the period
	// Daily series of the Work cards, one point per day of Days: median task
	// duration in seconds, attempts per passed task and tokens per passed task.
	DurationSeries, AttemptsSeries, TokensSeries []TrendsPoint
	Changes                                      []TrendsChange

	// The lower sections. An empty slice or nil pointer means there is no
	// history for that section, and the page shows its empty state.
	Steps  []TrendsStep
	Agents []TrendsAgent
	// ByWorkflow is one row per workflow of the selection, for the by-workflow
	// panel of the Work detail pages.
	ByWorkflow []TrendsWorkflow
	// WorkFailed is set when the runs could not be read (as against there being
	// none); a Work detail page then offers "Try again".
	WorkFailed bool
	Capacity   *TrendsCapacity
	Host       *TrendsHost
	// CapacityFailed and HostFailed are set when the samples could not be read
	// (as against there being none); their cards then offer "Try again".
	CapacityFailed, HostFailed bool
	// CollectingSince is when the engine and host history started; zero when
	// unknown. The empty states of those two sections name it.
	CollectingSince time.Time
}

// TrendsPoint is one day of a series.
type TrendsPoint struct {
	Value  float64
	NoData bool // nothing recorded that day; the chart leaves it out of the line
}

// TrendsWorkflow is how one workflow of one project did in the period, and the
// value of each Work measure in the period before (the Prev fields).
type TrendsWorkflow struct {
	Project, Name                            string // Project is the console slug; empty when unknown
	Runs, Tasks                              int
	PassRate, PassRatePrev                   float64 // 0..1
	HasPrev                                  bool    // the previous period had runs; false means PassRatePrev is not a real 0
	Median, MedianPrev                       time.Duration
	AttemptsPerPassed, AttemptsPerPassedPrev float64 // 0 when nothing passed
	TokensPerPassed, TokensPerPassedPrev     int     // 0 when nothing passed
}

// TrendsStep is how one step of one workflow did in the period.
type TrendsStep struct {
	Project            string // console slug of the workflow's project; empty when unknown
	Workflow, Name     string
	Median, MedianPrev time.Duration // MedianPrev is 0 when it did not run before
	Trend              []TrendsPoint // median seconds per day, oldest first
	FailureRate        float64       // 0..1
	Tokens             int           // 0 when the step used none
	Attempts           int           // executions of the step in the period
	Retries            int           // executions that were not the first of their run: where retries started
}

// TrendsAgent is one agent's tokens per passed task, one point per day of
// TrendsData.Days.
type TrendsAgent struct {
	Name   string
	Tokens []TrendsPoint
}

// TrendsCapacity is the engine's load over the period. The series are daily,
// oldest first.
type TrendsCapacity struct {
	SlotLimit    int
	SlotsAlert   int           // threshold of the slots chart; 0 means SlotLimit
	QueueAlert   int           // threshold of the queue chart; 0 means SlotLimit
	SlotsBusy    []TrendsPoint // daily average
	SlotsAverage float64
	SlotsAtLimit float64       // share of the time every slot was busy, 0..1
	QueuePeaks   []TrendsPoint // daily peak
	QueuePeak    int
	QueueAverage float64
	Waits        []TrendsPoint // daily median wait, seconds
	WaitMedian   time.Duration
	WaitLongest  time.Duration
	WaitAlert    time.Duration
}

// TrendsHost is the machine's health over the period. The series are daily,
// oldest first; disk, CPU and memory are percentages.
type TrendsHost struct {
	Disk, CPU, Memory, Load []TrendsPoint

	DiskNow, MemoryNow   int     // percent used now
	DiskUnknown          bool    // no sample of the period could read the disk
	CPUAverage, CPUPeak  int     // percent
	LoadAverage, LoadMax float64 // load average

	DiskAlert, CPUAlert, MemoryAlert int     // percent
	LoadAlert                        float64 // default: the CPU core count
}

// TrendsProvider supplies the Trends page data. Without WithTrendsProvider the
// handler uses sampleTrends (see trends_sample.go).
type TrendsProvider interface {
	Trends(ctx context.Context, q TrendsQuery) TrendsData
}

// WithTrendsProvider overrides the Trends page data source.
func WithTrendsProvider(p TrendsProvider) HandlerOption {
	return func(h *Handler) { h.trends = p }
}

// WithHistoryStore overrides where the engine and host samples are read from.
func WithHistoryStore(s ports.HistoryStore) HandlerOption {
	return func(h *Handler) { h.samples = s }
}

// ---- view model ----

type trendsKPIView struct {
	Label, Value, Compare, Class string // Class: kpi-good, kpi-bad or kpi-flat
	Arrow                        string // decorative; the words carry the meaning
}

type trendsPick struct {
	Label   string
	Value   string
	Pressed bool
}

type trendsPicker struct {
	Action  string // the page the form submits to
	Name    string // query parameter
	Label   string
	Hidden  [][2]string // the other pickers' current values, kept on submit
	Options []trendsPick
}

type chartPoint struct{ X, Y string }

type chartTick struct{ X, Y, GY, Label, Anchor string } // GY: the gridline height of a Y tick

// chartMarker is one edit: a dashed line at its day, a numbered badge at the
// top of the line, and the legend entry the number points to.
type chartMarker struct {
	X, BadgeY, Num, Text, Date string
}

type trendsChartView struct {
	W, H                       int
	Label                      string
	Points                     string
	Dots                       []chartPoint
	YTicks                     []chartTick
	XTicks                     []chartTick
	Markers                    []chartMarker
	PlotL, PlotR, PlotT, PlotB string
}

type trendsView struct {
	Title         string
	Sample        bool
	PeriodLabel   string
	Pickers       []trendsPicker
	HeaderPickers bool // the Status header's Project and Group-by pickers; never set here
	Groups        []trendsCardGroup
	WorkflowHint  string
	Chart         trendsChartView
	// SampleNote and its link are the empty-history next action, shown with the pill.
	SampleNote, SampleHref, SampleLabel string
}

// loadTrends reads the data the query asks for. The option lists come from the
// data, so an unknown project or workflow in the address is dropped (shown as
// "all") and the data read again.
func (h *Handler) loadTrends(r *http.Request) (TrendsQuery, TrendsData) {
	p := h.trends
	if p == nil {
		p = liveTrends{store: h.store, captures: h.captures, history: h.history,
			samples: h.samples, hosts: h.thresholds.host(h.engineCfg.DiskAlertPercent, 0), limits: h.thresholds,
			fallback: sampleTrends{diskAlert: h.engineCfg.DiskAlertPercent, limits: h.thresholds}}
	}
	q := parseTrendsQuery(r.URL.Query())
	data := p.Trends(r.Context(), q)
	if (q.Project != "" && !contains(data.Projects, q.Project)) || (q.Workflow != "" && !contains(data.Workflows, q.Workflow)) {
		if !contains(data.Projects, q.Project) {
			q.Project = ""
		}
		if !contains(data.Workflows, q.Workflow) {
			q.Workflow = ""
		}
		data = p.Trends(r.Context(), q)
	}
	return q, data
}

func (h *Handler) handleTrends(w http.ResponseWriter, r *http.Request) {
	q, data := h.loadTrends(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.page(r, "trends").ExecuteTemplate(w, "layout", buildTrendsView(q, data)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func parseTrendsQuery(v url.Values) TrendsQuery {
	q := TrendsQuery{Project: v.Get("project"), Workflow: v.Get("workflow"), Days: 30, Changes: v.Get("changes") == "1"}
	switch n, _ := strconv.Atoi(v.Get("days")); n {
	case 7, 30, 90:
		q.Days = n
	}
	return q
}

func trendsPeriods() []int { return []int{7, 30, 90} }

func buildTrendsView(q TrendsQuery, d TrendsData) trendsView {
	v := trendsView{Title: "Trends", Sample: d.Sample}
	if d.Sample {
		v.SampleNote = "No finished runs yet, so these numbers are examples."
		v.SampleHref, v.SampleLabel = "/system", "Review project loops to start some"
	}

	v.Pickers = buildTrendsPickers(q, d, "/trends")
	v.PeriodLabel = trendsPeriodLabel(q, d)

	v.Groups = buildTrendsCards(q, d)
	v.WorkflowHint = "The Workflow picker narrows the Work cards. Engine and Host ignore it."

	v.Chart = buildTrendsChart(q.Days, d)
	return v
}

func trendsValues(q TrendsQuery) url.Values {
	v := url.Values{}
	if q.Project != "" {
		v.Set("project", q.Project)
	}
	if q.Workflow != "" {
		v.Set("workflow", q.Workflow)
	}
	v.Set("days", strconv.Itoa(q.Days))
	if q.Changes {
		v.Set("changes", "1")
	}
	return v
}

// kpiCard builds a card. higherIsBetter picks the good/bad class; the words
// "up from" and "down from" state the direction either way. period, when set,
// follows the previous value ("up from 71% in the 30 days before").
func kpiCard(label, value, prevText string, now, prev float64, higherIsBetter, zeroOK bool, period string) trendsKPIView {
	c := trendsKPIView{Label: label, Value: value, Class: "kpi-flat"}
	if !zeroOK && (prev == 0 || now == 0) {
		// Nothing to compare (no passes in one of the periods).
		c.Compare = "no earlier value to compare"
		if prev != 0 {
			c.Compare = "was " + prevText + " in the period before"
		}
		return c
	}
	var word string
	switch {
	case math.Abs(now-prev) < 1e-9 || value == prevText:
		word, c.Arrow = "same as", "="
	case now > prev:
		word, c.Arrow = "up from", "▲"
		c.Class = goodBad(higherIsBetter)
	default:
		word, c.Arrow = "down from", "▼"
		c.Class = goodBad(!higherIsBetter)
	}
	c.Compare = word + " " + prevText
	if period != "" {
		c.Compare += " " + period
	}
	return c
}

func goodBad(good bool) string {
	if good {
		return "kpi-good"
	}
	return "kpi-bad"
}

func pct(f float64) string { return fmt.Sprintf("%d%%", int(math.Round(f*100))) }

// dashZero shows a dash for a value that has no meaning without a pass.
func dashZero(f float64, s string) string {
	if f == 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return "—"
	}
	return s
}

func durText(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	s := int(d.Round(time.Second).Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	default:
		return fmt.Sprintf("%dh %02dm", s/3600, s%3600/60)
	}
}

func tokText(n int) string {
	switch {
	case n <= 0:
		return "—"
	case n < 1000:
		return strconv.Itoa(n)
	case n < 1_000_000:
		return fmt.Sprintf("%dk", int(math.Round(float64(n)/1000)))
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
}

func shortDate(t time.Time) string { return t.Format("Jan 2") }

// ---- chart ----

const (
	chartW, chartH                 = 720, 300
	chartL, chartR, chartT, chartB = 48, chartW - 16, 44, chartH - 32
)

func buildTrendsChart(days int, d TrendsData) trendsChartView {
	n := len(d.Days)
	// Markers first: their badge rows decide how much room the plot leaves above it.
	markers := layoutMarkers(d)
	rows := 1
	for _, m := range markers {
		rows = max(rows, m.row+1)
	}
	top := chartT + (rows-1)*badgeRow
	c := trendsChartView{W: chartW, H: chartH + top - chartT,
		PlotL: strconv.Itoa(chartL), PlotR: strconv.Itoa(chartR), PlotT: strconv.Itoa(top), PlotB: strconv.Itoa(chartB + top - chartT)}
	plotB := float64(chartB + top - chartT)
	y := func(v float64) float64 {
		v = math.Max(0, math.Min(1, v))
		return plotB - v*(plotB-float64(top))
	}
	x := func(i float64) float64 {
		if n < 2 {
			return chartL
		}
		return chartL + i*float64(chartR-chartL)/float64(n-1)
	}

	for _, p := range []int{0, 25, 50, 75, 100} {
		c.YTicks = append(c.YTicks, chartTick{X: strconv.Itoa(chartL - 8), Y: coord(y(float64(p)/100) + 4), GY: coord(y(float64(p) / 100)), Label: fmt.Sprintf("%d%%", p), Anchor: "end"})
	}
	hasData := false
	for _, day := range d.Days {
		hasData = hasData || !day.NoData
	}
	if n == 0 || !hasData {
		c.Label = fmt.Sprintf("Pass rate by day, last %d days: no finished runs.", days)
		return c
	}
	var pts []string
	for i, day := range d.Days {
		if day.NoData {
			continue
		}
		px, py := coord(x(float64(i))), coord(y(day.PassRate))
		pts = append(pts, px+","+py)
		c.Dots = append(c.Dots, chartPoint{X: px, Y: py})
	}
	c.Points = strings.Join(pts, " ")
	for _, i := range []int{0, (n - 1) / 2, n - 1} {
		anchor := "middle"
		if i == 0 {
			anchor = "start"
		} else if i == n-1 {
			anchor = "end"
		}
		if n == 1 {
			anchor = "middle"
		}
		c.XTicks = append(c.XTicks, chartTick{X: coord(x(float64(i))), Y: strconv.Itoa(c.H - 10), Label: shortDate(d.Days[i].Date), Anchor: anchor})
		if n <= 2 {
			break
		}
	}

	var edits []string
	for _, m := range markers {
		c.Markers = append(c.Markers, m.chartMarker)
		edits = append(edits, m.Text+" "+m.Date)
	}

	k := n / 3
	if k > 7 {
		k = 7
	}
	if k < 1 {
		k = 1
	}
	a, b := avgPass(d.Days[:k]), avgPass(d.Days[n-k:])
	var trend string
	switch {
	case b-a >= 0.02:
		trend = fmt.Sprintf("rose from %s to %s", pct(a), pct(b))
	case a-b >= 0.02:
		trend = fmt.Sprintf("fell from %s to %s", pct(a), pct(b))
	default:
		trend = fmt.Sprintf("stayed near %s", pct(b))
	}
	c.Label = fmt.Sprintf("Pass rate by day, %s to %s: %s.", shortDate(d.Days[0].Date), shortDate(d.Days[n-1].Date), trend)
	if len(edits) > 0 {
		c.Label += " Dashed markers show edits: " + strings.Join(edits, ", ") + "."
	}
	return c
}

// Badge geometry in chart units: a numbered circle sits on the dashed marker
// at the top of the plot. Badges closer than badgeGap sideways go on another
// row, so none overlaps; the legend under the chart carries the names.
const (
	badgeR   = 9
	badgeGap = 2*badgeR + 3
	badgeRow = 2*badgeR + 2
)

type placedMarker struct {
	chartMarker
	row int
}

// layoutMarkers numbers the edits inside the period, oldest first, and puts
// each badge on the first row where it clears the badges already there.
func layoutMarkers(d TrendsData) []placedMarker {
	n := len(d.Days)
	if n == 0 {
		return nil
	}
	first := d.Days[0].Date
	chs := append([]TrendsChange(nil), d.Changes...)
	sort.SliceStable(chs, func(i, j int) bool { return chs[i].At.Before(chs[j].At) })
	var rowX [][]float64
	var out []placedMarker
	for _, ch := range chs {
		off := ch.At.Sub(first).Hours() / 24
		if off < 0 || off > float64(n-1) {
			continue
		}
		mx := float64(chartL)
		if n >= 2 {
			mx = chartL + off*float64(chartR-chartL)/float64(n-1)
		}
		row := 0
		for ; row < len(rowX); row++ {
			free := true
			for _, ox := range rowX[row] {
				if math.Abs(ox-mx) < badgeGap {
					free = false
					break
				}
			}
			if free {
				break
			}
		}
		if row == len(rowX) {
			rowX = append(rowX, nil)
		}
		rowX[row] = append(rowX[row], mx)
		num := len(out) + 1
		out = append(out, placedMarker{row: row, chartMarker: chartMarker{
			X: coord(mx), Num: strconv.Itoa(num), Text: ch.File + " edited", Date: shortDate(ch.At),
			BadgeY: strconv.Itoa(badgeR + 2 + row*badgeRow),
		}})
	}
	return out
}

// avgPass averages the days that have data; 0 when none do.
func avgPass(ds []TrendsDay) float64 {
	var s float64
	var n int
	for _, d := range ds {
		if !d.NoData {
			s += d.PassRate
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return s / float64(n)
}

// buildTrendsPickers are the Project, Workflow and Period pickers of a Trends
// page that submits to action.
func buildTrendsPickers(q TrendsQuery, d TrendsData, action string) []trendsPicker {
	// Pickers. Each is its own GET form whose buttons set one parameter and
	// carry the others as hidden inputs, so it works without JavaScript.
	hidden := func(skip string) [][2]string {
		var h [][2]string
		if skip != "project" && q.Project != "" {
			h = append(h, [2]string{"project", q.Project})
		}
		if skip != "workflow" && q.Workflow != "" {
			h = append(h, [2]string{"workflow", q.Workflow})
		}
		if skip != "days" {
			h = append(h, [2]string{"days", strconv.Itoa(q.Days)})
		}
		if q.Changes {
			h = append(h, [2]string{"changes", "1"})
		}
		return h
	}
	proj := trendsPicker{Action: action, Name: "project", Label: "Project", Hidden: hidden("project"),
		Options: []trendsPick{{Label: "All projects", Pressed: q.Project == ""}}}
	for _, n := range d.Projects {
		proj.Options = append(proj.Options, trendsPick{Label: n, Value: n, Pressed: q.Project == n})
	}
	wf := trendsPicker{Action: action, Name: "workflow", Label: "Workflow", Hidden: hidden("workflow"),
		Options: []trendsPick{{Label: "All workflows", Pressed: q.Workflow == ""}}}
	for _, n := range d.Workflows {
		wf.Options = append(wf.Options, trendsPick{Label: n, Value: n, Pressed: q.Workflow == n})
	}
	per := trendsPicker{Action: action, Name: "days", Label: "Period", Hidden: hidden("days")}
	for _, n := range trendsPeriods() {
		per.Options = append(per.Options, trendsPick{Label: fmt.Sprintf("%d days", n), Value: strconv.Itoa(n), Pressed: q.Days == n})
	}
	return []trendsPicker{proj, wf, per}
}

func trendsPeriodLabel(q TrendsQuery, d TrendsData) string {
	label := fmt.Sprintf("Last %d days, compared with the %d days before", q.Days, q.Days)
	if len(d.Days) > 0 {
		label = fmt.Sprintf("%s to %s, compared with the %d days before",
			shortDate(d.Days[0].Date), shortDate(d.Days[len(d.Days)-1].Date), q.Days)
	}
	return label
}
