package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
)

func TestCmdStatusTaskLatest_PrintsTheBaseBranch(t *testing.T) {
	client := &statusMockClient{taskResp: &pb.GetTaskResponse{TaskId: "TASK-1", Status: "pending", BaseBranch: "release/1.x"}}
	out := captureStdout(t, func() { cmdStatusTaskLatest(context.Background(), client, "TASK-1") })
	if !strings.Contains(out, "\nBase:    release/1.x\n") {
		t.Errorf("status has no Base line:\n%s", out)
	}

	// A daemon that predates base_branch sends none: no line.
	client.taskResp.BaseBranch = ""
	out = captureStdout(t, func() { cmdStatusTaskLatest(context.Background(), client, "TASK-1") })
	if strings.Contains(out, "Base:") {
		t.Errorf("status prints a Base line without a base branch:\n%s", out)
	}
}

// cmdRun exits on a --base without a branch, before it talks to the daemon:
// run it in a child process.
func TestCmdRun_BaseWithoutABranchIsRefused(t *testing.T) {
	if os.Getenv("CLOCHE_TEST_CMDRUN") == "1" {
		cmdRun(context.Background(), nil, []string{"main", "--base"})
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCmdRun_BaseWithoutABranchIsRefused$")
	cmd.Env = append(os.Environ(), "CLOCHE_TEST_CMDRUN=1")
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
		t.Fatalf("want exit status 1, got %v:\n%s", err, out)
	}
	if !strings.Contains(string(out), "--base requires a branch name") {
		t.Errorf("error does not name the flag:\n%s", out)
	}
}
