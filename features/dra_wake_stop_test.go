package features_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dra"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for features/dra_wake_stop.feature (wrapped_cloche-gx5).
//
// L1 steps drive the real daemon server in-process: wake-ups go through the
// RunWorkflow request `cloche dra wake` sends, stops through StopRun (what
// `cloche stop` calls), with the real container pool and session records.
// Only the container runtime is faked (wakeStopRuntime): its "containers"
// run an in-process agent whose step answers with a scripted result, or
// blocks until it is cancelled. For L2 its Stop can hang like a stuck
// Docker call, and its copy-out of notes.md names the container it came from.

func init() { registerScenarios(initDRAWakeStopScenarios) }

// wakeStopRuntime is a fake container runtime: each Start connects an agent
// to the pool, and every step that agent receives answers with the result
// scripted for its mode ("resume" or "fresh", told apart by agent_args).
// An empty result keeps the agent busy until the step is cancelled.
type wakeStopRuntime struct {
	pool *docker.ContainerPool

	mu           sync.Mutex
	n            int
	stops        map[string]chan struct{}
	steps        []string
	resumeResult string
	freshResult  string
	hangStop     map[string]chan struct{} // container -> Stop blocks (ignoring ctx) until closed
}

func (r *wakeStopRuntime) script(resume, fresh string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resumeResult, r.freshResult = resume, fresh
}

func (r *wakeStopRuntime) dispatched() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.steps...)
}

func (r *wakeStopRuntime) Start(_ context.Context, _ ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	r.n++
	id := fmt.Sprintf("wake-stop-agent-%d", r.n)
	r.stops[id] = make(chan struct{})
	r.mu.Unlock()
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		mode := "fresh"
		if strings.Contains(es.Config["agent_args"], "--resume ") {
			mode = "resume"
		}
		r.mu.Lock()
		r.steps = append(r.steps, mode)
		result := r.freshResult
		if mode == "resume" {
			result = r.resumeResult
		}
		r.mu.Unlock()
		if result != "" {
			go r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: result})
		}
		return nil
	})
	return id, nil
}

// hangStopOfLast makes Stop of the newest container hang until the
// returned func is called; it returns that container too.
func (r *wakeStopRuntime) hangStopOfLast() (string, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := fmt.Sprintf("wake-stop-agent-%d", r.n)
	ch := make(chan struct{})
	r.hangStop[id] = ch
	var once sync.Once
	return id, func() { once.Do(func() { close(ch) }) }
}

func (r *wakeStopRuntime) Stop(_ context.Context, id string) error {
	r.mu.Lock()
	hang := r.hangStop[id]
	r.mu.Unlock()
	if hang != nil {
		<-hang
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.stops[id]; ok {
		close(ch)
		delete(r.stops, id)
	}
	return nil
}

func (r *wakeStopRuntime) Wait(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	ch := r.stops[id]
	r.mu.Unlock()
	if ch == nil {
		return 0, nil
	}
	select {
	case <-ch:
		return 0, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (r *wakeStopRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) {
	return nil, nil
}

// CopyFrom writes a file naming the container it came from, so a scenario
// can tell whose notes.md reached the host.
func (r *wakeStopRuntime) CopyFrom(_ context.Context, id, _, dst string) error {
	return os.WriteFile(dst, []byte("notes written in "+id+"\n"), 0o644)
}
func (r *wakeStopRuntime) Logs(context.Context, string) (string, error) { return "", nil }
func (r *wakeStopRuntime) Remove(context.Context, string) error         { return nil }
// Inspect reports a container running until it is stopped, as Docker does;
// the pool's exit check waits on a container that reads as not running.
func (r *wakeStopRuntime) Inspect(_ context.Context, id string) (*ports.ContainerStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, running := r.stops[id]
	return &ports.ContainerStatus{Running: running}, nil
}
func (r *wakeStopRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, nil
}

type draWakeStopWorld struct {
	root     string
	name     string
	store    *sqlite.Store
	srv      *adaptgrpc.ClocheServer
	rt       *wakeStopRuntime
	runID    string // the wake under test
	newRunID string // the wake started after it

	hungContainer string // the wake's container whose Stop hangs
	unhang        func() // lets that Stop return
}

const wakeStopTimeout = 10 * time.Second

func (w *draWakeStopWorld) setup(name, storedSession string) error {
	root, err := os.MkdirTemp("", "dra-wake-stop-*")
	if err != nil {
		return err
	}
	w.root, w.name = root, name
	d := filepath.Join(root, ".cloche", "dras", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d, "charter.md"), []byte("# "+name+"\n"), 0o644); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(":memory:"); err != nil {
		return err
	}
	w.rt = &wakeStopRuntime{stops: map[string]chan struct{}{}, hangStop: map[string]chan struct{}{}}
	w.rt.pool = docker.NewContainerPool(w.rt)
	w.srv = adaptgrpc.NewClocheServerWithCaptures(w.store, w.store, w.rt, "")
	w.srv.SetContainerPool(w.rt.pool)
	if storedSession != "" {
		return dra.UpdateSession(root, name, func(s *dra.Session) { s.ID = storedSession })
	}
	return nil
}

func (w *draWakeStopWorld) session() dra.Session {
	s, _ := dra.LoadSessions(w.root)
	return s[w.name]
}

// wake sends the request `cloche dra wake <name>` sends.
func (w *draWakeStopWorld) wake(name string) (string, error) {
	resp, err := w.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{
		WorkflowName: dra.WakeRequest,
		ProjectDir:   w.root,
		Env:          map[string]string{dra.WakeEnvDRA: name, dra.WakeEnvMessage: "main is red"},
	})
	if err != nil {
		return "", err
	}
	return resp.RunId, nil
}

// wakeWhenFree retries a refused wake for a short while: the slot is freed
// just after the record is written, not at the same instant.
func (w *draWakeStopWorld) wakeWhenFree(name string) (string, error) {
	deadline := time.Now().Add(wakeStopTimeout)
	for {
		id, err := w.wake(name)
		if err == nil || !errors.Is(err, adaptgrpc.ErrWakeInProgress) || time.Now().After(deadline) {
			return id, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitEnded waits until runID's wake has written its final record.
func (w *draWakeStopWorld) waitEnded(runID string) error {
	deadline := time.Now().Add(wakeStopTimeout)
	for time.Now().Before(deadline) {
		s := w.session()
		if s.LastRunID == runID && s.LastResult != "running" && s.LastResult != "" {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("wake %s did not end: record %+v", runID, w.session())
}

func (w *draWakeStopWorld) startBusy(name, mode string) error {
	w.rt.script("", "")
	id, err := w.wake(name)
	if err != nil {
		return err
	}
	w.runID = id
	deadline := time.Now().Add(wakeStopTimeout)
	for time.Now().Before(deadline) {
		if got := w.rt.dispatched(); len(got) > 0 {
			if got[0] != mode {
				return fmt.Errorf("first agent step was %q, want %q", got[0], mode)
			}
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("no agent step was dispatched")
}

func (w *draWakeStopWorld) runToEnd(name, resume, fresh string) error {
	w.rt.script(resume, fresh)
	id, err := w.wake(name)
	if err != nil {
		return err
	}
	w.runID = id
	return w.waitEnded(id)
}

func (w *draWakeStopWorld) wantRecord(result, session string, checkSession bool) error {
	s := w.session()
	if s.LastRunID != w.runID {
		return fmt.Errorf("record names run %q, want %q", s.LastRunID, w.runID)
	}
	if s.LastResult != result {
		return fmt.Errorf("last result %q, want %q", s.LastResult, result)
	}
	if checkSession && s.ID != session {
		return fmt.Errorf("session %q, want %q", s.ID, session)
	}
	return nil
}

// startsNewWake checks a new wake starts and lets it finish.
func (w *draWakeStopWorld) startsNewWake(name string) error {
	w.rt.script("success", "success")
	id, err := w.wakeWhenFree(name)
	if err != nil {
		return fmt.Errorf("new wake refused: %w", err)
	}
	if id == w.runID {
		return fmt.Errorf("new wake reused run %s", id)
	}
	w.newRunID = id
	return w.waitEnded(id)
}

// stop sends the request `cloche stop` sends for the wake under test.
func (w *draWakeStopWorld) stop() error {
	run, err := w.store.GetRun(context.Background(), w.runID)
	if err != nil {
		return err
	}
	_, err = w.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID})
	return err
}

// waitTornDown waits until runID's container cleanup is over: the executor
// flags the run ContainerKept once it has stopped (and copied out of) the
// stopped wake's container.
func (w *draWakeStopWorld) waitTornDown(runID string) error {
	deadline := time.Now().Add(wakeStopTimeout)
	for time.Now().Before(deadline) {
		if run, err := w.store.GetRun(context.Background(), runID); err == nil && run.ContainerKept {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("the teardown of wake %s did not finish", runID)
}

// notes returns the DRA's notes.md on the host; a missing file is empty.
func (w *draWakeStopWorld) notes() (string, error) {
	b, err := os.ReadFile(filepath.Join(w.root, ".cloche", "dras", w.name, "notes.md"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// teardown waits for the last wake to finish before the store and project
// go away.
func (w *draWakeStopWorld) teardown() {
	if w.srv == nil {
		return
	}
	if w.unhang != nil {
		w.unhang()
	}
	// A scenario that ended at a pending step may leave a wake busy.
	if s := w.session(); s.LastResult == "running" {
		if run, err := w.store.GetRun(context.Background(), s.LastRunID); err == nil {
			_, _ = w.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID})
		}
	}
	deadline := time.Now().Add(wakeStopTimeout)
	for time.Now().Before(deadline) && w.session().LastResult == "running" {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // slot release and drain follow the record
	w.store.Close()
	os.RemoveAll(w.root)
}

func initDRAWakeStopScenarios(ctx *godog.ScenarioContext) {
	w := &draWakeStopWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = draWakeStopWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.teardown()
		return c, nil
	})

	// Setup
	ctx.Step(`^a DRA "([^"]*)" with a stored session "([^"]*)"$`, func(name, session string) error {
		return w.setup(name, session)
	})
	ctx.Step(`^a DRA "([^"]*)" with no stored session$`, func(name string) error {
		return w.setup(name, "")
	})
	ctx.Step(`^a wake of "([^"]*)" is running and its resume agent is busy$`, func(name string) error {
		return w.startBusy(name, "resume")
	})
	ctx.Step(`^a wake of "([^"]*)" is running and its agent is busy$`, func(name string) error {
		return w.startBusy(name, "fresh")
	})

	// Actions
	ctx.Step(`^the user runs cloche stop on the wake run$`, func() error {
		if err := w.stop(); err != nil {
			return err
		}
		if w.hungContainer != "" {
			// The teardown hangs: the wake has not ended yet.
			return nil
		}
		return w.waitEnded(w.runID)
	})
	ctx.Step(`^the DRA heartbeat fires for "([^"]*)"$`, func(name string) error {
		// The heartbeat interval has passed since the stopped wake started.
		if err := dra.UpdateSession(w.root, name, func(s *dra.Session) {
			s.LastWakeAt = s.LastWakeAt.Add(-dra.DefaultHeartbeat - time.Minute)
		}); err != nil {
			return err
		}
		w.rt.script("success", "success")
		queued, err := w.srv.NotifyDRAHeartbeat(w.root, name)
		if err != nil {
			return err
		}
		if !queued {
			return fmt.Errorf("heartbeat was not queued")
		}
		return nil
	})
	ctx.Step(`^a wake of "([^"]*)" runs and its resume agent fails without being stopped$`, func(name string) error {
		return w.runToEnd(name, "fail", "success")
	})
	ctx.Step(`^a wake of "([^"]*)" runs and ends with result "([^"]*)"$`, func(name, result string) error {
		switch domain.RunState(result) {
		case domain.RunStateSucceeded:
			return w.runToEnd(name, "success", "success")
		case domain.RunStateFailed:
			return w.runToEnd(name, "fail", "fail")
		}
		return fmt.Errorf("no script for result %q", result)
	})

	// Outcomes
	ctx.Step(`^no fresh agent is started for the stopped wake$`, func() error {
		if got := w.rt.dispatched(); len(got) != 1 || got[0] != "resume" {
			return fmt.Errorf("agent steps dispatched: %v, want only the resume", got)
		}
		return nil
	})
	ctx.Step(`^the stopped wake's session record shows last result "([^"]*)" with session "([^"]*)"$`, func(result, session string) error {
		return w.wantRecord(result, session, true)
	})
	ctx.Step(`^the stopped wake's session record shows last result "([^"]*)"$`, func(result string) error {
		return w.wantRecord(result, "", false)
	})
	ctx.Step(`^the wake's session record shows last result "([^"]*)"$`, func(result string) error {
		return w.wantRecord(result, "", false)
	})
	ctx.Step(`^running "cloche dra wake ([^"]*)" starts a new wake$`, w.startsNewWake)
	ctx.Step(`^the heartbeat starts a new wake of "([^"]*)"$`, func(name string) error {
		deadline := time.Now().Add(wakeStopTimeout)
		for time.Now().Before(deadline) {
			if s := w.session(); s.LastRunID != "" && s.LastRunID != w.runID {
				return w.waitEnded(s.LastRunID)
			}
			time.Sleep(10 * time.Millisecond)
		}
		return fmt.Errorf("the heartbeat started no wake: record %+v", w.session())
	})
	ctx.Step(`^a fresh agent is started for that wake$`, func() error {
		if got := w.rt.dispatched(); len(got) != 2 || got[0] != "resume" || got[1] != "fresh" {
			return fmt.Errorf("agent steps dispatched: %v, want resume then fresh", got)
		}
		return nil
	})
	ctx.Step(`^after the wake ends a new wake of "([^"]*)" can start$`, w.startsNewWake)

	// Teardown overlap
	ctx.Step(`^stopping that wake's container hangs$`, func() error {
		w.hungContainer, w.unhang = w.rt.hangStopOfLast()
		return nil
	})
	ctx.Step(`^the wait for a stopped wake's teardown is short$`, func() error {
		w.srv.SetDRAWakeTeardownWait(time.Second)
		return nil
	})
	ctx.Step(`^the user has run cloche stop on the wake run$`, func() error {
		if err := w.stop(); err != nil {
			return err
		}
		return w.waitEnded(w.runID)
	})
	ctx.Step(`^the wait for the stopped wake's teardown runs out$`, func() error {
		return w.waitEnded(w.runID)
	})
	ctx.Step(`^a new wake of "([^"]*)" is running$`, func(name string) error {
		w.rt.script("", "")
		id, err := w.wake(name)
		if err != nil {
			return err
		}
		w.newRunID = id
		return nil
	})
	ctx.Step(`^the hung container stop of the old wake completes$`, func() error {
		w.unhang()
		return w.waitTornDown(w.runID)
	})
	ctx.Step(`^a further wake of "([^"]*)" is still refused as already running$`, func(name string) error {
		_, err := w.wake(name)
		if !errors.Is(err, adaptgrpc.ErrWakeInProgress) {
			return fmt.Errorf("further wake: got %v, want %v", err, adaptgrpc.ErrWakeInProgress)
		}
		return nil
	})
	ctx.Step(`^the session record names the new wake's run$`, func() error {
		if s := w.session(); s.LastRunID != w.newRunID || s.LastResult != "running" {
			return fmt.Errorf("record names run %q (%s), want the new wake %q running", s.LastRunID, s.LastResult, w.newRunID)
		}
		return nil
	})
	ctx.Step(`^the DRA's notes are the ones the stopped wake copied out$`, func() error {
		got, err := w.notes()
		if err != nil {
			return err
		}
		if !strings.Contains(got, w.hungContainer) {
			return fmt.Errorf("notes.md is %q, want the copy-out of %s", got, w.hungContainer)
		}
		return nil
	})
	ctx.Step(`^the DRA's notes are not overwritten by the old wake's copy-out$`, func() error {
		got, err := w.notes()
		if err != nil {
			return err
		}
		if strings.Contains(got, w.hungContainer) {
			return fmt.Errorf("notes.md was overwritten by the old wake's copy-out: %q", got)
		}
		return nil
	})
}
