package web

import (
	"errors"
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func hostSamples() []domain.HistorySample {
	return []domain.HistorySample{
		hostSample(daysAgoAt(5, 9), domain.HostSample{DiskPercent: 78, CPUPercent: 30, MemoryPercent: 57, Load: 2.1}),
		hostSample(daysAgoAt(2, 9), domain.HostSample{DiskPercent: 85, CPUPercent: 96, MemoryPercent: 59, Load: 7.8}),
		hostSample(daysAgoAt(0, 9), domain.HostSample{DiskPercent: 91, CPUPercent: 34, MemoryPercent: 61, Load: 2.6}),
		hostSample(daysAgoAt(0, 10), domain.HostSample{DiskUnknown: true, CPUPercent: 34, MemoryPercent: 61, Load: 2.6}),
	}
}

func TestTrendsHostDetail_Pages(t *testing.T) {
	tests := []struct {
		slug, heading string
		now, change   string
		avgPeak       string
		threshold     string // the legend text; empty means none
	}{
		{"disk", "Disk used", "91%", "above the 90% alert · up from 78% on Dec 7", "Daily average 85%, peak 91%", "Alert at 90% (dotted)"},
		{"cpu", "CPU", "34%", "below the 90% alert · up from 30% on Dec 7", "Daily average 48%, peak 96%", "Alert at 90% (dotted)"},
		{"memory", "Memory used", "61%", "below the 90% alert · up from 57% on Dec 7", "Daily average 60%, peak 61%", "Alert at 90% (dotted)"},
		{"load", "Load average", "2.6", "below the 4.0 alert · up from 2.1 on Dec 7", "Daily average 3.8, peak 7.8", "Alert at 4.0 (CPU cores) (dotted)"},
	}
	h := detailHandler(t, hostSamples(), func(h *Handler) {
		// A fixed core count for the load threshold.
		h.thresholds.Load = 4
	})
	for _, tt := range tests {
		t.Run(tt.slug, func(t *testing.T) {
			code, body := samplesGet(t, h, "/trends/"+tt.slug+"?days=7&project=ignored")
			require.Equal(t, http.StatusOK, code)
			assert.Contains(t, body, "<h1>"+tt.heading+"</h1>")
			assert.Contains(t, body, `/ `+tt.heading+`</nav>`)

			now := section(t, body, "now")
			assert.Contains(t, now, `class="detail-value mono">`+tt.now+`<`)
			assert.Contains(t, now, `data-note="change">`+tt.change+`<`)
			assert.Contains(t, now, `<line class="threshold"`)
			assert.Contains(t, now, `data-legend="`+tt.threshold+`"`)
			assert.Contains(t, section(t, body, "avg-peak"), tt.avgPeak)

			svg := regexp.MustCompile(`<svg class="trends-svg[^>]*>`).FindString(now)
			assert.Equal(t, "img", attr(svg, "role"))
			assert.Contains(t, attr(svg, "aria-label"), tt.now, "the label states the value")
			assert.Regexp(t, `(up|down) from|same as`, attr(svg, "aria-label"), "and the change")

		})
	}
}

func TestTrendsHostDetail_OnlyThePeriodPicker(t *testing.T) {
	h := detailHandler(t, hostSamples())
	_, body := samplesGet(t, h, "/trends/cpu?period=30&project=x&days=30")
	assert.Len(t, regexp.MustCompile(`role="group"`).FindAllString(body, -1), 1)
	assert.Contains(t, body, `aria-label="Period"`)
	assert.NotContains(t, body, `name="project"`)
	assert.Contains(t, body, `action="/trends/cpu"`)
	assert.Contains(t, body, `name="days" value="90" aria-pressed="false">90 days`)

	// The capacity page keeps the project and period.
	_, body = samplesGet(t, detailHandler(t, capacitySamples()), "/trends/capacity")
	assert.Len(t, regexp.MustCompile(`role="group"`).FindAllString(body, -1), 3) // project, period and the Show changes toggle
}

func TestTrendsHostDetail_LoadHasTheCoreCountThresholdByDefault(t *testing.T) {
	_, body := samplesGet(t, detailHandler(t, hostSamples()), "/trends/load")
	assert.Regexp(t, `data-legend="Alert at \d+\.\d \(CPU cores\) \(dotted\)"`, body)
}

func TestTrendsHostDetail_DiskBreakdown(t *testing.T) {
	res := HostResources{ImagesBytes: fakeSizeGB(61), ContainersBytes: fakeSizeGB(38), RunLogsBytes: fakeSizeGB(9.2), DatabaseBytes: fakeSizeGB(2)}
	h := detailHandler(t, hostSamples(), WithHostResourcesSource(NewFakeHostResources(res, nil)))
	_, body := samplesGet(t, h, "/trends/disk")
	use := section(t, body, "by-use")
	for _, want := range []string{"Now, by use", "Docker images", "61 GB", "Retained containers", "38 GB", "Run logs", "9.2 GB", "cloche.db", "2.0 GB"} {
		assert.Contains(t, use, want)
	}
	assert.Contains(t, use, `href="/system#retained"`)

	for _, slug := range []string{"cpu", "memory", "load"} {
		_, body := samplesGet(t, h, "/trends/"+slug)
		assert.NotContains(t, body, `data-panel="by-use"`, slug)
	}

	h = detailHandler(t, hostSamples(), WithHostResourcesSource(NewFakeHostResources(HostResources{}, errors.New("no docker"))))
	_, body = samplesGet(t, h, "/trends/disk")
	assert.Contains(t, section(t, body, "by-use"), "Could not read what the disk is used for.")
}

func TestTrendsHostDetail_UnknownDisk(t *testing.T) {
	h := detailHandler(t, []domain.HistorySample{hostSample(daysAgoAt(0, 9), domain.HostSample{DiskUnknown: true, CPUPercent: 5})})
	_, body := samplesGet(t, h, "/trends/disk")
	now := section(t, body, "now")
	assert.Contains(t, now, `>unknown<`)
	assert.Contains(t, now, "The host cannot read disk usage.")
	assert.NotContains(t, now, "<polyline")
}

func TestTrendsHostDetail_States(t *testing.T) {
	_, body := samplesGet(t, detailHandler(t, nil), "/trends/memory")
	assert.Contains(t, body, `data-state="empty"`)
	assert.Contains(t, body, "History is still being collected")

	h := detailHandler(t, nil, WithHistoryStore(failingHistory{fakeHistoryStore{err: errors.New("boom")}}))
	_, body = samplesGet(t, h, "/trends/memory?days=7")
	assert.Contains(t, body, "Could not load this measure")
	assert.Contains(t, body, `href="/trends/memory?days=7">Try again</a>`)
}

func TestTrendsHostDetail_OneDayHasNoEarlierValue(t *testing.T) {
	h := detailHandler(t, []domain.HistorySample{hostSample(daysAgoAt(0, 9), domain.HostSample{CPUPercent: 5})})
	_, body := samplesGet(t, h, "/trends/cpu")
	assert.Contains(t, body, "no earlier day to compare")
}

var _ = time.Now
