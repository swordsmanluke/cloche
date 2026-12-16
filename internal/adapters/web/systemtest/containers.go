package systemtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Docker stands in for the container runtime behind the System page's retained
// containers: pass it to web.WithContainerManager.
type Docker struct {
	mu      sync.Mutex
	sizes   map[string]int64 // the containers that exist
	removed []string
	running map[string]bool

	sizeCalls   map[string]int // ContainerSize calls by id
	inFlight    int
	maxInFlight int

	// Failures by container id. Set them before serving.
	InspectErr map[string]error
	SizeErr    map[string]error
	// SizeDelay makes each ContainerSize call take this long, so overlapping
	// calls can be seen. Set it before serving.
	SizeDelay time.Duration
	// SizeDelayFor overrides SizeDelay for one container.
	SizeDelayFor map[string]time.Duration
	RemoveErr    map[string]error
}

// NewDocker is a runtime with no containers.
func NewDocker() *Docker {
	return &Docker{sizes: map[string]int64{}, running: map[string]bool{}, sizeCalls: map[string]int{}, InspectErr: map[string]error{}, SizeErr: map[string]error{}, RemoveErr: map[string]error{}}
}

// Add creates a stopped container with a writable layer of size bytes.
func (d *Docker) Add(id string, size int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sizes[id] = size
}

// SetRunning makes the container a running one (Add it first).
func (d *Docker) SetRunning(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.running[id] = true
}

// Exists reports whether the container is still there.
func (d *Docker) Exists(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.sizes[id]
	return ok
}

// Removed is the ids Remove has removed, sorted.
func (d *Docker) Removed() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := slices.Clone(d.removed)
	slices.Sort(ids)
	return ids
}

// SizeCalls is how many times ContainerSize was called for the container.
func (d *Docker) SizeCalls(id string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sizeCalls[id]
}

// TotalSizeCalls is the ContainerSize calls for all containers.
func (d *Docker) TotalSizeCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, c := range d.sizeCalls {
		n += c
	}
	return n
}

// MaxSizeCallsInFlight is the most ContainerSize calls that ran at once.
func (d *Docker) MaxSizeCallsInFlight() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.maxInFlight
}

func (d *Docker) lookup(id string, failure error) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if failure != nil {
		return 0, failure
	}
	size, ok := d.sizes[id]
	if !ok {
		return 0, fmt.Errorf("container %s: %w", id, ports.ErrContainerNotFound)
	}
	return size, nil
}

func (d *Docker) ContainerSize(ctx context.Context, id string) (int64, error) {
	d.mu.Lock()
	d.sizeCalls[id]++
	d.inFlight++
	d.maxInFlight = max(d.maxInFlight, d.inFlight)
	delay := d.SizeDelay
	if v, ok := d.SizeDelayFor[id]; ok {
		delay = v
	}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.inFlight--
		d.mu.Unlock()
	}()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return d.lookup(id, d.SizeErr[id])
}

func (d *Docker) Inspect(_ context.Context, id string) (*ports.ContainerStatus, error) {
	if _, err := d.lookup(id, d.InspectErr[id]); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return &ports.ContainerStatus{Running: d.running[id]}, nil
}

func (d *Docker) Logs(context.Context, string) (string, error) { return "", nil }

func (d *Docker) Stop(context.Context, string) error { return nil }

func (d *Docker) Remove(_ context.Context, id string) error {
	if _, err := d.lookup(id, d.RemoveErr[id]); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sizes, id)
	d.removed = append(d.removed, id)
	return nil
}

// Run is a finished (or parked) run and its container.
type Run struct {
	ID, ProjectDir, TaskID, Container string
	State                             domain.RunState
	Kept                              bool // Run.ContainerKept
	Ended                             time.Time
}

// SeedRun records r in the run store.
func SeedRun(ctx context.Context, store ports.RunStore, r Run) error {
	if r.ID == "" || r.Container == "" {
		return errors.New("a seeded run needs an id and a container")
	}
	run := domain.NewRun(r.ID, "develop")
	run.ProjectDir, run.TaskID, run.ContainerID = r.ProjectDir, r.TaskID, r.Container
	run.State, run.ContainerKept = r.State, r.Kept
	run.StartedAt, run.CompletedAt = r.Ended.Add(-time.Minute), r.Ended
	return store.CreateRun(ctx, run)
}

// Sample is one container of the design's sample data.
type Sample struct {
	Container, Project, Task, Run string
	State                         domain.RunState // succeeded means --keep-container
	SizeBytes                     int64
	Days                          int // since the run ended
}

// Samples is the design's 14 retained containers, 38 GB.
func Samples() []Sample {
	const (
		mb     = 1 << 20
		failed = domain.RunStateFailed
		cancel = domain.RunStateCancelled
		kept   = domain.RunStateSucceeded
	)
	return []Sample{
		{"cl-usjb-a3", "cloche", "cloche-usjb", "usjb-develop", failed, 6656 * mb, 1},
		{"cl-usjb-a2", "cloche", "cloche-usjb", "usjb2-develop", failed, 5632 * mb, 1},
		{"cl-hecd-a1", "cloche", "user-hecd", "hecd-main", cancel, 4608 * mb, 3},
		{"weave-pd2-a2", "weave", "weaver-pd2", "pd2-develop", failed, 4096 * mb, 18},
		{"cl-usjb-a1", "cloche", "cloche-usjb", "usjb1-develop", failed, 3584 * mb, 2},
		{"cl-m4kq-a1", "cloche", "cloche-m4kq", "m4kq-develop", kept, 3072 * mb, 4},
		{"weave-r7a-a1", "weave", "weaver-r7a", "r7a-develop", cancel, 2560 * mb, 5},
		{"cl-9fzt-a2", "cloche", "cloche-9fzt", "9fzt-vertical", failed, 2048 * mb, 6},
		{"cl-9fzt-a1", "cloche", "cloche-9fzt", "9fzt1-vertical", failed, 1792 * mb, 6},
		{"weave-k2m-a1", "weave", "weaver-k2m", "k2m-develop", failed, 1536 * mb, 9},
		{"cl-b8wd-a1", "cloche", "cloche-b8wd", "b8wd-document", kept, 1280 * mb, 11},
		{"cl-x3pn-a1", "cloche", "cloche-x3pn", "x3pn-develop", cancel, 1024 * mb, 12},
		{"weave-t5c-a1", "weave", "weaver-t5c", "t5c-develop", failed, 640 * mb, 15},
		{"cl-q6hs-a1", "cloche", "cloche-q6hs", "q6hs-develop", failed, 384 * mb, 21},
	}
}

// SeedSamples records s as kept containers of projects under /work.
func SeedSamples(ctx context.Context, store ports.RunStore, d *Docker, s []Sample) error {
	for _, c := range s {
		d.Add(c.Container, c.SizeBytes)
		if err := SeedRun(ctx, store, Run{ID: c.Run, ProjectDir: "/work/" + c.Project, TaskID: c.Task, Container: c.Container,
			State: c.State, Kept: true, Ended: time.Now().Add(-time.Duration(c.Days) * 24 * time.Hour)}); err != nil {
			return err
		}
	}
	return nil
}
