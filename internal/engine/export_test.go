package engine

import (
	"context"
	"time"
)

// ClockLimit is the time limit of the workflow_name step ctx belongs to, which
// its context does not expose as a deadline. Valid until the clock first
// pauses.
func ClockLimit(ctx context.Context) (time.Duration, bool) {
	c := enclosingClock(ctx)
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remaining, true
}
