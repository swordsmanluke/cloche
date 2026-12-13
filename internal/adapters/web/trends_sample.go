package web

import (
	"context"
	"math"
	"time"
)

// sampleTrends is the Trends data source for an empty history: the spec's sample
// numbers (docs/design/web-redesign.md, "Trends page"), not read from any run.
// liveTrends answers with it when no run finished in the periods it looks at.
// The page shows its "Sample data" pill whenever the data has Sample set.
type sampleTrends struct {
	now       func() time.Time // injectable clock; nil means time.Now
	diskAlert int              // [daemon] disk_alert_percent; <= 0 means 90
	cores     int              // CPU cores, the load threshold; <= 0 means this machine's
	limits    TrendsThresholds // the other [daemon] alert thresholds
}

var (
	sampleProjects  = []string{"cloche", "weave"}
	sampleWorkflows = []string{"develop", "vertical", "document"}
)

// Trends ignores the project and workflow filters: the sample numbers are the
// same for every selection. It honours the period only to size the chart.
func (s sampleTrends) Trends(_ context.Context, q TrendsQuery) TrendsData {
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	end := now()
	end = time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, end.Location())

	d := TrendsData{
		Sample:    true,
		Projects:  sampleProjects,
		Workflows: sampleWorkflows,
		KPIs: TrendsKPIs{
			PassRate: 0.78, PassRatePrev: 0.71, HasPrev: true,
			AttemptsPerPassed: 1.6, AttemptsPerPassedPrev: 1.9,
			MedianDuration: 11*time.Minute + 20*time.Second, MedianDurationPrev: 10*time.Minute + 5*time.Second,
			TokensPerPassed: 84000, TokensPerPassedPrev: 97000,
		},
	}
	// A slow rise from about 71% to 79% with a little day-to-day wobble.
	for i := 0; i < q.Days; i++ {
		t := 1.0
		if q.Days > 1 {
			t = float64(i) / float64(q.Days-1)
		}
		v := 0.70 + 0.09*t + 0.03*math.Sin(float64(i)*1.3)
		d.Days = append(d.Days, TrendsDay{
			Date:     end.AddDate(0, 0, i-(q.Days-1)),
			PassRate: math.Round(v*100) / 100,
		})
	}
	d.DurationSeries = sampleSeries(q.Days, 605, 680, 30)
	d.AttemptsSeries = sampleSeries(q.Days, 1.9, 1.6, 0.1)
	d.TokensSeries = sampleSeries(q.Days, 97000, 84000, 4000)
	changes := []TrendsChange{
		{
			File: "implement.md", OldRev: "9c2e1f0", NewRev: "e0ad5d4", At: end.AddDate(0, 0, -10),
			PassBefore: 0.64, PassAfter: 0.81, AttemptsBefore: 2.1, AttemptsAfter: 1.5,
			TasksBefore: 23, TasksAfter: 26, Verdict: VerdictBetter,
		},
		{
			File: "develop.cloche", OldRev: "e0ad5d4", NewRev: "4b1c9aa", At: end.AddDate(0, 0, -21),
			PassBefore: 0.77, PassAfter: 0.79, AttemptsBefore: 1.7, AttemptsAfter: 1.6,
			TasksBefore: 24, TasksAfter: 22, Verdict: VerdictNoClearChange,
		},
	}
	// Only edits inside the period are shown.
	first := d.Days[0].Date
	for _, c := range changes {
		if !c.At.Before(first) {
			d.Changes = append(d.Changes, c)
		}
	}
	d.Steps = sampleSteps(q)
	d.ByWorkflow = sampleWorkflows2()
	d.Agents = []TrendsAgent{
		{Name: "claude", Tokens: sampleSeries(q.Days, 99000, 86000, 5000)},
		{Name: "codex", Tokens: sampleSeries(q.Days, 88000, 73000, 4000)},
	}
	d.Capacity = sampleCapacity(q.Days)
	s.limits.capacity(d.Capacity)
	d.Host = s.sampleHost(q.Days)
	return d
}

// sampleSeries is a line from about "from" to exactly "to" with a little wobble.
func sampleSeries(days int, from, to, wobble float64) []TrendsPoint {
	out := make([]TrendsPoint, days)
	for i := range out {
		t := 1.0
		if days > 1 {
			t = float64(i) / float64(days-1)
		}
		v := from + (to-from)*t + wobble*math.Sin(float64(i)*1.7)
		if i == days-1 {
			v = to
		}
		out[i] = TrendsPoint{Value: math.Max(0, v)}
	}
	return out
}

// sampleSteps lists the spec's five steps. The spec fixes only their names and
// the "+38% slower" example; the other figures are made up for the sample. The
// rows belong to the picked workflow, or to "develop" for all workflows.
func sampleSteps(q TrendsQuery) []TrendsStep {
	wf := q.Workflow
	if wf == "" {
		wf = "develop"
	}
	var out []TrendsStep
	for _, r := range []struct {
		name         string
		median, prev int // seconds
		failure      float64
		tokens       int
		retries      int
	}{
		{"implement", 400, 390, 0.04, 52000, 3},
		{"test", 112, 81, 0.18, 0, 14},
		{"fix", 185, 220, 0.09, 21000, 9},
		{"review", 130, 128, 0.02, 11000, 1},
		{"finalize", 28, 29, 0.01, 0, 0},
	} {
		out = append(out, TrendsStep{
			Workflow: wf, Name: r.name,
			Median: time.Duration(r.median) * time.Second, MedianPrev: time.Duration(r.prev) * time.Second,
			Trend:       sampleSeries(q.Days, float64(r.prev), float64(r.median), float64(r.median)*0.06),
			FailureRate: r.failure, Tokens: r.tokens, Attempts: 40, Retries: r.retries,
		})
	}
	return out
}

const sampleSlotLimit = 5

func sampleCapacity(days int) *TrendsCapacity {
	queue := sampleSeries(days, 1, 3, 1)
	for i := range queue {
		queue[i].Value = math.Min(3, math.Round(queue[i].Value))
	}
	return &TrendsCapacity{
		SlotLimit: sampleSlotLimit,
		SlotsBusy: sampleSeries(days, 3.6, 4.4, 0.4), SlotsAverage: 4.2, SlotsAtLimit: 0.61,
		QueuePeaks: queue, QueuePeak: 3, QueueAverage: 0.8,
		Waits: sampleSeries(days, 95, 150, 40), WaitMedian: 2*time.Minute + 10*time.Second,
		WaitLongest: 14 * time.Minute,
	}
}

func (s sampleTrends) sampleHost(days int) *TrendsHost {
	t := s.limits.host(s.diskAlert, s.cores)
	return &TrendsHost{
		Disk: sampleSeries(days, 78, 91, 1), DiskNow: 91,
		CPU: sampleSeries(days, 30, 37, 9), CPUAverage: 34, CPUPeak: 96,
		Memory: sampleSeries(days, 57, 61, 4), MemoryNow: 61,
		Load: sampleSeries(days, 2.1, 2.6, 0.7), LoadAverage: 2.4, LoadMax: 7.8,
		DiskAlert: t.Disk, CPUAlert: t.CPU, MemoryAlert: t.Memory, LoadAlert: t.Load,
	}
}

// sampleWorkflows2 are the by-workflow rows of the sample numbers; the figures
// are made up, like the steps'.
func sampleWorkflows2() []TrendsWorkflow {
	m := time.Minute
	return []TrendsWorkflow{
		{Project: "cloche", Name: "develop", Runs: 52, Tasks: 41, PassRate: 0.78, PassRatePrev: 0.71, HasPrev: true, Median: 14*m + 2*time.Second, MedianPrev: 11*m + 53*time.Second,
			AttemptsPerPassed: 1.6, AttemptsPerPassedPrev: 1.9, TokensPerPassed: 84000, TokensPerPassedPrev: 97000},
		{Project: "cloche", Name: "vertical", Runs: 14, Tasks: 12, PassRate: 0.86, PassRatePrev: 0.8, HasPrev: true, Median: 9*m + 40*time.Second, MedianPrev: 10 * m,
			AttemptsPerPassed: 1.3, AttemptsPerPassedPrev: 1.4, TokensPerPassed: 61000, TokensPerPassedPrev: 64000},
		{Project: "cloche", Name: "document", Runs: 8, Tasks: 8, PassRate: 1, PassRatePrev: 1, HasPrev: true, Median: 3*m + 15*time.Second, MedianPrev: 3*m + 15*time.Second,
			AttemptsPerPassed: 1, AttemptsPerPassedPrev: 1, TokensPerPassed: 18000, TokensPerPassedPrev: 18000},
	}
}
