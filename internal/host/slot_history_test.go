package host

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A task that turns up while every slot is busy is only listed by the loop once
// a slot frees; ObserveTasks is what dates its wait from its arrival.
func TestPhaseLoop_RecordsSlotWaits(t *testing.T) {
	first := Task{ID: "one", Status: "open"}
	both := []Task{first, {ID: "two", Status: "open"}, {ID: "done", Status: "closed"}}
	arrived := make(chan struct{})
	release := make(chan struct{})
	list := func(context.Context, string) ([]Task, error) {
		select {
		case <-arrived:
			return both, nil
		default:
			return []Task{first}, nil
		}
	}
	main := func(_ context.Context, _, taskID, _, _ string) (*RunResult, error) {
		if taskID == "one" {
			<-release
		}
		return &RunResult{State: "succeeded"}, nil
	}
	loop := NewPhaseLoop(LoopConfig{ProjectDir: t.TempDir(), MaxConcurrent: 1, DedupTimeout: time.Hour},
		newSQLiteStore(t), list, main)
	waits := make(chan time.Duration, 4)
	loop.SetOnSlotWait(func(limit int, wait time.Duration) {
		assert.Equal(t, 1, limit)
		waits <- wait
	})
	loop.Start()
	defer loop.Stop()

	next := func() time.Duration {
		select {
		case w := <-waits:
			return w
		case <-time.After(10 * time.Second):
			require.FailNow(t, "no run got a slot")
			return 0
		}
	}
	assert.Less(t, next(), 100*time.Millisecond, "a free slot: no wait")

	close(arrived)
	loop.ObserveTasks(both)
	_, queued, err := loop.SlotCounts(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, queued, "only the open, unassigned task waits")

	time.Sleep(150 * time.Millisecond)
	close(release)
	assert.GreaterOrEqual(t, next(), 150*time.Millisecond)
}

// A loop whose cap was raised at runtime reports the raised cap, not the
// configured one, to the slot history.
func TestPhaseLoop_SlotWaitReportsRaisedCap(t *testing.T) {
	list := func(context.Context, string) ([]Task, error) { return []Task{{ID: "one", Status: "open"}}, nil }
	main := func(context.Context, string, string, string, string) (*RunResult, error) {
		return &RunResult{State: "succeeded"}, nil
	}
	loop := NewPhaseLoop(LoopConfig{ProjectDir: t.TempDir(), MaxConcurrent: 2, DedupTimeout: time.Hour},
		newSQLiteStore(t), list, main)
	limits := make(chan int, 4)
	loop.SetOnSlotWait(func(limit int, _ time.Duration) { limits <- limit })
	loop.SetMaxConcurrent(6)
	loop.Start()
	defer loop.Stop()

	select {
	case got := <-limits:
		assert.Equal(t, 6, got)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "no run got a slot")
	}
}
