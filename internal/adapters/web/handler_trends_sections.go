package web

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// View model of the Trends page's lower sections: step performance, tokens by
// agent, engine capacity and host. Each section is built only from what
// TrendsData holds; with nothing it renders its own empty state.

type trendsEmptyView struct{ Text, Href, Link string }

type trendsSpark struct {
	W, H          int
	Points, Label string
}

type trendsStepView struct {
	Name, Median, Change, ChangeClass string
	Failure, Tokens                   string
	Spark                             trendsSpark
}

type trendsStepGroup struct {
	Workflow string // heading; empty when one workflow is picked
	Rows     []trendsStepView
}

type trendsAgentLine struct {
	Name, Legend, Colour, Dash, Points string
}

type trendsAgentsView struct {
	W, H           int
	Label          string
	PlotL, PlotR   string
	YTicks, XTicks []chartTick
	Lines          []trendsAgentLine
}

type trendsMetricChart struct {
	W, H                      int
	Points, ThresholdY, Label string
}

type trendsMetricView struct {
	Name, Kind, Reading, Threshold, Note string
	Chart                                trendsMetricChart
}

type trendsLowerView struct {
	StepsSub, PeriodSub, SparkHead                    string
	StepGroups                                        []trendsStepGroup
	Agents                                            *trendsAgentsView
	Capacity, Host                                    []trendsMetricView
	StepsEmpty, AgentsEmpty, CapacityEmpty, HostEmpty trendsEmptyView
}

func buildTrendsLower(q TrendsQuery, d TrendsData) trendsLowerView {
	scope := "all workflows"
	if q.Workflow != "" {
		scope = q.Workflow + " workflow"
	}
	v := trendsLowerView{
		StepsSub:      fmt.Sprintf("%s, last %d days against the %d before", scope, q.Days, q.Days),
		PeriodSub:     fmt.Sprintf("last %d days", q.Days),
		SparkHead:     fmt.Sprintf("%d-day trend", q.Days),
		StepsEmpty:    trendsEmptyView{"Step history is still being collected.", "/system", "Review project loops"},
		AgentsEmpty:   trendsEmptyView{"Token history by agent is still being collected.", "/system", "Review project loops"},
		CapacityEmpty: trendsEmptyView{"Engine capacity history is still being collected.", "/", "See what is running now"},
		HostEmpty:     trendsEmptyView{"Host history is still being collected.", "/system", "See current host readings"},
	}
	if !d.CollectingSince.IsZero() {
		since := d.CollectingSince.Format("Jan 2, 2006 at 15:04")
		v.CapacityEmpty.Text = "Engine capacity history is still being collected, since " + since + "."
		v.HostEmpty.Text = "Host history is still being collected, since " + since + "."
	}
	v.StepGroups = buildStepGroups(q, d.Steps)
	v.Agents = buildAgentsChart(q.Days, d)
	if c := d.Capacity; c != nil {
		v.Capacity = buildCapacityCards(q.Days, *c)
	}
	if h := d.Host; h != nil {
		v.Host = buildHostCards(q.Days, *h)
	}
	return v
}

// ---- step performance ----

// stepChange is the Change pill: 10% or more slower or faster is called out,
// anything less (or no earlier time to compare) is not.
func stepChange(now, prev time.Duration) (text, class string) {
	if prev > 0 && now > 0 {
		diff := now - prev
		n := int(math.Round(math.Abs(float64(diff)) * 100 / float64(prev)))
		switch {
		case diff*10 >= prev:
			return fmt.Sprintf("+%d%% slower", n), "p-warn"
		case -diff*10 >= prev:
			return fmt.Sprintf("%d%% faster", n), "p-ok"
		}
	}
	return "no clear change", "p-mute"
}

// buildStepGroups keeps the steps in the order given and, for all workflows,
// groups them under their workflow in order of first appearance.
func buildStepGroups(q TrendsQuery, steps []TrendsStep) []trendsStepGroup {
	var groups []trendsStepGroup
	index := map[string]int{}
	for _, s := range steps {
		key := ""
		if q.Workflow == "" {
			key = s.Workflow
		}
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, trendsStepGroup{Workflow: key})
		}
		change, class := stepChange(s.Median, s.MedianPrev)
		label := fmt.Sprintf("%s median time over the last %d days: %s, %s.", s.Name, q.Days, durText(s.Median), change)
		groups[i].Rows = append(groups[i].Rows, trendsStepView{
			Name: s.Name, Median: durText(s.Median), Change: change, ChangeClass: class,
			Failure: pct(s.FailureRate), Tokens: tokText(s.Tokens),
			Spark: buildSpark(s.Trend, label),
		})
	}
	return groups
}

func buildSpark(series []TrendsPoint, label string) trendsSpark {
	const w, h = 110, 24
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, p := range series {
		if !p.NoData {
			lo, hi = math.Min(lo, p.Value), math.Max(hi, p.Value)
		}
	}
	y := func(v float64) float64 {
		if hi <= lo {
			return h / 2
		}
		return h - 2 - (v-lo)/(hi-lo)*(h-4)
	}
	return trendsSpark{W: w, H: h, Label: label, Points: seriesPoints(series, 2, w-2, y)}
}

// seriesPoints is a polyline's points for a daily series between x = left and
// right, skipping days with no data. A single reading is drawn as a short dash,
// since a one-point polyline is invisible.
func seriesPoints(series []TrendsPoint, left, right float64, y func(float64) float64) string {
	var pts []string
	var lastX, lastY float64
	for i, p := range series {
		if p.NoData {
			continue
		}
		lastX = (left + right) / 2
		if len(series) > 1 {
			lastX = left + float64(i)*(right-left)/float64(len(series)-1)
		}
		lastY = y(p.Value)
		pts = append(pts, coord(lastX)+","+coord(lastY))
	}
	if len(pts) == 1 {
		pts = []string{coord(lastX-2) + "," + coord(lastY), coord(lastX+2) + "," + coord(lastY)}
	}
	return strings.Join(pts, " ")
}

func coord(v float64) string { return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64) }

// ---- tokens by agent ----

// claude and codex keep the design's pair. Further agents take these colours
// and dash patterns in turn, so each differs from the pair in both. The five
// colours pass an all-pairs colour-blind check on the panel colour, and the 3
// colours and 4 patterns give 12 distinct further lines.
var (
	agentColours      = map[string]string{"claude": "#338ced", "codex": "#e76624"}
	extraAgentColours = []string{"#e0c341", "#7fd4ff", "#a83a8c"}
	extraAgentDashes  = []string{"8 4", "2 3", "10 3 2 3", "14 4"}
)

// agentRank orders the legend: claude, codex, others by name, unknown last.
func agentRank(name string) int {
	switch name {
	case "claude":
		return 0
	case "codex":
		return 1
	case "unknown":
		return 3
	}
	return 2
}

// niceCeil is the top of a y axis with four equal, round intervals.
func niceCeil(max float64) float64 {
	if max <= 0 {
		return 4
	}
	step := max / 4
	mag := math.Pow(10, math.Floor(math.Log10(step)))
	for _, m := range []float64{1, 2, 3, 5, 10} {
		if step <= m*mag {
			return 4 * m * mag
		}
	}
	return 40 * mag
}

// buildAgentsChart returns nil when no agent has a reading.
func buildAgentsChart(days int, d TrendsData) *trendsAgentsView {
	const w, h = 720, 240
	const l, r, t, b = 48, w - 16, 12, h - 32

	var agents []TrendsAgent
	now := map[string]int{}
	var max float64
	for _, a := range d.Agents {
		has := false
		for _, p := range a.Tokens {
			if !p.NoData {
				has = true
				now[a.Name] = int(math.Round(p.Value))
				max = math.Max(max, p.Value)
			}
		}
		if has {
			agents = append(agents, a)
		}
	}
	if len(agents) == 0 {
		return nil
	}
	sort.SliceStable(agents, func(i, j int) bool {
		ri, rj := agentRank(agents[i].Name), agentRank(agents[j].Name)
		if ri != rj {
			return ri < rj
		}
		return agents[i].Name < agents[j].Name
	})

	top := niceCeil(max)
	y := func(v float64) float64 { return b - v/top*(b-t) }
	c := &trendsAgentsView{W: w, H: h, PlotL: strconv.Itoa(l), PlotR: strconv.Itoa(r)}
	for i := 0; i <= 4; i++ {
		val := top * float64(i) / 4
		label := "0"
		if i > 0 {
			label = tokText(int(val))
		}
		c.YTicks = append(c.YTicks, chartTick{X: strconv.Itoa(l - 8), Y: coord(y(val) + 4), GY: coord(y(val)), Label: label, Anchor: "end"})
	}
	if n := len(d.Days); n > 1 {
		for _, tick := range []struct {
			i      int
			anchor string
		}{{0, "start"}, {(n - 1) / 2, "middle"}, {n - 1, "end"}} {
			x := l + float64(tick.i)*(r-l)/float64(n-1)
			c.XTicks = append(c.XTicks, chartTick{X: coord(x), Y: strconv.Itoa(h - 10), Label: shortDate(d.Days[tick.i].Date), Anchor: tick.anchor})
		}
	}

	var facts []string
	extra := 0
	for _, a := range agents {
		line := trendsAgentLine{Name: a.Name, Colour: agentColours[a.Name],
			Legend: fmt.Sprintf("%s · %s now", a.Name, tokText(now[a.Name])),
			Points: seriesPoints(a.Tokens, l, r, y)}
		if line.Colour == "" {
			line.Colour = extraAgentColours[extra%len(extraAgentColours)]
			line.Dash = extraAgentDashes[extra%len(extraAgentDashes)]
			extra++
		}
		c.Lines = append(c.Lines, line)
		facts = append(facts, fmt.Sprintf("%s %s", a.Name, tokText(now[a.Name])))
	}
	c.Label = fmt.Sprintf("Tokens per passed task by agent over the last %d days. Latest: %s.", days, strings.Join(facts, ", "))
	return c
}

// ---- engine capacity and host ----

// metricChart draws a daily series from zero with the threshold as a dotted
// line. The scale always holds both, with some headroom.
func metricChart(series []TrendsPoint, threshold float64, label string) trendsMetricChart {
	const w, h = 300, 90
	top := threshold
	for _, p := range series {
		if !p.NoData {
			top = math.Max(top, p.Value)
		}
	}
	if top <= 0 {
		top = 1
	}
	top *= 1.1
	y := func(v float64) float64 { return h - 2 - v/top*(h-4) }
	return trendsMetricChart{W: w, H: h, Label: label,
		ThresholdY: coord(y(threshold)), Points: seriesPoints(series, 2, w-2, y)}
}

// shortWait is durText without a zero seconds part ("14m", not "14m 00s"), and
// "0s" when no run waited.
func shortWait(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	return strings.TrimSuffix(durText(d), " 00s")
}

func against(value, threshold float64) string {
	switch {
	case value > threshold:
		return "above"
	case value < threshold:
		return "below"
	}
	return "at"
}

func buildCapacityCards(days int, c TrendsCapacity) []trendsMetricView {
	card := func(name, kind, reading, threshold, note string, series []TrendsPoint, at float64) trendsMetricView {
		label := fmt.Sprintf("%s, %s over the last %d days: %s. The dotted line is the %s.", name, kind, days, reading, threshold)
		return trendsMetricView{Name: name, Kind: kind, Reading: reading, Note: note,
			Threshold: "Dotted line: " + threshold, Chart: metricChart(series, at, label)}
	}
	// threshold is the slot limit unless [daemon] sets another.
	threshold := func(alert int) (string, float64) {
		if alert <= 0 || alert == c.SlotLimit {
			return fmt.Sprintf("slot limit of %d", c.SlotLimit), float64(c.SlotLimit)
		}
		return fmt.Sprintf("alert threshold of %d", alert), float64(alert)
	}
	slotsText, slotsAt := threshold(c.SlotsAlert)
	queueText, queueAt := threshold(c.QueueAlert)
	return []trendsMetricView{
		card("Slots busy", "daily average",
			fmt.Sprintf("%.1f of %d, at the limit %s of the time", c.SlotsAverage, c.SlotLimit, pct(c.SlotsAtLimit)),
			slotsText, "Time at the limit is time when no further run could start.",
			c.SlotsBusy, slotsAt),
		card("Queue depth", "daily peak",
			fmt.Sprintf("%d, average %.1f", c.QueuePeak, c.QueueAverage),
			queueText, "Runs waiting for a slot: a queue that stays up means work arrives faster than it finishes.",
			c.QueuePeaks, queueAt),
		card("Wait for a slot", "median",
			fmt.Sprintf("%s, longest %s", shortWait(c.WaitMedian), shortWait(c.WaitLongest)),
			shortWait(c.WaitAlert)+" wait threshold", "How long a run sat in the queue before it could start.",
			c.Waits, c.WaitAlert.Seconds()),
	}
}

func buildHostCards(days int, h TrendsHost) []trendsMetricView {
	percent := func(name, kind string, value, alert int, series []TrendsPoint, extra string) trendsMetricView {
		label := fmt.Sprintf("%s %d%%%s over the last %d days, %s the %d%% alert threshold.",
			name, value, extra, days, against(float64(value), float64(alert)), alert)
		return trendsMetricView{Name: name, Kind: kind, Reading: fmt.Sprintf("%d%%", value),
			Threshold: fmt.Sprintf("alert at %d%%", alert) + extra, Chart: metricChart(series, float64(alert), label)}
	}
	load := strconv.FormatFloat(h.LoadAlert, 'f', -1, 64)
	disk := percent("Disk used", "now", h.DiskNow, h.DiskAlert, h.Disk, "")
	if h.DiskUnknown {
		disk.Reading = "unknown"
		disk.Chart.Label = fmt.Sprintf("Disk used unknown over the last %d days: the host cannot read disk usage.", days)
	}
	return []trendsMetricView{
		disk,
		percent("CPU", "daily average", h.CPUAverage, h.CPUAlert, h.CPU, fmt.Sprintf(" (peak %d%%)", h.CPUPeak)),
		percent("Memory used", "now", h.MemoryNow, h.MemoryAlert, h.Memory, ""),
		{Name: "Load", Kind: "daily average", Reading: fmt.Sprintf("%.1f", h.LoadAverage),
			Threshold: fmt.Sprintf("alert at %s (peak %.1f)", load, h.LoadMax),
			Chart: metricChart(h.Load, h.LoadAlert, fmt.Sprintf(
				"Load daily average %.1f (peak %.1f) over the last %d days, %s the alert threshold of %s.",
				h.LoadAverage, h.LoadMax, days, against(h.LoadAverage, h.LoadAlert), load))},
	}
}
