package web

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// The Trends overview is a grid of cards, one per measure, under the headings
// Work, Engine and Host. buildTrendsCards is a pure function of TrendsData, so
// every card's text, link, state and label is testable without an engine; the
// template only loops over its result.

// Measure names a card and the detail page /trends/{measure} it links to.
// The detail pages (L2 and L3) use the same constants.
type Measure string

const (
	MeasurePassRate Measure = "pass-rate"
	MeasureDuration Measure = "duration"
	MeasureAttempts Measure = "attempts"
	MeasureTokens   Measure = "tokens"
	MeasureCapacity Measure = "capacity"
	MeasureDisk     Measure = "disk"
	MeasureCPU      Measure = "cpu"
	MeasureMemory   Measure = "memory"
	MeasureLoad     Measure = "load"
)

// trendsGroups is the one list of measures: card order and heading.
var trendsGroups = []struct {
	Heading  string
	Measures []Measure
}{
	{"Work", []Measure{MeasurePassRate, MeasureDuration, MeasureAttempts, MeasureTokens}},
	{"Engine", []Measure{MeasureCapacity}},
	{"Host", []Measure{MeasureDisk, MeasureCPU, MeasureMemory, MeasureLoad}},
}

// TrendsCardState is what a card shows.
type TrendsCardState string

const (
	CardOK    TrendsCardState = "ok"
	CardEmpty TrendsCardState = "empty" // nothing recorded in the period
	CardError TrendsCardState = "error" // the source could not be read
)

// isHost reports whether the card ignores the Project and Workflow pickers.
func (m Measure) isHost() bool {
	return m == MeasureDisk || m == MeasureCPU || m == MeasureMemory || m == MeasureLoad
}

type trendsCardChart struct {
	W, H       int
	Points     string
	ThresholdY string // empty when the card has no threshold
}

type trendsCardView struct {
	Measure        Measure
	Label          string
	Value, Compare string
	Class, Arrow   string // Class: kpi-good, kpi-bad or kpi-flat
	State          TrendsCardState
	Chart          trendsCardChart
	AriaLabel      string // the chart's text alternative
	LinkLabel      string // "See breakdown of <label>"
	Href           string // the detail page; empty when the card has none (error)
	ActionLabel    string // the next action of an empty or failed card
	ActionHref     string
	GoText         string // the link's own words under the chart
}

type trendsCardGroup struct {
	Heading string
	Cards   []trendsCardView
}

const cardW, cardH = 200, 50

func buildTrendsCards(q TrendsQuery, d TrendsData) []trendsCardGroup {
	var groups []trendsCardGroup
	for _, g := range trendsGroups {
		grp := trendsCardGroup{Heading: g.Heading}
		for _, m := range g.Measures {
			c := buildCard(q, d, m)
			c.Href = cardHref(q, m)
			c.LinkLabel = "See breakdown of " + c.Label
			if c.State == CardError {
				c.Href = ""
			}
			grp.Cards = append(grp.Cards, c)
		}
		groups = append(groups, grp)
	}
	return groups
}

func cardHref(q TrendsQuery, m Measure) string {
	v := url.Values{}
	if !m.isHost() {
		if q.Project != "" {
			v.Set("project", q.Project)
		}
		if q.Workflow != "" {
			v.Set("workflow", q.Workflow)
		}
	}
	v.Set("days", strconv.Itoa(q.Days))
	return "/trends/" + string(m) + "?" + v.Encode()
}

func buildCard(q TrendsQuery, d TrendsData, m Measure) trendsCardView {
	switch m {
	case MeasurePassRate, MeasureDuration, MeasureAttempts, MeasureTokens:
		return workCard(q, d, m)
	case MeasureCapacity:
		return capacityCard(q, d)
	}
	return hostCard(q, d, m)
}

// ---- work ----

func workCard(q TrendsQuery, d TrendsData, m Measure) trendsCardView {
	k := d.KPIs
	period := fmt.Sprintf("in the %d days before", q.Days)
	var kc trendsKPIView
	var c trendsCardView
	var series []TrendsPoint
	switch m {
	case MeasurePassRate:
		if k.HasPrev {
			kc = kpiCard("Pass rate", pct(k.PassRate), pct(k.PassRatePrev), k.PassRate, k.PassRatePrev, true, true, period)
		} else {
			kc = trendsKPIView{Label: "Pass rate", Value: pct(k.PassRate), Class: "kpi-flat", Compare: "no earlier value to compare"}
		}
		for _, day := range d.Days {
			series = append(series, TrendsPoint{Value: day.PassRate, NoData: day.NoData})
		}
	case MeasureDuration:
		kc = kpiCard("Median task duration", durText(k.MedianDuration), durText(k.MedianDurationPrev),
			k.MedianDuration.Seconds(), k.MedianDurationPrev.Seconds(), false, false, "")
		series = d.DurationSeries
	case MeasureAttempts:
		kc = kpiCard("Attempts per passed task", dashZero(k.AttemptsPerPassed, fmt.Sprintf("%.1f", k.AttemptsPerPassed)),
			dashZero(k.AttemptsPerPassedPrev, fmt.Sprintf("%.1f", k.AttemptsPerPassedPrev)), k.AttemptsPerPassed, k.AttemptsPerPassedPrev, false, false, "")
		series = d.AttemptsSeries
	case MeasureTokens:
		kc = kpiCard("Tokens per passed task", tokText(k.TokensPerPassed), tokText(k.TokensPerPassedPrev),
			float64(k.TokensPerPassed), float64(k.TokensPerPassedPrev), false, false, "")
		series = d.TokensSeries
	}
	c = trendsCardView{Measure: m, Label: kc.Label, Value: kc.Value, Compare: kc.Compare, Class: kc.Class, Arrow: kc.Arrow, State: CardOK}
	c.GoText = map[Measure]string{
		MeasurePassRate: "See breakdown by workflow and step",
		MeasureDuration: "See breakdown by workflow and step",
		MeasureAttempts: "See breakdown by workflow and step",
		MeasureTokens:   "See breakdown by workflow, step and agent",
	}[m]

	empty := ""
	switch {
	case !hasData(d.Days):
		empty = "No finished runs in this period"
	case (m == MeasureAttempts || m == MeasureTokens) && !hasPoints(series):
		empty = "No passed tasks in this period"
	}
	if empty != "" {
		c.State, c.Value, c.Arrow, c.Class = CardEmpty, "—", "", "kpi-flat"
		c.Compare = empty
		c.AriaLabel = c.Label + ": " + strings.ToLower(empty[:1]) + empty[1:]
		if q.Days < 90 {
			nq := q
			nq.Days = 90
			c.ActionLabel, c.ActionHref = "Show 90 days", "/trends?"+trendsValues(nq).Encode()
		}
		c.Chart = trendsCardChart{W: cardW, H: cardH}
		return c
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, p := range series {
		if !p.NoData {
			lo, hi = math.Min(lo, p.Value), math.Max(hi, p.Value)
		}
	}
	if m == MeasurePassRate {
		lo, hi = 0, 1
	}
	c.Chart = cardChart(series, lo, hi, nil)
	c.AriaLabel = c.Label + " " + c.Value + ", " + c.Compare
	return c
}

func hasPoints(ps []TrendsPoint) bool {
	for _, p := range ps {
		if !p.NoData {
			return true
		}
	}
	return false
}

func hasData(days []TrendsDay) bool {
	for _, d := range days {
		if !d.NoData {
			return true
		}
	}
	return false
}

// ---- engine and host ----

// collecting is the empty text of the Engine and Host cards.
func collecting(d TrendsData) string {
	if d.CollectingSince.IsZero() {
		return "History is still being collected"
	}
	return "History is still being collected, since " + d.CollectingSince.Format("Jan 2, 2006 at 15:04")
}

// unavailable turns a card into the empty or error state of its source.
func unavailable(c trendsCardView, d TrendsData, q TrendsQuery, failed bool, actionLabel, actionHref string) trendsCardView {
	c.Value, c.Arrow, c.Class = "—", "", "kpi-flat"
	c.Chart = trendsCardChart{W: cardW, H: cardH}
	if failed {
		c.State, c.Compare = CardError, "Could not load"
		c.AriaLabel = c.Label + ": could not load"
		c.ActionLabel, c.ActionHref = "Try again", "/trends?"+trendsValues(q).Encode()
		return c
	}
	c.State, c.Compare = CardEmpty, collecting(d)
	c.AriaLabel = c.Label + ": " + c.Compare
	c.ActionLabel, c.ActionHref = actionLabel, actionHref
	return c
}

func capacityCard(q TrendsQuery, d TrendsData) trendsCardView {
	c := trendsCardView{Measure: MeasureCapacity, Label: "Engine capacity", State: CardOK, Class: "kpi-flat",
		GoText: "See slots, queue, waits and polls"}
	cp := d.Capacity
	if cp == nil {
		return unavailable(c, d, q, d.CapacityFailed, "See what is running now", "/")
	}
	c.Value = fmt.Sprintf("%.1f of %d slots", cp.SlotsAverage, cp.SlotLimit)
	c.Compare = fmt.Sprintf("at the limit %s of the time", pct(cp.SlotsAtLimit))
	at := float64(cp.SlotLimit)
	if cp.SlotsAlert > 0 {
		at = float64(cp.SlotsAlert)
	}
	c.Chart = cardChart(cp.SlotsBusy, 0, math.Max(at, maxValue(cp.SlotsBusy)), &at)
	c.AriaLabel = fmt.Sprintf("Engine capacity %.1f of %d slots busy, %s", cp.SlotsAverage, cp.SlotLimit, c.Compare)
	return c
}

func hostCard(q TrendsQuery, d TrendsData, m Measure) trendsCardView {
	c := trendsCardView{Measure: m, State: CardOK, Class: "kpi-flat"}
	switch m {
	case MeasureDisk:
		c.Label, c.GoText = "Disk used", "See disk history and breakdown"
	case MeasureCPU:
		c.Label, c.GoText = "CPU", "See CPU history"
	case MeasureMemory:
		c.Label, c.GoText = "Memory used", "See memory history"
	case MeasureLoad:
		c.Label, c.GoText = "Load average", "See load history"
	}
	h := d.Host
	if h == nil {
		return unavailable(c, d, q, d.HostFailed, "See current host readings", "/system")
	}
	pctCard := func(name string, value, alert int, series []TrendsPoint, extra string) {
		a := float64(alert)
		c.Value = fmt.Sprintf("%d%%", value)
		c.Compare = against(float64(value), a) + fmt.Sprintf(" the %d%% alert", alert)
		if extra != "" {
			c.Compare = extra
		}
		c.Chart = cardChart(series, 0, math.Max(a, maxValue(series)), &a)
		c.AriaLabel = fmt.Sprintf("%s %d%%%s", name, value, extra)
	}
	switch m {
	case MeasureDisk:
		pctCard("Disk", h.DiskNow, h.DiskAlert, h.Disk, "")
		c.AriaLabel = fmt.Sprintf("Disk %d%% used, %s the alert threshold", h.DiskNow, against(float64(h.DiskNow), float64(h.DiskAlert)))
		if h.DiskUnknown {
			c.Value, c.Compare = "unknown", "the host cannot read disk usage"
			c.AriaLabel = "Disk usage unknown: the host cannot read disk usage"
		}
	case MeasureCPU:
		pctCard("CPU", h.CPUAverage, h.CPUAlert, h.CPU, fmt.Sprintf("daily average, peak %d%%", h.CPUPeak))
		c.AriaLabel = fmt.Sprintf("CPU %d%% daily average, peak %d%%", h.CPUAverage, h.CPUPeak)
	case MeasureMemory:
		pctCard("Memory", h.MemoryNow, h.MemoryAlert, h.Memory, "")
		c.AriaLabel = fmt.Sprintf("Memory %d%% used, %s the alert threshold", h.MemoryNow, against(float64(h.MemoryNow), float64(h.MemoryAlert)))
	case MeasureLoad:
		at := h.LoadAlert
		c.Value = fmt.Sprintf("%.1f", h.LoadAverage)
		c.Compare = fmt.Sprintf("daily average, peak %.1f", h.LoadMax)
		c.Chart = cardChart(h.Load, 0, math.Max(at, maxValue(h.Load)), &at)
		c.AriaLabel = fmt.Sprintf("Load average %.1f daily average, peak %.1f", h.LoadAverage, h.LoadMax)
	}
	return c
}

func maxValue(series []TrendsPoint) float64 {
	m := 0.0
	for _, p := range series {
		if !p.NoData {
			m = math.Max(m, p.Value)
		}
	}
	return m
}

// cardChart scales a daily series into the card's box between lo and hi, with a
// little room at the edges. A flat series is drawn in the middle. threshold,
// when set, is drawn as a dotted line on the same scale.
// cardPad is the room a card chart leaves at its edges.
const cardPad = 4.0

func cardChart(series []TrendsPoint, lo, hi float64, threshold *float64) trendsCardChart {
	const pad = cardPad
	y := func(v float64) float64 {
		if hi <= lo {
			return cardH / 2
		}
		return cardH - pad - (v-lo)/(hi-lo)*(cardH-2*pad)
	}
	c := trendsCardChart{W: cardW, H: cardH, Points: seriesPoints(series, pad, cardW-pad, y)}
	if threshold != nil {
		c.ThresholdY = coord(math.Max(pad/2, y(*threshold)))
	}
	return c
}
