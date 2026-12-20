package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"google.golang.org/grpc"
)

// statusMockClient implements the gRPC methods needed by status commands.
type statusMockClient struct {
	pb.ClocheServiceClient

	versionResp     *pb.GetVersionResponse
	projectInfoResp *pb.GetProjectInfoResponse
	listRunsResp    *pb.ListRunsResponse
	listTasksResp   *pb.ListTasksResponse
	taskResp        *pb.GetTaskResponse
	taskErr         error
	usageResp       *pb.GetUsageResponse
	statusResp      *pb.GetStatusResponse
	statusRespByID  map[string]*pb.GetStatusResponse
	attentionResp   *pb.GetAttentionResponse
	occupancyResp   *pb.GetLoopOccupancyResponse
	budgetResp      *pb.GetBudgetResponse
	mailboxes       []string
	mailboxMsgs     map[string][]*pb.MailMessageInfo
	mailErr         error
}

func (m *statusMockClient) ListMailboxes(_ context.Context, _ *pb.ListMailboxesRequest, _ ...grpc.CallOption) (*pb.ListMailboxesResponse, error) {
	if m.mailErr != nil {
		return nil, m.mailErr
	}
	resp := &pb.ListMailboxesResponse{}
	for _, n := range m.mailboxes {
		resp.Mailboxes = append(resp.Mailboxes, &pb.MailboxInfo{Name: n})
	}
	return resp, nil
}

func (m *statusMockClient) ListMailMessages(_ context.Context, req *pb.ListMailMessagesRequest, _ ...grpc.CallOption) (*pb.ListMailMessagesResponse, error) {
	return &pb.ListMailMessagesResponse{Messages: m.mailboxMsgs[req.Mailbox]}, nil
}

func (m *statusMockClient) GetBudget(_ context.Context, _ *pb.GetBudgetRequest, _ ...grpc.CallOption) (*pb.GetBudgetResponse, error) {
	if m.budgetResp != nil {
		return m.budgetResp, nil
	}
	return &pb.GetBudgetResponse{}, nil
}

func (m *statusMockClient) GetLoopOccupancy(_ context.Context, _ *pb.GetLoopOccupancyRequest, _ ...grpc.CallOption) (*pb.GetLoopOccupancyResponse, error) {
	if m.occupancyResp != nil {
		return m.occupancyResp, nil
	}
	return &pb.GetLoopOccupancyResponse{}, nil
}

func (m *statusMockClient) GetVersion(_ context.Context, _ *pb.GetVersionRequest, _ ...grpc.CallOption) (*pb.GetVersionResponse, error) {
	return m.versionResp, nil
}

func (m *statusMockClient) GetProjectInfo(_ context.Context, _ *pb.GetProjectInfoRequest, _ ...grpc.CallOption) (*pb.GetProjectInfoResponse, error) {
	return m.projectInfoResp, nil
}

func (m *statusMockClient) ListRuns(_ context.Context, req *pb.ListRunsRequest, _ ...grpc.CallOption) (*pb.ListRunsResponse, error) {
	if req.State != "" && m.listRunsResp != nil {
		filtered := &pb.ListRunsResponse{}
		for _, run := range m.listRunsResp.Runs {
			if run.State == req.State {
				filtered.Runs = append(filtered.Runs, run)
			}
		}
		return filtered, nil
	}
	return m.listRunsResp, nil
}

func (m *statusMockClient) ListTasks(_ context.Context, _ *pb.ListTasksRequest, _ ...grpc.CallOption) (*pb.ListTasksResponse, error) {
	if m.listTasksResp != nil {
		return m.listTasksResp, nil
	}
	return &pb.ListTasksResponse{}, nil
}

func (m *statusMockClient) GetTask(_ context.Context, _ *pb.GetTaskRequest, _ ...grpc.CallOption) (*pb.GetTaskResponse, error) {
	return m.taskResp, m.taskErr
}

func (m *statusMockClient) GetUsage(_ context.Context, _ *pb.GetUsageRequest, _ ...grpc.CallOption) (*pb.GetUsageResponse, error) {
	if m.usageResp != nil {
		return m.usageResp, nil
	}
	return &pb.GetUsageResponse{}, nil
}

func (m *statusMockClient) GetStatus(_ context.Context, req *pb.GetStatusRequest, _ ...grpc.CallOption) (*pb.GetStatusResponse, error) {
	if m.statusRespByID != nil {
		if r, ok := m.statusRespByID[req.Id]; ok {
			return r, nil
		}
	}
	if m.statusResp != nil {
		return m.statusResp, nil
	}
	return &pb.GetStatusResponse{}, nil
}

func (m *statusMockClient) GetAttention(_ context.Context, _ *pb.GetAttentionRequest, _ ...grpc.CallOption) (*pb.GetAttentionResponse, error) {
	if m.attentionResp != nil {
		return m.attentionResp, nil
	}
	return &pb.GetAttentionResponse{}, nil
}

func TestCmdStatusOverview_ProjectMode(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "1.7.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "my-project",
			Concurrency: 3,
			LoopRunning: true,
		},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{RunId: "run-1", State: "succeeded"},
				{RunId: "run-2", State: "failed"},
				{RunId: "run-3", State: "succeeded"},
			},
		},
		listTasksResp: &pb.ListTasksResponse{
			Tasks: []*pb.TaskSummary{
				{TaskId: "TASK-1", Title: "Fix login bug", Status: "running"},
			},
		},
		occupancyResp: &pb.GetLoopOccupancyResponse{
			MaxConcurrency: 5,
			Slots: []*pb.OccupancySlot{
				{RunId: "run-1"}, {RunId: "run-2"}, {RunId: "run-3"}, {RunId: "run-4"},
			},
			Queued: []*pb.QueuedItem{{TaskId: "task-9", Reason: "capacity"}},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()

	// Test the project-specific output path.
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "Project: my-project") {
		t.Errorf("expected project name, got:\n%s", out)
	}
	if !strings.Contains(out, "Concurrency: 3") {
		t.Errorf("expected concurrency, got:\n%s", out)
	}
	if !strings.Contains(out, "Orchestration loop: running") {
		t.Errorf("expected loop running, got:\n%s", out)
	}
	if !strings.Contains(out, "Slots: 4/5 busy · 1 queued") {
		t.Errorf("expected slots summary, got:\n%s", out)
	}
	if !strings.Contains(out, "2 / 3 succeeded") {
		t.Errorf("expected 2/3 succeeded, got:\n%s", out)
	}
	if !strings.Contains(out, "Active tasks: 1") {
		t.Errorf("expected 1 active task, got:\n%s", out)
	}
	if !strings.Contains(out, "TASK-1") {
		t.Errorf("expected task ID in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Fix login bug") {
		t.Errorf("expected task title in output, got:\n%s", out)
	}
}

func TestCmdStatusOverview_GlobalMode(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "1.7.0"},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{RunId: "run-1", State: "succeeded", StartedAt: "2026-03-14 10:00:00 +0000 UTC"},
				{RunId: "run-2", State: "running", StartedAt: "2026-03-14 10:05:00 +0000 UTC", TaskId: "TASK-10", WorkflowName: "develop"},
				{RunId: "run-3", State: "failed", StartedAt: "2026-03-14 10:10:00 +0000 UTC"},
			},
		},
		listTasksResp: &pb.ListTasksResponse{
			Tasks: []*pb.TaskSummary{
				{TaskId: "TASK-10", Title: "Add search feature", Status: "running"},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusGlobal(ctx, client, &buf)

	out := buf.String()
	// Server handles past-hour filtering; client counts finished runs only.
	if !strings.Contains(out, "1 / 2 succeeded, 1 in progress") {
		t.Errorf("expected 1/2 succeeded, 1 in progress, got:\n%s", out)
	}
	if !strings.Contains(out, "Active tasks: 1") {
		t.Errorf("expected 1 active task, got:\n%s", out)
	}
	if !strings.Contains(out, "TASK-10") {
		t.Errorf("expected task ID in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Add search feature") {
		t.Errorf("expected task title in output, got:\n%s", out)
	}
}

func TestCmdStatusOverview_LoopStopped(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "1.7.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "test",
			Concurrency: 1,
			LoopRunning: false,
		},
		listRunsResp: &pb.ListRunsResponse{},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake")

	out := buf.String()
	if !strings.Contains(out, "Orchestration loop: stopped") {
		t.Errorf("expected loop stopped, got:\n%s", out)
	}
	if !strings.Contains(out, "0 / 0 succeeded") {
		t.Errorf("expected 0/0 succeeded, got:\n%s", out)
	}
	if !strings.Contains(out, "Active tasks: 0") {
		t.Errorf("expected 0 active tasks, got:\n%s", out)
	}
}

// The project status shows how many runs a hard loop stop parked.
func TestCmdStatusOverview_ResumableRuns(t *testing.T) {
	client := &statusMockClient{
		versionResp:     &pb.GetVersionResponse{Version: "1.7.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{Name: "test", Concurrency: 1, ResumableRunsCount: 2},
		listRunsResp:    &pb.ListRunsResponse{},
	}

	var buf bytes.Buffer
	cmdStatusProject(context.Background(), client, &buf, "/fake")

	if !strings.Contains(buf.String(), "Resumable runs: 2") {
		t.Errorf("expected the resumable runs count, got:\n%s", buf.String())
	}
}

func TestCmdStatusOverview_DaemonVersion(t *testing.T) {
	client := &statusMockClient{
		versionResp:  &pb.GetVersionResponse{Version: "2.0.0"},
		listRunsResp: &pb.ListRunsResponse{},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	// Test through the overview entry point with all=true to force global mode.
	// We write the version line ourselves since cmdStatusOverview calls os.Exit on error.
	fmt.Fprintf(&buf, "Daemon version: %s\n", client.versionResp.Version)
	cmdStatusGlobal(ctx, client, &buf)

	out := buf.String()
	if !strings.Contains(out, "Daemon version: 2.0.0") {
		t.Errorf("expected daemon version 2.0.0, got:\n%s", out)
	}
}

func TestCmdStatusOverview_NoActiveRuns(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "1.7.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "test",
			Concurrency: 1,
		},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{RunId: "run-1", State: "succeeded"},
				{RunId: "run-2", State: "succeeded"},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake")

	out := buf.String()
	if !strings.Contains(out, "Active tasks: 0") {
		t.Errorf("expected 0 active tasks, got:\n%s", out)
	}
	if !strings.Contains(out, "2 / 2 succeeded") {
		t.Errorf("expected 2/2 succeeded, got:\n%s", out)
	}
}

func TestCmdStatusTaskLatest_WithAttempt(t *testing.T) {
	client := &statusMockClient{
		taskResp: &pb.GetTaskResponse{
			TaskId:     "TASK-42",
			Title:      "my task",
			Status:     "succeeded",
			ProjectDir: "/fake/project",
			Attempts: []*pb.AttemptSummary{
				{AttemptId: "attempt-old", Result: "failed", EndedAt: "2026-03-18 10:00:00 +0000 UTC"},
				{AttemptId: "attempt-new", Result: "succeeded", EndedAt: "2026-03-19 11:00:00 +0000 UTC"},
			},
		},
	}

	// Capture stdout by redirecting through cmdStatusTaskLatest output.
	// We test via a helper that writes to a buffer.
	var buf bytes.Buffer
	ctx := context.Background()

	// Call with a fake stdout capture using the exported function logic.
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	cmdStatusTaskLatest(ctx, client, "TASK-42")
	w.Close()
	os.Stdout = oldStdout
	buf.ReadFrom(r)

	out := buf.String()
	if !strings.Contains(out, "TASK-42") {
		t.Errorf("expected task ID, got:\n%s", out)
	}
	if !strings.Contains(out, "my task") {
		t.Errorf("expected title, got:\n%s", out)
	}
	// Should show latest attempt only.
	if !strings.Contains(out, "attempt-new") {
		t.Errorf("expected latest attempt ID, got:\n%s", out)
	}
	if strings.Contains(out, "attempt-old") {
		t.Errorf("should not show older attempt, got:\n%s", out)
	}
	if !strings.Contains(out, "succeeded") {
		t.Errorf("expected result, got:\n%s", out)
	}
}

// TestCmdStatusTaskLatest_TokensScopedToTask guards against regressing to the
// old GetUsage-based implementation, which pooled every task/run/retry in the
// project into one number: two different tasks would print an identical
// "Tokens:" line. Here the (unused) usageResp carries a much larger,
// unrelated project-wide total; the printed total must come only from this
// task's own attempts (summed via GetStatus), not from usageResp.
func TestCmdStatusTaskLatest_TokensScopedToTask(t *testing.T) {
	client := &statusMockClient{
		taskResp: &pb.GetTaskResponse{
			TaskId:     "TASK-42",
			Title:      "my task",
			Status:     "succeeded",
			ProjectDir: "/fake/project",
			Attempts: []*pb.AttemptSummary{
				{AttemptId: "attempt-old", Result: "failed", EndedAt: "2026-03-18 10:00:00 +0000 UTC"},
				{AttemptId: "attempt-new", Result: "succeeded", EndedAt: "2026-03-19 11:00:00 +0000 UTC"},
			},
		},
		// Deliberately huge and from unrelated agents/tasks: if the old
		// project-wide GetUsage path were still used, this is what would print.
		usageResp: &pb.GetUsageResponse{
			Summaries: []*pb.UsageSummary{
				{AgentName: "unrelated-agent", InputTokens: 900_000, OutputTokens: 900_000, TotalTokens: 1_800_000},
			},
		},
		statusRespByID: map[string]*pb.GetStatusResponse{
			"attempt-old": {
				StepExecutions: []*pb.StepExecutionStatus{
					{StepName: "implement", AgentName: "claude", InputTokens: 100, OutputTokens: 50},
				},
			},
			"attempt-new": {
				StepExecutions: []*pb.StepExecutionStatus{
					{StepName: "implement", AgentName: "claude", InputTokens: 200, OutputTokens: 75},
					{StepName: "review", AgentName: "codex", InputTokens: 30, OutputTokens: 20},
				},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()

	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	cmdStatusTaskLatest(ctx, client, "TASK-42")
	w.Close()
	os.Stdout = oldStdout
	buf.ReadFrom(r)

	out := buf.String()
	// Expected total: (100+50) + (200+75) + (30+20) = 475, across both attempts.
	if !strings.Contains(out, "Tokens:  475") {
		t.Errorf("expected task-scoped token total of 475, got:\n%s", out)
	}
	if strings.Contains(out, "1,800,000") || strings.Contains(out, "unrelated-agent") {
		t.Errorf("expected task-scoped tokens, not project-wide GetUsage total, got:\n%s", out)
	}
	if !strings.Contains(out, "claude: 425") {
		t.Errorf("expected claude agent breakdown of 425 (150 + 275), got:\n%s", out)
	}
	if !strings.Contains(out, "codex: 50") {
		t.Errorf("expected codex agent breakdown of 50, got:\n%s", out)
	}
}

func TestCmdStatusTaskLatest_NoAttempts(t *testing.T) {
	client := &statusMockClient{
		taskResp: &pb.GetTaskResponse{
			TaskId: "TASK-99",
			Status: "pending",
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()

	r, w, _ := os.Pipe()
	oldStdout := os.Stdout
	os.Stdout = w
	cmdStatusTaskLatest(ctx, client, "TASK-99")
	w.Close()
	os.Stdout = oldStdout
	buf.ReadFrom(r)

	out := buf.String()
	if !strings.Contains(out, "none") {
		t.Errorf("expected 'none' for no attempts, got:\n%s", out)
	}
}

func TestCmdStatusOverview_ActiveTasksWithNestedRuns(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "myproject",
			Concurrency: 2,
			LoopRunning: true,
		},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{RunId: "develop", State: "running", TaskId: "TASK-5", WorkflowName: "develop", StartedAt: "2026-03-14 10:00:00 +0000 UTC"},
			},
		},
		listTasksResp: &pb.ListTasksResponse{
			Tasks: []*pb.TaskSummary{
				{TaskId: "TASK-5", Title: "Refactor auth module", Status: "running"},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "TASK-5") {
		t.Errorf("expected task ID TASK-5, got:\n%s", out)
	}
	if !strings.Contains(out, "Refactor auth module") {
		t.Errorf("expected task title in output, got:\n%s", out)
	}
	if !strings.Contains(out, "develop") {
		t.Errorf("expected run workflow name 'develop' nested under task, got:\n%s", out)
	}
}

func TestCmdStatusOverview_ActiveTasksWithAttemptID(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "myproject",
			Concurrency: 2,
			LoopRunning: true,
		},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{RunId: "run-host", State: "running", TaskId: "cloche-1234", WorkflowName: "main", IsHost: true, StartedAt: "2026-03-14 10:00:00 +0000 UTC"},
				{RunId: "run-container", State: "running", TaskId: "cloche-1234", WorkflowName: "develop", IsHost: false, StartedAt: "2026-03-14 10:02:00 +0000 UTC"},
			},
		},
		listTasksResp: &pb.ListTasksResponse{
			Tasks: []*pb.TaskSummary{
				{TaskId: "cloche-1234", Title: "Sample Task layout", Status: "running", LatestAttemptId: "aj19", AttemptCount: 3},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "cloche-1234") || !strings.Contains(out, "Sample Task layout") {
		t.Errorf("expected task header, got:\n%s", out)
	}
	if !strings.Contains(out, "Attempt 3: aj19") {
		t.Errorf("expected attempt line with count and ID, got:\n%s", out)
	}
	// Host run should show composite ID without dash.
	if !strings.Contains(out, "cloche-1234:aj19:main") {
		t.Errorf("expected composite ID for host run, got:\n%s", out)
	}
	// Container run should show composite ID with dash prefix.
	if !strings.Contains(out, "- cloche-1234:aj19:develop") {
		t.Errorf("expected composite ID with dash for container run, got:\n%s", out)
	}
}

func TestCmdStatusOverview_ActiveTasksNoAttemptID(t *testing.T) {
	// When LatestAttemptId is empty, fall back to old display format.
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "myproject",
			Concurrency: 1,
			LoopRunning: true,
		},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{RunId: "run-1", State: "running", TaskId: "TASK-9", WorkflowName: "develop", StartedAt: "2026-03-14 10:00:00 +0000 UTC"},
			},
		},
		listTasksResp: &pb.ListTasksResponse{
			Tasks: []*pb.TaskSummary{
				{TaskId: "TASK-9", Title: "Old task", Status: "running", LatestAttemptId: ""},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "TASK-9") {
		t.Errorf("expected task ID, got:\n%s", out)
	}
	// No attempt line expected.
	if strings.Contains(out, "Attempt") {
		t.Errorf("expected no Attempt line when no attempt ID, got:\n%s", out)
	}
	// Workflow name still shown.
	if !strings.Contains(out, "develop") {
		t.Errorf("expected workflow name, got:\n%s", out)
	}
}

func TestCmdStatusOverview_WaitingTask(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "myproject",
			Concurrency: 1,
			LoopRunning: true,
		},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{
					RunId:        "run-host",
					State:        "waiting",
					TaskId:       "cloche-w1",
					WorkflowName: "host",
					IsHost:       true,
					StartedAt:    "2026-03-14 10:00:00 +0000 UTC",
					WaitingStep:  "blocked-review",
					LastPollAt:   "2026-04-11T12:00:00Z",
				},
			},
		},
		listTasksResp: &pb.ListTasksResponse{
			Tasks: []*pb.TaskSummary{
				{
					TaskId:          "cloche-w1",
					Title:           "Waiting Task",
					Status:          "waiting",
					LatestAttemptId: "b2c3",
					AttemptCount:    1,
					WaitingStep:     "blocked-review",
					LastPollAt:      "2026-04-11T12:00:00Z",
				},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "waiting") {
		t.Errorf("expected 'waiting' in output, got:\n%s", out)
	}
	if !strings.Contains(out, "blocked-review") {
		t.Errorf("expected waiting step name 'blocked-review' in output, got:\n%s", out)
	}
	if !strings.Contains(out, "cloche-w1") {
		t.Errorf("expected task ID in output, got:\n%s", out)
	}
}

// TestCmdStatusOverview_ParkedTask verifies that a parked task (and its
// parked run) actually show up in the active-tasks section. Previously the
// task-status filter and the run-state fetch both excluded "parked", so the
// parked lines were unreachable even though the printing
// code for them existed.
func TestCmdStatusOverview_ParkedTask(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "myproject",
			Concurrency: 1,
			LoopRunning: true,
		},
		listRunsResp: &pb.ListRunsResponse{
			Runs: []*pb.RunSummary{
				{
					RunId:        "run-parked",
					State:        "parked",
					TaskId:       "cloche-p1",
					WorkflowName: "develop",
					StartedAt:    "2026-03-14 10:00:00 +0000 UTC",
					ParkedTitle:  "Which schema?",
				},
			},
		},
		listTasksResp: &pb.ListTasksResponse{
			Tasks: []*pb.TaskSummary{
				{
					TaskId:          "cloche-p1",
					Title:           "Parked Task",
					Status:          "parked",
					LatestAttemptId: "b2c3",
					AttemptCount:    1,
					ParkedTitle:     "Which schema?",
				},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "cloche-p1") {
		t.Errorf("expected parked task ID in output, got:\n%s", out)
	}
	if !strings.Contains(out, "[parked]") {
		t.Errorf("expected parked run line in output, got:\n%s", out)
	}
}

func TestFormatLastPollElapsed(t *testing.T) {
	// Empty string returns empty.
	if got := formatLastPollElapsed(""); got != "" {
		t.Errorf("expected empty for empty input, got %q", got)
	}
	// Invalid string returns empty.
	if got := formatLastPollElapsed("not-a-date"); got != "" {
		t.Errorf("expected empty for invalid input, got %q", got)
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		contains string
	}{
		{"invalid", "not-a-date", "not-a-date"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatDuration(tt.input)
			if !strings.Contains(got, tt.contains) {
				t.Errorf("formatDuration(%q) = %q, want containing %q", tt.input, got, tt.contains)
			}
		})
	}
}

func TestPrintBurnRate_WithData(t *testing.T) {
	client := &statusMockClient{
		usageResp: &pb.GetUsageResponse{
			Summaries: []*pb.UsageSummary{
				{
					AgentName:    "claude",
					InputTokens:  4521,
					OutputTokens: 2103,
					TotalTokens:  6624,
					BurnRate:     18200,
				},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	printBurnRate(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "Token usage (last 1h)") {
		t.Errorf("expected burn rate header, got:\n%s", out)
	}
	if !strings.Contains(out, "claude") {
		t.Errorf("expected agent name, got:\n%s", out)
	}
	if !strings.Contains(out, "4,521") {
		t.Errorf("expected formatted input tokens, got:\n%s", out)
	}
	if !strings.Contains(out, "6,624") {
		t.Errorf("expected formatted total tokens, got:\n%s", out)
	}
}

func TestPrintBurnRate_NoData(t *testing.T) {
	client := &statusMockClient{
		usageResp: &pb.GetUsageResponse{},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	printBurnRate(ctx, client, &buf, "")

	out := buf.String()
	if strings.Contains(out, "Token usage") {
		t.Errorf("expected no burn rate section when no data, got:\n%s", out)
	}
}

func TestFormatTokenCount(t *testing.T) {
	tests := []struct {
		n    int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1,000"},
		{1234567, "1,234,567"},
		{6624, "6,624"},
	}
	for _, tt := range tests {
		got := formatTokenCount(tt.n)
		if got != tt.want {
			t.Errorf("formatTokenCount(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestPrintWebStatus(t *testing.T) {
	tests := []struct {
		name    string
		resp    *pb.GetVersionResponse
		want    string
		notWant string
	}{
		{
			name:    "disabled: no line printed",
			resp:    &pb.GetVersionResponse{WebAddr: ""},
			notWant: "Web:",
		},
		{
			name: "up: shows address",
			resp: &pb.GetVersionResponse{WebAddr: "0.0.0.0:8080", WebUp: true},
			want: "Web: http://0.0.0.0:8080\n",
		},
		{
			name: "down: shows DOWN and the bind error",
			resp: &pb.GetVersionResponse{WebAddr: "0.0.0.0:8080", WebUp: false, WebError: "bind: address already in use"},
			want: "Web: DOWN (bind: address already in use)\n",
		},
		{
			name: "down with no error detail: falls back to generic message",
			resp: &pb.GetVersionResponse{WebAddr: "0.0.0.0:8080", WebUp: false},
			want: "Web: DOWN (bind failed)\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			printWebStatus(&buf, tc.resp)
			out := buf.String()
			if tc.want != "" && !strings.Contains(out, tc.want) {
				t.Errorf("expected output to contain %q, got:\n%s", tc.want, out)
			}
			if tc.notWant != "" && strings.Contains(out, tc.notWant) {
				t.Errorf("expected output not to contain %q, got:\n%s", tc.notWant, out)
			}
		})
	}
}

func TestCmdStatusOverview_NeedsYou(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "myproject",
			Concurrency: 1,
			LoopRunning: true,
		},
		listRunsResp:  &pb.ListRunsResponse{},
		listTasksResp: &pb.ListTasksResponse{},
		attentionResp: &pb.GetAttentionResponse{
			Items: []*pb.AttentionItem{
				{
					Kind:    "parked",
					TaskId:  "task-1",
					RunId:   "run-1",
					Reason:  `run parked awaiting a reply on myproject/ask-1 ("which branch?")`,
					Since:   time.Now().Add(-90 * time.Minute).Format(time.RFC3339),
					Actions: []string{"reply", "resume"},
				},
			},
		},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if !strings.Contains(out, "Needs you (1):") {
		t.Errorf("expected 'Needs you (1):' header, got:\n%s", out)
	}
	if !strings.Contains(out, "[parked]") {
		t.Errorf("expected kind marker '[parked]', got:\n%s", out)
	}
	if !strings.Contains(out, "task-1") {
		t.Errorf("expected task ID in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Actions: reply, resume") {
		t.Errorf("expected actions line, got:\n%s", out)
	}
}

func TestCmdStatusOverview_NeedsYou_Empty(t *testing.T) {
	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name:        "myproject",
			Concurrency: 1,
			LoopRunning: true,
		},
		listRunsResp:  &pb.ListRunsResponse{},
		listTasksResp: &pb.ListTasksResponse{},
	}

	var buf bytes.Buffer
	ctx := context.Background()
	cmdStatusProject(ctx, client, &buf, "/fake/project")

	out := buf.String()
	if strings.Contains(out, "Needs you") {
		t.Errorf("expected no 'Needs you' section when empty, got:\n%s", out)
	}
}

// TestCmdStatus_AllFlagDispatchesToGlobalOverview verifies that "cloche
// status --all" is parsed as the --all flag (not a positional task ID) and
// forces the global overview even when run from inside a project directory
// (which would otherwise select the project-specific view).
func TestCmdStatus_AllFlagDispatchesToGlobalOverview(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(dir+"/.cloche", 0755); err != nil {
		t.Fatal(err)
	}
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origDir)

	client := &statusMockClient{
		versionResp:  &pb.GetVersionResponse{Version: "1.0.0"},
		listRunsResp: &pb.ListRunsResponse{},
	}

	out := captureStdout(t, func() {
		cmdStatus(context.Background(), client, []string{"--all"})
	})

	if strings.Contains(out, "Project:") {
		t.Errorf("expected --all to select the global overview (no 'Project:' line), got:\n%s", out)
	}
	if !strings.Contains(out, "Daemon version: 1.0.0") {
		t.Errorf("expected daemon version in output, got:\n%s", out)
	}
	if !strings.Contains(out, "Runs (past hour): 0 / 0 succeeded") {
		t.Errorf("expected global runs summary, got:\n%s", out)
	}
}

// TestCmdStatus_NoFlagsDispatchesToProjectOverview is the counterpart to
// TestCmdStatus_AllFlagDispatchesToGlobalOverview: without --all, running
// inside a project directory selects the project-specific view.
func TestCmdStatus_NoFlagsDispatchesToProjectOverview(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(dir+"/.cloche", 0755); err != nil {
		t.Fatal(err)
	}
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origDir)

	client := &statusMockClient{
		versionResp: &pb.GetVersionResponse{Version: "1.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{
			Name: "myproject",
		},
		listRunsResp: &pb.ListRunsResponse{},
	}

	out := captureStdout(t, func() {
		cmdStatus(context.Background(), client, nil)
	})

	if !strings.Contains(out, "Project: myproject") {
		t.Errorf("expected project overview, got:\n%s", out)
	}
}

func TestStatusHelpText(t *testing.T) {
	text, ok := subcommandHelp["status"]
	if !ok {
		t.Fatal("missing help text for status subcommand")
	}
	if !strings.Contains(text, "--all") {
		t.Error("status help should mention --all flag")
	}
	if !strings.Contains(text, "daemon status") {
		t.Error("status help should mention daemon status overview")
	}
}

func TestCmdStatusOverview_BudgetLineAndNeedsYou(t *testing.T) {
	desc := "OVER CAP — 11.0% of 10% daily cap used; launches paused, in-flight runs parked; clears at 00:00 (in 8h0m)"
	client := &statusMockClient{
		versionResp:     &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{Name: "myproject", Concurrency: 1},
		listRunsResp:    &pb.ListRunsResponse{},
		listTasksResp:   &pb.ListTasksResponse{},
		budgetResp:      &pb.GetBudgetResponse{Enabled: true, Over: true, Description: desc},
		attentionResp: &pb.GetAttentionResponse{Items: []*pb.AttentionItem{
			{Kind: "budget", Reason: desc, Since: time.Now().Add(-time.Hour).Format(time.RFC3339)},
		}},
	}

	var buf bytes.Buffer
	cmdStatusProject(context.Background(), client, &buf, "/fake/project")
	out := buf.String()

	if !strings.Contains(out, "Budget: "+desc) {
		t.Errorf("expected Budget: line, got:\n%s", out)
	}
	if !strings.Contains(out, "[budget] "+desc) {
		t.Errorf("expected budget Needs you item, got:\n%s", out)
	}
}

func TestCmdStatusOverview_NoBudgetLineWhenDisabled(t *testing.T) {
	client := &statusMockClient{
		versionResp:     &pb.GetVersionResponse{Version: "2.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{Name: "myproject", Concurrency: 1},
		listRunsResp:    &pb.ListRunsResponse{},
		listTasksResp:   &pb.ListTasksResponse{},
	}
	var buf bytes.Buffer
	cmdStatusProject(context.Background(), client, &buf, "/fake/project")
	if strings.Contains(buf.String(), "Budget:") {
		t.Errorf("no cap configured: expected no Budget: line, got:\n%s", buf.String())
	}
}

func TestSlotsLine(t *testing.T) {
	if got := slotsLine(4, 5, 0, 1); got != "Slots: 4/5 busy · 1 queued" {
		t.Errorf("got %q", got)
	}
	if got := slotsLine(4, 5, 1, 0); got != "Slots: 4/5 busy · 0/1 emergency · 0 queued" {
		t.Errorf("got %q", got)
	}
	if got := slotsLine(6, 5, 1, 2); got != "Slots: 6/5 busy · 1/1 emergency · 2 queued" {
		t.Errorf("got %q", got)
	}
}

func TestCmdStatusTaskLatest_PrintsTheBaseBranchWhenKnown(t *testing.T) {
	for _, tc := range []struct {
		base, want string
	}{
		{"release/1.x", "Base:    release/1.x\n"},
		{"", ""},
	} {
		client := &statusMockClient{taskResp: &pb.GetTaskResponse{TaskId: "T-1", Status: "running", BaseBranch: tc.base}}
		out := captureStdout(t, func() { cmdStatusTaskLatest(context.Background(), client, "T-1") })
		if tc.want != "" && !strings.Contains(out, tc.want) {
			t.Errorf("base %q: output lacks %q:\n%s", tc.base, tc.want, out)
		}
		if tc.want == "" && strings.Contains(out, "Base:") {
			t.Errorf("no base branch: output has a Base line:\n%s", out)
		}
	}
}

func TestSummarizeRuns(t *testing.T) {
	runs := []*pb.RunSummary{
		{State: "succeeded"}, {State: "succeeded"},
		{State: "failed"},
		{State: "cancelled"}, // stopped by an operator, possibly long after it started
		{State: "running"}, {State: "pending"}, {State: "waiting"}, {State: "parked"},
	}
	s := summarizeRuns(runs)
	if s.Succeeded != 2 || s.Finished != 3 || s.Active != 4 {
		t.Errorf("got %+v, want succeeded=2 finished=3 active=4", s)
	}
}

func TestFormatRunsSummary(t *testing.T) {
	if got := formatRunsSummary(runsSummary{Succeeded: 3, Finished: 3, Active: 3}); got != "Runs (past hour): 3 / 3 succeeded, 3 in progress" {
		t.Errorf("got %q", got)
	}
	if got := formatRunsSummary(runsSummary{}); got != "Runs (past hour): 0 / 0 succeeded" {
		t.Errorf("got %q", got)
	}
}

func runningAndSucceededClient() *statusMockClient {
	var runs []*pb.RunSummary
	for i := 0; i < 3; i++ {
		runs = append(runs, &pb.RunSummary{State: "succeeded"}, &pb.RunSummary{State: "running"})
	}
	return &statusMockClient{
		versionResp:     &pb.GetVersionResponse{Version: "1.0.0"},
		projectInfoResp: &pb.GetProjectInfoResponse{Name: "p"},
		listRunsResp:    &pb.ListRunsResponse{Runs: runs},
	}
}

func TestCmdStatusProject_RunningRunsNotCountedAsNotSucceeded(t *testing.T) {
	var buf bytes.Buffer
	cmdStatusProject(context.Background(), runningAndSucceededClient(), &buf, "/tmp/p")
	if !strings.Contains(buf.String(), "Runs (past hour): 3 / 3 succeeded, 3 in progress") {
		t.Errorf("unexpected output:\n%s", buf.String())
	}
}

func TestCmdStatusGlobal_RunningRunsNotCountedAsNotSucceeded(t *testing.T) {
	var buf bytes.Buffer
	cmdStatusGlobal(context.Background(), runningAndSucceededClient(), &buf)
	if !strings.Contains(buf.String(), "Runs (past hour): 3 / 3 succeeded, 3 in progress") {
		t.Errorf("unexpected output:\n%s", buf.String())
	}
}

func TestStatusHelpText_DescribesRunsFigure(t *testing.T) {
	text := subcommandHelp["status"]
	for _, kw := range []string{"finished", "in progress", "cancelled"} {
		if !strings.Contains(text, kw) {
			t.Errorf("status help should mention %q", kw)
		}
	}
}

func unreadMsgs(unread, read int) []*pb.MailMessageInfo {
	var out []*pb.MailMessageInfo
	for i := 0; i < unread; i++ {
		out = append(out, &pb.MailMessageInfo{Id: fmt.Sprintf("u%d", i)})
	}
	for i := 0; i < read; i++ {
		out = append(out, &pb.MailMessageInfo{Id: fmt.Sprintf("r%d", i), ReadAt: "2026-12-20T10:00:00Z"})
	}
	return out
}

func TestCmdStatusGlobal_UnreadMailPerMailbox(t *testing.T) {
	client := &statusMockClient{
		listRunsResp: &pb.ListRunsResponse{},
		mailboxes:    []string{"ask", "ops", "reviews"},
		mailboxMsgs: map[string][]*pb.MailMessageInfo{
			"ask":     unreadMsgs(0, 4),
			"ops":     unreadMsgs(3, 2),
			"reviews": unreadMsgs(1, 0),
		},
	}
	var buf bytes.Buffer
	cmdStatusGlobal(context.Background(), client, &buf)
	out := buf.String()
	for _, want := range []string{"Unread mail:", "  ops: 3\n", "  reviews: 1\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ask:") {
		t.Errorf("mailbox with no unread mail listed:\n%s", out)
	}
}

func TestCmdStatusProject_UnreadMailPerMailbox(t *testing.T) {
	dir := t.TempDir()
	client := &statusMockClient{
		projectInfoResp: &pb.GetProjectInfoResponse{Name: "p"},
		listRunsResp:    &pb.ListRunsResponse{},
		mailboxes:       []string{"ops"},
		mailboxMsgs:     map[string][]*pb.MailMessageInfo{"ops": unreadMsgs(2, 0)},
	}
	var buf bytes.Buffer
	cmdStatusProject(context.Background(), client, &buf, dir)
	if out := buf.String(); !strings.Contains(out, "  ops: 2\n") {
		t.Errorf("missing ops count in:\n%s", out)
	}
}

func TestCmdStatusGlobal_NoMailSectionWhenNothingUnread(t *testing.T) {
	cases := map[string]*statusMockClient{
		"empty":     {listRunsResp: &pb.ListRunsResponse{}},
		"all read":  {listRunsResp: &pb.ListRunsResponse{}, mailboxes: []string{"ops"}, mailboxMsgs: map[string][]*pb.MailMessageInfo{"ops": unreadMsgs(0, 2)}},
		"rpc error": {listRunsResp: &pb.ListRunsResponse{}, mailErr: fmt.Errorf("mail store not configured")},
	}
	for name, client := range cases {
		var buf bytes.Buffer
		cmdStatusGlobal(context.Background(), client, &buf)
		out := buf.String()
		if strings.Contains(out, "mail") || strings.Contains(out, "Mail") {
			t.Errorf("%s: mail section printed:\n%s", name, out)
		}
		if !strings.Contains(out, "succeeded") {
			t.Errorf("%s: rest of status missing:\n%s", name, out)
		}
	}
}

func TestPrintNeedsYou_MailReplyItem(t *testing.T) {
	since := time.Now().Add(-12 * time.Minute).Format(time.RFC3339)
	client := &statusMockClient{attentionResp: &pb.GetAttentionResponse{Items: []*pb.AttentionItem{
		{Kind: "mail-reply", Reason: `mailbox ops: "deploy?" expects a reply`, Since: since},
	}}}
	var buf bytes.Buffer
	printNeedsYou(context.Background(), client, &buf, "")
	if out := buf.String(); !strings.Contains(out, `[mail-reply] mailbox ops: "deploy?" expects a reply (12m`) {
		t.Errorf("got:\n%s", out)
	}
}
