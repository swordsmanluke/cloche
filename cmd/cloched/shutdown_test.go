package main

import (
	"sync"
	"testing"
	"time"
)

// fakeShutdownServer records the order of shutdown calls. Its WaitHostRuns
// behaves like a run whose step ignores cancellation: it uses the full
// timeout and reports the run as still active.
type fakeShutdownServer struct {
	mu    sync.Mutex
	calls []string
	stuck []string
}

func (f *fakeShutdownServer) record(c string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

func (f *fakeShutdownServer) BeginShutdown() { f.record("begin") }
func (f *fakeShutdownServer) WaitHostRuns(timeout time.Duration) []string {
	f.record("wait")
	if len(f.stuck) > 0 {
		time.Sleep(timeout)
	}
	return f.stuck
}

// fakeGRPC's GracefulStop blocks until Stop when hang is set, like a
// grpc.Server with an open stream.
type fakeGRPC struct {
	srv     *fakeShutdownServer
	hang    bool
	stopped chan struct{}
	once    sync.Once
}

func (g *fakeGRPC) GracefulStop() {
	g.srv.record("graceful")
	if g.hang {
		<-g.stopped
	}
}

func (g *fakeGRPC) Stop() {
	g.srv.record("stop")
	g.once.Do(func() { close(g.stopped) })
}

func TestShutdownDaemon_StuckRunAndStreamStillReturnWithinBound(t *testing.T) {
	srv := &fakeShutdownServer{stuck: []string{"a1-w7t7"}}
	gs := &fakeGRPC{srv: srv, hang: true, stopped: make(chan struct{})}
	b := shutdownBounds{hostRunGrace: 100 * time.Millisecond, grpcStop: 100 * time.Millisecond}

	start := time.Now()
	shutdownDaemon(srv, gs, b)
	elapsed := time.Since(start)

	if bound := b.hostRunGrace + b.grpcStop + 300*time.Millisecond; elapsed > bound {
		t.Fatalf("shutdownDaemon took %s, want under %s", elapsed, bound)
	}
	want := []string{"begin", "wait", "graceful", "stop"}
	if got := srv.calls; !equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestShutdownDaemon_CleanStopSkipsHardStop(t *testing.T) {
	srv := &fakeShutdownServer{}
	gs := &fakeGRPC{srv: srv, stopped: make(chan struct{})}

	shutdownDaemon(srv, gs, shutdownBounds{hostRunGrace: time.Second, grpcStop: time.Second})

	want := []string{"begin", "wait", "graceful"}
	if got := srv.calls; !equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestShutdownBoundsFromEnv(t *testing.T) {
	t.Setenv("CLOCHE_SHUTDOWN_GRACE", "")
	if b := shutdownBoundsFromEnv(); b.hostRunGrace != defaultHostRunGrace || b.grpcStop != grpcStopTimeout {
		t.Fatalf("defaults = %+v", b)
	}
	if defaultHostRunGrace+grpcStopTimeout >= 30*time.Second {
		t.Fatalf("default bound %s is not under make install's 30s SIGKILL", defaultHostRunGrace+grpcStopTimeout)
	}
	t.Setenv("CLOCHE_SHUTDOWN_GRACE", "2s")
	if b := shutdownBoundsFromEnv(); b.hostRunGrace != 2*time.Second {
		t.Fatalf("override: hostRunGrace = %s, want 2s", b.hostRunGrace)
	}
	t.Setenv("CLOCHE_SHUTDOWN_GRACE", "soon")
	if b := shutdownBoundsFromEnv(); b.hostRunGrace != defaultHostRunGrace {
		t.Fatalf("invalid value: hostRunGrace = %s, want default", b.hostRunGrace)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
