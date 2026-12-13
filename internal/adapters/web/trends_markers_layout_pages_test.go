package web

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// markersLayoutEnv names the directory TestWriteTrendsMarkersLayoutPage writes to.
const markersLayoutEnv = "CLOCHE_MARKERS_LAYOUT_DIR"

// crowdedTrends is 30 days with n edits on consecutive days from day 5, the
// last with a 60 character name.
func crowdedTrends(n int) TrendsData {
	start := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	d := TrendsData{Projects: []string{"p"}, KPIs: TrendsKPIs{PassRate: 0.7, PassRatePrev: 0.6, HasPrev: true}}
	for i := 0; i < 30; i++ {
		d.Days = append(d.Days, TrendsDay{Date: start.AddDate(0, 0, i), PassRate: 0.5 + float64(i%5)/10})
	}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("prompt-%d.md", i)
		if i == n-1 {
			name = strings.Repeat("long-name-", 6)[:54] + ".md"
		}
		d.Changes = append(d.Changes, TrendsChange{File: name, At: start.AddDate(0, 0, 5+i).Add(12 * time.Hour)})
	}
	return d
}

// TestWriteTrendsMarkersLayoutPage renders the Trends page with twelve edits on
// consecutive days into trends-markers.html, and the sample page into
// trends-sample.html, in CLOCHE_MARKERS_LAYOUT_DIR.
// trends-markers-layout.test.js runs it.
func TestWriteTrendsMarkersLayoutPage(t *testing.T) {
	out := os.Getenv(markersLayoutEnv)
	if out == "" {
		t.Skip(markersLayoutEnv + " is not set; run by trends-markers-layout.test.js")
	}
	h, _ := setupHandler(t)
	WithTrendsProvider(fakeTrends{crowdedTrends(12)})(h)
	body := getTrends(t, h, "/trends")
	require.NoError(t, os.WriteFile(filepath.Join(out, "trends-markers.html"), []byte(body), 0o644))

	// The sample page a daemon with no run history shows.
	sample, _ := setupHandler(t)
	require.NoError(t, os.WriteFile(filepath.Join(out, "trends-sample.html"), []byte(getTrends(t, sample, "/trends")), 0o644))
}

func TestLayoutMarkers_BadgesNeverOverlap(t *testing.T) {
	for _, n := range []int{1, 3, 12} {
		ms := layoutMarkers(crowdedTrends(n))
		require.Len(t, ms, n)
		for i := range ms {
			assert.Equal(t, fmt.Sprint(i+1), ms[i].Num, "numbered oldest first")
			for j := i + 1; j < len(ms); j++ {
				dx := parseCoord(t, ms[i].X) - parseCoord(t, ms[j].X)
				if ms[i].row == ms[j].row {
					assert.GreaterOrEqual(t, dx*dx, float64(badgeGap*badgeGap), "same row: %d and %d", i+1, j+1)
				}
			}
		}
	}
}

func TestLayoutMarkers_SameDayEditsGetOwnRows(t *testing.T) {
	d := crowdedTrends(0)
	for i := 0; i < 4; i++ {
		d.Changes = append(d.Changes, TrendsChange{File: fmt.Sprintf("f%d", i), At: d.Days[10].Date})
	}
	ms := layoutMarkers(d)
	require.Len(t, ms, 4)
	rows := map[int]bool{}
	for _, m := range ms {
		rows[m.row] = true
	}
	assert.Len(t, rows, 4)

	c := buildTrendsChart(30, d)
	assert.Equal(t, 4, len(c.Markers))
	assert.Greater(t, c.H, chartH, "the chart grows to fit the badge rows")
}

func parseCoord(t *testing.T, s string) float64 {
	t.Helper()
	var f float64
	_, err := fmt.Sscanf(s, "%g", &f)
	require.NoError(t, err)
	return f
}
