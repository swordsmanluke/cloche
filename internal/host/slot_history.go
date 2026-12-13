package host

import (
	"context"
	"time"
)

// What the daemon's history samples read from a loop: how busy its slots are,
// how much work waits for one, and how long each run that got one had waited.

// ObserveTasks notes which of the tracker's tasks are waiting for a slot. The
// loop only lists tasks while it has a slot free, so the daemon also passes in
// the lists it fetches for other reasons; without them a task that arrives
// while every slot is busy would look like it never waited.
func (l *Loop) ObserveTasks(tasks []Task) {
	l.dedupMu.Lock()
	defer l.dedupMu.Unlock()
	l.observeTasksLocked(tasks, time.Now())
}

// observeTasksLocked keeps, for each task the loop could pick, when it was
// first seen so. The caller holds dedupMu.
func (l *Loop) observeTasksLocked(tasks []Task, now time.Time) {
	waiting := make(map[string]time.Time)
	for _, t := range tasks {
		if t.ID == "" || !t.IsOpen() {
			continue
		}
		if ts, ok := l.dedup[t.ID]; ok && now.Sub(ts) < l.config.DedupTimeout {
			continue // already assigned
		}
		since, ok := l.slotWaiting[t.ID]
		if !ok {
			since = now
		}
		waiting[t.ID] = since
	}
	l.slotWaiting = waiting
}

// SetOnSlotWait registers fn to be told, for each run that gets a slot (a new
// task or a run resuming after a poll step), how long it had waited for it.
// Call before Start.
func (l *Loop) SetOnSlotWait(fn func(limit int, wait time.Duration)) {
	l.onSlotWait = fn
}

func (l *Loop) slotGranted(since time.Time) {
	if l.onSlotWait == nil {
		return
	}
	var wait time.Duration
	if !since.IsZero() {
		wait = time.Since(since)
	}
	l.onSlotWait(l.MaxConcurrent(), wait)
}

// SlotCounts returns the busy slots, the number of tasks and resuming runs
// waiting for one, and the runs parked at a poll step. A run at a poll step is
// in state waiting and holds no slot, so polls is not part of busy.
func (l *Loop) SlotCounts(ctx context.Context) (busy, queued, polls int, err error) {
	busy, err = l.store.CountActiveRunsByProject(ctx, l.config.ProjectDir, true)
	if err != nil {
		return 0, 0, 0, err
	}
	polls, err = l.store.CountWaitingRunsByProject(ctx, l.config.ProjectDir, true)
	if err != nil {
		return 0, 0, 0, err
	}
	l.dedupMu.Lock()
	queued = len(l.slotWaiting)
	l.dedupMu.Unlock()
	if l.pollCoord != nil {
		queued += l.pollCoord.PendingResumeCount(l.config.ProjectDir)
	}
	return busy, queued, polls, nil
}
