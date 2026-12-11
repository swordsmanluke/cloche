package host

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/ports"
)

// PollCoordinator manages poll step poll sessions. Individual executors
// register sessions and block on result channels. Every poll, the first
// included, fires from the session's own timer, so neither the cadence nor the
// 4× overage check depends on an orchestration loop. DrivePolls remains as a
// catch-up.
//
// Design: the executor goroutine blocks on a result channel. Poll scripts run
// in a background goroutine. When the script returns a
// decision (non-empty, non-pending result), the result is sent on the
// channel, unblocking the executor.
type PollCoordinator struct {
	mu       sync.Mutex
	sessions map[string]*pollSession

	// Concurrency-slot handoff: a parked executor goroutine calls ReleaseSlot
	// before blocking so the orchestration loop can use its slot for other
	// work, then ReacquireSlot before resuming, so it gets priority over
	// brand-new task launches. See Loop.runPhased.
	//
	// The coordinator is shared by every project's loop, but each loop counts
	// its own slots, so slot state is partitioned by scope (the project
	// directory). A shared pool would let one loop drain or grant another
	// loop's releases, leaving phantom in-flight slots that never complete.
	slotMu sync.Mutex
	slots  map[string]*slotState

	// now is the coordinator's clock; nil means time.Now. Tests swap in a fake
	// clock (see FakePollClock) to check poll cadence
	// without sleeping.
	now func() time.Time

	// afterFunc schedules f to run after d and returns a stop function; nil
	// means time.AfterFunc. Tests swap in the fake clock's timers.
	afterFunc func(d time.Duration, f func()) (stop func())

	// store is the PollStore last handed to DrivePolls; timer-driven polls
	// use it to persist last_poll_at the same way loop-driven ones do.
	store ports.PollStore
}

func (c *PollCoordinator) schedule(d time.Duration, f func()) func() {
	if c.afterFunc != nil {
		return c.afterFunc(d, f)
	}
	return realPollClock{}.AfterFunc(d, f)
}

// scheduleNext arms s's own timer to fire when its next poll is due
// (lastPollAt+interval), independent of the orchestration loop tick.
// Caller must hold c.mu.
func (c *PollCoordinator) scheduleNext(s *pollSession) {
	if s.stopTimer != nil {
		s.stopTimer()
	}
	delay := s.lastPollAt.Add(s.interval).Sub(c.clock())
	if delay < 0 {
		delay = 0
	}
	s.stopTimer = c.schedule(delay, func() { c.timerFired(s) })
}

// timerFired runs when a session's own timer elapses: either the next poll is
// due, or the invocation in flight has run past its limit.
func (c *PollCoordinator) timerFired(s *pollSession) {
	c.mu.Lock()
	key := sessionKey(s.runID, s.stepName)
	cur, ok := c.sessions[key]
	if !ok || cur != s {
		c.mu.Unlock()
		return
	}
	store := c.store
	if s.inFlight {
		overdue := c.clock().Sub(s.invStart) > 4*s.interval
		if overdue {
			c.dropOverdue(key, s)
		}
		c.mu.Unlock()
		if overdue {
			deliverOverdue(context.Background(), s, store)
		}
		return
	}
	due := c.clock().Sub(s.lastPollAt) >= s.interval
	c.mu.Unlock()
	if due {
		c.triggerPoll(s, store)
	}
}

// dropOverdue cancels a session whose invocation ran past 4× its interval.
// Caller must hold c.mu and then call deliverOverdue without it.
func (c *PollCoordinator) dropOverdue(key string, s *pollSession) {
	log.Printf("poll coordinator: step %q run %q: invocation running for %v (>4× interval %v), failing",
		s.stepName, s.runID, c.clock().Sub(s.invStart).Round(time.Second), s.interval)
	if s.invCancel != nil {
		s.invCancel()
	}
	s.inFlight = false
	s.invCancel = nil
	if s.stopTimer != nil {
		s.stopTimer()
	}
	delete(c.sessions, key)
}

func deliverOverdue(ctx context.Context, s *pollSession, store ports.PollStore) {
	s.resultCh <- "fail"
	if store != nil {
		// Safe to ignore: the waiting executor deletes the record again once
		// it receives the result.
		_ = store.DeletePoll(ctx, s.runID, s.stepName)
	}
}

func (c *PollCoordinator) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// slotState is the slot-handoff state for one scope (one project's loop).
type slotState struct {
	loop        chan struct{}    // identifies the loop serving this scope; closed when it exits, nil when none
	released    int              // pending ReleaseSlot() calls not yet applied to inFlight
	resumeQueue []*resumeRequest // FIFO of pending ReacquireSlot() grants
	wake        chan struct{}    // buffered(1); wakes the loop to reprocess slot state
}

// slotsFor returns the slot state for scope, creating it on first use.
// Caller must hold slotMu.
func (c *PollCoordinator) slotsFor(scope string) *slotState {
	st, ok := c.slots[scope]
	if !ok {
		st = &slotState{wake: make(chan struct{}, 1)}
		c.slots[scope] = st
	}
	return st
}

// WakeChan returns the channel that signals the loop for scope to reprocess
// slot state.
func (c *PollCoordinator) WakeChan(scope string) chan struct{} {
	c.slotMu.Lock()
	defer c.slotMu.Unlock()
	return c.slotsFor(scope).wake
}

// resumeRequest tracks a single pending ReacquireSlot() call, identifying the
// run/step waiting to resume and when it started waiting, for observability
// (see PendingResumes).
type resumeRequest struct {
	runID    string
	stepName string
	queuedAt time.Time
	grant    chan struct{}
}

// ResumeInfo describes a run currently waiting to reacquire a concurrency
// slot after finishing a poll step. Exposed for occupancy reporting.
type ResumeInfo struct {
	RunID    string
	StepName string
	QueuedAt time.Time
}

type pollSession struct {
	runID      string
	stepName   string                                    // the step's call path (see domain.CallPathSep)
	resultCh   chan string                               // buffered(1); executor blocks on this
	invokeFn   func(ctx context.Context) (string, error) // runs one poll invocation
	interval   time.Duration
	lastPollAt time.Time // time the last poll invocation was started
	inFlight   bool      // true while an invocation goroutine is running
	invStart   time.Time // when the current in-flight invocation started
	invCancel  context.CancelFunc
	stopTimer  func() // cancels the session's next-due timer
}

// NewPollCoordinator creates a new PollCoordinator.
func NewPollCoordinator() *PollCoordinator {
	return &PollCoordinator{
		sessions: make(map[string]*pollSession),
		slots:    make(map[string]*slotState),
	}
}

// serveSlots records that a loop for scope has started handing out slots. The
// returned func must be called when that loop exits: it frees every run still
// waiting to resume, since nothing else would ever grant it.
func (c *PollCoordinator) serveSlots(scope string) (stop func()) {
	loop := make(chan struct{})
	c.slotMu.Lock()
	st := c.slotsFor(scope)
	st.endLoop()
	st.loop = loop
	c.slotMu.Unlock()
	return func() {
		c.slotMu.Lock()
		defer c.slotMu.Unlock()
		if st.loop == loop {
			st.endLoop()
		}
	}
}

// endLoop drops the state belonging to the serving loop. Caller must hold slotMu.
func (st *slotState) endLoop() {
	if st.loop == nil {
		return
	}
	close(st.loop)
	st.loop = nil
	st.released = 0
	for _, req := range st.resumeQueue {
		req.grant <- struct{}{}
	}
	st.resumeQueue = nil
}

// ReleaseSlot gives up a concurrency slot without exiting the calling
// goroutine. Called by an executor goroutine right before it parks at a poll
// step, so the orchestration loop for scope can immediately use the freed slot
// for other work while this run waits. Must be paired with exactly one
// ReacquireSlot call, which is given the returned value: it identifies the
// loop the slot was released to (nil when no loop is serving scope).
func (c *PollCoordinator) ReleaseSlot(scope string) chan struct{} {
	c.slotMu.Lock()
	st := c.slotsFor(scope)
	loop := st.loop
	if loop != nil {
		st.released++
	}
	c.slotMu.Unlock()
	c.wakeLoop(scope)
	return loop
}

// ReacquireSlot blocks until the orchestration loop for scope grants this run
// a concurrency slot again. Pending reacquire requests are served ahead of
// brand-new task launches (see Loop.runPhased), so a poll step that becomes
// ready resumes before the loop starts unrelated work. runID and stepName
// identify the waiting run for occupancy reporting (see PendingResumes).
//
// A loop only counts the runs it launched itself, so when the loop the slot
// was released to has exited, there is nothing to reacquire and this returns
// at once, even if another loop has since started.
func (c *PollCoordinator) ReacquireSlot(scope, runID, stepName string, loop chan struct{}) {
	grant := make(chan struct{}, 1)
	req := &resumeRequest{runID: runID, stepName: stepName, queuedAt: time.Now(), grant: grant}
	c.slotMu.Lock()
	st := c.slotsFor(scope)
	if loop == nil || st.loop != loop {
		c.slotMu.Unlock()
		return
	}
	st.resumeQueue = append(st.resumeQueue, req)
	c.slotMu.Unlock()
	c.wakeLoop(scope)
	<-grant
}

func (c *PollCoordinator) wakeLoop(scope string) {
	select {
	case c.WakeChan(scope) <- struct{}{}:
	default:
	}
}

// drainReleasedSlots returns the number of ReleaseSlot calls made for scope
// since the last call, resetting the counter to zero. Called by the
// orchestration loop.
func (c *PollCoordinator) drainReleasedSlots(scope string) int {
	c.slotMu.Lock()
	defer c.slotMu.Unlock()
	st := c.slotsFor(scope)
	n := st.released
	st.released = 0
	return n
}

// grantNextResume signals the oldest pending ReacquireSlot call for scope to
// proceed. Returns true if a request was granted. Called by the orchestration
// loop before it considers launching a brand-new task.
func (c *PollCoordinator) grantNextResume(scope string) bool {
	c.slotMu.Lock()
	st := c.slotsFor(scope)
	if len(st.resumeQueue) == 0 {
		c.slotMu.Unlock()
		return false
	}
	req := st.resumeQueue[0]
	st.resumeQueue = st.resumeQueue[1:]
	c.slotMu.Unlock()
	req.grant <- struct{}{}
	return true
}

// PendingResumeCount reports how many parked runs in scope are currently
// waiting to reacquire a concurrency slot. Exposed for tests/observability.
func (c *PollCoordinator) PendingResumeCount(scope string) int {
	c.slotMu.Lock()
	defer c.slotMu.Unlock()
	return len(c.slotsFor(scope).resumeQueue)
}

// PendingResumes returns the runs in scope currently waiting to reacquire a
// concurrency slot after finishing a poll step, oldest first. Exposed for
// occupancy reporting (see Loop.QueuedTasks).
func (c *PollCoordinator) PendingResumes(scope string) []ResumeInfo {
	c.slotMu.Lock()
	defer c.slotMu.Unlock()
	q := c.slotsFor(scope).resumeQueue
	out := make([]ResumeInfo, len(q))
	for i, req := range q {
		out[i] = ResumeInfo{RunID: req.runID, StepName: req.stepName, QueuedAt: req.queuedAt}
	}
	return out
}

func sessionKey(runID, stepName string) string {
	return runID + ":" + stepName
}

// Register creates a session for (runID, stepName) and returns a channel
// that receives the final result when the poll script returns a decision.
// The first poll is due at once.
func (c *PollCoordinator) Register(
	runID, stepName string,
	invokeFn func(ctx context.Context) (string, error),
	interval time.Duration,
) <-chan string {
	c.mu.Lock()
	defer c.mu.Unlock()

	ch := make(chan string, 1)
	s := &pollSession{
		runID:      runID,
		stepName:   stepName,
		resultCh:   ch,
		invokeFn:   invokeFn,
		interval:   interval,
		lastPollAt: c.clock().Add(-interval), // eligible for immediate first poll
	}
	c.sessions[sessionKey(runID, stepName)] = s
	c.scheduleNext(s)
	return ch
}

// Unregister removes the session and cancels any in-flight invocation.
// Called when the executor's context is cancelled (e.g. step timeout).
func (c *PollCoordinator) Unregister(runID, stepName string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := sessionKey(runID, stepName)
	if s, ok := c.sessions[key]; ok {
		if s.invCancel != nil {
			s.invCancel()
		}
		if s.stopTimer != nil {
			s.stopTimer()
		}
		delete(c.sessions, key)
	}
}

// DrivePolls checks all sessions and:
//   - triggers polls that are due (now >= lastPollAt + interval)
//   - fails sessions whose in-flight invocation exceeds 4× the interval
//
// Should be called on each orchestration loop tick. store is optional; when
// provided, last_poll_at is updated in the DB after each pending result.
func (c *PollCoordinator) DrivePolls(ctx context.Context, store ports.PollStore) {
	c.mu.Lock()
	var toTrigger []*pollSession
	var toFail []*pollSession
	if store != nil {
		c.store = store
	}
	now := c.clock()
	for key, s := range c.sessions {
		if s.inFlight {
			if now.Sub(s.invStart) > 4*s.interval {
				c.dropOverdue(key, s)
				toFail = append(toFail, s)
			}
		} else if now.Sub(s.lastPollAt) >= s.interval {
			toTrigger = append(toTrigger, s)
		}
	}
	c.mu.Unlock()

	// Deliver fail results outside the lock.
	for _, s := range toFail {
		deliverOverdue(ctx, s, store)
	}

	for _, s := range toTrigger {
		c.triggerPoll(s, store)
	}
}

// triggerPoll starts a background invocation for the given session.
func (c *PollCoordinator) triggerPoll(s *pollSession, store ports.PollStore) {
	c.mu.Lock()
	key := sessionKey(s.runID, s.stepName)
	if _, ok := c.sessions[key]; !ok {
		c.mu.Unlock()
		return // session was unregistered
	}
	if s.inFlight {
		c.mu.Unlock()
		return // already running
	}

	invCtx, invCancel := context.WithCancel(context.Background())
	s.inFlight = true
	s.invStart = c.clock()
	s.invCancel = invCancel
	if s.stopTimer != nil {
		s.stopTimer()
	}
	s.stopTimer = c.schedule(4*s.interval+time.Millisecond, func() { c.timerFired(s) })
	runID := s.runID
	stepName := s.stepName
	invokeFn := s.invokeFn
	log.Printf("poll coordinator: polling step %q run %q (interval=%v)", stepName, runID, s.interval)
	c.mu.Unlock()

	go func() {
		result, err := invokeFn(invCtx)
		// Note: invCancel() is called at the end of each path to release resources.
		// It must NOT be called before checking invCtx.Err(), because calling it
		// would set invCtx.Err() != nil and mask whether an external cancellation
		// (from Unregister or 4× overage check) occurred.

		c.mu.Lock()
		s2, ok := c.sessions[sessionKey(runID, stepName)]
		if !ok {
			// Session unregistered while in-flight (e.g. executor context cancelled).
			c.mu.Unlock()
			invCancel()
			return
		}

		// If the invocation context was cancelled by an external caller
		// (Unregister or 4× overage check), do not deliver any result —
		// the caller already handled it.
		if invCtx.Err() != nil {
			s2.inFlight = false
			s2.invCancel = nil
			c.mu.Unlock()
			invCancel()
			return
		}

		s2.inFlight = false
		s2.invCancel = nil

		var deliver string
		if err != nil {
			log.Printf("poll coordinator: poll error for step %q run %q: %v", stepName, runID, err)
			deliver = "fail"
		} else {
			deliver = result // "" = pending, non-empty = decision
		}

		if deliver != "" {
			// Decision (or error): deliver result and clean up.
			if s2.stopTimer != nil {
				s2.stopTimer()
			}
			s2.resultCh <- deliver
			delete(c.sessions, sessionKey(runID, stepName))
			c.mu.Unlock()
			invCancel()
			if store != nil {
				_ = store.DeletePoll(context.Background(), runID, stepName)
			}
		} else {
			// Pending: record the poll timestamp and continue.
			s2.lastPollAt = c.clock()
			c.scheduleNext(s2)
			lastPollAt := s2.lastPollAt
			c.mu.Unlock()
			invCancel()
			if store != nil {
				recordPoll(store, runID, stepName, lastPollAt)
			}
		}
	}()
}

// useStore sets the store timer-driven polls record to, so a run that no
// loop ever drives still has its poll count kept. nil is ignored.
func (c *PollCoordinator) useStore(store ports.PollStore) {
	if store == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.store = store
}

// recordPoll counts one pending check on an existing poll record.
func recordPoll(store ports.PollStore, runID, stepName string, at time.Time) {
	rec, err := store.GetPoll(context.Background(), runID, stepName)
	if err == nil && rec != nil {
		rec.LastPollAt = at
		rec.PollCount++
		err = store.UpsertPoll(context.Background(), rec)
	}
	if err != nil {
		log.Printf("poll coordinator: counting a poll of step %s in run %s: %v", stepName, runID, err)
	}
}

// SessionCount returns the number of active sessions. Useful for testing.
func (c *PollCoordinator) SessionCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sessions)
}
