package host

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakePollRunner is a stub poll script: it records the fake time of each run
// and always reports "pending" (empty result).
type fakePollRunner struct {
	clock *FakePollClock
	mu    sync.Mutex
	runs  []time.Time
}

func (r *fakePollRunner) invoke(ctx context.Context) (string, error) {
	r.mu.Lock()
	r.runs = append(r.runs, r.clock.Now())
	r.mu.Unlock()
	return "", nil
}

func (r *fakePollRunner) runTimes() []time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Time(nil), r.runs...)
}

// waitIdle blocks until no poll invocation is in flight, so the fake-clock
// simulation stays deterministic.
func waitIdle(t *testing.T, c *PollCoordinator) {
	t.Helper()
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, s := range c.sessions {
			if s.inFlight {
				return false
			}
		}
		return true
	}, 2*time.Second, time.Millisecond)
}

// simulatePolls runs a poll with the given interval for total fake time while
// the orchestration loop ticks every loopTick, and returns the fake times the
// poll script ran at.
func simulatePolls(t *testing.T, interval, loopTick, total time.Duration) []time.Time {
	t.Helper()
	clock := NewFakePollClock()
	coord := NewPollCoordinator()
	coord.SetClock(clock)
	clock.Settle = func() { waitIdle(t, coord) }
	runner := &fakePollRunner{clock: clock}
	coord.Register("run1", "wait", runner.invoke, interval)

	coord.DrivePolls(context.Background(), nil) // tick at t=0
	waitIdle(t, coord)
	for elapsed := time.Duration(0); elapsed < total; elapsed += loopTick {
		clock.Advance(loopTick)
		coord.DrivePolls(context.Background(), nil)
		waitIdle(t, coord)
	}
	return runner.runTimes()
}

func maxGap(runs []time.Time) time.Duration {
	var m time.Duration
	for i := 1; i < len(runs); i++ {
		if g := runs[i].Sub(runs[i-1]); g > m {
			m = g
		}
	}
	return m
}

// TestPollCadence_LoopTickSlowerThanInterval is the acceptance test for the
// poll-interval contract: interval=30s must poll about every 30s even when the
// orchestration loop only ticks every 60s.
//
// Before the fix DrivePolls was the only thing firing polls, so the effective
// cadence was the interval rounded up to a multiple of the loop tick.
//
// The coordinator arms a per-session timer for the next due poll, so the
// cadence no longer depends on the loop tick.
func TestPollCadence_LoopTickSlowerThanInterval(t *testing.T) {
	const interval, tolerance = 30 * time.Second, 2 * time.Second
	runs := simulatePolls(t, interval, 60*time.Second, 5*time.Minute)
	require.NotEmpty(t, runs)
	require.LessOrEqual(t, maxGap(runs), interval+tolerance, "runs=%d", len(runs))
	require.GreaterOrEqual(t, len(runs), 10)
}

// TestPollCadence_LoopTickFasterThanInterval guards the other direction: a
// fast loop must never poll more often than once per interval.
func TestPollCadence_LoopTickFasterThanInterval(t *testing.T) {
	const interval = 30 * time.Second
	runs := simulatePolls(t, interval, 5*time.Second, 5*time.Minute)
	for i := 1; i < len(runs); i++ {
		require.GreaterOrEqual(t, runs[i].Sub(runs[i-1]), interval)
	}
	require.GreaterOrEqual(t, len(runs), 9)
}

// scriptRun is a poll script stand-in that records the fake start and end time
// of each run, optionally "runs" for dur of fake time, and always reports pending.
type scriptRun struct {
	clock    *FakePollClock
	dur      time.Duration
	mu       sync.Mutex
	starts   []time.Time
	ends     []time.Time
	active   atomic.Int32
	sleeping atomic.Int32
}

func (r *scriptRun) invoke(ctx context.Context) (string, error) {
	r.active.Add(1)
	defer r.active.Add(-1)
	r.mu.Lock()
	r.starts = append(r.starts, r.clock.Now())
	r.mu.Unlock()
	if r.dur > 0 {
		done := make(chan struct{})
		r.sleeping.Add(1)
		stop := r.clock.AfterFunc(r.dur, func() { r.sleeping.Add(-1); close(done) })
		select {
		case <-done:
		case <-ctx.Done():
			stop()
			r.sleeping.Add(-1)
			return "", ctx.Err()
		}
	}
	r.mu.Lock()
	r.ends = append(r.ends, r.clock.Now())
	r.mu.Unlock()
	return "", nil
}

type pollSpec struct {
	name     string
	interval time.Duration
	dur      time.Duration // fake time one script run takes
}

type pollSim struct {
	scripts    map[string]*scriptRun
	t0         time.Time
	endedAfter time.Duration // fake time at which the step timed out; 0 = never
}

const simTolerance = 2 * time.Second

// simulateTimedPolls drives the specs for total fake time, in 1s steps, with
// the orchestration loop ticking every 10s (the coordinator) or not at all
// (standalone). At timeout the polls end.
func simulateTimedPolls(t *testing.T, standalone bool, specs []pollSpec, timeout, total time.Duration) *pollSim {
	t.Helper()
	clock := NewFakePollClock()
	sim := &pollSim{scripts: map[string]*scriptRun{}, t0: clock.Now()}
	for _, s := range specs {
		sim.scripts[s.name] = &scriptRun{clock: clock, dur: s.dur}
	}
	var coord *PollCoordinator
	settled := func() bool {
		var sleeping, active int32
		for _, r := range sim.scripts {
			sleeping += r.sleeping.Load()
			active += r.active.Load()
		}
		return active == sleeping && (coord == nil || int32(coord.InFlightCount()) == sleeping)
	}
	settle := func() {
		deadline := time.Now().Add(2 * time.Second)
		for !settled() && time.Now().Before(deadline) {
			time.Sleep(100 * time.Microsecond)
		}
		if coord == nil {
			time.Sleep(time.Millisecond) // the standalone loop has no in-flight counter
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if standalone {
		done := make(chan struct{})
		defer func() { cancel(); <-done }()
		go func() {
			defer close(done)
			PollStandalone(ctx, specs[0].name, specs[0].interval, sim.scripts[specs[0].name].invoke, clock)
		}()
		clock.Settle = settle
		clock.AfterFunc(timeout, func() { sim.endedAfter = clock.Now().Sub(sim.t0); cancel() })
		time.Sleep(time.Millisecond)
	} else {
		coord = NewPollCoordinator()
		coord.SetClock(clock)
		clock.Settle = settle
		for _, s := range specs {
			coord.Register("run1", s.name, sim.scripts[s.name].invoke, s.interval)
		}
		clock.AfterFunc(timeout, func() {
			sim.endedAfter = clock.Now().Sub(sim.t0)
			for _, s := range specs {
				coord.Unregister("run1", s.name)
			}
		})
	}
	for elapsed := time.Duration(0); elapsed <= total; elapsed += time.Second {
		if coord != nil && elapsed%(10*time.Second) == 0 {
			coord.DrivePolls(context.Background(), nil)
			settle()
		}
		clock.Advance(time.Second)
		settle()
	}
	return sim
}

func (s *pollSim) requireCadence(t *testing.T, name string, interval time.Duration) {
	t.Helper()
	r := s.scripts[name]
	r.mu.Lock()
	defer r.mu.Unlock()
	require.GreaterOrEqual(t, len(r.starts), 2, "%q ran %d times", name, len(r.starts))
	for i := 1; i < len(r.starts); i++ {
		require.InDelta(t, float64(interval), float64(r.starts[i].Sub(r.starts[i-1])), float64(simTolerance),
			"%q: gap before run %d (starts %v)", name, i, r.starts)
	}
}

func TestPollCadence_IndependentIntervals(t *testing.T) {
	sim := simulateTimedPolls(t, false, []pollSpec{
		{name: "fast", interval: 30 * time.Second},
		{name: "slow", interval: 90 * time.Second},
	}, 24*time.Hour, 6*time.Minute)
	sim.requireCadence(t, "fast", 30*time.Second)
	sim.requireCadence(t, "slow", 90*time.Second)
}

func TestPollCadence_TimeoutStopsPolling(t *testing.T) {
	sim := simulateTimedPolls(t, false, []pollSpec{{name: "wait", interval: 30 * time.Second}}, 2*time.Minute, 5*time.Minute)
	require.NotZero(t, sim.endedAfter, "step never timed out")
	require.InDelta(t, float64(2*time.Minute), float64(sim.endedAfter), float64(simTolerance))
	for _, st := range sim.scripts["wait"].starts {
		require.LessOrEqual(t, st.Sub(sim.t0), sim.endedAfter, "poll script ran after the timeout")
	}
}

func TestPollCadence_SlowScriptNeverOverlaps(t *testing.T) {
	sim := simulateTimedPolls(t, false, []pollSpec{{name: "wait", interval: 30 * time.Second, dur: 45 * time.Second}}, 24*time.Hour, 5*time.Minute)
	r := sim.scripts["wait"]
	require.GreaterOrEqual(t, len(r.starts), 2)
	for i := 1; i < len(r.starts); i++ {
		require.False(t, r.starts[i].Before(r.ends[i-1]), "run %d started at %v before run %d ended at %v", i, r.starts[i], i-1, r.ends[i-1])
	}
}

func TestPollCadence_StandaloneHonoursInterval(t *testing.T) {
	sim := simulateTimedPolls(t, true, []pollSpec{{name: "wait", interval: 30 * time.Second}}, 24*time.Hour, 5*time.Minute)
	sim.requireCadence(t, "wait", 30*time.Second)
}
