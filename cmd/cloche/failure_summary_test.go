package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// failureSummaryFor stores a failed host run of task T-land with a failed
// child run whose step "land" failed with childOut, and optionally a host-run
// step "prepare" with hostOut. It prints the summary through an in-process
// gRPC server over that store.
func failureSummaryFor(t *testing.T, childOut, hostOut string) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	fail := func(r *domain.Run) {
		t.Helper()
		if err := store.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		r.StartedAt = time.Now().Add(-time.Minute)
		r.Fail("boom")
		if err := store.UpdateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	// capture records a failed step and writes its output where the daemon keeps it.
	capture := func(runID, step, output string) {
		t.Helper()
		now := time.Now()
		for _, e := range []*domain.StepExecution{{StepName: step, StartedAt: now}, {StepName: step, Result: "fail", StartedAt: now, CompletedAt: now}} {
			if err := store.SaveCapture(ctx, runID, e); err != nil {
				t.Fatal(err)
			}
		}
		if output == "" {
			return
		}
		out := filepath.Join(dir, ".cloche", runID, "output")
		if err := os.MkdirAll(out, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, step+".log"), []byte(output), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	host := domain.NewRun("host-0", "main")
	host.ProjectDir, host.IsHost, host.TaskID, host.AttemptID = dir, true, "T-land", "att-0"
	fail(host)
	if hostOut != "" {
		capture("host-0", "prepare", hostOut)
	}
	child := domain.NewRun("child-0", "develop")
	child.ProjectDir, child.TaskID, child.AttemptID, child.ParentRunID = dir, "T-land", "att-0", "host-0"
	fail(child)
	capture("child-0", "land", childOut)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterClocheServiceServer(srv, adaptgrpc.NewClocheServerWithCaptures(store, store, nil, ""))
	go srv.Serve(ln)
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return captureStdout(t, func() {
		cmdFailureSummary(ctx, pb.NewClocheServiceClient(conn), []string{"T-land"})
	})
}

func numberedLines(n int, last string) []string {
	var lines []string
	for i := 1; i < n; i++ {
		lines = append(lines, fmt.Sprintf("log line %03d of %d", i, n))
	}
	return append(lines, last)
}

func TestFailureSummary_ChildRunFailure(t *testing.T) {
	long := numberedLines(60, "FATAL: final cause")
	cases := []struct {
		name         string
		childOut     string
		hostOut      string
		want, reject []string
	}{
		{
			name:     "names the child run's step and its cause",
			childOut: strings.Join(numberedLines(3, "error: could not apply 1a2b3c4"), "\n") + "\n",
			want:     []string{`failed at step "land"`, "error: could not apply 1a2b3c4"},
			reject:   []string{`failed at step "unknown"`},
		},
		{
			name:     "reads the log of the child run that owned the step, not the host run's",
			childOut: strings.Join(numberedLines(3, "REBASE CONFLICT in internal/foo.go"), "\n") + "\n",
			hostOut:  "host log\nhost-only: unrelated line\n",
			want:     []string{"REBASE CONFLICT in internal/foo.go"},
			reject:   []string{"host-only: unrelated line"},
		},
		{
			name:     "shows only the last 20 lines of the output",
			childOut: strings.Join(long, "\n") + "\n",
			want:     []string{"FATAL: final cause", long[len(long)-20]},
			reject:   []string{long[len(long)-21]},
		},
		{
			name:   "no captured output still names the step",
			want:   []string{`failed at step "land"`, "No step output was captured"},
			reject: []string{`failed at step "unknown"`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := failureSummaryFor(t, tc.childOut, tc.hostOut)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("summary lacks %q:\n%s", w, got)
				}
			}
			for _, r := range tc.reject {
				if strings.Contains(got, r) {
					t.Errorf("summary contains %q:\n%s", r, got)
				}
			}
		})
	}
}
