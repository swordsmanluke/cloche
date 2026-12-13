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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// landFailureSummaryFor serves the real daemon API over a store holding one failed
// attempt of task T-land whose "land" step left output, and returns what
// cmdFailureSummary prints for it. An empty output means none was captured.
func landFailureSummaryFor(t *testing.T, output string) string {
	t.Helper()
	dir := t.TempDir()
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })

	ctx := context.Background()
	run := domain.NewRun("host-0", "main")
	run.ProjectDir, run.IsHost, run.TaskID, run.AttemptID = dir, true, "T-land", "att-0"
	require.NoError(t, store.CreateRun(ctx, run))
	run.Fail("boom")
	require.NoError(t, store.UpdateRun(ctx, run))
	now := time.Now()
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "land", StartedAt: now}))
	require.NoError(t, store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "land", Result: "fail", StartedAt: now, CompletedAt: now}))
	if output != "" {
		out := filepath.Join(dir, ".cloche", run.ID, "output")
		require.NoError(t, os.MkdirAll(out, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(out, "land.log"), []byte(output), 0o644))
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	gsrv := grpc.NewServer()
	pb.RegisterClocheServiceServer(gsrv, adaptgrpc.NewClocheServerWithCaptures(store, store, nil, ""))
	go gsrv.Serve(ln)
	t.Cleanup(gsrv.Stop)
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	return captureStdout(t, func() {
		cmdFailureSummary(ctx, pb.NewClocheServiceClient(conn), []string{"T-land"})
	})
}

// The failure summary names the failing step and holds the last 20 lines of
// its output, or says none was captured.
func TestCmdFailureSummary_NamesTheStepAndTheCause(t *testing.T) {
	long := ""
	for i := 1; i <= 59; i++ {
		long += fmt.Sprintf("log line %02d\n", i)
	}
	long += "FATAL: final cause\n"

	for _, tc := range []struct {
		name, output string
		contains     []string
		absent       []string
	}{
		{name: "cause line", output: "a\nb\nREBASE CONFLICT in internal/foo.go\n", contains: []string{"REBASE CONFLICT in internal/foo.go"}, absent: []string{"No step output"}},
		{name: "only the last 20 lines", output: long, contains: []string{"FATAL: final cause", "log line 41"}, absent: []string{"log line 40"}},
		{name: "no captured output", contains: []string{"No step output was captured"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := landFailureSummaryFor(t, tc.output)
			assert.Contains(t, got, `failed at step "land"`)
			for _, want := range tc.contains {
				assert.Contains(t, got, want)
			}
			for _, no := range append(tc.absent, "unknown") {
				assert.NotContains(t, got, no)
			}
		})
	}
}

// The tail and the formatting are pure.
func TestFormatFailureSummary(t *testing.T) {
	st := &pb.GetStatusResponse{ErrorMessage: "boom"}
	got := formatFailureSummary("T-1", st, "", "")
	assert.Contains(t, got, `failed at step "unknown"`)
	assert.Contains(t, got, "Error: boom")
	assert.Contains(t, got, "No step output was captured")

	got = formatFailureSummary("T-1", st, "land", "cause")
	assert.True(t, strings.Contains(got, "Last 20 lines of step \"land\" output:\ncause"), got)
}
