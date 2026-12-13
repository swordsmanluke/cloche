package web

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Dash patterns of the detail charts. The poll line and the threshold lines
// differ in dash as well as colour, and the legend names each, so no meaning
// rests on colour alone.
const (
	dashPoll      = "6 3" // a series drawn apart from a solid one
	dashThreshold = "2 3" // a limit or alert threshold
)

const (
	dW, dH         = 720, 220
	dL, dR, dT, dB = 56, dW - 16, 12, dH - 28
	dPlotWidth     = dR - dL
	dMinYTop       = 1.0
	dTickCount     = 2 // gridlines above zero
)

// chartSeries is one line of a detail chart: a daily series with its name,
// colour class ("a" or "b") and dash ("" for a solid line).
type chartSeries struct {
	Name, Class, Dash string
	Points            []TrendsPoint
}

// detailLine is a drawn line.
type detailLine struct {
	Name, Class, Dash, Points string
}

// detailThreshold is a dotted horizontal line with its name.
type detailThreshold struct {
	Y, Label string
}

// legendItem names a line or threshold the way the chart draws it.
type legendItem struct {
	Class, Dash, Text string
}

// detailChart is a drawn daily chart.
type detailChart struct {
	W, H      int
	PlotL     string
	PlotR     string
	Label     string // the text alternative
	Lines     []detailLine
	Threshold *detailThreshold
	YTicks    []chartTick
	XTicks    []chartTick
	Legend    []legendItem
	PlotT     string // top and bottom of the plot, where change markers run between
	PlotB     string
	Changes   []changeMark
}

// chartAxis says how a chart's Y axis reads: its largest value (0 means from the
// data) and how a value is written.
type chartAxis struct {
	Top    float64
	Format func(float64) string
}

// buildDetailChart draws daily series ending on the last day of a period that
// starts on first. threshold, when set, is a dotted line named thresholdText.
func buildDetailChart(series []chartSeries, first time.Time, threshold *float64, thresholdText string, axis chartAxis, label string) detailChart {
	n := 0
	top := axis.Top
	for _, s := range series {
		n = max(n, len(s.Points))
		if axis.Top == 0 {
			top = math.Max(top, maxValue(s.Points))
		}
	}
	if axis.Top == 0 && threshold != nil {
		top = math.Max(top, *threshold)
	}
	if axis.Top == 0 {
		top = niceTop(top)
	}
	top = math.Max(top, dMinYTop)
	y := func(v float64) float64 {
		v = math.Max(0, math.Min(top, v))
		return float64(dB) - v/top*float64(dB-dT)
	}
	c := detailChart{W: dW, H: dH, PlotL: strconv.Itoa(dL), PlotR: strconv.Itoa(dR), PlotT: strconv.Itoa(dT), PlotB: strconv.Itoa(dB), Label: label}
	for i := 0; i <= dTickCount; i++ {
		v := top * float64(i) / dTickCount
		c.YTicks = append(c.YTicks, chartTick{X: strconv.Itoa(dL - 8), Y: coord(y(v) + 4), GY: coord(y(v)), Label: axis.Format(v), Anchor: "end"})
	}
	for _, s := range series {
		c.Lines = append(c.Lines, detailLine{Name: s.Name, Class: s.Class, Dash: s.Dash,
			Points: seriesPoints(s.Points, dL, dR, y)})
		c.Legend = append(c.Legend, legendItem{Class: s.Class, Dash: s.Dash, Text: legendText(s)})
	}
	if threshold != nil {
		c.Threshold = &detailThreshold{Y: coord(y(*threshold)), Label: thresholdText}
		c.Legend = append(c.Legend, legendItem{Class: "threshold", Dash: dashThreshold, Text: thresholdText + " (dotted)"})
	}
	for _, i := range []int{0, (n - 1) / 2, n - 1} {
		if n == 0 {
			break
		}
		anchor := "middle"
		switch {
		case n == 1:
		case i == 0:
			anchor = "start"
		case i == n-1:
			anchor = "end"
		}
		x := float64(dL) + float64(dPlotWidth)/2
		if n > 1 {
			x = float64(dL) + float64(i)*float64(dPlotWidth)/float64(n-1)
		}
		c.XTicks = append(c.XTicks, chartTick{X: coord(x), Y: strconv.Itoa(dH - 8), Label: shortDate(first.AddDate(0, 0, i)), Anchor: anchor})
		if n <= 2 {
			break
		}
	}
	return c
}

func legendText(s chartSeries) string {
	switch s.Dash {
	case "":
		return s.Name
	case dashPoll:
		return s.Name + " (dashed)"
	}
	return s.Name
}

// niceTop rounds the top of an axis up to 1, 2, 5 times a power of ten.
func niceTop(v float64) float64 {
	if v <= 0 {
		return dMinYTop
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 5, 10} {
		if v <= m*p {
			return m * p
		}
	}
	return 10 * p
}

func fmtPercent(v float64) string { return fmt.Sprintf("%.0f%%", v) }
func fmtCount(v float64) string   { return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") }
func fmtSeconds(v float64) string { return shortWait(time.Duration(v * float64(time.Second))) }
