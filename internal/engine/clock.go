package engine

import (
	"context"
	"sync"
	"time"
)

// stepClock is the context of a workflow_name step: a time limit on the whole
// called workflow that stops counting while the only thing happening under the
// step is a wait at a poll step (see PauseClocks and CountWork).
//
// Once expired, Err is context.DeadlineExceeded, here and in every context
// derived from it, as with context.WithTimeout. Deadline reports only the
// parent's: when this clock will expire is not known in advance.
type stepClock struct {
	context.Context // the parent

	outer *stepClock // the enclosing step's clock, or nil
	done  chan struct{}

	mu        sync.Mutex
	err       error
	remaining time.Duration // time left as of started
	started   time.Time     // when the clock last started counting
	timer     *time.Timer   // nil while paused
	working   int           // agent and script steps running under the step
	waiting   int           // poll waits under the step
}

// withStepClock returns a context that expires once limit has been counted.
func withStepClock(parent context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	c := &stepClock{
		Context:   parent,
		outer:     enclosingClock(parent),
		done:      make(chan struct{}),
		remaining: limit,
	}
	c.mu.Lock()
	c.update()
	c.mu.Unlock()
	stop := context.AfterFunc(parent, func() { c.finish(parent.Err()) })
	return c, func() {
		stop()
		c.finish(context.Canceled)
	}
}

func enclosingClock(ctx context.Context) *stepClock {
	c, _ := ctx.Value(clockKey).(*stepClock)
	return c
}

func (c *stepClock) Value(key any) any {
	if key == clockKey {
		return c
	}
	return c.Context.Value(key)
}

func (c *stepClock) Done() <-chan struct{} { return c.done }

func (c *stepClock) Err() error {
	// The parent's cancellation reaches done asynchronously; report it now.
	if err := c.Context.Err(); err != nil {
		c.finish(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *stepClock) finish(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finishLocked(err)
}

func (c *stepClock) finishLocked(err error) {
	if c.err != nil {
		return
	}
	c.err = err
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	close(c.done)
}

// update pauses or restarts the clock to match what is running under it.
// Caller must hold c.mu.
func (c *stepClock) update() {
	if c.err != nil {
		return
	}
	paused := c.waiting > 0 && c.working == 0
	switch {
	case paused && c.timer != nil:
		c.timer.Stop()
		c.timer = nil
		c.remaining -= time.Since(c.started)
		if c.remaining <= 0 {
			c.finishLocked(context.DeadlineExceeded)
		}
	case !paused && c.timer == nil:
		c.started = time.Now()
		c.timer = time.AfterFunc(c.remaining, c.expire)
	}
}

func (c *stepClock) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	// A timer stopped too late finds the clock paused, or restarted with
	// time still to run.
	if c.timer == nil || time.Since(c.started) < c.remaining {
		return
	}
	c.finishLocked(context.DeadlineExceeded)
}

// count adds to the work and wait tallies of every clock enclosing ctx and
// returns the func that takes them off again.
func count(ctx context.Context, working, waiting int) (undo func()) {
	add := func(sign int) {
		for c := enclosingClock(ctx); c != nil; c = c.outer {
			c.mu.Lock()
			c.working += sign * working
			c.waiting += sign * waiting
			c.update()
			c.mu.Unlock()
		}
	}
	add(1)
	return func() { add(-1) }
}

// PauseClocks marks a wait at a poll step: until resume is called, the time
// limits of the enclosing workflow_name steps do not count, except while an
// agent or script step is also running under them. The poll step's own time
// limit is unaffected.
func PauseClocks(ctx context.Context) (resume func()) {
	return count(ctx, 0, 1)
}

// CountWork marks agent or script work, which keeps the enclosing clocks
// counting until done is called even while another branch waits. The engine
// does this for agent and script steps; executors need it only for scripts
// they run on behalf of other kinds of step.
func CountWork(ctx context.Context) (done func()) {
	return count(ctx, 1, 0)
}
