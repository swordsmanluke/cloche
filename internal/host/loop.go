package host

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/swordsmanluke/cloche/internal/activitylog"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// AttemptIDMetadataKey is the gRPC metadata key used to propagate an attempt ID
// from a host executor to a child container dispatch.
const AttemptIDMetadataKey = "x-cloche-attempt-id"

const (
	defaultMaxConcurrent          = 1
	defaultDedupTimeout           = 5 * time.Minute
	defaultMaxConsecutiveFailures = 3
	idlePollInterval              = 2 * time.Minute
	capacityPollInterval          = 30 * time.Second
)

// LoopConfig holds configuration for an orchestration loop.
type LoopConfig struct {
	ProjectDir             string
	MaxConcurrent          int
	Emergency              int           // urgent tasks that may launch above MaxConcurrent (0 = off)
	StaggerDelay           time.Duration // delay between launching consecutive runs
	DedupTimeout           time.Duration // how long to suppress reassignment of the same task ID
	StopOnError            bool          // halt loop on unrecovered error (allow in-flight work to finish)
	MaxConsecutiveFailures int           // halt loop after N consecutive failures (default: 3, must be > 0)
	Once                   bool          // launch at most one task, then stop (launched run continues)
}

// ListTasksFunc is called to discover available tasks. It should run the
// list-tasks workflow (or equivalent) and return the parsed tasks.
type ListTasksFunc func(ctx context.Context, projectDir string) ([]Task, error)

// MainFunc is called to execute the main workflow for a given task.
// attemptID is the ID of the Attempt record created for this loop iteration.
type MainFunc func(ctx context.Context, projectDir string, taskID string, taskTitle string, attemptID string) (*RunResult, error)

// ClaimFunc runs the claim-task phase for a picked task before main. It
// returns (nil, nil) when the project has no claim-task phase (main then
// claims for itself). A lost claim is ClaimResult.Unavailable, not an error.
type ClaimFunc func(ctx context.Context, projectDir, taskID, attemptID string) (*ClaimResult, error)

// RunFunc is the legacy function signature for launching a host workflow run.
// When taskID is non-empty, the runner should propagate it as CLOCHE_TASK_ID.
// attemptID is the ID of the Attempt record for this run (may be empty).
type RunFunc func(ctx context.Context, projectDir string, taskID string, attemptID string) (*RunResult, error)

// TaskAssignment tracks the assignment state of a task.
type TaskAssignment struct {
	AssignedAt time.Time
	RunID      string // run ID handling this task (set after main completes)
}

// TaskStateEntry combines a task with its assignment state.
type TaskStateEntry struct {
	Task        Task
	Assigned    bool
	AssignedAt  time.Time
	RunID       string    // empty if not yet known
	QueuedSince time.Time // set when the task is open but not yet assigned a slot
}

// OccupancySlot describes a single busy concurrency slot: an in-flight host
// run currently occupying it.
type OccupancySlot struct {
	Index       int
	RunID       string
	TaskID      string
	AttemptID   string
	CurrentStep string
	StartedAt   time.Time
}

// QueuedEntry describes a task or run waiting for a concurrency slot. Reason
// is "capacity" (an open task discovered but no free slot yet) or "resuming"
// (a run that finished a poll step and is waiting to reacquire its slot).
type QueuedEntry struct {
	TaskID string
	RunID  string
	Reason string
	Since  time.Time
}

// PollEntry describes a poll step currently being driven asynchronously —
// parked, not holding a concurrency slot.
type PollEntry struct {
	RunID      string
	Step       string
	LastPollAt time.Time
	PollCount  int
}

// Occupancy summarizes a loop's current concurrency-slot usage: which runs
// hold a slot, what's queued waiting for one, and which polls are being
// driven asynchronously without holding a slot.
type Occupancy struct {
	MaxConcurrency int
	Slots          []OccupancySlot
	Queued         []QueuedEntry
	Polls          []PollEntry
}

// Loop manages a continuous orchestration loop for a project, keeping up to
// MaxConcurrent host workflow runs active at all times when work is available.
//
// The loop uses a two-phase approach: list-tasks discovers available work and
// main executes the work for each task. When no list-tasks function is
// configured (e.g. via NewLoop without a task assigner), an untracked sentinel
// task is used so main runs continuously.
//
// On each tick the loop also drives poll step polling via drivePollSteps,
// which calls PollCoordinator.DrivePolls to trigger due poll invocations and
// deliver decisions to waiting executor goroutines.
type Loop struct {
	config              LoopConfig
	listTasks           ListTasksFunc
	mainFn              MainFunc
	claimFn             ClaimFunc // optional; claim-task phase run before main
	store               ports.RunStore
	taskStore           ports.TaskStore                 // optional; ensures Task records exist when set
	activityLog         *activitylog.Logger             // optional; records attempt lifecycle events
	assigner            TaskAssigner                    // optional; feeds listTasks in NewLoop-created loops
	pollCoord           *PollCoordinator                // optional; drives poll step polling on each tick
	pollStore           ports.PollStore                 // optional; persists poll step poll state
	helpArchiver        HelpArchiver                    // optional; archives a task's help threads on success
	postTaskScanner     PostTaskScanner                 // optional; enqueues an intent-scan after a task succeeds
	onAttemptComplete   func(projectDir string)         // optional; notified whenever an attempt reaches a terminal state
	onAttemptFailed     func(projectDir, taskID string) // optional; notified when a task's attempt fails
	onTaskResult        func(TaskResult)                // optional; notified when a task finishes, fails or parks
	taskLabels          sync.Map                        // task id -> []string labels seen at assignment
	taskBaseFields      sync.Map                        // task id -> string base_branch field seen at assignment
	launchGate          func() bool                     // optional; true holds back new launches (budget cap)
	gateLogged          atomic.Bool
	emergencyOverflow   atomic.Bool // urgent tasks launch even while the launch gate holds
	stopCh              chan struct{}
	mu                  sync.Mutex
	running             bool
	failureMu           sync.Mutex
	consecutiveFailures int // number of consecutive failed runs
	dedupMu             sync.Mutex
	dedup               map[string]time.Time // task ID -> last assignment time
	tasksMu             sync.RWMutex
	lastTasks           []Task                    // most recently fetched tasks
	taskRuns            map[string]TaskAssignment // task ID -> assignment info
	queuedSince         map[string]time.Time      // task ID -> time first observed open+unassigned; guarded by dedupMu
	slotWaiting         map[string]time.Time      // pickable task ID -> first seen waiting (see slot_history.go); guarded by dedupMu
	pickedSince         time.Time                 // when the last picked task started waiting; loop goroutine only
	onSlotWait          func(limit int, wait time.Duration)
}

// NewLoop creates an orchestration loop using a single run function. Internally
// it uses the three-phase approach: if a task assigner is configured via
// SetTaskAssigner, tasks are discovered through it and their IDs passed to
// runFn; without a task assigner the loop runs runFn continuously with an empty
// task ID (no task-level tracking).
func NewLoop(cfg LoopConfig, store ports.RunStore, runFn RunFunc) *Loop {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = defaultMaxConcurrent
	}
	if cfg.DedupTimeout <= 0 {
		cfg.DedupTimeout = defaultDedupTimeout
	}
	if cfg.MaxConsecutiveFailures <= 0 {
		cfg.MaxConsecutiveFailures = defaultMaxConsecutiveFailures
	}
	l := &Loop{
		config:      cfg,
		store:       store,
		dedup:       make(map[string]time.Time),
		taskRuns:    make(map[string]TaskAssignment),
		queuedSince: make(map[string]time.Time),
	}
	// listTasks delegates to the assigner when set, otherwise returns a single
	// untracked sentinel task (empty ID) so main runs unconditionally.
	l.listTasks = func(ctx context.Context, projectDir string) ([]Task, error) {
		if l.assigner != nil {
			return l.assigner.ListTasks(ctx, projectDir)
		}
		return []Task{{ID: ""}}, nil
	}
	l.mainFn = func(ctx context.Context, projectDir string, taskID string, _ string, attemptID string) (*RunResult, error) {
		return runFn(ctx, projectDir, taskID, attemptID)
	}
	return l
}

// NewPhaseLoop creates a two-phase orchestration loop. The listTasksFn
// discovers available tasks and mainFn executes the main workflow for each task.
func NewPhaseLoop(cfg LoopConfig, store ports.RunStore, listTasksFn ListTasksFunc, mainFn MainFunc) *Loop {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = defaultMaxConcurrent
	}
	if cfg.DedupTimeout <= 0 {
		cfg.DedupTimeout = defaultDedupTimeout
	}
	if cfg.MaxConsecutiveFailures <= 0 {
		cfg.MaxConsecutiveFailures = defaultMaxConsecutiveFailures
	}
	return &Loop{
		config:      cfg,
		listTasks:   listTasksFn,
		mainFn:      mainFn,
		store:       store,
		dedup:       make(map[string]time.Time),
		taskRuns:    make(map[string]TaskAssignment),
		queuedSince: make(map[string]time.Time),
	}
}

// SetTaskAssigner configures a TaskAssigner for task discovery in loops created
// with NewLoop. Must be called before Start.
func (l *Loop) SetTaskAssigner(a TaskAssigner) {
	l.assigner = a
}

// SetClaimFunc configures the claim-task phase run for each picked task
// before main. Must be called before Start.
func (l *Loop) SetClaimFunc(fn ClaimFunc) {
	l.claimFn = fn
}

// gateRecheckInterval is how often a loop held back by the launch gate
// re-checks it. A variable so tests can shorten it.
var gateRecheckInterval = 10 * time.Second

// SetLaunchGate installs a gate consulted before each new task launch; while
// it reports true the loop launches nothing (the daily budget cap). A nil gate
// never blocks.
func (l *Loop) SetLaunchGate(gate func() bool) {
	l.tasksMu.Lock()
	defer l.tasksMu.Unlock()
	l.launchGate = gate
}

// SetEmergencyOverflow lets urgent tasks launch while the launch gate holds
// (budget emergency_overflow = true).
func (l *Loop) SetEmergencyOverflow(v bool) {
	l.emergencyOverflow.Store(v)
}

// launchMode says which tasks the slot arithmetic currently allows to launch.
type launchMode int

const (
	launchNone    launchMode = iota // no slot free
	launchUrgent                    // only an urgent task, in an emergency slot
	launchAnyOpen                   // any task
)

// slotLaunchMode is the slot arithmetic. inFlight tasks hold slots out of
// max ordinary plus emergency extra ones. Emergency tasks count against max,
// so an ordinary task starts only while inFlight < max; an urgent task may
// also start while inFlight < max+emergency.
func slotLaunchMode(inFlight, max, emergency int) launchMode {
	if emergency < 0 {
		emergency = 0
	}
	switch {
	case inFlight < max:
		return launchAnyOpen
	case inFlight < max+emergency:
		return launchUrgent
	}
	return launchNone
}

func (l *Loop) launchBlocked() bool {
	l.tasksMu.Lock()
	gate := l.launchGate
	l.tasksMu.Unlock()
	if gate == nil || !gate() {
		l.gateLogged.Store(false)
		return false
	}
	if !l.gateLogged.Swap(true) {
		log.Printf("orchestration loop: %s: daily budget cap reached; not launching new tasks", l.config.ProjectDir)
	}
	return true
}

// SetTaskStore configures a TaskStore so the loop can ensure Task records exist
// before creating Attempt records against them.
func (l *Loop) SetTaskStore(ts ports.TaskStore) {
	l.taskStore = ts
}

// SetActivityLogger attaches an activity logger so the loop records attempt
// lifecycle events (started/ended) to the project's .cloche/activity.log.
func (l *Loop) SetActivityLogger(al *activitylog.Logger) {
	l.activityLog = al
}

// SetPollCoordinator configures the PollCoordinator so the loop drives poll
// step polling on each tick. Must be called before Start.
func (l *Loop) SetPollCoordinator(coord *PollCoordinator) {
	l.pollCoord = coord
}

// SetPollStore configures the PollStore used by DrivePolls to
// persist last_poll_at timestamps. Must be called before Start.
func (l *Loop) SetPollStore(store ports.PollStore) {
	l.pollStore = store
}

// HelpArchiver archives a task's help threads once its attempt succeeds.
// Satisfied by *help.Router.
type HelpArchiver interface {
	ArchiveTaskThreads(ctx context.Context, taskID string) (int64, error)
}

// SetHelpArchiver configures the HelpArchiver used to archive a task's help
// threads when its attempt completes successfully.
func (l *Loop) SetHelpArchiver(archiver HelpArchiver) {
	l.helpArchiver = archiver
}

// PostTaskScanner enqueues an incremental intent-scan run after a task's
// attempt succeeds (config intent.scan_after_tasks). Satisfied by an
// adapter that dispatches the intent-scan host workflow.
type PostTaskScanner interface {
	EnqueueScan(ctx context.Context, projectDir, taskID string) error
}

// SetPostTaskScanner configures the PostTaskScanner invoked when a task's
// attempt completes successfully. Leave unset (nil) to disable — the caller
// is expected to only wire this in when intent.scan_after_tasks is on and
// the project defines an intent-scan workflow.
func (l *Loop) SetPostTaskScanner(scanner PostTaskScanner) {
	l.postTaskScanner = scanner
}

// SetOnAttemptComplete configures a callback invoked with the loop's project
// directory whenever an attempt reaches a terminal state (succeeded, failed,
// or cancelled) — used to trigger an out-of-band attention-cache refresh
// (see internal/attention.Cache) so the "Needs you" set doesn't wait for the
// next timer tick after a run finishes.
func (l *Loop) SetOnAttemptComplete(fn func(projectDir string)) {
	l.onAttemptComplete = fn
}

// KVTaskLabels is the attempt-scoped KV key holding the task's labels
// (newline-separated) as seen at assignment.
const KVTaskLabels = "_task.labels"

// TaskResult describes how a task's attempt ended, for DRA wake-up triggers.
type TaskResult struct {
	ProjectDir string
	TaskID     string
	Title      string
	Labels     []string
	State      domain.RunState
}

// SetOnTaskResult configures a callback invoked when a tracked task's attempt
// reaches a terminal or parked state, with the labels it carried when it was
// assigned.
func (l *Loop) SetOnTaskResult(fn func(TaskResult)) { l.onTaskResult = fn }

// SetOnAttemptFailed configures a callback invoked with the project directory
// and task ID whenever a task's attempt ends failed — used by the daemon to
// post a repeated-failure signal once the failure threshold is reached.
func (l *Loop) SetOnAttemptFailed(fn func(projectDir, taskID string)) {
	l.onAttemptFailed = fn
}

// PostTaskScannerConfigured reports whether a PostTaskScanner is wired for
// this loop, i.e. whether a task's successful attempt will trigger an
// intent-scan enqueue.
func (l *Loop) PostTaskScannerConfigured() bool {
	return l.postTaskScanner != nil
}

// Start begins the orchestration loop. No-op if already running.
func (l *Loop) Start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running {
		return
	}
	l.running = true
	l.stopCh = make(chan struct{})
	go l.run()
	log.Printf("orchestration loop: started for %s (max_concurrent=%d, stagger=%s)", l.config.ProjectDir, l.config.MaxConcurrent, l.config.StaggerDelay)
}

// Stop signals the loop to stop. Active runs continue to completion.
func (l *Loop) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.running {
		return
	}
	l.running = false
	close(l.stopCh)
	log.Printf("orchestration loop: stopped for %s", l.config.ProjectDir)
}

// Running returns whether the loop is currently active.
func (l *Loop) Running() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.running
}

// recordConsecutiveFailure increments the consecutive failure counter and
// returns true if the threshold has been reached.
func (l *Loop) recordConsecutiveFailure() bool {
	l.failureMu.Lock()
	defer l.failureMu.Unlock()
	l.consecutiveFailures++
	return l.consecutiveFailures >= l.config.MaxConsecutiveFailures
}

// resetConsecutiveFailures resets the consecutive failure counter to zero.
func (l *Loop) resetConsecutiveFailures() {
	l.failureMu.Lock()
	defer l.failureMu.Unlock()
	l.consecutiveFailures = 0
}

func (l *Loop) run() {
	l.runPhased()
}

// runPhased implements the two-phase orchestration loop:
// 1. list-tasks → discover available work
// 2. main → execute work for each open task (up to MaxConcurrent)
func (l *Loop) runPhased() {
	type result struct {
		state  domain.RunState
		errMsg string
	}

	completions := make(chan result, l.config.MaxConcurrent)
	inFlight := 0

	for {
		// Drive poll step polls on each loop tick.
		l.drivePollSteps()

		// Apply slots released by runs that parked at a poll step since the
		// last tick, freeing them up immediately for other work.
		if l.pollCoord != nil {
			if released := l.pollCoord.drainReleasedSlots(l.config.ProjectDir); released > 0 {
				inFlight -= released
				if inFlight < 0 {
					inFlight = 0
				}
			}
		}

		// Fill up to max concurrent slots.
		launched := 0
		gated := false
		for slotLaunchMode(inFlight, l.config.MaxConcurrent, l.config.Emergency) != launchNone {
			select {
			case <-l.stopCh:
				return
			default:
			}

			// Runs that finished polling and are just waiting to resume take
			// priority over brand-new task launches.
			if inFlight < l.config.MaxConcurrent && l.pollCoord != nil {
				// Only this loop grants its resumes, so the oldest pending
				// one is the one granted.
				pending := l.pollCoord.PendingResumes(l.config.ProjectDir)
				if l.pollCoord.grantNextResume(l.config.ProjectDir) {
					var since time.Time
					if len(pending) > 0 {
						since = pending[0].QueuedAt
					}
					l.slotGranted(since)
					inFlight++
					continue
				}
			}

			// Check how many host runs are active for this project.
			// The store count can exceed inFlight (e.g. resumed runs), so the
			// mode is the stricter of the two.
			active := l.countActiveHostRuns()
			mode := slotLaunchMode(inFlight, l.config.MaxConcurrent, l.config.Emergency)
			if m := slotLaunchMode(active, l.config.MaxConcurrent, l.config.Emergency); m < mode {
				mode = m
			}
			if mode == launchNone {
				break
			}

			// Stagger consecutive launches.
			if launched > 0 && l.config.StaggerDelay > 0 {
				if !l.sleep(l.config.StaggerDelay) {
					return
				}
			}

			// Budget gate: over the daily cap, launch nothing new. The loop
			// keeps ticking, so launching resumes on its own once usage is
			// back under the cap.
			// emergency_overflow lets urgent tasks through the gate.
			urgentOnly := mode == launchUrgent
			if l.launchBlocked() {
				if !l.emergencyOverflow.Load() || l.config.Emergency <= 0 {
					gated = true
					break
				}
				urgentOnly = true
			}

			// Phase 1: list-tasks — discover available work.
			taskID, taskTitle, taskRepos, ok := l.pickTaskFromPhase(urgentOnly)
			if !ok {
				if urgentOnly && mode == launchAnyOpen {
					gated = true // held by the gate; recheck soon
				}
				break // no assignable tasks
			}

			// Claim phase: runs before the attempt record exists, so a lost
			// claim leaves no trace. The attempt ID is allocated up front
			// because the phase's KV is namespaced by it.
			attempt := l.newAttempt(taskID)
			attempt.Repos = taskRepos
			// A task whose base branch is unusable is not claimed and runs no
			// workflow; it is recorded below as a failed attempt.
			baseBranch, tracked, baseErr := l.baseBranchFor(taskID, taskRepos)
			if baseErr == nil {
				// Set before the attempt is saved (it is stored on insert only):
				// containers are seeded and results land from this field.
				attempt.BaseBranch = baseBranch
			}
			if l.claimFn != nil && taskID != "" && baseErr == nil {
				claim, err := l.claimFn(context.Background(), l.config.ProjectDir, taskID, attempt.ID)
				if err != nil {
					log.Printf("orchestration loop: claim-task failed for %s task %s: %v", l.config.ProjectDir, taskID, err)
					continue // task stays deduped for the dedup window
				}
				if claim != nil && claim.Unavailable {
					log.Printf("orchestration loop: task %s unavailable (claimed elsewhere) for %s; skipping for dedup window", taskID, l.config.ProjectDir)
					continue
				}
				if claim != nil && claim.Title != "" {
					taskTitle = claim.Title
				}
				if err := RecordTaskEvent(l.config.ProjectDir, TaskEvent{TaskID: taskID, Kind: TaskEventClaimed, Source: TaskEventSourceLoop}); err != nil {
					log.Printf("orchestration loop: recording claim of task %s: %v", taskID, err)
				}
			}

			// Create an Attempt record for this loop iteration.
			attemptID, saveErr := l.saveAttemptForTask(attempt, taskTitle, l.config.ProjectDir)
			if saveErr != nil {
				if attempt.BaseBranch != "" {
					// Without the record the run would use HEAD and land on
					// whatever is checked out.
					baseErr = fmt.Errorf("recording base branch %q on attempt %s: %w", attempt.BaseBranch, attemptID, saveErr)
				} else {
					log.Printf("orchestration loop: failed to create attempt for task %s: %v", taskID, saveErr)
				}
			}
			if v, ok := l.taskLabels.Load(taskID); ok && attemptID != "" {
				if labels, _ := v.([]string); len(labels) > 0 {
					// Recorded so paths that only know the run (parking) can
					// still resolve the task's owning DRA.
					_ = l.store.SetContextKey(context.Background(), taskID, attemptID, "", KVTaskLabels, strings.Join(labels, "\n"))
				}
			}

			if tracked && baseErr == nil {
				baseErr = l.storeBaseBranch(taskID, baseBranch)
			}

			if baseErr == nil {
				l.slotGranted(l.pickedSince)
			}

			// Launch main in a goroutine.
			inFlight++
			launched++
			tid := taskID
			ttitle := taskTitle
			aid := attemptID
			go func() {
				// overallState defaults to failed; the deferred function guarantees
				// completeAttempt and the completions signal are always sent, even on
				// panic, so no attempt can be left permanently stuck as 'running'.
				overallState := domain.RunStateFailed
				defer func() {
					if r := recover(); r != nil {
						log.Printf("orchestration loop: panic in task %s goroutine: %v\n%s", tid, r, debug.Stack())
					}
					l.completeAttempt(aid, overallState)
					completions <- result{state: overallState, errMsg: fmt.Sprintf("task %s failed", tid)}
				}()

				if baseErr != nil {
					l.recordDispatchFailure(tid, ttitle, aid, taskRepos, baseErr)
					return
				}

				// Phase 2: main — do the work.
				mainResult, err := l.mainFn(context.Background(), l.config.ProjectDir, tid, ttitle, aid)
				if err != nil {
					log.Printf("orchestration loop: main failed for %s task %s: %v", l.config.ProjectDir, tid, err)
					if mainResult == nil {
						mainResult = &RunResult{State: domain.RunStateFailed}
					}
				}
				if mainResult == nil {
					mainResult = &RunResult{State: domain.RunStateFailed}
				}

				// Track the run ID for this task and persist the task title.
				if mainResult.RunID != "" {
					l.tasksMu.Lock()
					l.taskRuns[tid] = TaskAssignment{
						AssignedAt: time.Now(),
						RunID:      mainResult.RunID,
					}
					l.tasksMu.Unlock()

					if ttitle != "" {
						if r, err := l.store.GetRun(context.Background(), mainResult.RunID); err == nil && r.TaskTitle == "" {
							r.TaskTitle = ttitle
							_ = l.store.UpdateRun(context.Background(), r)
						}
					}
				}

				overallState = mainResult.State
			}()

			// Once mode: one task launched — stop the loop. The launched
			// goroutine continues to completion (completions is buffered, so
			// its final send never blocks).
			if l.config.Once {
				log.Printf("orchestration loop: once mode — launched task %q for %s, stopping loop", tid, l.config.ProjectDir)
				l.Stop()
				return
			}
		}

		// While the budget gate holds launches back, re-check it more often so
		// launching resumes soon after usage is back under the cap.
		wake := capacityPollInterval
		if gated {
			wake = gateRecheckInterval
		}

		if inFlight == 0 {
			// Once mode: nothing assignable on the first pass — stop rather
			// than idle-wait for work to appear.
			if l.config.Once {
				log.Printf("orchestration loop: once mode — nothing launched for %s (no assignable tasks or at capacity), stopping loop", l.config.ProjectDir)
				l.Stop()
				return
			}
			// Nothing in flight and couldn't launch anything — wait before checking again.
			if !l.sleep(wake) {
				return
			}
			// Drive poll steps after waking from idle sleep.
			l.drivePollSteps()
			continue
		}

		// Wait for any run to complete (or the poll interval, whichever comes first).
		select {
		case <-l.wakeCh():
			// A parked poll step released or requested its slot back — loop
			// around immediately to process it ahead of the next tick.
		case r := <-completions:
			inFlight--
			if r.state == domain.RunStateSucceeded {
				l.resetConsecutiveFailures()
				// Work was done — try to fill slots immediately.
				continue
			}
			if r.state == domain.RunStateCancelled {
				// Stopped on request (cloche stop): a deliberate act, not an
				// unrecovered error, so neither stop_on_error nor the
				// consecutive-failure count applies to it.
				log.Printf("orchestration loop: %s: a task was stopped on request (%s); loop continues", l.config.ProjectDir, r.errMsg)
				continue
			}
			// Run failed or aborted.
			if l.config.StopOnError {
				log.Printf("orchestration loop: stopping for %s (stop_on_error): %s", l.config.ProjectDir, r.errMsg)
				l.Stop()
				return
			}
			if l.recordConsecutiveFailure() {
				log.Printf("orchestration loop: stopping for %s after %d consecutive failures: %s", l.config.ProjectDir, l.config.MaxConsecutiveFailures, r.errMsg)
				l.Stop()
				return
			}
			// Back off.
			if !l.sleep(idlePollInterval) {
				return
			}
			// Drive poll steps after waking from backoff sleep.
			l.drivePollSteps()
		case <-time.After(wake):
			// Periodic wake to drive poll steps even when runs are in flight.
			l.drivePollSteps()
		case <-l.stopCh:
			return
		}
	}
}

// drivePollSteps calls DrivePolls on the PollCoordinator if one is configured.
// Called on each loop tick to drive poll step poll timing.
func (l *Loop) drivePollSteps() {
	if l.pollCoord == nil {
		return
	}
	l.pollCoord.DrivePolls(context.Background(), l.pollStore)
}

// GetTaskSnapshot returns the current task pipeline state: the most recently
// fetched tasks with their assignment information.
func (l *Loop) GetTaskSnapshot() []TaskStateEntry {
	l.tasksMu.RLock()
	tasks := make([]Task, len(l.lastTasks))
	copy(tasks, l.lastTasks)
	l.tasksMu.RUnlock()

	l.dedupMu.Lock()
	defer l.dedupMu.Unlock()

	now := time.Now()
	var entries []TaskStateEntry
	for _, task := range tasks {
		entry := TaskStateEntry{Task: task}
		if ts, ok := l.dedup[task.ID]; ok && now.Sub(ts) < l.config.DedupTimeout {
			entry.Assigned = true
			entry.AssignedAt = ts
		}

		l.tasksMu.RLock()
		if a, ok := l.taskRuns[task.ID]; ok {
			entry.RunID = a.RunID
			if !entry.Assigned {
				entry.AssignedAt = a.AssignedAt
			}
		}
		l.tasksMu.RUnlock()

		// Track how long an open, unassigned (non-sentinel) task has been
		// queued waiting for a free slot, so occupancy reporting can surface a
		// "since" timestamp for it.
		if task.ID != "" {
			if entry.Assigned {
				delete(l.queuedSince, task.ID)
			} else {
				since, ok := l.queuedSince[task.ID]
				if !ok {
					since = now
					l.queuedSince[task.ID] = since
				}
				entry.QueuedSince = since
			}
		}

		entries = append(entries, entry)
	}
	return entries
}

// MaxConcurrent returns the loop's configured concurrency cap.
func (l *Loop) MaxConcurrent() int {
	return l.config.MaxConcurrent
}

// Slots returns the concurrency slots currently occupied by in-flight host
// runs for this loop's project, ordered by start time.
func (l *Loop) Slots(ctx context.Context) []OccupancySlot {
	runs, err := l.store.ListRunsByProject(ctx, l.config.ProjectDir, time.Time{})
	if err != nil {
		return nil
	}

	var active []*domain.Run
	for _, r := range runs {
		if r.IsHost && (r.State == domain.RunStatePending || r.State == domain.RunStateRunning) {
			active = append(active, r)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].StartedAt.Before(active[j].StartedAt) })

	slots := make([]OccupancySlot, len(active))
	for i, r := range active {
		slots[i] = OccupancySlot{
			Index:       i,
			RunID:       r.ID,
			TaskID:      r.TaskID,
			AttemptID:   r.AttemptID,
			CurrentStep: strings.Join(r.ActiveSteps, ","),
			StartedAt:   r.StartedAt,
		}
	}
	return slots
}

// QueuedTasks returns open tasks discovered by the loop but not yet assigned
// a slot ("capacity" reason), plus runs parked at a poll step that are
// currently waiting to reacquire their slot ahead of new launches
// ("resuming" reason).
func (l *Loop) QueuedTasks(ctx context.Context) []QueuedEntry {
	var queued []QueuedEntry

	for _, e := range l.GetTaskSnapshot() {
		if e.Assigned || e.Task.ID == "" {
			continue
		}
		queued = append(queued, QueuedEntry{TaskID: e.Task.ID, Reason: "capacity", Since: e.QueuedSince})
	}

	if l.pollCoord != nil {
		for _, r := range l.pollCoord.PendingResumes(l.config.ProjectDir) {
			run, err := l.store.GetRun(ctx, r.RunID)
			if err != nil || run.ProjectDir != l.config.ProjectDir {
				continue
			}
			queued = append(queued, QueuedEntry{RunID: r.RunID, Reason: "resuming", Since: r.QueuedAt})
		}
	}

	return queued
}

// Polls returns the poll steps currently being driven asynchronously for
// this loop's project — parked at a poll step, not holding a concurrency
// slot. Returns nil when no PollStore is configured.
func (l *Loop) Polls(ctx context.Context) []PollEntry {
	if l.pollStore == nil {
		return nil
	}
	runs, err := l.store.ListRunsByProject(ctx, l.config.ProjectDir, time.Time{})
	if err != nil {
		return nil
	}

	var polls []PollEntry
	for _, r := range runs {
		if r.State != domain.RunStateWaiting {
			continue
		}
		records, err := l.pollStore.ListPolls(ctx, r.ID)
		if err != nil {
			continue
		}
		for _, rec := range records {
			polls = append(polls, PollEntry{
				RunID:      r.ID,
				Step:       rec.StepName,
				LastPollAt: rec.LastPollAt,
				PollCount:  rec.PollCount,
			})
		}
	}
	return polls
}

// Occupancy summarizes the loop's current concurrency-slot usage: busy
// slots, queued work, and asynchronously-driven polls.
func (l *Loop) Occupancy(ctx context.Context) Occupancy {
	return Occupancy{
		MaxConcurrency: l.config.MaxConcurrent,
		Slots:          l.Slots(ctx),
		Queued:         l.QueuedTasks(ctx),
		Polls:          l.Polls(ctx),
	}
}

// pickTaskFromPhase runs the list-tasks function and picks the first open,
// non-deduped task. Returns the task ID, title, and whether a task was found.
// With urgentOnly set only urgent tasks are eligible; urgent tasks are always
// picked ahead of ordinary ones.
func (l *Loop) pickTaskFromPhase(urgentOnly bool) (string, string, []string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tasks, err := l.listTasks(ctx, l.config.ProjectDir)
	if err != nil {
		log.Printf("orchestration loop: list-tasks failed for %s: %v", l.config.ProjectDir, err)
		return "", "", nil, false
	}

	// Cache the latest tasks for snapshot queries.
	l.tasksMu.Lock()
	l.lastTasks = tasks
	l.tasksMu.Unlock()

	now := time.Now()
	l.dedupMu.Lock()
	defer l.dedupMu.Unlock()

	// Expire old dedup entries.
	for id, ts := range l.dedup {
		if now.Sub(ts) >= l.config.DedupTimeout {
			delete(l.dedup, id)
		}
	}
	l.observeTasksLocked(tasks, now)
	l.pickedSince = time.Time{}

	ordered := make([]Task, 0, len(tasks))
	for _, task := range tasks {
		if task.IsUrgent() {
			ordered = append(ordered, task)
		}
	}
	for _, task := range tasks {
		if !task.IsUrgent() {
			ordered = append(ordered, task)
		}
	}

	for _, task := range ordered {
		if task.ID == "" {
			// Untracked sentinel task: always available, skip dedup and tracking.
			if urgentOnly {
				continue
			}
			return "", task.Title, nil, true
		}
		if urgentOnly && !task.IsUrgent() {
			continue
		}
		if !task.IsOpen() {
			continue
		}
		if ts, ok := l.dedup[task.ID]; ok && now.Sub(ts) < l.config.DedupTimeout {
			continue
		}
		l.dedup[task.ID] = now
		l.pickedSince = l.slotWaiting[task.ID]
		delete(l.slotWaiting, task.ID)
		l.taskLabels.Store(task.ID, append([]string(nil), task.Labels...))
		l.taskBaseFields.Store(task.ID, task.BaseBranch)
		log.Printf("orchestration loop: assigned task %s for %s", task.ID, l.config.ProjectDir)
		return task.ID, task.Title, task.Repos, true
	}

	return "", "", nil, false
}

// baseBranchFor resolves the picked task's base branch from the base_branch
// field and labels seen at assignment and checks that it exists. tracked is false for the untracked
// sentinel task, which carries no tracker data.
func (l *Loop) baseBranchFor(taskID string, repos []string) (branch string, tracked bool, err error) {
	v, ok := l.taskLabels.Load(taskID)
	if !ok || taskID == "" {
		return "", false, nil
	}
	labels, _ := v.([]string)
	f, _ := l.taskBaseFields.Load(taskID)
	field, _ := f.(string)
	branch, err = ResolveBaseBranch(field, labels)
	if err == nil && branch != "" {
		err = CheckBaseBranch(l.config.ProjectDir, branch, repos)
	}
	return branch, true, err
}

// storeBaseBranch writes the base branch onto the task record; "" clears it,
// so removing the field or label takes effect.
func (l *Loop) storeBaseBranch(taskID, branch string) error {
	if l.taskStore == nil {
		return nil
	}
	ctx := context.Background()
	task, err := l.taskStore.GetTask(ctx, taskID)
	if err == nil && task.BaseBranch != branch {
		task.BaseBranch = branch
		err = l.taskStore.SaveTask(ctx, task)
	}
	if err != nil {
		return fmt.Errorf("storing base branch of task %s: %w", taskID, err)
	}
	return nil
}

// recordDispatchFailure leaves a failed main run carrying cause, so a dispatch
// that never started a workflow still shows in `cloche list` and the dashboard.
func (l *Loop) recordDispatchFailure(taskID, taskTitle, attemptID string, repos []string, cause error) {
	log.Printf("orchestration loop: not dispatching task %s for %s: %v", taskID, l.config.ProjectDir, cause)
	run := domain.NewRun(domain.GenerateRunID("main", attemptID), "main")
	run.ProjectDir = l.config.ProjectDir
	run.IsHost = true
	run.TaskID = taskID
	run.TaskTitle = taskTitle
	run.AttemptID = attemptID
	run.Repository = domain.SingleRepo(repos)
	run.Repositories = domain.ResolveRunRepositories(run.Repository, "", nil, repos)
	run.Start()
	run.Fail(cause.Error())
	if err := l.store.CreateRun(context.Background(), run); err != nil {
		log.Printf("orchestration loop: failed to record dispatch failure of task %s: %v", taskID, err)
	}
}

// createAttemptForTask ensures a Task record exists in the store and creates a
// new running Attempt for it. Always returns a non-empty attempt ID, even when
// the store save fails, ensuring each concurrent run gets a unique container
// pool key and KV namespace.
func (l *Loop) createAttemptForTask(taskID, taskTitle, projectDir string) string {
	id, _ := l.saveAttemptForTask(l.newAttempt(taskID), taskTitle, projectDir) // only the ID is wanted, stored or not
	return id
}

// newAttempt builds a running attempt with an ID from the store's counter.
// Task-less runs use it too: their attempts aren't saved, but their run records
// carry the ID.
func (l *Loop) newAttempt(taskID string) *domain.Attempt {
	attempt := domain.NewAttempt(taskID)
	attempt.ID = ports.AllocateAttemptID(context.Background(), l.store)
	return attempt
}

// saveAttemptForTask persists a freshly created attempt (see
// createAttemptForTask). Every attempt has a unique ID: without one,
// concurrent tasks would share the same container pool key
// (attemptID+":"+containerID) and get routed to the same container,
// receiving the wrong task's environment vars. The ID is returned even with an
// error, which reports that the attempt record was not stored.
func (l *Loop) saveAttemptForTask(attempt *domain.Attempt, taskTitle, projectDir string) (string, error) {
	taskID := attempt.TaskID

	if taskID == "" {
		// Sentinel task: no record to persist, but still need a unique ID.
		return attempt.ID, nil
	}

	ctx := context.Background()

	// Ensure the task exists before creating an attempt that references it.
	if l.taskStore != nil {
		if _, err := l.taskStore.GetTask(ctx, taskID); err != nil {
			task := &domain.Task{
				ID:         taskID,
				Title:      taskTitle,
				Source:     domain.TaskSourceExternal,
				ProjectDir: projectDir,
				CreatedAt:  time.Now(),
			}
			if saveErr := l.taskStore.SaveTask(ctx, task); saveErr != nil {
				log.Printf("orchestration loop: failed to save task %s: %v", taskID, saveErr)
			}
		}
	}

	if err := l.store.SaveAttempt(ctx, attempt); err != nil {
		// Return the generated ID anyway so the pool key is still unique.
		return attempt.ID, err
	}
	log.Printf("orchestration loop: created attempt %s for task %s", attempt.ID, taskID)

	if l.activityLog != nil {
		_ = l.activityLog.Append(activitylog.Entry{
			Kind:      activitylog.KindAttemptStarted,
			TaskID:    taskID,
			AttemptID: attempt.ID,
		})
	}

	return attempt.ID, nil
}

// completeAttempt marks the attempt with the given ID as finished with the
// result derived from the run state. No-op if the attempt ID is empty.
func (l *Loop) completeAttempt(attemptID string, state domain.RunState) {
	if attemptID == "" {
		return
	}
	ctx := context.Background()
	attempt, err := l.store.GetAttempt(ctx, attemptID)
	if err != nil {
		log.Printf("orchestration loop: failed to get attempt %s for completion: %v", attemptID, err)
		return
	}
	result := domain.AttemptResultFromRunState(state)
	attempt.Complete(result)
	if err := l.store.SaveAttempt(ctx, attempt); err != nil {
		log.Printf("orchestration loop: failed to complete attempt %s: %v", attemptID, err)
	}

	if l.activityLog != nil {
		_ = l.activityLog.Append(activitylog.Entry{
			Kind:      activitylog.KindAttemptEnded,
			TaskID:    attempt.TaskID,
			AttemptID: attemptID,
			State:     string(result),
		})
	}

	if result == domain.AttemptResultSucceeded && l.helpArchiver != nil && attempt.TaskID != "" {
		if n, err := l.helpArchiver.ArchiveTaskThreads(ctx, attempt.TaskID); err != nil {
			log.Printf("orchestration loop: failed to archive help threads for task %s: %v", attempt.TaskID, err)
		} else if n > 0 {
			log.Printf("orchestration loop: archived %d help thread(s) for task %s", n, attempt.TaskID)
		}
	}

	if result == domain.AttemptResultSucceeded && l.postTaskScanner != nil && attempt.TaskID != "" {
		if err := l.postTaskScanner.EnqueueScan(ctx, l.config.ProjectDir, attempt.TaskID); err != nil {
			log.Printf("orchestration loop: failed to enqueue intent-scan for task %s: %v", attempt.TaskID, err)
		}
	}

	if result == domain.AttemptResultFailed && l.onAttemptFailed != nil && attempt.TaskID != "" {
		l.onAttemptFailed(l.config.ProjectDir, attempt.TaskID)
	}

	if l.onTaskResult != nil && attempt.TaskID != "" {
		var labels []string
		if v, ok := l.taskLabels.Load(attempt.TaskID); ok {
			labels, _ = v.([]string)
		}
		l.onTaskResult(TaskResult{ProjectDir: l.config.ProjectDir, TaskID: attempt.TaskID, Labels: labels, State: state})
	}

	if l.onAttemptComplete != nil {
		l.onAttemptComplete(l.config.ProjectDir)
	}
}

// countActiveHostRuns counts running or pending host runs for the project.
func (l *Loop) countActiveHostRuns() int {
	ctx := context.Background()
	runs, err := l.store.ListRunsByProject(ctx, l.config.ProjectDir, time.Time{})
	if err != nil {
		return 0
	}
	count := 0
	for _, r := range runs {
		if r.IsHost && (r.State == domain.RunStatePending || r.State == domain.RunStateRunning) {
			count++
		}
	}
	return count
}

// sleep waits for the given duration or until the loop is stopped. Also
// returns early (true) when a parked poll step releases or requests its slot
// back, so freed/priority work is not left waiting out the full duration.
// Returns false if the loop was stopped.
func (l *Loop) sleep(d time.Duration) bool {
	select {
	case <-time.After(d):
		return true
	case <-l.wakeCh():
		return true
	case <-l.stopCh:
		return false
	}
}

// wakeCh returns the PollCoordinator's wake channel, or nil (which blocks
// forever in a select) when no coordinator is configured.
func (l *Loop) wakeCh() chan struct{} {
	if l.pollCoord == nil {
		return nil
	}
	return l.pollCoord.WakeChan(l.config.ProjectDir)
}

// ReadListTasksOutput reads the output directory from a list-tasks workflow run
// and parses JSONL task output from the last step's output file.
func ReadListTasksOutput(outputDir string) ([]Task, error) {
	entries, err := os.ReadDir(outputDir)
	if err != nil {
		return nil, fmt.Errorf("reading list-tasks output dir: %w", err)
	}

	// Find the most recently modified .log file.
	var latest string
	var latestMod time.Time
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".log" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if latest == "" || info.ModTime().After(latestMod) {
			latest = e.Name()
			latestMod = info.ModTime()
		}
	}

	if latest == "" {
		return nil, fmt.Errorf("no output files found in %s", outputDir)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, latest))
	if err != nil {
		return nil, fmt.Errorf("reading output file %s: %w", latest, err)
	}

	return ParseTasksJSONL(string(data))
}
