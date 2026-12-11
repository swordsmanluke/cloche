package grpc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dra"
	"github.com/swordsmanluke/cloche/internal/host"
)

// DRA wake-ups (autonomous-loop design, Part 5 "How it lives"). A wake-up is
// a recorded host run, "dra-wake-<name>", built in Go from dra.WakeSpec: a
// container workflow in the DRA image, resuming the DRA's named Claude Code
// session or, if there is none or resuming fails, starting a new one. Its
// agent may ask through the project's "ask" workflow and carry on.

// ErrWakeInProgress is returned when a DRA already has a wake-up running.
// Wake-ups are refused, not queued: a DRA that is already awake will see the
// new state of the world (and the tracker) when it next looks, and a queue
// would only replay stale messages after it.
var ErrWakeInProgress = errors.New("a wake-up of this DRA is already running")

// ErrBudgetBlocked is returned for an automatic wake-up while the daily
// budget cap is exceeded. A wake-up started by hand is only warned about.
var ErrBudgetBlocked = errors.New("daily budget cap reached: no new DRA wake-ups launch")

func wakeKey(projectDir, name string) string { return projectDir + "\x00" + name }

// WakeDRA starts a wake-up of the named DRA with a message saying what
// happened, and returns its run id. The run proceeds in the background.
// manual is true for `cloche dra wake`, which the budget cap never blocks;
// every automatic trigger passes false and is held back while the cap is
// exceeded.
func (s *ClocheServer) WakeDRA(ctx context.Context, projectDir, name, message string, manual bool) (string, error) {
	projectDir = normalizeProjectDir(projectDir)
	d, err := dra.Find(projectDir, name)
	if err != nil {
		return "", err
	}
	if message == "" {
		return "", fmt.Errorf("a wake-up needs a message saying what happened")
	}
	if !manual && s.budgetBlocked() {
		return "", ErrBudgetBlocked
	}
	if s.container == nil {
		return "", fmt.Errorf("no container runtime configured")
	}
	if err := dra.EnsureNotes(d); err != nil {
		return "", fmt.Errorf("creating notes.md: %w", err)
	}

	// One wake-up per DRA at a time.
	key := wakeKey(projectDir, name)
	s.mu.Lock()
	if running, busy := s.wakeActive[key]; busy {
		s.mu.Unlock()
		return "", fmt.Errorf("%w: DRA %q, run %s", ErrWakeInProgress, name, running)
	}
	if s.wakeActive == nil {
		s.wakeActive = map[string]string{}
	}
	s.wakeActive[key] = "starting"
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		delete(s.wakeActive, key)
		s.mu.Unlock()
	}

	sessions, err := dra.LoadSessions(projectDir)
	if err != nil {
		release()
		return "", err
	}
	attemptID, _ := s.ensureTaskAndAttempt(ctx, "", "DRA wake-up: "+name, projectDir, "", nil) // errors only with a base branch
	taskID := "user-" + attemptID
	runID := domain.GenerateRunID(dra.WorkflowName(name), attemptID)
	spec := dra.WakeSpec{Name: name, RunID: runID, ResumeID: sessions[name].ID, NewID: dra.NewSessionID()}
	if err := dra.WriteMessage(projectDir, runID, message); err != nil {
		release()
		return "", fmt.Errorf("writing wake-up message: %w", err)
	}
	hostWF, containers := spec.Workflows()
	// The wake-up has no host script step to seed temp_file_dir before its
	// agent needs it for a question file.
	if err := s.store.SetContextKey(ctx, taskID, attemptID, runID, "temp_file_dir", spec.TempFileDir()); err != nil {
		release()
		return "", fmt.Errorf("seeding temp_file_dir: %w", err)
	}

	exec, ok := s.daemonExecutorFor(projectDir, taskID, attemptID).(*DaemonExecutor)
	if !ok {
		release()
		return "", fmt.Errorf("daemon executor unavailable")
	}
	// A wake-up lands no work, so its agent reads the project as checked out.
	exec.seedFromHEAD = true
	if exec.allWFs == nil {
		exec.allWFs = map[string]*domain.Workflow{}
	}
	for n, wf := range containers {
		exec.allWFs[n] = wf
	}
	s.mu.Lock()
	s.wakeActive[key] = runID
	s.mu.Unlock()
	_ = dra.UpdateSession(projectDir, name, func(ss *dra.Session) {
		ss.LastRunID, ss.LastWakeAt, ss.LastResult, ss.LastMode = runID, time.Now(), "running", ""
	})

	runner := &host.Runner{
		Store:         s.store,
		Captures:      s.captures,
		LogBroadcast:  s.logBroadcast,
		ActivityLog:   s.activityLoggerFor(projectDir),
		Executor:      exec,
		TaskID:        taskID,
		AttemptID:     attemptID,
		UserInitiated: manual,
	}
	runCtx, cancel := s.hostRunContext()
	// A stopped wake-up starts no further agent: without this, the engine
	// turns the cancelled "resume" into "fail" and launches "fresh".
	exec.haltDispatch = runCtx
	// Container teardown (stop, log and notes.md copy-out) runs with this
	// context. If a stopped wake-up's teardown outlives the bounded wait,
	// abandonTeardown closes the gate, so a late copy-out cannot overwrite
	// the notes of the wake-up that follows, and cancels the context.
	gate := &docker.WriteBackGate{}
	teardownCtx, cancelTeardown := context.WithCancel(docker.WithWriteBackGate(context.Background(), gate))
	exec.teardownCtx = teardownCtx
	abandonTeardown := func() {
		gate.Close()
		cancelTeardown()
	}

	// end frees the DRA once, whichever comes first: the wake-up's
	// goroutine returning, or the bounded wait for a stopped wake-up's
	// teardown running out. The record and the slot are only touched while
	// they still belong to this run, so a late end cannot clobber a newer
	// wake-up.
	var endOnce sync.Once
	end := func(record func(*dra.Session)) {
		endOnce.Do(func() {
			if record != nil {
				var mine bool
				if err := dra.UpdateSession(projectDir, name, func(ss *dra.Session) {
					if mine = ss.LastRunID == runID; mine {
						record(ss)
					}
				}); err != nil {
					log.Printf("dra wake-up %s: saving session: %v", runID, err)
				} else if !mine {
					log.Printf("dra wake-up %s: session record belongs to another run; left as is", runID)
				}
			}
			s.mu.Lock()
			if s.wakeActive[key] == runID {
				delete(s.wakeActive, key)
			}
			delete(s.hostCancels, runID)
			s.mu.Unlock()
			// Events that arrived while it ran go out now, together.
			s.draWakeEnded(projectDir, name)
		})
	}

	done := make(chan struct{})
	var stopOnce sync.Once
	stop := func() {
		cancel()
		stopOnce.Do(func() {
			go s.boundWakeTeardown(runID, name, done, abandonTeardown, end)
		})
	}
	s.mu.Lock()
	s.hostCancels[runID] = stop
	s.mu.Unlock()
	go func() {
		defer close(done)
		defer func() {
			cancel()
			cancelTeardown()
			end(nil) // a no-op unless the run panicked before recording
		}()
		result, runErr := runner.RunWorkflowDef(runCtx, projectDir, hostWF, runID)
		state := domain.RunStateFailed
		if result != nil {
			state = result.State
		}
		if runErr != nil {
			log.Printf("dra wake-up %s (%s): %v", runID, name, runErr)
		}
		// The run row carries no step executions; the step records are the
		// captures.
		var steps []*domain.StepExecution
		if s.captures != nil {
			// Without the captures the outcome keeps the stored session.
			caps, err := s.captures.GetCaptures(context.Background(), runID)
			if err != nil {
				log.Printf("dra wake-up %s: reading step records: %v", runID, err)
			}
			steps = caps
		}
		lastResult, stopped := string(state), false
		if r, ok := s.stoppedWakeResult(runID); ok {
			lastResult, stopped = r, true
		}
		end(func(ss *dra.Session) {
			ss.LastResult = lastResult
			if stopped {
				// The steps of a stopped wake-up say nothing reliable about
				// the session ("fresh" may be recorded without having
				// started), so the stored session stays as it was.
				ss.LastMode = ""
				return
			}
			ss.ID, ss.LastMode = spec.Outcome(steps)
		})
		s.completeAttemptRecord(attemptID, state)
		s.TriggerAttentionRefresh(projectDir)
	}()
	return runID, nil
}

// defaultDRAWakeTeardownWait bounds how long a stopped wake-up's container
// teardown (stop, log and notes.md copy-out) may hold the DRA before a new
// wake-up is allowed (see boundWakeTeardown).
const defaultDRAWakeTeardownWait = 2 * time.Minute

// SetDRAWakeTeardownWait sets how long a stopped wake-up's teardown may hold
// the DRA; d <= 0 restores the default. For tests.
func (s *ClocheServer) SetDRAWakeTeardownWait(d time.Duration) {
	s.mu.Lock()
	s.draTeardownWait = d
	s.mu.Unlock()
}

func (s *ClocheServer) draWakeTeardownWait() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draTeardownWait > 0 {
		return s.draTeardownWait
	}
	return defaultDRAWakeTeardownWait
}

// stoppedWakeResult returns how a stopped wake-up ended: `cloche stop` and a
// budget park record the run's state (cancelled, parked) before cancelling
// it, and that state, not the engine's, is how it ended.
func (s *ClocheServer) stoppedWakeResult(runID string) (string, bool) {
	run, err := s.store.GetRun(context.Background(), runID)
	if err != nil || run == nil {
		return "", false
	}
	if run.State == domain.RunStateCancelled || run.State == domain.RunStateParked {
		return string(run.State), true
	}
	return "", false
}

// boundWakeTeardown runs when a wake-up is stopped (`cloche stop`, budget
// park). The DRA stays busy until the stopped run's goroutine returns, i.e.
// its container teardown including the notes.md copy-back is over, so a new
// wake-up never overlaps the old copy-out. A teardown stuck in a hung Docker
// call would hold the DRA until a daemon restart, so after the bounded wait
// the teardown is abandoned (no further write-back to the host) and the DRA
// is freed with its record showing the stop.
func (s *ClocheServer) boundWakeTeardown(runID, name string, done <-chan struct{}, abandon func(), end func(func(*dra.Session))) {
	wait := s.draWakeTeardownWait()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-done:
		return
	case <-t.C:
	}
	abandon()
	log.Printf("dra wake-up %s (%s): stopped, but its container teardown did not finish within %s; freeing the DRA (a late notes.md copy-out is dropped)", runID, name, wait)
	result, ok := s.stoppedWakeResult(runID)
	if !ok {
		result = string(domain.RunStateCancelled)
	}
	end(func(ss *dra.Session) {
		ss.LastResult, ss.LastMode = result, ""
	})
}

// runDRAWake handles a dra.WakeRequest arriving over RunWorkflow (`cloche dra
// wake`): always a hand-started wake-up.
func (s *ClocheServer) runDRAWake(ctx context.Context, req *pb.RunWorkflowRequest) (*pb.RunWorkflowResponse, error) {
	runID, err := s.WakeDRA(ctx, req.ProjectDir, req.Env[dra.WakeEnvDRA], req.Env[dra.WakeEnvMessage], true)
	if err != nil {
		return nil, err
	}
	return &pb.RunWorkflowResponse{RunId: runID}, nil
}
