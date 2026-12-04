package grpc

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dra"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// fakeAgentRuntime is a container runtime whose containers "run" an agent
// in-process: each Start connects an agent to the pool, and every
// ExecuteStep it receives answers with the result scripted for its mode
// (resume or fresh, told apart by agent_args). An empty result blocks the
// step until its context is cancelled, like an agent that is still busy.
type fakeAgentRuntime struct {
	pool *docker.ContainerPool

	mu           sync.Mutex
	n            int
	stops        map[string]chan struct{}
	steps        []string // "resume" or "fresh", in the order dispatched
	resumeResult string
	freshResult  string
	hangStop     map[string]chan struct{} // container -> Stop blocks until closed
	copied       map[string]bool          // containers whose notes.md was copied out
}

// hangStopOf makes Stop of container id block, ignoring its context like a
// hung Docker call, until the returned func is called.
func (r *fakeAgentRuntime) hangStopOf(id string) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hangStop == nil {
		r.hangStop = map[string]chan struct{}{}
	}
	ch := make(chan struct{})
	r.hangStop[id] = ch
	return func() { close(ch) }
}

func (r *fakeAgentRuntime) lastContainer() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fmt.Sprintf("fake-agent-%d", r.n)
}

func (r *fakeAgentRuntime) copiedOut(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.copied[id]
}

func newFakeAgentRuntime() *fakeAgentRuntime {
	rt := &fakeAgentRuntime{stops: map[string]chan struct{}{}}
	rt.pool = docker.NewContainerPool(rt)
	return rt
}

func (r *fakeAgentRuntime) script(resume, fresh string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resumeResult, r.freshResult = resume, fresh
}

func (r *fakeAgentRuntime) dispatched() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.steps...)
}

func (r *fakeAgentRuntime) Start(_ context.Context, _ ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	r.n++
	id := fmt.Sprintf("fake-agent-%d", r.n)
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

func (r *fakeAgentRuntime) Stop(_ context.Context, id string) error {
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

func (r *fakeAgentRuntime) Wait(ctx context.Context, id string) (int, error) {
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

func (r *fakeAgentRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) {
	return nil, nil
}
// CopyFrom "copies out" a file whose content names the container, so a test
// can tell whose notes.md reached the host.
func (r *fakeAgentRuntime) CopyFrom(_ context.Context, id, src, dst string) error {
	if strings.HasSuffix(src, "/notes.md") {
		r.mu.Lock()
		if r.copied == nil {
			r.copied = map[string]bool{}
		}
		r.copied[id] = true
		r.mu.Unlock()
	}
	return os.WriteFile(dst, []byte("notes written in "+id+"\n"), 0o644)
}

func (r *fakeAgentRuntime) Logs(context.Context, string) (string, error)           { return "", nil }
func (r *fakeAgentRuntime) Remove(context.Context, string) error                   { return nil }
// Inspect reports a container running until it is stopped, as Docker does;
// the pool's exit check waits on a container that reads as not running.
func (r *fakeAgentRuntime) Inspect(_ context.Context, id string) (*ports.ContainerStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, running := r.stops[id]
	return &ports.ContainerStatus{Running: running}, nil
}
func (r *fakeAgentRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, nil
}

// agentWakeServer is wakeServer with containers that run fakeAgentRuntime
// agents. storedSession, when set, is the DRA's session before the wake.
func agentWakeServer(t *testing.T, storedSession string) (*ClocheServer, *fakeAgentRuntime, string) {
	t.Helper()
	srv, root := wakeServer(t)
	rt := newFakeAgentRuntime()
	srv.container = rt
	srv.captures = srv.store.(*sqlite.Store) // as cloched wires it
	srv.SetContainerPool(rt.pool)
	if storedSession != "" {
		require.NoError(t, dra.UpdateSession(root, "auth", func(s *dra.Session) { s.ID = storedSession }))
	}
	return srv, rt, root
}

func waitWakeEnded(t *testing.T, srv *ClocheServer) {
	t.Helper()
	require.Eventually(t, func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.wakeActive) == 0
	}, 10*time.Second, 10*time.Millisecond, "the wake-up slot must be freed")
}

func session(t *testing.T, root string) dra.Session {
	t.Helper()
	s, err := dra.LoadSessions(root)
	require.NoError(t, err)
	return s["auth"]
}

// stopBusyWake starts a wake whose agent never answers, waits for the agent
// step to be dispatched, and stops the run the way `cloche stop` does.
func stopBusyWake(t *testing.T, srv *ClocheServer, rt *fakeAgentRuntime, root string) string {
	t.Helper()
	rt.script("", "")
	runID, err := srv.WakeDRA(context.Background(), root, "auth", "main is red", true)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(rt.dispatched()) == 1 }, 10*time.Second, 10*time.Millisecond)

	run, err := srv.store.GetRun(context.Background(), runID)
	require.NoError(t, err)
	_, err = srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID})
	require.NoError(t, err)
	waitWakeEnded(t, srv)
	return runID
}

// Stopping a wake that resumes a stored session ends it: the fallback
// "fresh" agent does not start, the slot is freed, the record shows the
// stop and keeps the session, and a new wake-up starts.
func TestWakeDRA_StopDuringResume_NoFallbackAndSlotFreed(t *testing.T) {
	srv, rt, root := agentWakeServer(t, "sess-old")

	runID := stopBusyWake(t, srv, rt, root)

	assert.Equal(t, []string{"resume"}, rt.dispatched(), "no fresh agent may start after cloche stop")
	s := session(t, root)
	assert.Equal(t, runID, s.LastRunID)
	assert.Equal(t, string(domain.RunStateCancelled), s.LastResult)
	assert.Equal(t, "sess-old", s.ID, "the stored session is kept")
	assert.Empty(t, s.LastMode)

	rt.script("success", "success")
	_, err := srv.WakeDRA(context.Background(), root, "auth", "again", true)
	assert.NoError(t, err, "a new wake-up starts after the stop")
	waitWakeEnded(t, srv)
}

// The same for a first wake-up, which has no session to resume: the record
// shows the stop and no session id is invented.
func TestWakeDRA_StopFirstWake_SlotFreed(t *testing.T) {
	srv, rt, root := agentWakeServer(t, "")

	stopBusyWake(t, srv, rt, root)

	assert.Equal(t, []string{"fresh"}, rt.dispatched())
	s := session(t, root)
	assert.Equal(t, string(domain.RunStateCancelled), s.LastResult)
	assert.Empty(t, s.ID, "the never-finished fresh session is not stored")
	assert.Empty(t, s.LastMode)

	rt.script("", "success")
	_, err := srv.WakeDRA(context.Background(), root, "auth", "again", true)
	assert.NoError(t, err)
	waitWakeEnded(t, srv)
}

// A resume that fails on its own (not stopped) still falls back to a new
// session.
func TestWakeDRA_ResumeFailsOnItsOwn_FallsBackToFresh(t *testing.T) {
	srv, rt, root := agentWakeServer(t, "sess-old")
	rt.script("fail", "success")

	_, err := srv.WakeDRA(context.Background(), root, "auth", "main is red", true)
	require.NoError(t, err)
	waitWakeEnded(t, srv)

	assert.Equal(t, []string{"resume", "fresh"}, rt.dispatched())
	s := session(t, root)
	assert.Equal(t, string(domain.RunStateSucceeded), s.LastResult)
	assert.Equal(t, dra.ModeFallback, s.LastMode)
	assert.NotEqual(t, "sess-old", s.ID)
	assert.NotEmpty(t, s.ID)
}

// Wake-ups that end on their own free the slot and record how they ended.
func TestWakeDRA_EndsOnItsOwn_SlotFreedAndRecorded(t *testing.T) {
	cases := []struct {
		name           string
		resume, fresh  string
		want           domain.RunState
		wantMode       string
		keepsSessionID bool
	}{
		{"succeeded", "success", "success", domain.RunStateSucceeded, dra.ModeResumed, true},
		{"failed", "fail", "fail", domain.RunStateFailed, dra.ModeFallback, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, rt, root := agentWakeServer(t, "sess-old")
			rt.script(tc.resume, tc.fresh)

			runID, err := srv.WakeDRA(context.Background(), root, "auth", "main is red", true)
			require.NoError(t, err)
			waitWakeEnded(t, srv)

			s := session(t, root)
			assert.Equal(t, runID, s.LastRunID)
			assert.Equal(t, string(tc.want), s.LastResult)
			assert.Equal(t, tc.wantMode, s.LastMode)
			assert.Equal(t, tc.keepsSessionID, s.ID == "sess-old")

			_, err = srv.WakeDRA(context.Background(), root, "auth", "next", true)
			assert.NoError(t, err)
			waitWakeEnded(t, srv)
		})
	}
}

// hangAndStopWake starts a wake whose agent never answers, makes its
// container's Stop hang, and stops the run the way `cloche stop` does,
// without waiting for the wake to end. It returns the run, its container
// and the func that lets the hung Stop return.
func hangAndStopWake(t *testing.T, srv *ClocheServer, rt *fakeAgentRuntime, root string) (string, string, func()) {
	t.Helper()
	rt.script("", "")
	runID, err := srv.WakeDRA(context.Background(), root, "auth", "main is red", true)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(rt.dispatched()) == 1 }, 10*time.Second, 10*time.Millisecond)
	container := rt.lastContainer()
	unhang := rt.hangStopOf(container)
	var once sync.Once
	t.Cleanup(func() { once.Do(unhang) })

	run, err := srv.store.GetRun(context.Background(), runID)
	require.NoError(t, err)
	_, err = srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID})
	require.NoError(t, err)
	return runID, container, func() { once.Do(unhang) }
}

func activeWake(srv *ClocheServer, root string) string {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return srv.wakeActive[wakeKey(normalizeProjectDir(root), "auth")]
}

func notes(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, ".cloche", "dras", "auth", "notes.md"))
	require.NoError(t, err)
	return string(b)
}

// waitTornDown waits until the wake's executor has finished its container
// cleanup: it flags the run ContainerKept after stopping (and copying out
// of) the stopped wake's container.
func waitTornDown(t *testing.T, srv *ClocheServer, runID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		run, err := srv.store.GetRun(context.Background(), runID)
		return err == nil && run.ContainerKept
	}, 10*time.Second, 10*time.Millisecond, "the stopped wake's teardown must finish")
}

// A stopped wake holds the DRA until its container's teardown, including
// the notes.md copy-back, is over: a new wake is refused meanwhile and
// starts once the teardown ends.
func TestWakeDRA_StopWaitsForTeardown(t *testing.T) {
	srv, rt, root := agentWakeServer(t, "sess-old")
	runID, container, unhang := hangAndStopWake(t, srv, rt, root)

	for i := 0; i < 5; i++ {
		_, err := srv.WakeDRA(context.Background(), root, "auth", "again", true)
		require.ErrorIs(t, err, ErrWakeInProgress, "a new wake must not overlap the old teardown")
		time.Sleep(20 * time.Millisecond)
	}
	assert.Equal(t, runID, activeWake(srv, root))

	unhang()
	waitWakeEnded(t, srv)
	assert.True(t, rt.copiedOut(container), "the teardown copies notes.md out before the DRA is freed")
	assert.Contains(t, notes(t, root), container)
	s := session(t, root)
	assert.Equal(t, runID, s.LastRunID)
	assert.Equal(t, string(domain.RunStateCancelled), s.LastResult)
	assert.Equal(t, "sess-old", s.ID)

	rt.script("success", "success")
	_, err := srv.WakeDRA(context.Background(), root, "auth", "again", true)
	assert.NoError(t, err)
	waitWakeEnded(t, srv)
}

// A teardown stuck in a hung Docker call holds the DRA only for the bounded
// wait. After it the DRA is freed with the stop recorded, and when the hung
// call finally returns, the old run neither copies its notes over the new
// wake's, nor frees the new wake's slot, nor rewrites its record.
func TestWakeDRA_HungTeardown_FreedAfterBoundedWait(t *testing.T) {
	srv, rt, root := agentWakeServer(t, "sess-old")
	srv.SetDRAWakeTeardownWait(time.Second)
	oldRun, oldContainer, unhang := hangAndStopWake(t, srv, rt, root)

	_, err := srv.WakeDRA(context.Background(), root, "auth", "again", true)
	require.ErrorIs(t, err, ErrWakeInProgress, "the DRA is held during the bounded wait")

	waitWakeEnded(t, srv)
	s := session(t, root)
	assert.Equal(t, oldRun, s.LastRunID)
	assert.Equal(t, string(domain.RunStateCancelled), s.LastResult)
	assert.Equal(t, "sess-old", s.ID)
	assert.Empty(t, s.LastMode)

	// A new wake starts and stays busy.
	rt.script("", "")
	newRun, err := srv.WakeDRA(context.Background(), root, "auth", "again", true)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(rt.dispatched()) == 2 }, 10*time.Second, 10*time.Millisecond)
	notesBefore := notes(t, root)

	unhang()
	waitTornDown(t, srv, oldRun)

	assert.False(t, rt.copiedOut(oldContainer), "the abandoned teardown copies nothing out")
	assert.Equal(t, notesBefore, notes(t, root))
	assert.Equal(t, newRun, activeWake(srv, root), "the old run must not free the new wake's slot")
	_, err = srv.WakeDRA(context.Background(), root, "auth", "third", true)
	assert.ErrorIs(t, err, ErrWakeInProgress)
	s = session(t, root)
	assert.Equal(t, newRun, s.LastRunID)
	assert.Equal(t, "running", s.LastResult)

	// Let the new wake end before the test's cleanup.
	run, err := srv.store.GetRun(context.Background(), newRun)
	require.NoError(t, err)
	_, err = srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID})
	require.NoError(t, err)
	waitWakeEnded(t, srv)
}
