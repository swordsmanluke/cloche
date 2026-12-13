package grpc

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func TestClaimLane_OverlappingCallsGetDistinctLanes_SequentialReuseLaneZero(t *testing.T) {
	d := &DaemonExecutor{}
	a, relA := d.claimLane("dream")
	b, relB := d.claimLane("dream")
	other, relO := d.claimLane("other")
	assert.Equal(t, 0, a)
	assert.Equal(t, 1, b)
	assert.Equal(t, 0, other, "lanes are per workflow")
	relA()
	relB()
	relO()
	c, relC := d.claimLane("dream")
	defer relC()
	assert.Equal(t, 0, c, "a call after the others finished reuses the first container")
}

func TestTrackPoolKey_Concurrent(t *testing.T) {
	d := &DaemonExecutor{}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.trackPoolKey(fmt.Sprintf("att:box%d:img", i))
			d.containerPoolKeys("box1")
		}()
	}
	wg.Wait()
	assert.Len(t, d.trackedPoolKeys(), 50)
}

// barrierRuntime is a fake agent that holds every step until n have arrived, so
// the calls overlap, and records the containers started and removed.
type barrierRuntime struct {
	*fakeAgentRuntime
	n       int
	arrived chan struct{}

	mu      sync.Mutex
	started map[string]bool
	removed map[string]bool
}

func (r *barrierRuntime) Start(context.Context, ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	id := fmt.Sprintf("barrier-%d", len(r.started)+1)
	r.started[id] = true
	r.mu.Unlock()
	r.fakeAgentRuntime.mu.Lock()
	r.stops[id] = make(chan struct{})
	r.fakeAgentRuntime.mu.Unlock()
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		r.arrived <- struct{}{}
		go func() {
			for len(r.arrived) < r.n { // wait for all steps to be in flight
				time.Sleep(5 * time.Millisecond)
			}
			r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: "success"})
		}()
		return nil
	})
	return id, nil
}

func (r *barrierRuntime) Remove(_ context.Context, id string) error {
	r.mu.Lock()
	r.removed[id] = true
	r.mu.Unlock()
	return nil
}

// One host run fanning out to several steps that call the same container
// workflow at once: no panic, every call succeeds in its own container with its
// own child run id, and closing the run cleans every container up.
func TestDaemonExecutor_ParallelCallsOfOneContainerWorkflow(t *testing.T) {
	const calls = 6
	rt := &barrierRuntime{fakeAgentRuntime: newFakeAgentRuntime(), n: calls, arrived: make(chan struct{}, calls),
		started: map[string]bool{}, removed: map[string]bool{}}
	rt.pool = docker.NewContainerPool(rt)

	var mu sync.Mutex
	extracted := map[string]string{} // child run id -> container
	dream := &domain.Workflow{
		Name: "dream", Location: domain.LocationContainer, EntryStep: "work",
		Steps:  map[string]*domain.Step{"work": {Name: "work", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}}},
		Wiring: []domain.Wire{{From: "work", Result: "success", To: domain.StepDone}},
	}
	dir := t.TempDir()
	initGitRepo(t, dir)
	gitCmd(t, dir, "branch", "-M", "main")
	de := NewDaemonExecutor(DaemonExecutorConfig{
		Pool: rt.pool, ProjectDir: dir, TaskID: "task1", AttemptID: "att1",
		AllWFs:        map[string]*domain.Workflow{"dream": dream},
		ContainerSeed: RepoSeed{SHA: gitHEAD(dir), Branch: "main"},
		ExtractResults: func(_ context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			mu.Lock()
			extracted[opts.RunID] = opts.ContainerID
			mu.Unlock()
			return docker.ExtractResult{}, nil
		},
	})

	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	results := make([]domain.StepResult, calls)
	errs := make([]error, calls)
	var wg sync.WaitGroup
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			step := &domain.Step{
				Name: fmt.Sprintf("scan-%d", i+1), Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
				Config: map[string]string{"workflow_name": "dream"},
			}
			results[i], errs[i] = de.Execute(engine.WithWorkflow(context.Background(), host), step)
		}()
	}
	wg.Wait()

	for i := range results {
		require.NoError(t, errs[i])
		assert.Equal(t, "success", results[i].Result, "step scan-%d", i+1)
	}
	rt.mu.Lock()
	assert.Len(t, rt.started, calls, "each call has its own container")
	rt.mu.Unlock()
	mu.Lock()
	assert.Len(t, extracted, calls, "each call has a distinct child run id")
	containers := map[string]bool{}
	for _, c := range extracted {
		containers[c] = true
	}
	assert.Len(t, containers, calls)
	mu.Unlock()

	de.Close(true)
	rt.mu.Lock()
	assert.Len(t, rt.removed, calls, "every pool key was tracked, so Close removes every container")
	rt.mu.Unlock()
}
