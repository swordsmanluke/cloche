package docker_test

import (
	"context"
	"os"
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
	require.NoError(t, fake.AddImage("cloche-agent:latest", nil))

	pool := docker.NewContainerPool(&docker.Runtime{})
	pool.SetClock(tickClock(10 * time.Millisecond))
	rec := &memRecorder{}
	pool.SetStartTimingsRecorder(rec)
	return &startEnv{pool: pool, fake: fake, rec: rec, cfg: ports.ContainerConfig{
		Image:        "cloche-agent:latest",
		ImageSpec:    &ports.ImageSpec{Tag: "cloche-agent:latest"},
		WorkflowName: "develop",
		ProjectDir:   proj,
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
	_, err := e.pool.SessionFor(context.Background(), "att1:develop:img", e.cfg)
	return err
}

func TestSessionFor_RecordsNormalStartPhasesInOrder(t *testing.T) {
	e := newStartEnv(t)
	require.NoError(t, e.start(t))

	got := e.rec.runs["run1"]
	require.Len(t, got, 1)
	assert.False(t, got[0].Locked)
	assert.Equal(t, []domain.StartPhase{
		domain.PhaseFreshness, domain.PhaseCreate, domain.PhaseCopy, domain.PhaseOverrides,
		domain.PhaseStart, domain.PhaseRunning, domain.PhaseAgentReady,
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
		domain.PhaseEgress, domain.PhaseCreate, domain.PhaseCopy, domain.PhaseOverrides,
		domain.PhaseStart, domain.PhaseRunning, domain.PhaseAgentReady,
	}, phaseNames(got[0]))
}

func TestSessionFor_FailedCopyRecordsPhasesReached(t *testing.T) {
	e := newStartEnv(t)
	require.NoError(t, e.fake.FailCopy("att1-develop"))

	err := e.start(t)
	require.Error(t, err)

	got := e.rec.runs["run1"]
	require.Len(t, got, 1)
	assert.Equal(t, []domain.StartPhase{domain.PhaseFreshness, domain.PhaseCreate, domain.PhaseCopy}, phaseNames(got[0]))
}

func TestSessionFor_ContinuesAnExecutorsSnapshotPhase(t *testing.T) {
	e := newStartEnv(t)
	timer := domain.NewStartTimer(tickClock(10 * time.Millisecond))
	timer.Begin(domain.PhaseSnapshot)
	e.pool.NotifyReady("att1-develop")
	_, err := e.pool.SessionFor(domain.WithStartTimer(context.Background(), timer), "att1:develop:img", e.cfg)
	require.NoError(t, err)

	got := e.rec.runs["run1"]
	require.Len(t, got, 1)
	assert.Equal(t, domain.PhaseSnapshot, got[0].Phases[0].Phase)
	assert.Equal(t, domain.PhaseFreshness, got[0].Phases[1].Phase)
}

func TestSessionFor_TimingDoesNotChangeTheDockerCommands(t *testing.T) {
	withRec := newStartEnv(t)
	require.NoError(t, withRec.start(t))
	callsWith, err := withRec.fake.Calls()
	require.NoError(t, err)

	without := newStartEnv(t)
	without.pool.SetStartTimingsRecorder(nil)
	require.NoError(t, without.start(t))
	callsWithout, err := without.fake.Calls()
	require.NoError(t, err)

	// Temp dirs differ per env; mask them and compare the full command lines.
	tmp := regexp.MustCompile(`/tmp/[^ /]+(/[^ /]+)?`)
	norm := func(calls [][]string) []string {
		var out []string
		for _, c := range calls {
			out = append(out, tmp.ReplaceAllString(strings.Join(c, " "), "TMP"))
		}
		return out
	}
	assert.Equal(t, norm(callsWithout), norm(callsWith))
}
