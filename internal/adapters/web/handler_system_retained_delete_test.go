package web

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// hangingMgr removes containers at once, except hangOn, whose Remove blocks
// until its context ends.
type hangingMgr struct {
	hangOn  string
	removed []string
	onHang  chan struct{}
}

func (m *hangingMgr) Logs(context.Context, string) (string, error) { return "", nil }
func (m *hangingMgr) Stop(context.Context, string) error            { return nil }
func (m *hangingMgr) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (m *hangingMgr) Remove(ctx context.Context, id string) error {
	if id == m.hangOn {
		close(m.onHang)
		<-ctx.Done()
		return ctx.Err()
	}
	m.removed = append(m.removed, id)
	return nil
}

// deleteSetup keeps 4 containers k0..k3 and hangs on k2.
func deleteSetup(t *testing.T) (*Handler, *hangingMgr, storeRetainedContainers) {
	t.Helper()
	h, store := setupHandler(t)
	t.Cleanup(h.Close)
	mgr := &hangingMgr{hangOn: "k2", onHang: make(chan struct{})}
	h.container = mgr
	for _, id := range []string{"k0", "k1", "k2", "k3"} {
		run := domain.NewRun("run-"+id, "develop")
		run.ProjectDir, run.ContainerID, run.ContainerKept = "/work/p", id, true
		run.State = domain.RunStateFailed
		require.NoError(t, store.CreateRun(context.Background(), run))
	}
	return h, mgr, storeRetainedContainers{h: h}
}

func deleteAll(s storeRetainedContainers, ctx context.Context) (chan DeleteOutcome, chan error) {
	outc, errc := make(chan DeleteOutcome, 1), make(chan error, 1)
	go func() {
		out, err := s.delete(ctx, func(keptContainer) bool { return true })
		outc <- out
		errc <- err
	}()
	return outc, errc
}

func TestRetainedDelete_HandlerCloseStopsAHungDelete(t *testing.T) {
	h, mgr, s := deleteSetup(t)
	outc, errc := deleteAll(s, context.Background())
	<-mgr.onHang
	go h.Close()

	select {
	case err := <-errc:
		out := <-outc
		require.Error(t, err)
		assert.Equal(t, 2, out.Removed)
		assert.Equal(t, 2, out.Failed)
		assert.Contains(t, err.Error(), "2")
	case <-time.After(5 * time.Second):
		t.Fatal("delete did not stop when the handler was closed")
	}
}

func TestRetainedDelete_TimeoutStopsAHungDelete(t *testing.T) {
	old := retainedDeleteTimeout
	retainedDeleteTimeout = 50 * time.Millisecond
	t.Cleanup(func() { retainedDeleteTimeout = old })
	_, _, s := deleteSetup(t)
	outc, errc := deleteAll(s, context.Background())

	select {
	case err := <-errc:
		out := <-outc
		require.Error(t, err)
		assert.Equal(t, 2, out.Removed)
		assert.Equal(t, 2, out.Failed)
	case <-time.After(5 * time.Second):
		t.Fatal("delete did not stop at the timeout")
	}
}

func TestRetainedDeleteTimeout_IsGenerousForManyContainers(t *testing.T) {
	assert.GreaterOrEqual(t, retainedDeleteTimeout, 10*time.Minute)
}

// expiringMgr succeeds at Remove (or reports the container gone from
// Inspect) and then waits for the delete context to end, so the store update
// that follows runs after the deadline.
type expiringMgr struct{ goneOnInspect bool }

func (m *expiringMgr) Logs(context.Context, string) (string, error) { return "", nil }
func (m *expiringMgr) Stop(context.Context, string) error            { return nil }
func (m *expiringMgr) Inspect(ctx context.Context, _ string) (*ports.ContainerStatus, error) {
	if m.goneOnInspect {
		<-ctx.Done()
		return nil, ports.ErrContainerNotFound
	}
	return &ports.ContainerStatus{}, nil
}
func (m *expiringMgr) Remove(ctx context.Context, _ string) error {
	<-ctx.Done()
	return nil
}

func TestRetainedDelete_ClearsKeptFlagWhenDeadlineEndsAfterRemoval(t *testing.T) {
	for name, gone := range map[string]bool{"removed": false, "already gone": true} {
		t.Run(name, func(t *testing.T) {
			old := retainedDeleteTimeout
			retainedDeleteTimeout = 50 * time.Millisecond
			t.Cleanup(func() { retainedDeleteTimeout = old })
			h, store := setupHandler(t)
			t.Cleanup(h.Close)
			h.container = &expiringMgr{goneOnInspect: gone}
			run := domain.NewRun("run-k", "develop")
			run.ProjectDir, run.ContainerID, run.ContainerKept = "/work/p", "k", true
			run.State = domain.RunStateFailed
			require.NoError(t, store.CreateRun(context.Background(), run))

			out, err := storeRetainedContainers{h: h}.delete(context.Background(), func(keptContainer) bool { return true })

			require.NoError(t, err)
			assert.Equal(t, 1, out.Removed)
			assert.Equal(t, 0, out.Failed)
			got, err := store.GetRun(context.Background(), "run-k")
			require.NoError(t, err)
			assert.False(t, got.ContainerKept)
		})
	}
}
