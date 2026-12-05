package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Shutdown bounds. Together they keep daemon exit well under the 30s after
// which `make install` sends SIGKILL.
const (
	// defaultHostRunGrace is how long shutdown waits for cancelled host runs
	// to finish (their steps killed, their end recorded) before it stops the
	// gRPC server anyway. The server keeps serving meanwhile, so a step
	// already calling back into the daemon still gets an answer.
	defaultHostRunGrace = 15 * time.Second
	// grpcStopTimeout bounds GracefulStop, which waits for every open RPC —
	// including long-lived streams such as `cloche logs -f` and container
	// agent sessions — before falling back to a hard Stop.
	grpcStopTimeout = 5 * time.Second
)

// hostRunStopper is the part of the daemon server shutdown drives.
type hostRunStopper interface {
	BeginShutdown()
	WaitHostRuns(timeout time.Duration) []string
}

// grpcStopper is the part of *grpc.Server shutdown drives.
type grpcStopper interface {
	GracefulStop()
	Stop()
}

type shutdownBounds struct {
	hostRunGrace time.Duration
	grpcStop     time.Duration
}

// shutdownBoundsFromEnv returns the default bounds. CLOCHE_SHUTDOWN_GRACE (a
// Go duration, e.g. "2s") overrides the host-run grace period; tests use it
// to keep the "step ignores cancellation" case short.
func shutdownBoundsFromEnv() shutdownBounds {
	b := shutdownBounds{hostRunGrace: defaultHostRunGrace, grpcStop: grpcStopTimeout}
	if v := os.Getenv("CLOCHE_SHUTDOWN_GRACE"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			b.hostRunGrace = d
		} else {
			fmt.Fprintf(os.Stderr, "warning: ignoring invalid CLOCHE_SHUTDOWN_GRACE %q\n", v)
		}
	}
	return b
}

// shutdownDaemon is the one shutdown path for both `cloche shutdown` and
// SIGTERM/SIGINT. It cancels all host runs and stops the orchestration loops
// (so no host step starts from here on), waits up to b.hostRunGrace for the
// runs to finish, then stops the gRPC server, hard-stopping it if a graceful
// stop takes longer than b.grpcStop. It returns within roughly
// b.hostRunGrace + b.grpcStop whatever the runs and clients do.
func shutdownDaemon(srv hostRunStopper, gs grpcStopper, b shutdownBounds) {
	start := time.Now()
	fmt.Fprintf(os.Stderr, "shutdown: cancelling host runs and stopping orchestration loops\n")
	srv.BeginShutdown()
	if left := srv.WaitHostRuns(b.hostRunGrace); len(left) > 0 {
		fmt.Fprintf(os.Stderr, "shutdown: %d host run(s) still running after %s, exiting anyway: %s\n",
			len(left), b.hostRunGrace, strings.Join(left, ", "))
	}
	if !stopGRPC(gs, b.grpcStop) {
		fmt.Fprintf(os.Stderr, "shutdown: gRPC graceful stop exceeded %s; forced stop\n", b.grpcStop)
	}
	fmt.Fprintf(os.Stderr, "shutdown: complete in %s\n", time.Since(start).Round(time.Millisecond))
}

// stopGRPC runs GracefulStop, falling back to Stop after timeout. It reports
// whether the graceful stop finished in time.
func stopGRPC(gs grpcStopper, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		gs.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		gs.Stop()
		return false
	}
}
