package web

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// gatedSource answers each scan with the list current when it started, once
// that scan's gate (if any) is released.
type gatedSource struct {
	mu    sync.Mutex
	list  []RetainedContainer
	gates []chan struct{}
}

func (g *gatedSource) RetainedContainers(ctx context.Context) ([]RetainedContainer, error) {
	g.mu.Lock()
	snap := append([]RetainedContainer(nil), g.list...)
	var gate chan struct{}
	if len(g.gates) > 0 {
		gate, g.gates = g.gates[0], g.gates[1:]
	}
	g.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return snap, nil
}
func (g *gatedSource) DeleteRetainedContainer(context.Context, string) (DeleteOutcome, error) {
	return DeleteOutcome{}, nil
}
func (g *gatedSource) DeleteProjectContainers(context.Context, string) (DeleteOutcome, error) {
	return DeleteOutcome{}, nil
}

func TestRetainedScannerStaleScanDoesNotOverwriteNewer(t *testing.T) {
	src := &gatedSource{list: []RetainedContainer{{ContainerID: "a"}, {ContainerID: "b"}}}
	s := startRetainedScanner(src, time.Hour, time.Minute)
	defer s.Stop()
	<-s.first

	gate := make(chan struct{})
	src.mu.Lock()
	src.gates = []chan struct{}{gate}
	src.mu.Unlock()
	done := make(chan struct{})
	go func() { s.Refresh(context.Background()); close(done) }()
	for { // wait for the slow scan to have taken its snapshot
		src.mu.Lock()
		n := len(src.gates)
		src.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	src.mu.Lock()
	src.list = src.list[1:] // "a" deleted
	src.mu.Unlock()
	s.Refresh(context.Background())
	close(gate)
	<-done

	if got := s.Latest().list; len(got) != 1 || got[0].ContainerID != "b" {
		t.Fatalf("latest = %v, want only b", got)
	}
}

func TestRetainedScannerStopWaitsForScans(t *testing.T) {
	src := &gatedSource{gates: []chan struct{}{make(chan struct{})}}
	s := startRetainedScanner(src, time.Hour, time.Minute)
	time.Sleep(20 * time.Millisecond) // the first scan is blocked on its gate
	done := make(chan struct{})
	go func() { s.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not end the scan in progress")
	}
}

func TestRetainedScannerHangingScanIsGivenUpOnAndKeepsTheLastGoodList(t *testing.T) {
	src := &gatedSource{list: []RetainedContainer{{ContainerID: "a"}, {ContainerID: "b"}}}
	s := startRetainedScanner(src, time.Hour, 50*time.Millisecond)
	defer s.Stop()
	<-s.first

	src.mu.Lock()
	src.gates = []chan struct{}{make(chan struct{})} // never released
	src.mu.Unlock()
	s.Refresh(context.Background())

	latest := s.Latest()
	if !errors.Is(latest.err, errRetainedScanTimeout) {
		t.Fatalf("scan error = %v, want the timeout", latest.err)
	}
	if len(latest.list) != 2 {
		t.Fatalf("list after the failed scan = %v, want the last good one (a, b)", latest.list)
	}
}

func TestRetainedScanInterval_IsOneHour(t *testing.T) {
	if retainedScanInterval != time.Hour {
		t.Fatalf("retainedScanInterval = %v, want 1h", retainedScanInterval)
	}
}
