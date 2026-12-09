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
	now func() time.Time // injectable clock; nil means time.Now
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
			PassRate: 0.78, PassRatePrev: 0.71,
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
	return d
}
