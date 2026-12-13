package web

import (
	"math"
	"sort"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// The numbers of the Trends detail pages for Engine capacity and the Host
// measures. They are pure functions of the samples and the clock, so the pages'
// text is testable without a server.

// capacityDetail is Engine capacity with what only its detail page shows: the
// runs waiting at a poll step. Such a run is in state waiting and holds no slot,
// so Polls is on top of SlotsBusy, not part of it.
type capacityDetail struct {
	*TrendsCapacity
	Polls           []TrendsPoint // daily average of the runs waiting at a poll step
	PollAverage     float64
	PollPeak        int
	PollPrevAverage float64 // average in the period before
	PollPrevKnown   bool    // that period has a sample
	Projects        []capacityProjectRow
}

// capacityProjectRow is one project of the by-project table.
type capacityProjectRow struct {
	Dir          string
	SlotsAverage float64
	SlotLimit    int
	AtLimit      float64 // 0..1
	PollAverage  float64
	PollPeak     int
	WaitMedian   time.Duration
}

// computeCapacityDetail summarizes the engine's samples for the project in dir,
// or all projects when dir is empty. Samples of the period before (the same
// number of days) give the poll line's change. It returns nil when the period
// has no sample of the selection.
func computeCapacityDetail(samples []domain.HistorySample, dir string, now time.Time, days int) *capacityDetail {
	c := computeCapacity(samples, dir, now, days)
	if c == nil {
		return nil
	}
	d := &capacityDetail{TrendsCapacity: c}
	polls := make(daySeries, days)
	var prevSum float64
	var prevN int
	for _, s := range samples {
		day, ok := periodDay(s.At, now, days)
		if !ok {
			continue
		}
		sum, found := 0, false
		for _, p := range s.Projects {
			if dir == "" || p.ProjectDir == dir {
				sum += p.PollWaiting
				found = true
			}
		}
		if !found {
			continue
		}
		if day < 0 {
			prevSum += float64(sum)
			prevN++
			continue
		}
		polls.add(day, float64(sum))
	}
	d.Polls = polls.averages()
	var peak float64
	d.PollAverage, peak = polls.total()
	d.PollPeak = int(peak)
	if prevN > 0 {
		d.PollPrevAverage, d.PollPrevKnown = prevSum/float64(prevN), true
	}

	dirs := map[string]bool{}
	for _, s := range samples {
		if day, ok := periodDay(s.At, now, days); !ok || day < 0 {
			continue
		}
		for _, p := range s.Projects {
			if dir == "" || p.ProjectDir == dir {
				dirs[p.ProjectDir] = true
			}
		}
	}
	for pd := range dirs {
		pc := computeCapacity(samples, pd, now, days)
		if pc == nil {
			continue
		}
		pp := pollTotalsOf(samples, pd, now, days)
		d.Projects = append(d.Projects, capacityProjectRow{Dir: pd, SlotsAverage: pc.SlotsAverage, SlotLimit: pc.SlotLimit,
			AtLimit: pc.SlotsAtLimit, PollAverage: pp.avg, PollPeak: pp.peak, WaitMedian: pc.WaitMedian})
	}
	sort.Slice(d.Projects, func(i, j int) bool { return d.Projects[i].Dir < d.Projects[j].Dir })
	return d
}

type pollTotals struct {
	avg  float64
	peak int
}

// pollTotalsOf is the poll average and peak of one project.
func pollTotalsOf(samples []domain.HistorySample, dir string, now time.Time, days int) pollTotals {
	var sum float64
	var n, peak int
	for _, s := range samples {
		if day, ok := periodDay(s.At, now, days); !ok || day < 0 {
			continue
		}
		for _, p := range s.Projects {
			if p.ProjectDir == dir {
				sum += float64(p.PollWaiting)
				n++
				peak = max(peak, p.PollWaiting)
			}
		}
	}
	if n == 0 {
		return pollTotals{}
	}
	return pollTotals{avg: sum / float64(n), peak: peak}
}

// hostDetail is one Host measure over the period. Values are percentages for
// disk, CPU and memory and the load average for load.
type hostDetail struct {
	Measure  Measure
	Series   []TrendsPoint // daily average
	Known    bool          // false when no sample could read the disk
	Now      float64       // the newest reading
	First    float64       // the average of the first day with a reading
	FirstDay time.Time
	Average  float64 // of every reading of the period
	Peak     float64
	Alert    float64
	HasAlert bool
}

// computeHostDetail summarizes one Host measure. It returns nil when the period
// has no sample. Samples whose disk the host could not read are left out of the
// disk figures.
func computeHostDetail(samples []domain.HistorySample, m Measure, t hostThresholds, now time.Time, days int) *hostDetail {
	series := make(daySeries, days)
	d := &hostDetail{Measure: m}
	any := false
	for _, s := range samples {
		day, ok := periodDay(s.At, now, days)
		if !ok || day < 0 {
			continue
		}
		any = true
		var v float64
		switch m {
		case MeasureDisk:
			if s.Host.DiskUnknown || s.Host.DiskPercent < 0 {
				continue
			}
			v = s.Host.DiskPercent
		case MeasureCPU:
			v = s.Host.CPUPercent
		case MeasureMemory:
			v = s.Host.MemoryPercent
		case MeasureLoad:
			v = s.Host.Load
		}
		series.add(day, v)
		d.Now, d.Known = v, true // samples are oldest first
	}
	if !any {
		return nil
	}
	d.Series = series.averages()
	for i, p := range d.Series {
		if !p.NoData {
			d.First, d.FirstDay = p.Value, startOfDay(now).AddDate(0, 0, i-(days-1))
			break
		}
	}
	d.Average, d.Peak = series.total()
	switch m {
	case MeasureDisk:
		d.Alert = float64(t.Disk)
	case MeasureCPU:
		d.Alert = float64(t.CPU)
	case MeasureMemory:
		d.Alert = float64(t.Memory)
	case MeasureLoad:
		d.Alert = t.Load
	}
	d.HasAlert = d.Alert > 0
	if math.IsNaN(d.Average) {
		d.Average = 0
	}
	return d
}
