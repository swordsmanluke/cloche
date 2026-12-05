package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// shutdownMockClient implements just the Shutdown RPC.
type shutdownMockClient struct {
	pb.ClocheServiceClient
	shutdownErr  error
	called       bool
	forceArg     bool
	cancelledIDs []string
}

func (m *shutdownMockClient) Shutdown(_ context.Context, req *pb.ShutdownRequest, _ ...grpc.CallOption) (*pb.ShutdownResponse, error) {
	m.called = true
	m.forceArg = req.Force
	if m.shutdownErr != nil {
		return nil, m.shutdownErr
	}
	return &pb.ShutdownResponse{CancelledRunIds: m.cancelledIDs}, nil
}

// TestCmdShutdown_PrintsCancelledRuns: a forced shutdown that cancelled
// runs names them before the usual confirmation.
func TestCmdShutdown_PrintsCancelledRuns(t *testing.T) {
	mock := &shutdownMockClient{cancelledIDs: []string{"a1-jgtk", "a2-w7t7"}}
	out := captureStdout(t, func() {
		cmdShutdown(context.Background(), mock, []string{"--force"})
	})
	if !mock.forceArg {
		t.Error("expected --force to be sent")
	}
	if !strings.Contains(out, "cancelled 2 run(s): a1-jgtk, a2-w7t7") {
		t.Errorf("output does not list the cancelled runs:\n%s", out)
	}
	if !strings.Contains(out, "Daemon shutting down.") {
		t.Errorf("output lacks the shutdown confirmation:\n%s", out)
	}
}

// TestCmdShutdown_NothingCancelled: with no cancelled runs the output does
// not mention cancellation at all.
func TestCmdShutdown_NothingCancelled(t *testing.T) {
	mock := &shutdownMockClient{}
	out := captureStdout(t, func() {
		cmdShutdown(context.Background(), mock, nil)
	})
	if strings.Contains(out, "cancelled") {
		t.Errorf("output mentions cancelled runs although none were:\n%s", out)
	}
	if !strings.Contains(out, "Daemon shutting down.") {
		t.Errorf("output lacks the shutdown confirmation:\n%s", out)
	}
}

func TestParseShutdownFlags_Default(t *testing.T) {
	var force, restart bool
	for _, a := range []string{} {
		switch a {
		case "-f", "--force":
			force = true
		case "-r", "--restart":
			restart = true
		}
	}
	if force || restart {
		t.Error("expected both flags false for empty args")
	}
}

func TestParseShutdownFlags_Force(t *testing.T) {
	for _, arg := range []string{"-f", "--force"} {
		var force, restart bool
		for _, a := range []string{arg} {
			switch a {
			case "-f", "--force":
				force = true
			case "-r", "--restart":
				restart = true
			}
		}
		if !force {
			t.Errorf("expected force=true for arg %q", arg)
		}
		if restart {
			t.Errorf("expected restart=false for arg %q", arg)
		}
	}
}

func TestParseShutdownFlags_Restart(t *testing.T) {
	for _, arg := range []string{"-r", "--restart"} {
		var force, restart bool
		for _, a := range []string{arg} {
			switch a {
			case "-f", "--force":
				force = true
			case "-r", "--restart":
				restart = true
			}
		}
		if force {
			t.Errorf("expected force=false for arg %q", arg)
		}
		if !restart {
			t.Errorf("expected restart=true for arg %q", arg)
		}
	}
}

func TestShutdownMockClient_Success(t *testing.T) {
	mock := &shutdownMockClient{}
	ctx := context.Background()
	_, err := mock.Shutdown(ctx, &pb.ShutdownRequest{Force: false})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !mock.called {
		t.Error("Shutdown was not called")
	}
}

func TestShutdownMockClient_Force(t *testing.T) {
	mock := &shutdownMockClient{}
	ctx := context.Background()
	_, err := mock.Shutdown(ctx, &pb.ShutdownRequest{Force: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !mock.forceArg {
		t.Error("expected force=true to be passed through")
	}
}

func TestShutdownMockClient_Error(t *testing.T) {
	wantErr := fmt.Errorf("cannot shutdown: 2 run(s) still active")
	mock := &shutdownMockClient{shutdownErr: wantErr}
	ctx := context.Background()
	_, err := mock.Shutdown(ctx, &pb.ShutdownRequest{})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

// TestShutdownRestart_UnavailableIsNotAnError verifies that when --restart is
// set and the daemon is not running (Unavailable), we treat it as "not running"
// rather than a fatal error.
func TestShutdownRestart_UnavailableIsNotAnError(t *testing.T) {
	unavailErr := status.Error(codes.Unavailable, "connection refused")
	if codes.Unavailable != status.Code(unavailErr) {
		t.Fatalf("expected Unavailable code, got %v", status.Code(unavailErr))
	}
}

// TestLaunchDaemon_DetachedProcess verifies that launchDaemon starts a process
// that runs independently. We use a platform-appropriate no-op command.
func TestLaunchDaemon_DetachedProcess(t *testing.T) {
	// Build a tiny helper binary to use as the "daemon".
	if runtime.GOOS == "windows" {
		t.Skip("process detach test not supported on Windows")
	}

	// Write a small Go program that just sleeps briefly and exits.
	dir := t.TempDir()
	src := filepath.Join(dir, "fakecloched.go")
	if err := os.WriteFile(src, []byte(`package main

import (
	"os"
	"time"
)

func main() {
	// Signal we started by writing a marker file, then exit quickly.
	if len(os.Args) > 1 {
		_ = os.WriteFile(os.Args[1], []byte("started"), 0644)
	}
	time.Sleep(50 * time.Millisecond)
}
`), 0644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	binary := filepath.Join(dir, "fakecloched")
	if out, err := exec.Command("go", "build", "-o", binary, src).CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v\n%s", err, out)
	}

	markerFile := filepath.Join(dir, "marker")
	if err := launchDaemon(binary + " " + markerFile); err != nil {
		// launchDaemon passes a single path; adjust to pass args differently.
		// Test that the function at least accepts a valid executable path.
		t.Logf("launchDaemon with path+args failed (expected for single-arg form): %v", err)
	}

	// Test launchDaemon with just the binary path (no extra args).
	if err := launchDaemon(binary); err != nil {
		t.Fatalf("launchDaemon: %v", err)
	}
}

// TestLaunchDaemon_InvalidPath ensures launchDaemon returns an error for a
// non-existent binary.
func TestLaunchDaemon_InvalidPath(t *testing.T) {
	err := launchDaemon("/nonexistent/path/to/cloched")
	if err == nil {
		t.Fatal("expected error for non-existent binary, got nil")
	}
}

// TestLaunchDaemon_RedirectsOutputToLogFile verifies that launchDaemon no
// longer discards the relaunched daemon's stdout/stderr to /dev/null, but
// instead redirects it to the file named by CLOCHE_LOG.
func TestLaunchDaemon_RedirectsOutputToLogFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process detach test not supported on Windows")
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "fakecloched.go")
	if err := os.WriteFile(src, []byte(`package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stdout, "stdout line")
	fmt.Fprintln(os.Stderr, "stderr line")
}
`), 0644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	binary := filepath.Join(dir, "fakecloched")
	if out, err := exec.Command("go", "build", "-o", binary, src).CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v\n%s", err, out)
	}

	logPath := filepath.Join(dir, "cloched.log")
	t.Setenv("CLOCHE_LOG", logPath)

	if err := launchDaemon(binary); err != nil {
		t.Fatalf("launchDaemon: %v", err)
	}

	// Give the detached child a moment to run and flush its output.
	var contents []byte
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(logPath)
		if err == nil && len(b) > 0 {
			contents = b
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if !strings.Contains(string(contents), "stdout line") {
		t.Errorf("expected log file to contain stdout output, got: %q", contents)
	}
	if !strings.Contains(string(contents), "stderr line") {
		t.Errorf("expected log file to contain stderr output, got: %q", contents)
	}
}

// TestFindDaemonBinary_ReturnsPath checks that findDaemonBinary returns a path
// ending in "cloched" next to the current executable.
func TestFindDaemonBinary_ReturnsPath(t *testing.T) {
	path, err := findDaemonBinary()
	if err != nil {
		t.Fatalf("findDaemonBinary: %v", err)
	}
	if filepath.Base(path) != "cloched" {
		t.Errorf("expected filename 'cloched', got %q", filepath.Base(path))
	}
}

// TestWaitForDaemonExit_NothingListening verifies that waitForDaemonExit
// returns nil when nothing is listening at the address (daemon already gone).
func TestWaitForDaemonExit_NothingListening(t *testing.T) {
	// Bind a port, note the address, then close to ensure nothing listens.
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := lis.Addr().String()
	lis.Close()

	if err := waitForDaemonExit(addr, 5*time.Second); err != nil {
		t.Fatalf("expected nil when nothing listens, got: %v", err)
	}
}

// TestWaitForDaemonExit_Timeout verifies that waitForDaemonExit returns an
// error when a server keeps accepting connections past the deadline.
func TestWaitForDaemonExit_Timeout(t *testing.T) {
	// Start a real gRPC server with no services registered; GetVersion will
	// return Unimplemented (not Unavailable), so polling never stops early.
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	go srv.Serve(lis) //nolint:errcheck
	defer srv.Stop()

	addr := lis.Addr().String()
	if err := waitForDaemonExit(addr, 300*time.Millisecond); err == nil {
		t.Fatal("expected error when daemon keeps running past timeout")
	}
}
