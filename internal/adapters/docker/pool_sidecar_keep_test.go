package docker

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/ports"
)

type tearRuntime struct {
	ports.ContainerRuntime
	torn    []string
	stopped []string
}

func (t *tearRuntime) TeardownSidecar(_ context.Context, id string) { t.torn = append(t.torn, id) }
func (t *tearRuntime) Stop(_ context.Context, id string) error {
	t.stopped = append(t.stopped, id)
	return nil
}

func TestCleanupAttemptKeepContainerTearsDownSidecar(t *testing.T) {
	rt := &tearRuntime{}
	p := NewContainerPool(rt)
	p.mu.Lock()
	p.attempts["a1"] = &poolEntry{sessions: []*ContainerSession{{ContainerID: "c1"}}}
	p.mu.Unlock()
	if err := p.CleanupAttempt(context.Background(), "a1", true, false); err != nil {
		t.Fatal(err)
	}
	if len(rt.torn) != 1 || rt.torn[0] != "c1" || len(rt.stopped) != 0 {
		t.Fatalf("torn=%v stopped=%v", rt.torn, rt.stopped)
	}
}

// egressRuntime's containers exit as soon as they start (or, with
// neverReady, run until stopped) and it records egress teardown calls.
type egressRuntime struct {
	ports.ContainerRuntime
	neverReady bool
	mu         sync.Mutex
	stopCh     chan struct{}
	torn, nets []string
	copied     bool
}

func (e *egressRuntime) Start(context.Context, ports.ContainerConfig) (string, error) {
	e.stopCh = make(chan struct{})
	return "c1", nil
}
func (e *egressRuntime) Wait(ctx context.Context, _ string) (int, error) {
	if e.neverReady {
		select {
		case <-e.stopCh:
		case <-ctx.Done():
		}
		return 137, nil
	}
	return 97, nil
}
func (e *egressRuntime) Logs(context.Context, string) (string, error) {
	return "agent exited early", nil
}
func (e *egressRuntime) Stop(context.Context, string) error {
	close(e.stopCh)
	return nil
}
func (e *egressRuntime) CopyFrom(context.Context, string, string, string) error {
	e.mu.Lock()
	e.copied = true
	e.mu.Unlock()
	return nil
}
func (e *egressRuntime) TeardownSidecar(_ context.Context, id string) {
	e.mu.Lock()
	e.torn = append(e.torn, id)
	e.mu.Unlock()
}
func (e *egressRuntime) RemoveEgressNetwork(_ context.Context, id string) {
	e.mu.Lock()
	e.nets = append(e.nets, id)
	e.mu.Unlock()
}

// A container with an allowlist that exits before AgentReady loses its sidecar and
// network in SessionFor itself: its pool entry is dropped, so no later
// CleanupAttempt would find it. Nothing is copied out of it.
func TestSessionForEarlyExitReleasesEgress(t *testing.T) {
	rt := &egressRuntime{}
	p := NewContainerPool(rt)
	cfg := ports.ContainerConfig{Egress: egressConfig([]string{"api.anthropic.com"}), HostProjectDir: t.TempDir()}
	_, err := p.SessionFor(context.Background(), "a1:allowlist", cfg)
	if err == nil || !strings.Contains(err.Error(), "agent exited early") {
		t.Fatalf("err = %v, want early-exit error with logs", err)
	}
	if fmt.Sprint(rt.torn) != "[c1]" || fmt.Sprint(rt.nets) != "[c1]" {
		t.Fatalf("torn=%v nets=%v", rt.torn, rt.nets)
	}
	if rt.copied {
		t.Fatal("writable paths copied out of a container whose agent never ran")
	}
}

func TestSessionForReadyTimeoutReleasesEgress(t *testing.T) {
	rt := &egressRuntime{neverReady: true}
	p := NewContainerPool(rt)
	p.SetAgentReadyTimeout(50 * time.Millisecond)
	cfg := ports.ContainerConfig{Egress: egressConfig([]string{"api.anthropic.com"})}
	if _, err := p.SessionFor(context.Background(), "a1:allowlist", cfg); err == nil {
		t.Fatal("want ready-timeout error")
	}
	if fmt.Sprint(rt.torn) != "[c1]" || fmt.Sprint(rt.nets) != "[c1]" {
		t.Fatalf("torn=%v nets=%v", rt.torn, rt.nets)
	}
}

// A container without an allowlist has no egress to release.
func TestSessionForEarlyExitWithoutAllowlistLeavesEgressAlone(t *testing.T) {
	rt := &egressRuntime{}
	p := NewContainerPool(rt)
	if _, err := p.SessionFor(context.Background(), "a1:dev", ports.ContainerConfig{}); err == nil {
		t.Fatal("want early-exit error")
	}
	if len(rt.torn)+len(rt.nets) != 0 {
		t.Fatalf("torn=%v nets=%v", rt.torn, rt.nets)
	}
}

// Every CleanupAttempt of a session with an allowlist — kept on failure or removed on
// success — removes the egress network as well as the sidecar.
func TestCleanupAttemptReleasesEgressNetwork(t *testing.T) {
	for _, succeeded := range []bool{false, true} {
		rt := &cleanupEgressRuntime{}
		p := NewContainerPool(rt)
		p.mu.Lock()
		p.attempts["a1"] = &poolEntry{sessions: []*ContainerSession{{ContainerID: "c1", egressCfg: &ports.EgressConfig{}}}}
		p.mu.Unlock()
		if err := p.CleanupAttempt(context.Background(), "a1", false, succeeded); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(rt.torn) != "[c1]" || fmt.Sprint(rt.nets) != "[c1]" {
			t.Fatalf("succeeded=%v: torn=%v nets=%v", succeeded, rt.torn, rt.nets)
		}
	}
}

type cleanupEgressRuntime struct {
	tearRuntime
	nets []string
}

func (c *cleanupEgressRuntime) RemoveEgressNetwork(_ context.Context, id string) {
	c.nets = append(c.nets, id)
}
func (c *cleanupEgressRuntime) Remove(context.Context, string) error { return nil }
