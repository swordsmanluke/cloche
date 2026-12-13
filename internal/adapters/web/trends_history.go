package web

import (
	"context"
	"log"
	"math"
	"runtime"
	"time"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// The Engine capacity and Host sections of Trends, computed from the samples of
// a ports.HistoryStore.

const (
	defaultWaitAlert   = 5 * time.Minute
	defaultCPUAlert    = 90
	defaultMemoryAlert = 90
)

// hostThresholds are the alert thresholds of the Host cards.
type hostThresholds struct {
	Disk, CPU, Memory int     // percent
	Load              float64 // load average
}

// TrendsThresholds are the [daemon] alert thresholds of the Engine capacity and
// Host cards, other than Disk's (EngineStatusConfig.DiskAlertPercent). A zero
// field means the default.
type TrendsThresholds struct {
	Slots, Queue              int           // default: the slot limit
	Wait                      time.Duration // default 5m
	CPUPercent, MemoryPercent int           // default 90
	Load                      float64       // default: the CPU core count
}

// ThresholdsFromConfig reads the thresholds of the global [daemon] table. A
// wait_alert that is not a positive duration is logged and means the default.
func ThresholdsFromConfig(c config.DaemonConfig) TrendsThresholds {
	t := TrendsThresholds{Slots: c.SlotsAlert, Queue: c.QueueAlert, CPUPercent: c.CPUAlertPercent,
		MemoryPercent: c.MemoryAlertPercent, Load: c.LoadAlert}
	if c.WaitAlert != "" {
		d, err := time.ParseDuration(c.WaitAlert)
		if err != nil || d <= 0 {
			log.Printf("web: [daemon] wait_alert %q is not a positive duration; using %s", c.WaitAlert, shortWait(defaultWaitAlert))
		} else {
			t.Wait = d
		}
	}
	return t
}

// WithTrendsThresholds sets the alert thresholds of the Trends page.
func WithTrendsThresholds(t TrendsThresholds) HandlerOption {
	return func(h *Handler) { h.thresholds = t }
}

// capacity sets the thresholds of the Engine capacity cards. Slots and Queue
// stay zero by default: the cards then use the slot limit of the data.
func (t TrendsThresholds) capacity(c *TrendsCapacity) {
	if c == nil {
		return
	}
	c.SlotsAlert, c.QueueAlert, c.WaitAlert = max(t.Slots, 0), max(t.Queue, 0), t.Wait
	if c.WaitAlert <= 0 {
		c.WaitAlert = defaultWaitAlert
	}
}

// host is the thresholds of the Host cards; see defaultHostThresholds.
func (t TrendsThresholds) host(diskAlert, cores int) hostThresholds {
	h := defaultHostThresholds(diskAlert, cores)
	if t.CPUPercent > 0 {
		h.CPU = t.CPUPercent
	}
	if t.MemoryPercent > 0 {
		h.Memory = t.MemoryPercent
	}
	if t.Load > 0 {
		h.Load = t.Load
	}
	return h
}

// defaultHostThresholds takes [daemon] disk_alert_percent (<= 0 means 90) and
// the core count that is the load threshold (<= 0 means this machine's).
func defaultHostThresholds(diskAlert, cores int) hostThresholds {
	if diskAlert <= 0 {
		diskAlert = defaultDiskAlert
	}
	if cores <= 0 {
		cores = runtime.NumCPU()
	}
	return hostThresholds{Disk: diskAlert, CPU: defaultCPUAlert, Memory: defaultMemoryAlert, Load: float64(cores)}
}

// loadSamples reads the samples of the period. A read failure is returned, so
// that the Engine and Host cards can say so, and leaves the rest of the page as
// it is.
func (l liveTrends) loadSamples(ctx context.Context, now time.Time, days int) ([]domain.HistorySample, error) {
	if l.samples == nil {
		return nil, nil
	}
	end := startOfDay(now).AddDate(0, 0, 1)
	samples, err := l.samples.Samples(ctx, end.AddDate(0, 0, -days), end)
	if err != nil {
		log.Printf("web: trends: reading history samples: %v", err)
		return nil, err
	}
	return samples, nil
}

// collectingSince is when the history started, zero when unknown.
func (l liveTrends) collectingSince(ctx context.Context) time.Time {
	if l.samples == nil {
		return time.Time{}
	}
	since, err := l.samples.CollectingSince(ctx)
	if err != nil {
		log.Printf("web: trends: reading the start of history: %v", err)
	}
	return since
}

// daySeries collects readings into the days of the period.
type daySeries []struct {
	sum, max float64
	n        int
}

func (s daySeries) add(day int, v float64) {
	s[day].sum += v
	s[day].max = math.Max(s[day].max, v)
	s[day].n++
}

func (s daySeries) points(value func(day int) float64) []TrendsPoint {
	out := make([]TrendsPoint, len(s))
	for i := range s {
		if s[i].n == 0 {
			out[i] = TrendsPoint{NoData: true}
			continue
		}
		out[i] = TrendsPoint{Value: value(i)}
	}
	return out
}

func (s daySeries) averages() []TrendsPoint {
	return s.points(func(i int) float64 { return s[i].sum / float64(s[i].n) })
}

func (s daySeries) peaks() []TrendsPoint {
	return s.points(func(i int) float64 { return s[i].max })
}

// total is the average and peak of every reading in the period.
func (s daySeries) total() (average, peak float64) {
	var sum float64
	var n int
	for _, d := range s {
		sum += d.sum
		n += d.n
		peak = math.Max(peak, d.max)
	}
	if n > 0 {
		average = sum / float64(n)
	}
	return average, peak
}

// computeCapacity summarizes the engine's samples for one project, or for all
// projects added together when dir is empty; they are then at the limit only
// when each of them is. It returns nil when the period has
// no sample of the selection.
func computeCapacity(samples []domain.HistorySample, dir string, now time.Time, days int) *TrendsCapacity {
	busy, queued := make(daySeries, days), make(daySeries, days)
	waits := make([]stats, days)
	var all stats // every wait of the period
	var longest time.Duration
	var n, atLimit, limit int
	for _, s := range samples {
		day, ok := periodDay(s.At, now, days)
		if !ok || day < 0 {
			continue
		}
		var b, l, q int
		found, free := false, false
		for _, p := range s.Projects {
			if dir != "" && p.ProjectDir != dir {
				continue
			}
			found = true
			free = free || p.SlotsBusy < p.SlotLimit
			b, l, q = b+p.SlotsBusy, l+p.SlotLimit, q+p.Queued
			for _, w := range p.Waits {
				waits[day].durations = append(waits[day].durations, w)
				all.durations = append(all.durations, w)
				longest = max(longest, w)
			}
		}
		if !found {
			continue
		}
		n++
		limit = l // the latest sample's limit is the current one
		// Each project has its own limit, so one project over its limit (an
		// emergency slot) does not make up for another's free slot.
		if l > 0 && !free {
			atLimit++
		}
		busy.add(day, float64(b))
		queued.add(day, float64(q))
	}
	if n == 0 {
		return nil
	}
	c := &TrendsCapacity{SlotLimit: limit, SlotsBusy: busy.averages(), QueuePeaks: queued.peaks(),
		SlotsAtLimit: float64(atLimit) / float64(n), WaitMedian: all.median(), WaitLongest: longest,
		Waits: medianPoints(waits)}
	c.SlotsAverage, _ = busy.total()
	average, peak := queued.total()
	c.QueueAverage, c.QueuePeak = average, int(peak)
	return c
}

// computeHost summarizes the machine's samples. It returns nil when the period
// has none.
func computeHost(samples []domain.HistorySample, t hostThresholds, now time.Time, days int) *TrendsHost {
	disk, cpu := make(daySeries, days), make(daySeries, days)
	memory, load := make(daySeries, days), make(daySeries, days)
	var latest *domain.HostSample
	var latestDisk *domain.HostSample // the newest sample with a readable disk
	for i, s := range samples {
		day, ok := periodDay(s.At, now, days)
		if !ok || day < 0 {
			continue
		}
		latest = &samples[i].Host
		if !s.Host.DiskUnknown && s.Host.DiskPercent >= 0 {
			disk.add(day, s.Host.DiskPercent)
			latestDisk = &samples[i].Host
		}
		cpu.add(day, s.Host.CPUPercent)
		memory.add(day, s.Host.MemoryPercent)
		load.add(day, s.Host.Load)
	}
	if latest == nil {
		return nil
	}
	round := func(v float64) int { return int(math.Round(v)) }
	h := &TrendsHost{Disk: disk.averages(), CPU: cpu.averages(), Memory: memory.averages(), Load: load.averages(),
		DiskUnknown: latestDisk == nil, MemoryNow: round(latest.MemoryPercent),
		DiskAlert: t.Disk, CPUAlert: t.CPU, MemoryAlert: t.Memory, LoadAlert: t.Load}
	if latestDisk != nil {
		h.DiskNow = round(latestDisk.DiskPercent)
	}
	cpuAverage, cpuPeak := cpu.total()
	h.CPUAverage, h.CPUPeak = round(cpuAverage), round(cpuPeak)
	h.LoadAverage, h.LoadMax = load.total()
	return h
}
