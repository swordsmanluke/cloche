package web

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
)

var detailNow = time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

// daysAgoAt is hours into the day that is daysAgo days before detailNow's day.
func daysAgoAt(daysAgo, hour int) time.Time {
	return time.Date(2026, 12, 12-daysAgo, hour, 0, 0, 0, time.UTC)
}

func engineSample(t time.Time, ps ...domain.ProjectSample) domain.HistorySample {
	return domain.HistorySample{At: t, Projects: ps}
}

func TestComputeCapacityDetail_PollSeries(t *testing.T) {
	a := func(busy, polls int) domain.ProjectSample {
		return domain.ProjectSample{ProjectDir: "/a", SlotsBusy: busy, SlotLimit: 2, PollWaiting: polls}
	}
	b := func(polls int) domain.ProjectSample {
		return domain.ProjectSample{ProjectDir: "/b", SlotLimit: 1, PollWaiting: polls}
	}
	tests := []struct {
		name     string
		samples  []domain.HistorySample
		dir      string
		days     int
		wantNil  bool
		avg      float64
		peak     int
		prev     float64
		prevOK   bool
		today    TrendsPoint
		firstDay TrendsPoint
	}{
		{name: "no samples", days: 7, wantNil: true},
		{name: "only before the period", days: 7, wantNil: true,
			samples: []domain.HistorySample{engineSample(daysAgoAt(8, 9), a(1, 2))}},
		{name: "daily average and peak, projects added together", days: 7,
			samples: []domain.HistorySample{
				engineSample(daysAgoAt(0, 9), a(1, 1), b(1)),  // 2
				engineSample(daysAgoAt(0, 10), a(1, 3), b(1)), // 4
				engineSample(daysAgoAt(6, 9), a(0, 0)),        // first day of a 7-day period
			},
			avg: 2, peak: 4, today: TrendsPoint{Value: 3}, firstDay: TrendsPoint{Value: 0}},
		{name: "one project", dir: "/b", days: 7,
			samples: []domain.HistorySample{engineSample(daysAgoAt(0, 9), a(1, 5), b(2))},
			avg:     2, peak: 2, today: TrendsPoint{Value: 2}, firstDay: TrendsPoint{NoData: true}},
		{name: "change is against the period before", days: 7,
			samples: []domain.HistorySample{
				engineSample(daysAgoAt(1, 9), a(0, 4)),
				engineSample(daysAgoAt(9, 9), a(0, 1)), // 8-14 days ago: the period before
				engineSample(daysAgoAt(13, 9), a(0, 3)),
			},
			avg: 4, peak: 4, prev: 2, prevOK: true, today: TrendsPoint{NoData: true}, firstDay: TrendsPoint{NoData: true}},
		{name: "a project with no samples in the selection", dir: "/nobody", days: 7, wantNil: true,
			samples: []domain.HistorySample{engineSample(daysAgoAt(0, 9), a(1, 1))}},
		{name: "the first moment of the period belongs to it", days: 7,
			samples: []domain.HistorySample{engineSample(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), a(0, 2))},
			avg:     2, peak: 2, firstDay: TrendsPoint{Value: 2}, today: TrendsPoint{NoData: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := computeCapacityDetail(tt.samples, tt.dir, detailNow, tt.days)
			if tt.wantNil {
				assert.Nil(t, c)
				return
			}
			require.NotNil(t, c)
			require.Len(t, c.Polls, tt.days)
			assert.InDelta(t, tt.avg, c.PollAverage, 1e-9)
			assert.Equal(t, tt.peak, c.PollPeak)
			assert.InDelta(t, tt.prev, c.PollPrevAverage, 1e-9)
			assert.Equal(t, tt.prevOK, c.PollPrevKnown)
			assert.Equal(t, tt.today, c.Polls[tt.days-1])
			assert.Equal(t, tt.firstDay, c.Polls[0])
		})
	}
}

func TestComputeCapacityDetail_ByProject(t *testing.T) {
	samples := []domain.HistorySample{
		engineSample(daysAgoAt(0, 9),
			domain.ProjectSample{ProjectDir: "/a", SlotsBusy: 2, SlotLimit: 2, PollWaiting: 1, Waits: []time.Duration{time.Minute, 3 * time.Minute}},
			domain.ProjectSample{ProjectDir: "/b", SlotsBusy: 0, SlotLimit: 1, PollWaiting: 3}),
		engineSample(daysAgoAt(0, 10),
			domain.ProjectSample{ProjectDir: "/a", SlotsBusy: 1, SlotLimit: 2, PollWaiting: 0},
			domain.ProjectSample{ProjectDir: "/b", SlotsBusy: 1, SlotLimit: 1, PollWaiting: 1}),
	}
	all := computeCapacityDetail(samples, "", detailNow, 7)
	require.Len(t, all.Projects, 2)
	a, b := all.Projects[0], all.Projects[1]
	assert.Equal(t, "/a", a.Dir)
	assert.InDelta(t, 1.5, a.SlotsAverage, 1e-9)
	assert.Equal(t, 2, a.SlotLimit)
	assert.InDelta(t, 0.5, a.AtLimit, 1e-9)
	assert.InDelta(t, 0.5, a.PollAverage, 1e-9)
	assert.Equal(t, 1, a.PollPeak)
	assert.Equal(t, 2*time.Minute, a.WaitMedian)
	assert.Equal(t, "/b", b.Dir)
	assert.InDelta(t, 2, b.PollAverage, 1e-9)
	assert.Equal(t, 3, b.PollPeak)

	one := computeCapacityDetail(samples, "/b", detailNow, 7)
	require.Len(t, one.Projects, 1, "the Project picker narrows the table")
	assert.Equal(t, "/b", one.Projects[0].Dir)
}

func hostSample(t time.Time, h domain.HostSample) domain.HistorySample {
	return domain.HistorySample{At: t, Host: h}
}

func TestComputeHostDetail(t *testing.T) {
	th := defaultHostThresholds(90, 4)
	samples := []domain.HistorySample{
		hostSample(daysAgoAt(5, 9), domain.HostSample{DiskPercent: 70, CPUPercent: 10, MemoryPercent: 50, Load: 1}),
		hostSample(daysAgoAt(5, 10), domain.HostSample{DiskPercent: 74, CPUPercent: 30, MemoryPercent: 52, Load: 3}),
		hostSample(daysAgoAt(0, 9), domain.HostSample{DiskPercent: 91, CPUPercent: 96, MemoryPercent: 60, Load: 7}),
		hostSample(daysAgoAt(0, 10), domain.HostSample{DiskUnknown: true, CPUPercent: 20, MemoryPercent: 61, Load: 2}),
	}
	tests := []struct {
		m                    Measure
		now, first           float64
		average, peak, alert float64
		hasAlert             bool
	}{
		{MeasureDisk, 91, 72, 78.333333333, 91, 90, true},
		{MeasureCPU, 20, 20, 39, 96, 90, true},
		{MeasureMemory, 61, 51, 55.75, 61, 90, true},
		{MeasureLoad, 2, 2, 3.25, 7, 4, true},
	}
	for _, tt := range tests {
		t.Run(string(tt.m), func(t *testing.T) {
			d := computeHostDetail(samples, tt.m, th, detailNow, 7)
			require.NotNil(t, d)
			assert.True(t, d.Known)
			assert.InDelta(t, tt.now, d.Now, 1e-6)
			assert.InDelta(t, tt.first, d.First, 1e-6)
			assert.Equal(t, daysAgoAt(5, 0), d.FirstDay)
			assert.InDelta(t, tt.average, d.Average, 1e-6)
			assert.InDelta(t, tt.peak, d.Peak, 1e-6)
			assert.Equal(t, tt.hasAlert, d.HasAlert)
			assert.InDelta(t, tt.alert, d.Alert, 1e-9)
			require.Len(t, d.Series, 7)
			assert.True(t, d.Series[0].NoData, "nothing was sampled on the first day of the period")
		})
	}
}

func TestComputeHostDetail_EmptyAndUnknownDisk(t *testing.T) {
	th := defaultHostThresholds(90, 4)
	assert.Nil(t, computeHostDetail(nil, MeasureCPU, th, detailNow, 7))

	d := computeHostDetail([]domain.HistorySample{
		hostSample(daysAgoAt(1, 9), domain.HostSample{DiskUnknown: true, CPUPercent: 5}),
	}, MeasureDisk, th, detailNow, 7)
	require.NotNil(t, d)
	assert.False(t, d.Known, "no sample could read the disk")
	for _, p := range d.Series {
		assert.True(t, p.NoData)
	}
}
