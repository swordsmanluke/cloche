package grpc

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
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

func (r *fakeAgentRuntime) CopyFrom(_ context.Context, id, src, dst string) error {
	return os.WriteFile(dst, []byte("copied from "+id+"\n"), 0o644)
}

func (r *fakeAgentRuntime) Logs(context.Context, string) (string, error) { return "", nil }
func (r *fakeAgentRuntime) Remove(context.Context, string) error         { return nil }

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
