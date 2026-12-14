package docker_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// fullContainerID is a 64-char Docker ID; agents report its 12-char prefix
// (their hostname).
const fullContainerID = "0123456789ab0123456789ab0123456789ab0123456789ab0123456789abcdef"

// crashRuntime's single container runs until crash or Stop; Wait then
// reports the given exit code.
type crashRuntime struct {
	fakeRuntime
	mu     sync.Mutex
	exitCh chan struct{}
	once   sync.Once
	code   int
}

func newCrashRuntime(logs string) *crashRuntime {
	rt := &crashRuntime{exitCh: make(chan struct{})}
	rt.logsOutput = logs
	return rt
}

func (r *crashRuntime) Start(context.Context, ports.ContainerConfig) (string, error) {
	return fullContainerID, nil
}

func (r *crashRuntime) crash(code int) {
	r.mu.Lock()
	r.code = code
	r.mu.Unlock()
	r.once.Do(func() { close(r.exitCh) })
}

func (r *crashRuntime) Stop(_ context.Context, id string) error {
	r.fakeRuntime.mu.Lock()
	r.stopped = append(r.stopped, id)
	r.fakeRuntime.mu.Unlock()
	r.crash(137)
	return nil
}

func (r *crashRuntime) Wait(ctx context.Context, _ string) (int, error) {
	select {
	case <-r.exitCh:
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.code, nil
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

// readySession starts a session whose agent connected under its short ID.
// onExecute, if set, is called with each ExecuteStep request id.
func readySession(t *testing.T, pool *docker.ContainerPool, onExecute func(reqID string)) *docker.ContainerSession {
	t.Helper()
	go func() {
		time.Sleep(10 * time.Millisecond)
		pool.NotifyReadyWithStream(fullContainerID[:12], func(m *pb.DaemonMessage) error {
			if es := m.GetExecuteStep(); es != nil && onExecute != nil {
				onExecute(es.RequestId)
			}
			return nil
		})
	}()
	sess, err := pool.SessionFor(context.Background(), "att", ports.ContainerConfig{Image: "img"})
	require.NoError(t, err)
	return sess
}

func executeAsync(sess *docker.ContainerSession) <-chan domain.StepResult {
	done := make(chan domain.StepResult, 1)
	go func() {
		res, _ := sess.ExecuteStep(context.Background(), &domain.Step{Name: "s1", Type: domain.StepTypeAgent}, docker.PrevStep{}, false, nil)
		done <- res
	}()
	return done
}

func awaitResult(t *testing.T, done <-chan domain.StepResult, within time.Duration) domain.StepResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(within):
		t.Fatalf("ExecuteStep did not return within %s", within)
		return domain.StepResult{}
	}
}

// AgentSession reports the short hostname; sessions hold the full ID. The
// pending step must still be failed.
func TestFailPendingRequests_ShortContainerIDUnblocksCaller(t *testing.T) {
	rt := newCrashRuntime("")
	pool := docker.NewContainerPool(rt)
	sent := make(chan string, 1)
	sess := readySession(t, pool, func(id string) { sent <- id })
	done := executeAsync(sess)
	<-sent

	pool.FailPendingRequests(fullContainerID[:12])

	assert.Equal(t, "fail", awaitResult(t, done, 2*time.Second).Result)
}

// A container that exits mid-step fails the step even though nothing closes
// the agent's stream, records its last output and calls the exit hook.
func TestContainerExitMidStepFailsPendingStep(t *testing.T) {
	rt := newCrashRuntime("working...\nagent crashed\n")
	pool := docker.NewContainerPool(rt)
	hooked := make(chan string, 1)
	pool.OnContainerExit(func(id string) { hooked <- id })
	sent := make(chan string, 1)
	sess := readySession(t, pool, func(id string) { sent <- id })
	done := executeAsync(sess)
	<-sent

	rt.crash(1)

	assert.Equal(t, "fail", awaitResult(t, done, 2*time.Second).Result)
	require.Error(t, sess.ExitErr())
	assert.Contains(t, sess.ExitErr().Error(), "agent crashed")
	assert.Contains(t, sess.ExitErr().Error(), "exit code 1")
	select {
	case id := <-hooked:
		assert.Equal(t, fullContainerID, id)
	case <-time.After(2 * time.Second):
		t.Fatal("exit hook not called")
	}

	// A later step on the dead container fails at once.
	assert.Equal(t, "fail", awaitResult(t, executeAsync(sess), time.Second).Result)
}

// The watcher outlives the SessionFor call's context: a long-lived session spans
// steps, each with its own context.
func TestContainerExitDetectedAfterSessionForContextEnds(t *testing.T) {
	rt := newCrashRuntime("")
	pool := docker.NewContainerPool(rt)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		pool.NotifyReadyWithStream(fullContainerID[:12], func(*pb.DaemonMessage) error { return nil })
	}()
	sess, err := pool.SessionFor(ctx, "att", ports.ContainerConfig{Image: "img"})
	require.NoError(t, err)
	cancel()

	done := executeAsync(sess)
	time.Sleep(20 * time.Millisecond)
	rt.crash(1)
	assert.Equal(t, "fail", awaitResult(t, done, 2*time.Second).Result)
}

// An agent that reports its result and then exits 0 has succeeded.
func TestContainerExitZeroAfterResultIsNotAFailure(t *testing.T) {
	rt := newCrashRuntime("")
	pool := docker.NewContainerPool(rt)
	var once sync.Once
	sess := readySession(t, pool, func(id string) {
		once.Do(func() {
			go func() {
				pool.DeliverResult(fullContainerID[:12], &pb.StepResult{RequestId: id, Result: "success"})
				rt.crash(0)
			}()
		})
	})

	assert.Equal(t, "success", awaitResult(t, executeAsync(sess), 2*time.Second).Result)
}

// Containers CleanupAttempt stops on purpose are not reported as crashes.
func TestCleanupAttemptStopIsNotAnExit(t *testing.T) {
	rt := newCrashRuntime("")
	pool := docker.NewContainerPool(rt)
	hooked := make(chan string, 1)
	pool.OnContainerExit(func(id string) { hooked <- id })
	sess := readySession(t, pool, nil)

	require.NoError(t, pool.CleanupAttempt(context.Background(), "att", false, false))

	select {
	case id := <-hooked:
		t.Fatalf("exit hook called for %s after a deliberate stop", id)
	case <-time.After(100 * time.Millisecond):
	}
	assert.NoError(t, sess.ExitErr())
}

// A failing `docker wait` on a running container is retried, not taken as
// an exit.
func TestWaitErrorOnRunningContainerIsNotAnExit(t *testing.T) {
	rt := &flakyWaitRuntime{crashRuntime: newCrashRuntime("")}
	pool := docker.NewContainerPool(rt)
	sess := readySession(t, pool, nil)
	time.Sleep(50 * time.Millisecond)
	assert.NoError(t, sess.ExitErr())
}

type flakyWaitRuntime struct {
	*crashRuntime
	calls int
}

func (f *flakyWaitRuntime) Wait(ctx context.Context, id string) (int, error) {
	f.crashRuntime.mu.Lock()
	f.calls++
	first := f.calls == 1
	f.crashRuntime.mu.Unlock()
	if first {
		return -1, context.DeadlineExceeded
	}
	return f.crashRuntime.Wait(ctx, id)
}
