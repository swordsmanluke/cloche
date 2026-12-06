package domain

import (
	"context"
	"sync"
	"time"
)

// StartPhase names one phase of a container start-up.
type StartPhase string

// PhaseSnapshot and PhaseCopy are no longer recorded: a start pushes the base
// commit (PhaseSeed) instead of checking out and copying the project on the
// host. They stay so timings stored by older daemons keep their names.
const (
	PhaseSnapshot   StartPhase = "snapshot"
	PhaseFreshness  StartPhase = "freshness"
	PhaseEgress     StartPhase = "egress" // locked DRA starts only
	PhaseCreate     StartPhase = "create"
	PhaseCopy       StartPhase = "copy"
	PhaseOverrides  StartPhase = "overrides/auth"
	PhaseStart      StartPhase = "start"
	PhaseRunning    StartPhase = "running check"
	PhaseSeed       StartPhase = "seed" // push-seeded workspace: init, push, checkout
	PhaseAgentReady StartPhase = "AgentReady"
)

// PhaseTiming is how long one start-up phase took.
type PhaseTiming struct {
	Phase    StartPhase
	Duration time.Duration
}

// StartTimings is the record of one container start: its phases in the order
// they ran. Observational only.
type StartTimings struct {
	Locked bool // true for a locked DRA start
	Phases []PhaseTiming
}

// Label is the user-visible kind of start.
func (s StartTimings) Label() string {
	if s.Locked {
		return "locked"
	}
	return "normal"
}

// Total is the sum of all recorded phase durations.
func (s StartTimings) Total() time.Duration {
	var t time.Duration
	for _, p := range s.Phases {
		t += p.Duration
	}
	return t
}

// StartTimer records the phases of one container start. Begin(p) closes the
// phase in progress (if any) and opens p; Finish closes the last one. A phase
// still open when the start fails is therefore recorded with the time it ran,
// and phases never begun are absent. Safe for concurrent use.
type StartTimer struct {
	mu      sync.Mutex
	now     func() time.Time
	locked  bool
	current StartPhase
	began   time.Time
	phases  []PhaseTiming
}

// NewStartTimer returns a timer reading now (time.Now when nil).
func NewStartTimer(now func() time.Time) *StartTimer {
	if now == nil {
		now = time.Now
	}
	return &StartTimer{now: now}
}

// Begin closes the phase in progress and opens phase.
func (t *StartTimer) Begin(phase StartPhase) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current == phase {
		return // still the same phase (e.g. overrides then auth)
	}
	t.closeLocked()
	t.current, t.began = phase, t.now()
}

// End closes the phase in progress without opening another, so time spent
// between phases is not attributed to the one before.
func (t *StartTimer) End() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.closeLocked()
	t.mu.Unlock()
}

// SetLocked marks the start as a locked DRA start.
func (t *StartTimer) SetLocked(locked bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.locked = locked
	t.mu.Unlock()
}

// Finish closes the phase in progress and returns the record.
func (t *StartTimer) Finish() StartTimings {
	if t == nil {
		return StartTimings{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeLocked()
	return StartTimings{Locked: t.locked, Phases: append([]PhaseTiming(nil), t.phases...)}
}

func (t *StartTimer) closeLocked() {
	if t.current == "" {
		return
	}
	t.phases = append(t.phases, PhaseTiming{Phase: t.current, Duration: t.now().Sub(t.began)})
	t.current = ""
}

type startTimerKey struct{}

// WithStartTimer returns ctx carrying t, so the layers of a container start
// (snapshot, image freshness, runtime) report into one record.
func WithStartTimer(ctx context.Context, t *StartTimer) context.Context {
	return context.WithValue(ctx, startTimerKey{}, t)
}

// StartTimerFrom returns the timer carried by ctx, or nil (all methods of a
// nil timer are no-ops).
func StartTimerFrom(ctx context.Context) *StartTimer {
	t, _ := ctx.Value(startTimerKey{}).(*StartTimer)
	return t
}
