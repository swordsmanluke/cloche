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
	mu        sync.Mutex
	exists    map[string]bool // the containers that exist
	removed   []string
	inspected map[string]int // Inspect calls by container id
	running   map[string]bool

	// Failures by container id. Set them before serving.
	InspectErr map[string]error
	RemoveErr  map[string]error

	// OnRemove, when set, is called at the start of every Remove, before it
	// acts: a test cancels the request here. Set it before serving.
	OnRemove func(id string)
}

// NewDocker is a runtime with no containers.
func NewDocker() *Docker {
	return &Docker{inspected: map[string]int{}, exists: map[string]bool{}, running: map[string]bool{}, InspectErr: map[string]error{}, RemoveErr: map[string]error{}}
}

// Add creates a stopped container.
func (d *Docker) Add(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.exists[id] = true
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
	return d.exists[id]
}

// Removed is the ids Remove has removed, sorted.
func (d *Docker) Removed() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := slices.Clone(d.removed)
	slices.Sort(ids)
	return ids
}

// Inspected is how many times Inspect has been called for the container.
func (d *Docker) Inspected(id string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.inspected[id]
}

func (d *Docker) lookup(id string, failure error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if failure != nil {
		return failure
	}
	if !d.exists[id] {
		return fmt.Errorf("container %s: %w", id, ports.ErrContainerNotFound)
	}
	return nil
}

func (d *Docker) Inspect(_ context.Context, id string) (*ports.ContainerStatus, error) {
	d.mu.Lock()
	d.inspected[id]++
	d.mu.Unlock()
	if err := d.lookup(id, d.InspectErr[id]); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return &ports.ContainerStatus{Running: d.running[id]}, nil
}

func (d *Docker) Logs(context.Context, string) (string, error) { return "", nil }

func (d *Docker) Stop(context.Context, string) error { return nil }

func (d *Docker) Remove(_ context.Context, id string) error {
	if d.OnRemove != nil {
		d.OnRemove(id)
	}
	if err := d.lookup(id, d.RemoveErr[id]); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.exists, id)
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
	Days                          int             // since the run ended
}

// Samples is the design's 14 retained containers.
func Samples() []Sample {
	const (
		failed = domain.RunStateFailed
		cancel = domain.RunStateCancelled
		kept   = domain.RunStateSucceeded
	)
	return []Sample{
		{"cl-usjb-a3", "cloche", "cloche-usjb", "usjb-develop", failed, 1},
		{"cl-usjb-a2", "cloche", "cloche-usjb", "usjb2-develop", failed, 1},
		{"cl-hecd-a1", "cloche", "user-hecd", "hecd-main", cancel, 3},
		{"weave-pd2-a2", "weave", "weaver-pd2", "pd2-develop", failed, 18},
		{"cl-usjb-a1", "cloche", "cloche-usjb", "usjb1-develop", failed, 2},
		{"cl-m4kq-a1", "cloche", "cloche-m4kq", "m4kq-develop", kept, 4},
		{"weave-r7a-a1", "weave", "weaver-r7a", "r7a-develop", cancel, 5},
		{"cl-9fzt-a2", "cloche", "cloche-9fzt", "9fzt-vertical", failed, 6},
		{"cl-9fzt-a1", "cloche", "cloche-9fzt", "9fzt1-vertical", failed, 6},
		{"weave-k2m-a1", "weave", "weaver-k2m", "k2m-develop", failed, 9},
		{"cl-b8wd-a1", "cloche", "cloche-b8wd", "b8wd-document", kept, 11},
		{"cl-x3pn-a1", "cloche", "cloche-x3pn", "x3pn-develop", cancel, 12},
		{"weave-t5c-a1", "weave", "weaver-t5c", "t5c-develop", failed, 15},
		{"cl-q6hs-a1", "cloche", "cloche-q6hs", "q6hs-develop", failed, 21},
	}
}

// SeedSamples records s as kept containers of projects under /work.
func SeedSamples(ctx context.Context, store ports.RunStore, d *Docker, s []Sample) error {
	for _, c := range s {
		d.Add(c.Container)
		if err := SeedRun(ctx, store, Run{ID: c.Run, ProjectDir: "/work/" + c.Project, TaskID: c.Task, Container: c.Container,
			State: c.State, Kept: true, Ended: time.Now().Add(-time.Duration(c.Days) * 24 * time.Hour)}); err != nil {
			return err
		}
	}
	return nil
}
