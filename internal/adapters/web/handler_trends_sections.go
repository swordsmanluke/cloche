package web

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Helpers shared by the Trends cards: polylines of daily series and the words
// that compare a reading with its threshold.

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
