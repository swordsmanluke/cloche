package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/attention"
	"google.golang.org/grpc/metadata"
)

// failureSummaryLines is how much of the failing step's output the summary holds.
const failureSummaryLines = 20

// cmdFailureSummary prints why a task's latest attempt failed: the failing
// step and the last lines of its output. A script (unclaim.sh) can post this
// as the comment on the task.
func cmdFailureSummary(ctx context.Context, client pb.ClocheServiceClient, args []string) {
	if len(args) < 1 {
		fmt.Fprintf(os.Stderr, "usage: cloche failure-summary <task-id>\n")
		os.Exit(1)
	}
	taskID := args[0]
	st, err := client.GetStatus(ctx, &pb.GetStatusRequest{Id: taskID})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	// The daemon resolves the deepest failed child run's step; fall back to the
	// resolved run's own steps for a daemon that does not report one.
	step, runID := st.FailedStep, st.FailedRunId
	if step == "" {
		step, runID = lastFailedStep(st.StepExecutions), st.RunId
	}
	fmt.Print(formatFailureSummary(taskID, st, step, stepOutputTail(client, runID, step)))
}

func lastFailedStep(execs []*pb.StepExecutionStatus) string {
	for i := len(execs) - 1; i >= 0; i-- {
		e := execs[i]
		if !e.Skipped && (e.Result == "fail" || e.Result == "failed" || e.Result == "error") {
			return e.StepName
		}
	}
	return ""
}

// stepOutputTail fetches the last lines of a step's output; "" when none was captured.
func stepOutputTail(client pb.ClocheServiceClient, runID, step string) string {
	if step == "" {
		return ""
	}
	ctx := metadata.AppendToOutgoingContext(context.Background(), "x-cloche-limit", fmt.Sprint(failureSummaryLines))
	stream, err := client.StreamLogs(ctx, &pb.StreamLogsRequest{RunId: runID, StepName: step})
	if err != nil {
		return ""
	}
	var out strings.Builder
	for {
		e, err := stream.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return "" // e.g. no log file for the step
			}
			break
		}
		if strings.HasSuffix(e.Type, "_log") || e.Type == "log_chunk" { // not run_completed and the like
			out.WriteString(e.Message)
		}
	}
	return attention.TailLines(out.String(), failureSummaryLines)
}

func formatFailureSummary(taskID string, st *pb.GetStatusResponse, step, output string) string {
	if step == "" {
		step = "unknown"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Task %s failed at step %q.\n", taskID, step)
	if st.ErrorMessage != "" {
		fmt.Fprintf(&b, "Error: %s\n", st.ErrorMessage)
	}
	if output == "" {
		fmt.Fprintf(&b, "No step output was captured for step %q.\n", step)
	} else {
		fmt.Fprintf(&b, "Last %d lines of step %q output:\n%s\n", failureSummaryLines, step, output)
	}
	return b.String()
}
