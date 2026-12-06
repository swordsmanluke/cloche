package docker

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// svcFake installs fakedocker first on PATH.
func svcFake(t *testing.T) *fakedocker.Fake {
	t.Helper()
	fake, err := fakedocker.Install(t.TempDir())
	require.NoError(t, err)
	t.Setenv("PATH", fake.BinDir()+":"+os.Getenv("PATH"))
	return fake
}

type runLogLines struct {
	mu    sync.Mutex
	lines []string
}

func (r *runLogLines) add(l string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, l)
}

func (r *runLogLines) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n")
}

func testStarter() *serviceStarter {
	s := newServiceStarter(nil)
	s.pollInterval = 20 * time.Millisecond
	s.settle = 10 * time.Millisecond
	return s
}

func dbConfig(keep bool) ports.ContainerConfig {
	return ports.ContainerConfig{
		AttemptID: "a1",
		Network:   "cloche-a1",
		Services: []domain.Service{{
			Name:         "db",
			Image:        "postgres:16",
			Env:          map[string]string{"POSTGRES_PASSWORD": "dev", "A": "b"},
			Ready:        "pg_isready -U postgres",
			ReadyTimeout: 5 * time.Second,
		}},
		KeepContainer: keep,
	}
}

func TestServiceStarter_StartsOnNetworkWithAliasLabelsAndNoHostAccess(t *testing.T) {
	fake := svcFake(t)
	var log runLogLines
	require.NoError(t, testStarter().Start(context.Background(), dbConfig(false), log.add))

	assert.True(t, fake.HasNetwork("cloche-a1"))
	assert.Equal(t, "a1", fake.NetworkLabels("cloche-a1")["cloche.attempt"])
	c, ok := fake.Container("cloche-a1-db")
	require.True(t, ok)
	assert.True(t, c.Running)
	assert.Equal(t, "cloche-a1", c.Network)
	assert.Equal(t, []string{"db"}, c.Aliases)
	assert.Equal(t, "postgres:16", c.Image)
	assert.Equal(t, "a1", c.Labels["cloche.attempt"])
	assert.NotContains(t, c.Labels, "cloche.keep")
	assert.Equal(t, []string{"A=b", "POSTGRES_PASSWORD=dev"}, c.Env)
	assert.Equal(t, "service db: ready", log.text())

	// No published ports, mounts or volumes on the run command.
	calls, err := fake.Calls()
	require.NoError(t, err)
	for _, call := range calls {
		if call[0] != "run" {
			continue
		}
		for _, a := range call {
			assert.NotContains(t, []string{"-p", "-P", "--publish", "-v", "--volume", "--mount", "--volumes-from"}, a)
		}
	}
	assert.Contains(t, calls, []string{"exec", "cloche-a1-db", "sh", "-c", "pg_isready -U postgres"})
}

func TestServiceStarter_KeepContainerLabelsService(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, testStarter().Start(context.Background(), dbConfig(true), func(string) {}))
	c, _ := fake.Container("cloche-a1-db")
	assert.Equal(t, "true", c.Labels["cloche.keep"])
	assert.Equal(t, "a1", c.Labels["cloche.attempt"])
}

func TestServiceStarter_UsesResolvedServiceImage(t *testing.T) {
	fake := svcFake(t)
	cfg := dbConfig(false)
	cfg.Services[0].Image = "pg"
	cfg.ServiceImages = map[string]ports.ImageSpec{"db": {Tag: "proj-pg"}}
	require.NoError(t, testStarter().Start(context.Background(), cfg, func(string) {}))
	c, _ := fake.Container("cloche-a1-db")
	assert.Equal(t, "proj-pg", c.Image)
}

func TestServiceStarter_ReadySucceedsAfterRetries(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, fake.SetExecExit("cloche-a1-db", 1))
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = fake.SetExecExit("cloche-a1-db", 0)
	}()
	var log runLogLines
	require.NoError(t, testStarter().Start(context.Background(), dbConfig(false), log.add))

	calls, _ := fake.Calls()
	probes := 0
	for _, c := range calls {
		if c[0] == "exec" {
			probes++
		}
	}
	assert.GreaterOrEqual(t, probes, 2, "ready is polled until it succeeds")
	assert.Equal(t, "service db: ready", log.text())
}

func TestServiceStarter_NoReadyKeyIsReadyOnceRunning(t *testing.T) {
	fake := svcFake(t)
	cfg := dbConfig(false)
	cfg.Services[0].Ready = ""
	require.NoError(t, testStarter().Start(context.Background(), cfg, func(string) {}))
	calls, _ := fake.Calls()
	for _, c := range calls {
		assert.NotEqual(t, "exec", c[0])
	}
}

func TestServiceStarter_NeverReadyTimesOutWithLogTail(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, fake.SetExecExit("cloche-a1-db", 1))
	var logs strings.Builder
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&logs, "pg line %d\n", i)
	}
	require.NoError(t, fake.SetLogs("cloche-a1-db", logs.String()))

	cfg := dbConfig(false)
	cfg.Services[0].ReadyTimeout = 300 * time.Millisecond
	var log runLogLines
	begin := time.Now()
	err := testStarter().Start(context.Background(), cfg, log.add)
	elapsed := time.Since(begin)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "service db")
	assert.Contains(t, err.Error(), "not ready within 300ms")
	assert.Less(t, elapsed, 2*time.Second)
	text := log.text()
	assert.Contains(t, text, "service db | pg line 80")
	assert.Contains(t, text, "service db | pg line 31")
	assert.NotContains(t, text, "pg line 30\n", "only the last 50 lines")
	assert.NotContains(t, text, "pg line 30")
	assert.NotContains(t, text, "service db: ready")
}

func TestServiceStarter_ExitsOnStartFailsWithLogTail(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, fake.ExitOnStart("cloche-a1-db"))
	require.NoError(t, fake.SetLogs("cloche-a1-db", "FATAL: bad config\n"))
	var log runLogLines
	s := testStarter()
	err := s.Start(context.Background(), dbConfig(false), log.add)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "service db")
	assert.Contains(t, err.Error(), "exited")
	assert.Contains(t, log.text(), "service db | FATAL: bad config")

	// The pool's teardown after the failed start must not log the tail again.
	require.NoError(t, s.Teardown(context.Background(), "a1"))
	assert.Equal(t, 1, strings.Count(log.text(), "FATAL: bad config"))
}

func TestServiceStarter_RunFailureIsAStartError(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, fake.FailRun("cloche-a1-db"))
	err := testStarter().Start(context.Background(), dbConfig(false), func(string) {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "service db: starting")
}

func TestServiceStarter_StartHonoursCancel(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, fake.SetExecExit("cloche-a1-db", 1))
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	err := testStarter().Start(ctx, dbConfig(false), func(string) {})
	require.Error(t, err)
}

func TestServiceStarter_TeardownRemovesServicesAndEmptyNetwork(t *testing.T) {
	fake := svcFake(t)
	s := testStarter()
	require.NoError(t, s.Start(context.Background(), dbConfig(false), func(string) {}))
	require.NoError(t, s.Teardown(context.Background(), "a1"))
	assert.Empty(t, fake.Containers())
	assert.False(t, fake.HasNetwork("cloche-a1"))
}

func TestServiceStarter_TeardownKeepsNetworkWhileAgentContainerRemains(t *testing.T) {
	fake := svcFake(t)
	s := testStarter()
	require.NoError(t, s.Start(context.Background(), dbConfig(false), func(string) {}))
	// A failed attempt's stopped agent container stays for debugging.
	require.NoError(t, fake.AddContainer("agent1", "cloche-a1", map[string]string{labelServiceNet: "cloche-a1"}, false))

	require.NoError(t, s.Teardown(context.Background(), "a1"))
	_, dbLeft := fake.Container("cloche-a1-db")
	assert.False(t, dbLeft, "service is removed")
	assert.True(t, fake.HasNetwork("cloche-a1"), "network stays while the agent container is attached")
}

func TestServiceStarter_TeardownOfNeverStartedAttemptIsHarmless(t *testing.T) {
	svcFake(t)
	require.NoError(t, testStarter().Teardown(context.Background(), "nope"))
}

func TestServiceStarter_TeardownLogsServicesThatExitedMidRun(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, fake.SetLogs("cloche-a1-db", "FATAL: out of memory\n"))
	s := testStarter()
	var log runLogLines
	require.NoError(t, s.Start(context.Background(), dbConfig(false), log.add))
	runDocker(t, "stop", "cloche-a1-db") // the service died mid-run

	require.NoError(t, s.Teardown(context.Background(), "a1"))
	assert.Contains(t, log.text(), "service db: exited before the attempt ended")
	assert.Contains(t, log.text(), "service db | FATAL: out of memory")
	assert.Empty(t, fake.Containers())
}

func TestServiceStarter_TeardownStaysQuietForServicesStillRunning(t *testing.T) {
	svcFake(t)
	s := testStarter()
	var log runLogLines
	require.NoError(t, s.Start(context.Background(), dbConfig(false), log.add))
	require.NoError(t, s.Teardown(context.Background(), "a1"))
	assert.NotContains(t, log.text(), "exited")
}

func runDocker(t *testing.T, args ...string) {
	t.Helper()
	_, err := dockerRun(context.Background(), args...)
	require.NoError(t, err)
}

func TestRuntimeRemove_DropsServiceNetworkWithLastContainer(t *testing.T) {
	fake := svcFake(t)
	labels := map[string]string{labelServiceNet: "cloche-a1"}
	require.NoError(t, fake.AddContainer("agent1", "cloche-a1", labels, false))
	require.NoError(t, fake.AddContainer("agent2", "cloche-a1", labels, false))
	_, err := dockerRun(context.Background(), "network", "create", "cloche-a1")
	require.NoError(t, err)

	rt := &Runtime{}
	require.NoError(t, rt.Remove(context.Background(), "agent1"))
	assert.True(t, fake.HasNetwork("cloche-a1"), "agent2 is still attached")

	require.NoError(t, rt.Remove(context.Background(), "agent2"))
	assert.False(t, fake.HasNetwork("cloche-a1"), "the last agent container takes the network with it")
}

func TestRuntimeRemove_KeepsNetworkWhileServicesRun(t *testing.T) {
	fake := svcFake(t)
	s := testStarter()
	require.NoError(t, s.Start(context.Background(), dbConfig(false), func(string) {}))
	require.NoError(t, fake.AddContainer("agent1", "cloche-a1", map[string]string{labelServiceNet: "cloche-a1"}, false))

	// A successful attempt: the pool removes the agent container, then tears
	// down the services, which takes the network.
	require.NoError(t, (&Runtime{}).Remove(context.Background(), "agent1"))
	assert.True(t, fake.HasNetwork("cloche-a1"))
	require.NoError(t, s.Teardown(context.Background(), "a1"))
	assert.False(t, fake.HasNetwork("cloche-a1"))
}

func TestRuntimeRemove_ContainerWithoutServiceNetworkTouchesNoNetwork(t *testing.T) {
	fake := svcFake(t)
	require.NoError(t, fake.AddContainer("plain", "", nil, false))
	require.NoError(t, (&Runtime{}).Remove(context.Background(), "plain"))
	calls, _ := fake.Calls()
	for _, c := range calls {
		assert.False(t, len(c) > 1 && c[0] == "network" && c[1] == "rm", "no network rm: %v", c)
	}
}
