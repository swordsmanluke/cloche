package grpc

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
)

// daemonStop is the daemon-wide shutdown signal. Every host run executes
// under a context derived from ctx and carrying ctx.Done() as its engine
// shutdown signal (engine.WithShutdownSignal), so cancelling ctx both
// cancels each run's current step and stops its engine from launching
// another — including fail-branch cleanup such as unclaim, which would only
// call back into a daemon that is going away. Initialised lazily so every
// way of constructing a ClocheServer gets one.
type daemonStop struct {
	once   sync.Once
	ctx    context.Context
	cancel context.CancelFunc
}

func (d *daemonStop) init() {
	d.once.Do(func() { d.ctx, d.cancel = context.WithCancel(context.Background()) })
}

// hostRunContext returns the context a host run executes under: cancelled by
// its own cancel func (cloche stop, which still walks fail wires) and by
// BeginShutdown (which does not).
func (s *ClocheServer) hostRunContext() (context.Context, context.CancelFunc) {
	s.daemonStop.init()
	ctx, cancel := context.WithCancel(s.daemonStop.ctx)
	return engine.WithShutdownSignal(ctx, s.daemonStop.ctx.Done()), cancel
}

// withShutdownSignal attaches the daemon shutdown signal to ctx without
// otherwise tying ctx to it, for host workflows the orchestration loop runs
// inline (list-tasks, claim-task).
func (s *ClocheServer) withShutdownSignal(ctx context.Context) context.Context {
	s.daemonStop.init()
	return engine.WithShutdownSignal(ctx, s.daemonStop.ctx.Done())
}

// BeginShutdown stops all host-side work so that no host step starts after
// it returns: it fires the shutdown signal (cancelling every host run's
// context, including runs dispatched later), calls each registered host-run
// and loop-run cancel func (DRA wake-ups use theirs to tear down their
// container), and stops every orchestration loop. It does not wait; see
// WaitHostRuns. Safe to call more than once.
func (s *ClocheServer) BeginShutdown() {
	s.daemonStop.init()
	s.daemonStop.cancel()

	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.hostCancels)+len(s.attemptCancels))
	for _, c := range s.hostCancels {
		cancels = append(cancels, c)
	}
	for _, c := range s.attemptCancels {
		cancels = append(cancels, c)
	}
	loops := s.loops
	s.loops = make(map[string]*host.Loop)
	s.mu.Unlock()

	// Outside s.mu: a cancel func may itself take it (DRA wake teardown).
	for _, cancel := range cancels {
		cancel()
	}
	for _, loop := range loops {
		loop.Stop()
	}
}

// WaitHostRuns waits up to timeout for every host run (direct, resumed, DRA
// wake-up, and loop-dispatched main) to finish and record its end. It
// returns the IDs still running when it gave up — host run IDs, and
// "attempt:<id>" for loop runs — or nil once all have finished. A step that
// ignores cancellation can hold its run past the timeout; the caller exits
// anyway and the next daemon start marks the run failed.
func (s *ClocheServer) WaitHostRuns(timeout time.Duration) []string {
	deadline := time.Now().Add(timeout)
	for {
		remaining := s.activeHostRuns()
		if len(remaining) == 0 || !time.Now().Before(deadline) {
			return remaining
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (s *ClocheServer) activeHostRuns() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.hostCancels)+len(s.attemptCancels) == 0 {
		return nil
	}
	ids := make([]string, 0, len(s.hostCancels)+len(s.attemptCancels))
	for id := range s.hostCancels {
		ids = append(ids, id)
	}
	for id := range s.attemptCancels {
		ids = append(ids, "attempt:"+id)
	}
	sort.Strings(ids)
	return ids
}
