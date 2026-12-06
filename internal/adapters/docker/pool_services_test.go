package docker_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// svcEvents is the ordered log shared by fakeServiceStarter and
// svcOrderRuntime, so a test can see whether services started before the
// container and were torn down after it stopped.
type svcEvents struct {
	mu  sync.Mutex
	log []string
}

func (e *svcEvents) add(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.log = append(e.log, s)
}

func (e *svcEvents) snapshot() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.log...)
}

// fakeServiceStarter records Start and Teardown calls.
type fakeServiceStarter struct {
	events   *svcEvents
	startErr error
}

func (f *fakeServiceStarter) Start(_ context.Context, cfg ports.ContainerConfig, _ func(string)) error {
	var names []string
	for _, s := range cfg.Services {
		names = append(names, s.Name)
	}
	f.events.add(fmt.Sprintf("services.Start %s %s [%s]", cfg.AttemptID, cfg.Network, strings.Join(names, ",")))
	return f.startErr
}

func (f *fakeServiceStarter) Teardown(_ context.Context, attemptID string) error {
	f.events.add("services.Teardown " + attemptID)
	return nil
}

// svcOrderRuntime is fakeRuntime that logs Start and Stop into the shared
// event log and answers AgentReady itself.
type svcOrderRuntime struct {
	fakeRuntime
	events *svcEvents
	pool   *docker.ContainerPool
}

func (r *svcOrderRuntime) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	id, err := r.fakeRuntime.Start(ctx, cfg)
	if err != nil {
		return "", err
	}
	r.events.add("runtime.Start " + id)
	notifyAfter(r.pool, id, 5*time.Millisecond)
	return id, nil
}

func (r *svcOrderRuntime) Stop(ctx context.Context, id string) error {
	r.events.add("runtime.Stop " + id)
	return r.fakeRuntime.Stop(ctx, id)
}

func newServicesPool(startErr error) (*docker.ContainerPool, *svcOrderRuntime, *svcEvents) {
	ev := &svcEvents{}
	rt := &svcOrderRuntime{events: ev}
	pool := docker.NewContainerPool(rt)
	rt.pool = pool
	pool.SetServiceStarter(&fakeServiceStarter{events: ev, startErr: startErr})
	return pool, rt, ev
}

func servicesCfg(attempt string) ports.ContainerConfig {
	return ports.ContainerConfig{
		Image:     "img",
		AttemptID: attempt,
		Services:  []domain.Service{{Name: "db", Image: "postgres:16"}},
		Network:   "cloche-" + attempt,
	}
}

// Two pool keys of one attempt (two container ids) share one Start, which
// runs before the first container; teardown waits for the last key's
// cleanup and follows its container's stop.
func TestContainerPool_Services_StartOncePerAttemptBeforeRuntimeStart(t *testing.T) {
	pool, _, ev := newServicesPool(nil)
	ctx := context.Background()

	_, err := pool.SessionFor(ctx, "att1:_default:img", servicesCfg("att1"))
	require.NoError(t, err)
	_, err = pool.SessionFor(ctx, "att1:other:img", servicesCfg("att1"))
	require.NoError(t, err)

	assert.Equal(t, []string{
		"services.Start att1 cloche-att1 [db]",
		"runtime.Start container-1",
		"runtime.Start container-2",
	}, ev.snapshot())

	require.NoError(t, pool.CleanupAttempt(ctx, "att1:_default:img", false, true))
	assert.NotContains(t, ev.snapshot(), "services.Teardown att1", "another key of the attempt still uses the services")

	require.NoError(t, pool.CleanupAttempt(ctx, "att1:other:img", false, false))
	got := ev.snapshot()
	assert.Equal(t, []string{"runtime.Stop container-2", "services.Teardown att1"}, got[len(got)-2:])
}

// Each attempt starts its own services.
func TestContainerPool_Services_PerAttempt(t *testing.T) {
	pool, _, ev := newServicesPool(nil)
	ctx := context.Background()

	_, err := pool.SessionFor(ctx, "att1:_default:img", servicesCfg("att1"))
	require.NoError(t, err)
	_, err = pool.SessionFor(ctx, "att2:_default:img", servicesCfg("att2"))
	require.NoError(t, err)

	var starts []string
	for _, e := range ev.snapshot() {
		if strings.HasPrefix(e, "services.Start") {
			starts = append(starts, e)
		}
	}
	assert.Equal(t, []string{"services.Start att1 cloche-att1 [db]", "services.Start att2 cloche-att2 [db]"}, starts)
}

func TestContainerPool_Services_NoneDeclaredNoStarterCalls(t *testing.T) {
	pool, _, ev := newServicesPool(nil)
	ctx := context.Background()

	_, err := pool.SessionFor(ctx, "att1:_default:img", ports.ContainerConfig{Image: "img", AttemptID: "att1"})
	require.NoError(t, err)
	require.NoError(t, pool.CleanupAttempt(ctx, "att1:_default:img", false, true))

	for _, e := range ev.snapshot() {
		assert.False(t, strings.HasPrefix(e, "services."), "unexpected starter call %q", e)
	}
}

func TestContainerPool_Services_KeepContainerKeepsServices(t *testing.T) {
	pool, _, ev := newServicesPool(nil)
	ctx := context.Background()

	_, err := pool.SessionFor(ctx, "att1:_default:img", servicesCfg("att1"))
	require.NoError(t, err)
	require.NoError(t, pool.CleanupAttempt(ctx, "att1:_default:img", true, false))

	assert.NotContains(t, ev.snapshot(), "services.Teardown att1")
}

// A failed Start fails the session before any container starts, tears down
// whatever was started, and lets a retry start the services again.
func TestContainerPool_Services_StartFailure(t *testing.T) {
	pool, rt, ev := newServicesPool(fmt.Errorf("db never became ready"))
	ctx := context.Background()

	_, err := pool.SessionFor(ctx, "att1:_default:img", servicesCfg("att1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "db never became ready")
	assert.Equal(t, 0, rt.startedCount())
	assert.Equal(t, []string{"services.Start att1 cloche-att1 [db]", "services.Teardown att1"}, ev.snapshot())

	_, err = pool.SessionFor(ctx, "att1:_default:img", servicesCfg("att1"))
	require.Error(t, err)
	assert.Len(t, ev.snapshot(), 4, "retry starts the services again")
}

// A container that fails to start releases the attempt's services.
func TestContainerPool_Services_RuntimeStartFailureTearsDown(t *testing.T) {
	pool, rt, ev := newServicesPool(nil)
	rt.startErr = fmt.Errorf("docker unavailable")

	_, err := pool.SessionFor(context.Background(), "att1:_default:img", servicesCfg("att1"))
	require.Error(t, err)
	assert.Equal(t, []string{"services.Start att1 cloche-att1 [db]", "services.Teardown att1"}, ev.snapshot())
}

// The pool's default starter runs services on real (fake-docker) networks:
// it logs each service once, and the attempt's end tears them down.
func realStarterPool(t *testing.T) (*docker.ContainerPool, *fakedocker.Fake, ports.ContainerConfig) {
	t.Helper()
	fake, err := fakedocker.Install(t.TempDir())
	require.NoError(t, err)
	t.Setenv("PATH", fake.BinDir()+":"+os.Getenv("PATH"))
	rt := &svcOrderRuntime{events: &svcEvents{}}
	pool := docker.NewContainerPool(rt)
	rt.pool = pool
	cfg := servicesCfg("att1")
	cfg.RunLogDir = t.TempDir()
	cfg.Services[0].Ready = "pg_isready"
	cfg.Services[0].ReadyTimeout = 2 * time.Second
	return pool, fake, cfg
}

func TestContainerPool_DefaultStarter_StartsServicesAndLogsOnce(t *testing.T) {
	pool, fake, cfg := realStarterPool(t)

	_, err := pool.SessionFor(context.Background(), "att1:_default:img", cfg)
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(cfg.RunLogDir, "full.log"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(data), "service db: ready"))
	c, ok := fake.Container("cloche-att1-db")
	require.True(t, ok)
	assert.True(t, c.Running)
	assert.True(t, fake.HasNetwork("cloche-att1"))
}

func TestContainerPool_DefaultStarter_SuccessRemovesServicesAndNetwork(t *testing.T) {
	pool, fake, cfg := realStarterPool(t)
	ctx := context.Background()
	_, err := pool.SessionFor(ctx, "att1:_default:img", cfg)
	require.NoError(t, err)

	require.NoError(t, pool.CleanupAttempt(ctx, "att1:_default:img", false, true))
	assert.Empty(t, fake.Containers())
	assert.False(t, fake.HasNetwork("cloche-att1"))
}

func TestContainerPool_DefaultStarter_FailureRemovesServicesButNetworkWaitsForAgent(t *testing.T) {
	pool, fake, cfg := realStarterPool(t)
	ctx := context.Background()
	_, err := pool.SessionFor(ctx, "att1:_default:img", cfg)
	require.NoError(t, err)
	// The stopped agent container a failed attempt keeps for debugging.
	require.NoError(t, fake.AddContainer("agent1", "cloche-att1", nil, false))

	require.NoError(t, pool.CleanupAttempt(ctx, "att1:_default:img", false, false))
	_, dbLeft := fake.Container("cloche-att1-db")
	assert.False(t, dbLeft)
	assert.True(t, fake.HasNetwork("cloche-att1"))
}

func TestContainerPool_DefaultStarter_KeepContainerKeepsLabelledServices(t *testing.T) {
	pool, fake, cfg := realStarterPool(t)
	cfg.KeepContainer = true
	ctx := context.Background()
	_, err := pool.SessionFor(ctx, "att1:_default:img", cfg)
	require.NoError(t, err)

	require.NoError(t, pool.CleanupAttempt(ctx, "att1:_default:img", true, true))
	c, ok := fake.Container("cloche-att1-db")
	require.True(t, ok, "service is kept")
	assert.True(t, c.Running)
	assert.Equal(t, "true", c.Labels["cloche.keep"])
	assert.Equal(t, "att1", c.Labels["cloche.attempt"])
}

func TestContainerPool_DefaultStarter_NeverReadyFailsSessionAndTearsDown(t *testing.T) {
	pool, fake, cfg := realStarterPool(t)
	require.NoError(t, fake.SetExecExit("cloche-att1-db", 1))
	require.NoError(t, fake.SetLogs("cloche-att1-db", "db: starting\n"))
	cfg.Services[0].ReadyTimeout = 1500 * time.Millisecond

	begin := time.Now()
	_, err := pool.SessionFor(context.Background(), "att1:_default:img", cfg)
	require.Error(t, err)
	assert.Less(t, time.Since(begin), 4*time.Second)
	assert.Contains(t, err.Error(), "service db")
	assert.Empty(t, fake.Containers())
	assert.False(t, fake.HasNetwork("cloche-att1"))
	data, _ := os.ReadFile(filepath.Join(cfg.RunLogDir, "full.log"))
	assert.Contains(t, string(data), "service db | db: starting")
}
