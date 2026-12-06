package web

import (
	"context"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// FakeStartTimings is the placeholder start record used until the Docker
// start path records real timings.
// TODO(wrapped_cloche-5ed.2): delete with fakeStartTimingsSource.
func FakeStartTimings(locked bool) domain.StartTimings {
	ms := time.Millisecond
	phases := []domain.PhaseTiming{
		{Phase: domain.PhaseSnapshot, Duration: 420 * ms},
		{Phase: domain.PhaseFreshness, Duration: 85 * ms},
	}
	if locked {
		phases = append(phases, domain.PhaseTiming{Phase: domain.PhaseEgress, Duration: 1300 * ms})
	}
	phases = append(phases,
		domain.PhaseTiming{Phase: domain.PhaseCreate, Duration: 210 * ms},
		domain.PhaseTiming{Phase: domain.PhaseCopy, Duration: 2400 * ms},
		domain.PhaseTiming{Phase: domain.PhaseOverrides, Duration: 60 * ms},
		domain.PhaseTiming{Phase: domain.PhaseStart, Duration: 350 * ms},
		domain.PhaseTiming{Phase: domain.PhaseRunning, Duration: 150 * ms},
		domain.PhaseTiming{Phase: domain.PhaseAgentReady, Duration: 900 * ms},
	)
	return domain.StartTimings{Locked: locked, Phases: phases}
}

// fakeStartTimingsSource serves fakeStartTimings for every run. byRun, when
// set, overrides per run ID (an empty slice means "no timings recorded").
// TODO(wrapped_cloche-5ed.2): replace with the store-backed source.
type fakeStartTimingsSource struct {
	byRun map[string][]domain.StartTimings
}

func (f fakeStartTimingsSource) StartTimings(_ context.Context, runID string) ([]domain.StartTimings, error) {
	if f.byRun != nil {
		return f.byRun[runID], nil
	}
	return []domain.StartTimings{FakeStartTimings(false)}, nil
}

// NewFakeStartTimingsSource returns the placeholder source for demos; see
// fakeStartTimingsSource.
func NewFakeStartTimingsSource() StartTimingsSource { return fakeStartTimingsSource{} }
