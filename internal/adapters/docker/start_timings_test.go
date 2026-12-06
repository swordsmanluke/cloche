package docker_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

type memRecorder struct {
	mu   sync.Mutex
	runs map[string][]domain.StartTimings
}

func (m *memRecorder) SaveStartTimings(_ context.Context, runID string, t domain.StartTimings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runs == nil {
		m.runs = map[string][]domain.StartTimings{}
	}
	m.runs[runID] = append(m.runs[runID], t)
	return nil
}

// tickClock advances by tick on every reading, so each timed phase lasts
// exactly one tick whatever the real elapsed time.
func tickClock(tick time.Duration) func() time.Time {
	var mu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(tick)
		return now
	}
}

func phaseNames(t domain.StartTimings) []domain.StartPhase {
	var out []domain.StartPhase
	for _, p := range t.Phases {
		out = append(out, p.Phase)
	}
	return out
}

const leakWatchersEnv = "CLOCHE_TEST_LEAK_WATCHERS"

// sessionKey is the pool key every test here starts its session under.
const sessionKey = "att1:develop:img"

type startEnv struct {
	pool *docker.ContainerPool
	fake *fakedocker.Fake
	rec  *memRecorder
	cfg  ports.ContainerConfig
}

// newStartEnv wires a real Runtime and ContainerPool to the fake docker CLI.
func newStartEnv(t *testing.T) *startEnv {
	t.Helper()
	fake, err := fakedocker.Install(t.TempDir())
	require.NoError(t, err)
	t.Setenv("PATH", fake.BinDir()+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())

	proj := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\n"), 0o644))
	for _, args := range [][]string{{"init", "-q", "-b", "master"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "base"}} {
		out, err := exec.Command("git", append([]string{"-C", proj}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	sha, err := exec.Command("git", "-C", proj, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	_, err = fake.EnableWorkspace("att1-develop")
	require.NoError(t, err)
	require.NoError(t, fake.AddImage("cloche-agent:latest", nil))

	pool := docker.NewContainerPool(&docker.Runtime{})
	pool.SetClock(tickClock(10 * time.Millisecond))
	// SessionFor's exit watcher outlives the call and ends only in
	// CleanupAttempt. Stop it before this test's PATH is restored, or it
	// would run docker commands against a later test's fake.
	// CLOCHE_TEST_LEAK_WATCHERS=1 skips it: the deterministic hook that
	// reproduces the original flake (see the repro test below).
	if os.Getenv(leakWatchersEnv) == "" {
		t.Cleanup(func() {
			if err := pool.CleanupAttempt(context.Background(), sessionKey, true, true); err != nil {
				t.Errorf("cleanup attempt: %v", err)
			}
		})
	}
	rec := &memRecorder{}
	pool.SetStartTimingsRecorder(rec)
	return &startEnv{pool: pool, fake: fake, rec: rec, cfg: ports.ContainerConfig{
		Image:        "cloche-agent:latest",
		ImageSpec:    &ports.ImageSpec{Tag: "cloche-agent:latest"},
		WorkflowName: "develop",
		ProjectDir:   proj,
		SeedPush:     &ports.PushSeed{RepoDir: proj, BaseSHA: strings.TrimSpace(string(sha)), Branch: "master"},
		RunID:        "run1",
		AttemptID:    "att1",
		TaskID:       "task1",
		Cmd:          []string{"cloche-agent"},
	}}
}

func (e *startEnv) start(t *testing.T) error {
	t.Helper()
	// The agent connects as soon as the container exists.
	e.pool.NotifyReady("att1-develop")
	_, err := e.pool.SessionFor(context.Background(), sessionKey, e.cfg)
	return err
}

func TestSessionFor_RecordsNormalStartPhasesInOrder(t *testing.T) {
	e := newStartEnv(t)
	require.NoError(t, e.start(t))

	got := e.rec.runs["run1"]
	require.Len(t, got, 1)
	assert.False(t, got[0].Locked)
	assert.Equal(t, []domain.StartPhase{
		domain.PhaseFreshness, domain.PhaseCreate, domain.PhaseStart, domain.PhaseRunning, domain.PhaseSeed,
		domain.PhaseOverrides, domain.PhaseAgentReady,
	}, phaseNames(got[0]))
	for _, p := range got[0].Phases {
		assert.Equal(t, 10*time.Millisecond, p.Duration, "phase %s on the injected clock", p.Phase)
	}
}

func TestSessionFor_RecordsLockedStartWithEgressBeforeCreate(t *testing.T) {
	e := newStartEnv(t)
	e.cfg.ImageSpec = nil // a locked profile's image is not ensured
	e.cfg.Locked = &ports.LockedConfig{AllowHosts: []string{"example.com:443"}}
	require.NoError(t, e.start(t))

	got := e.rec.runs["run1"]
	require.Len(t, got, 1)
	assert.True(t, got[0].Locked)
	assert.Equal(t, []domain.StartPhase{
		domain.PhaseEgress, domain.PhaseCreate, domain.PhaseStart, domain.PhaseRunning, domain.PhaseSeed,
		domain.PhaseOverrides, domain.PhaseAgentReady,
	}, phaseNames(got[0]))
}

func TestSessionFor_FailedSeedRecordsPhasesReached(t *testing.T) {
	e := newStartEnv(t)
	require.NoError(t, e.fake.FailPush("att1-develop"))

	err := e.start(t)
	require.Error(t, err)

	got := e.rec.runs["run1"]
	require.Len(t, got, 1)
	assert.Equal(t, []domain.StartPhase{domain.PhaseFreshness, domain.PhaseCreate, domain.PhaseStart, domain.PhaseRunning, domain.PhaseSeed}, phaseNames(got[0]))
}

func TestSessionFor_ContinuesAnExecutorsEarlierPhase(t *testing.T) {
	e := newStartEnv(t)
	timer := domain.NewStartTimer(tickClock(10 * time.Millisecond))
	timer.Begin(domain.PhaseSnapshot) // any phase the caller timed before the pool took over
	e.pool.NotifyReady("att1-develop")
	_, err := e.pool.SessionFor(domain.WithStartTimer(context.Background(), timer), sessionKey, e.cfg)
	require.NoError(t, err)

	got := e.rec.runs["run1"]
	require.Len(t, got, 1)
	assert.Equal(t, domain.PhaseSnapshot, got[0].Phases[0].Phase)
	assert.Equal(t, domain.PhaseFreshness, got[0].Phases[1].Phase)
}

// normCalls masks per-env temp dirs and drops the exit watcher's own commands.
// The watcher runs on its own goroutine and the fake container reports
// "exited" until it is started, so where `wait` and `logs` land relative to
// the start path is timing, not behaviour; settle asserts they happen.
func normCalls(calls [][]string) []string {
	tmp := regexp.MustCompile(`/tmp/[^ /]+(/[^ /]+)?`)
	var out []string
	for _, c := range calls {
		if len(c) > 0 && (c[0] == "wait" || c[0] == "logs") {
			continue
		}
		out = append(out, tmp.ReplaceAllString(strings.Join(c, " "), "TMP"))
	}
	return out
}

// startCommands returns the normalised start-path commands, which must include
// `inspect` (the running-state check). The fake container stays running after
// start, so the watcher blocks in `wait` and only ever issues `logs` if its
// `wait` raced ahead of `start`; neither is asserted.
func (e *startEnv) startCommands(t *testing.T) []string {
	t.Helper()
	calls, err := e.fake.Calls()
	require.NoError(t, err)
	got := normCalls(calls)
	assert.Contains(t, strings.Join(got, "\n"), "inspect --format")
	return got
}

func TestSessionFor_TimingDoesNotChangeTheDockerCommands(t *testing.T) {
	withRec := newStartEnv(t)
	require.NoError(t, withRec.start(t))
	with := withRec.startCommands(t)

	without := newStartEnv(t)
	without.pool.SetStartTimingsRecorder(nil)
	require.NoError(t, without.start(t))

	assert.Equal(t, without.startCommands(t), with)
}

func TestSessionFor_RepeatedStartsRecordIdenticalDockerCommands(t *testing.T) {
	var first []string
	for i := 0; i < 50; i++ {
		e := newStartEnv(t)
		require.NoError(t, e.start(t))
		got := e.startCommands(t)
		if first == nil {
			first = got
		}
		require.Equal(t, first, got, "start %d", i)
	}
}

func TestSessionFor_ReadyNotificationOrderDoesNotChangeTheDockerCommands(t *testing.T) {
	early := newStartEnv(t)
	require.NoError(t, early.start(t)) // NotifyReady, then SessionFor
	want := early.startCommands(t)

	late := newStartEnv(t)
	go func() {
		// Deliver the notification only once the container exists.
		for i := 0; i < 1000; i++ {
			// A read error just means "not yet"; the poll retries.
			if calls, _ := late.fake.Calls(); len(calls) > 2 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		late.pool.NotifyReady("att1-develop")
	}()
	_, err := late.pool.SessionFor(context.Background(), sessionKey, late.cfg)
	require.NoError(t, err)
	assert.Equal(t, want, late.startCommands(t))
}

// Repro for the TestSessionFor_TimingDoesNotChangeTheDockerCommands flake.
//
// Root cause: SessionFor starts `go p.watchExit(...)`, which outlives the call
// (it ends only in CleanupAttempt, which these tests never call). The fake
// container's state dir vanishes when its test ends, so `docker wait` returns
// and, the agent being ready, the watcher sleeps exitGrace (2s) and then runs
// `docker logs att1-develop` (plus wait/inspect) through whatever `docker` is first on PATH *at that moment*. PATH is
// process-global (t.Setenv), so a watcher leaked by an earlier test's pool
// records its calls in the fake of whichever test is running 2s later, and the
// victim's own watcher calls may not have happened yet when it reads Calls().
// The bug is in the tests (leaked pool + unsynchronised read of the call
// log), not in ContainerPool: the watcher is working as designed.
func TestSessionFor_LeakedWatcherDoesNotTouchAnotherEnvsDocker(t *testing.T) {
	// The victim env is installed first, so when the leaker subtest ends and
	// t.Setenv restores PATH, `docker` resolves to the victim's fake.
	victim := newStartEnv(t)
	require.NoError(t, victim.fake.ResetCalls())

	// The leaker's watcher runs `docker wait` against the leaker's fake, which
	// reports the container running until its state dir is removed (the
	// subtest's TempDir cleanup). When wait ends, the agent being ready, the
	// watcher sleeps exitGrace and then runs `docker logs` on the current PATH.
	t.Run("leaker", func(t *testing.T) {
		leaker := newStartEnv(t)
		require.NoError(t, leaker.start(t)) // its watchExit goroutine outlives the subtest
	})

	// Nothing was started in the victim, so it must see no docker calls at all.
	deadline := time.Now().Add(exitGrace + 3*time.Second)
	for time.Now().Before(deadline) {
		calls, err := victim.fake.Calls()
		require.NoError(t, err)
		if len(calls) > 0 {
			t.Fatalf("docker calls from another test's pool leaked into this env: %v", calls)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

const exitGrace = 2 * time.Second // mirrors docker.exitGrace (unexported)
