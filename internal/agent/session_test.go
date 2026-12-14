package agent_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/agent"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// fakeAgentSessionServer implements the ClocheServiceServer interface just
// enough to exercise the AgentSession RPC.
type fakeAgentSessionServer struct {
	pb.UnimplementedClocheServiceServer
	steps    []*pb.ExecuteStep // steps to dispatch after AgentReady
	gotReady chan *pb.AgentReady
	results  chan *pb.StepResult
	logs     chan *pb.StepLog
	started  chan *pb.StepStarted
}

func newFakeServer(steps []*pb.ExecuteStep) *fakeAgentSessionServer {
	return &fakeAgentSessionServer{
		steps:    steps,
		gotReady: make(chan *pb.AgentReady, 1),
		results:  make(chan *pb.StepResult, 10),
		logs:     make(chan *pb.StepLog, 100),
		started:  make(chan *pb.StepStarted, 10),
	}
}

func (f *fakeAgentSessionServer) AgentSession(stream pb.ClocheService_AgentSessionServer) error {
	// First message from agent should be AgentReady.
	msg, err := stream.Recv()
	if err != nil {
		return err
	}
	ready, ok := msg.Payload.(*pb.AgentMessage_Ready)
	if !ok {
		return nil
	}
	f.gotReady <- ready.Ready

	// Send each step command and collect results.
	for _, step := range f.steps {
		if err := stream.Send(&pb.DaemonMessage{
			Payload: &pb.DaemonMessage_ExecuteStep{ExecuteStep: step},
		}); err != nil {
			return err
		}
		// Collect messages until StepResult for this request_id.
		for {
			agentMsg, err := stream.Recv()
			if err != nil {
				return err
			}
			switch p := agentMsg.Payload.(type) {
			case *pb.AgentMessage_StepStarted:
				f.started <- p.StepStarted
			case *pb.AgentMessage_StepLog:
				f.logs <- p.StepLog
			case *pb.AgentMessage_StepResult:
				f.results <- p.StepResult
				goto nextStep
			}
		}
	nextStep:
	}

	// Send Shutdown.
	return stream.Send(&pb.DaemonMessage{
		Payload: &pb.DaemonMessage_Shutdown{Shutdown: &pb.Shutdown{}},
	})
}

// startFakeServer starts a gRPC server with fakeAgentSessionServer and returns
// its address and a cleanup function.
func startFakeServer(t *testing.T, srv *fakeAgentSessionServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	s := grpc.NewServer()
	pb.RegisterClocheServiceServer(s, srv)

	go func() {
		_ = s.Serve(lis)
	}()
	t.Cleanup(func() { s.Stop() })

	return lis.Addr().String()
}

func TestSession_AgentReady(t *testing.T) {
	srv := newFakeServer(nil)
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:      addr,
		RunID:     "run-1",
		AttemptID: "att-1",
		TaskID:    "task-1",
		WorkDir:   dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	expectedHostname, _ := os.Hostname()
	select {
	case ready := <-srv.gotReady:
		assert.Equal(t, expectedHostname, ready.RunId)
		assert.Equal(t, "att-1", ready.AttemptId)
	default:
		t.Fatal("AgentReady was not received")
	}
}

func TestSession_ExecuteScriptStep(t *testing.T) {
	// A script step that echoes a line and exits successfully.
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "build",
			StepType:  "script",
			Config:    map[string]string{"run": "echo 'hello from session'"},
			RequestId: "req-1",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-2",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	// Should have received StepStarted.
	select {
	case started := <-srv.started:
		assert.Equal(t, "req-1", started.RequestId)
		assert.Equal(t, "build", started.StepName)
	default:
		t.Fatal("StepStarted not received")
	}

	// Should have received StepResult.
	select {
	case result := <-srv.results:
		assert.Equal(t, "req-1", result.RequestId)
		assert.Equal(t, "success", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

func TestSession_ExecuteAgentStep(t *testing.T) {
	dir := t.TempDir()

	// A mock agent script that reads stdin and outputs a line.
	mockAgent := filepath.Join(dir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > /dev/null\necho 'agent output'\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "implement",
			StepType:  "agent",
			Config:    map[string]string{"prompt": "Do something.", "agent_command": mockAgent},
			RequestId: "req-2",
		},
	})
	addr := startFakeServer(t, srv)

	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-3",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-2", result.RequestId)
		assert.Equal(t, "success", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

// TestSession_ExecuteAgentStep_UsageCarriesAgentName verifies that when the
// prompt adapter reports token usage, the AgentName travels all the way
// through the pb.StepResult sent back to the daemon. A prior bug built
// pb.TokenUsage from only InputTokens/OutputTokens, silently dropping
// AgentName before it ever left the container (cloche-bb79).
func TestSession_ExecuteAgentStep_UsageCarriesAgentName(t *testing.T) {
	dir := t.TempDir()

	mockAgent := filepath.Join(dir, "mock-agent.sh")
	streamJSON := `{"type":"result","subtype":"success","result":"CLOCHE_RESULT:%s:success","usage":{"input_tokens":10,"output_tokens":5}}`
	require.NoError(t, os.WriteFile(mockAgent, []byte(
		"#!/bin/sh\ncat > /dev/null\nprintf '"+streamJSON+"\\n' \"$CLOCHE_RESULT_NONCE\"\n",
	), 0755))

	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "implement",
			StepType:  "agent",
			Config:    map[string]string{"prompt": "Do something.", "agent_command": mockAgent},
			RequestId: "req-usage",
		},
	})
	addr := startFakeServer(t, srv)

	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-usage",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "success", result.Result)
		require.NotNil(t, result.TokenUsage)
		assert.Equal(t, mockAgent, result.TokenUsage.AgentName)
		assert.Equal(t, int64(10), result.TokenUsage.InputTokens)
		assert.Equal(t, int64(5), result.TokenUsage.OutputTokens)
	default:
		t.Fatal("StepResult not received")
	}
}

func TestSession_StepLogStreaming(t *testing.T) {
	// A script step that emits multiple lines.
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "build",
			StepType:  "script",
			Config:    map[string]string{"run": "echo line1; echo line2; echo line3"},
			RequestId: "req-3",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-4",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	// Collect all received log lines.
	var lines []string
	for {
		select {
		case l := <-srv.logs:
			lines = append(lines, l.Line)
		default:
			goto done
		}
	}
done:
	assert.Contains(t, lines, "line1")
	assert.Contains(t, lines, "line2")
	assert.Contains(t, lines, "line3")
}

func TestSession_ResumeFlag(t *testing.T) {
	dir := t.TempDir()

	// Mock agent that records whether -c flag was passed.
	mockAgent := filepath.Join(dir, "mock-agent.sh")
	script := `#!/bin/sh
args="$*"
cat > /dev/null
if echo "$args" | grep -q -- '-c'; then
  echo 'resumed'
else
  echo 'fresh'
fi
echo CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success
`
	require.NoError(t, os.WriteFile(mockAgent, []byte(script), 0755))

	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "implement",
			StepType:  "agent",
			Config:    map[string]string{"prompt": "Do something.", "agent_command": mockAgent},
			RequestId: "req-4",
			Resume:    true,
		},
	})
	addr := startFakeServer(t, srv)

	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-5",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "success", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

func TestSession_MultipleSteps(t *testing.T) {
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "step1",
			StepType:  "script",
			Config:    map[string]string{"run": "echo step1"},
			RequestId: "req-s1",
		},
		{
			StepName:  "step2",
			StepType:  "script",
			Config:    map[string]string{"run": "echo step2"},
			RequestId: "req-s2",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-6",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	// Collect all results.
	var results []*pb.StepResult
	for {
		select {
		case r := <-srv.results:
			results = append(results, r)
		default:
			goto done
		}
	}
done:
	require.Len(t, results, 2)
	assert.Equal(t, "req-s1", results[0].RequestId)
	assert.Equal(t, "success", results[0].Result)
	assert.Equal(t, "req-s2", results[1].RequestId)
	assert.Equal(t, "success", results[1].Result)
}

// TestSession_GRPCStatusWriter_LogForwarding verifies that log lines emitted
// by an adapter's StatusWriter reach the daemon as StepLog messages.
func TestSession_GRPCStatusWriter_LogForwarding(t *testing.T) {
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "build",
			StepType:  "script",
			Config:    map[string]string{"run": "echo 'expected log line'"},
			RequestId: "req-log",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-8",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	var found bool
	for {
		select {
		case l := <-srv.logs:
			if l.Line == "expected log line" {
				found = true
			}
		default:
			goto check
		}
	}
check:
	assert.True(t, found, "expected log line should have been streamed as StepLog")
}

// TestSession_GRPCStatusWriter_UsageForwarding verifies the fix for the
// "Burn N/hr reads 0 while steps are running" bug: a per-turn usage event
// seen mid-stream by the prompt adapter must reach the daemon as a StepLog
// carrying a TokenUsage (piggybacked, not a log Line) before the step's
// StepResult arrives with its own, final usage.
func TestSession_GRPCStatusWriter_UsageForwarding(t *testing.T) {
	dir := t.TempDir()

	mockAgent := filepath.Join(dir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte(
		"#!/bin/sh\ncat > /dev/null\n"+
			`echo '{"type":"assistant","message":{"content":[{"type":"text","text":"working"}],"usage":{"input_tokens":500,"output_tokens":50}}}'`+"\n"+
			`printf '{"type":"result","subtype":"success","result":"CLOCHE_RESULT:%s:success","usage":{"input_tokens":900,"output_tokens":120}}\n' "$CLOCHE_RESULT_NONCE"`+"\n",
	), 0755))

	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "implement",
			StepType:  "agent",
			Config:    map[string]string{"prompt": "Do something.", "agent_command": mockAgent},
			RequestId: "req-usage-stream",
		},
	})
	addr := startFakeServer(t, srv)

	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-usage-stream",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	var foundInterim bool
	for {
		select {
		case l := <-srv.logs:
			if l.Usage != nil && l.Usage.InputTokens == 500 && l.Usage.OutputTokens == 50 {
				foundInterim = true
			}
		default:
			goto check
		}
	}
check:
	assert.True(t, foundInterim, "a running usage total should have streamed as a StepLog before the step completed")

	select {
	case result := <-srv.results:
		require.NotNil(t, result.TokenUsage)
		assert.Equal(t, int64(900), result.TokenUsage.InputTokens, "the final StepResult usage should be the settled total, not the interim one")
		assert.Equal(t, int64(120), result.TokenUsage.OutputTokens)
	default:
		t.Fatal("StepResult not received")
	}
}

// ---------------------------------------------------------------------------
// Poll step tests
// ---------------------------------------------------------------------------

// TestSession_ExecutePollStep_ImmediateDecision verifies that a poll step
// returns the correct wire result when the script emits a marker immediately.
func TestSession_ExecutePollStep_ImmediateDecision(t *testing.T) {
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "gate",
			StepType:  "poll",
			Config:    map[string]string{"poll": "echo 'CLOCHE_RESULT:approved'", "interval": "50ms"},
			RequestId: "req-h1",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-h1",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-h1", result.RequestId)
		assert.Equal(t, "approved", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

// TestSession_ExecutePollStep_PendingThenDecision verifies that the poll step
// keeps polling until the script emits a result marker after several pending responses.
func TestSession_ExecutePollStep_PendingThenDecision(t *testing.T) {
	dir := t.TempDir()

	// Script increments a counter file; emits result marker on the 3rd invocation.
	counterFile := filepath.Join(dir, "counter")
	require.NoError(t, os.WriteFile(counterFile, []byte("0"), 0644))

	scriptPath := filepath.Join(dir, "poll.sh")
	script := `#!/bin/sh
count=$(cat "` + counterFile + `")
count=$((count + 1))
echo "$count" > "` + counterFile + `"
if [ "$count" -ge 3 ]; then
  echo "CLOCHE_RESULT:approved"
fi
`
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0755))

	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "review",
			StepType:  "poll",
			Config:    map[string]string{"poll": scriptPath, "interval": "50ms"},
			RequestId: "req-h2",
		},
	})
	addr := startFakeServer(t, srv)

	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-h2",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-h2", result.RequestId)
		assert.Equal(t, "approved", result.Result)
	default:
		t.Fatal("StepResult not received")
	}

	// Verify the poll was invoked at least 3 times.
	data, err := os.ReadFile(counterFile)
	require.NoError(t, err)
	assert.Contains(t, string(data), "3")
}

// TestSession_ExecutePollStep_FailOnNonZeroExit verifies that a non-zero exit
// without a result marker produces a "fail" result.
func TestSession_ExecutePollStep_FailOnNonZeroExit(t *testing.T) {
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "gate",
			StepType:  "poll",
			Config:    map[string]string{"poll": "exit 1", "interval": "50ms"},
			RequestId: "req-h3",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-h3",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-h3", result.RequestId)
		assert.Equal(t, "fail", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

// TestSession_ExecutePollStep_WireOutputOnNonZeroExit verifies that wire output
// from a non-zero exit is honored over the default "fail".
func TestSession_ExecutePollStep_WireOutputOnNonZeroExit(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "poll.sh")
	script := "#!/bin/sh\necho 'CLOCHE_RESULT:fix'\nexit 1\n"
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0755))

	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "gate",
			StepType:  "poll",
			Config:    map[string]string{"poll": scriptPath, "interval": "50ms"},
			RequestId: "req-h4",
		},
	})
	addr := startFakeServer(t, srv)

	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-h4",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-h4", result.RequestId)
		assert.Equal(t, "fix", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

// TestSession_ExecutePollStep_ContextTimeout verifies that context cancellation
// during a poll step causes the session to exit cleanly without hanging.
// The poll step internally produces a "timeout" result, but the gRPC stream
// may close before the result is sent — so we verify clean exit, not the result.
func TestSession_ExecutePollStep_ContextTimeout(t *testing.T) {
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "gate",
			StepType:  "poll",
			Config:    map[string]string{"poll": "exit 0", "interval": "50ms"},
			RequestId: "req-h5",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-h5",
		WorkDir: dir,
	})

	// Short timeout so the poll step times out quickly.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- sess.Run(ctx) }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("session did not exit within 5s after context cancellation")
	}
}

// TestSession_ExecutePollStep_InvalidInterval verifies that an invalid interval
// produces a "fail" result (the error path sets result to "fail").
func TestSession_ExecutePollStep_InvalidInterval(t *testing.T) {
	srv := newFakeServer([]*pb.ExecuteStep{
		{
			StepName:  "gate",
			StepType:  "poll",
			Config:    map[string]string{"poll": "echo ok", "interval": "not-a-duration"},
			RequestId: "req-h6",
		},
	})
	addr := startFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-h6",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-h6", result.RequestId)
		assert.Equal(t, "fail", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

// parkingFakeServer sends a single ExecuteStep, waits for StepStarted, then
// sends ParkStep instead of waiting for the step to finish on its own —
// exercising cloche-agent's ParkStep handling (kill the subprocess, reply
// with the reserved "parked" result).
type parkingFakeServer struct {
	pb.UnimplementedClocheServiceServer
	step    *pb.ExecuteStep
	results chan *pb.StepResult
}

func (f *parkingFakeServer) AgentSession(stream pb.ClocheService_AgentSessionServer) error {
	msg, err := stream.Recv()
	if err != nil {
		return err
	}
	if _, ok := msg.Payload.(*pb.AgentMessage_Ready); !ok {
		return nil
	}

	if err := stream.Send(&pb.DaemonMessage{
		Payload: &pb.DaemonMessage_ExecuteStep{ExecuteStep: f.step},
	}); err != nil {
		return err
	}

	for {
		agentMsg, err := stream.Recv()
		if err != nil {
			return err
		}
		switch p := agentMsg.Payload.(type) {
		case *pb.AgentMessage_StepStarted:
			// The step has started; park it instead of waiting for it to
			// finish on its own.
			if err := stream.Send(&pb.DaemonMessage{
				Payload: &pb.DaemonMessage_ParkStep{ParkStep: &pb.ParkStep{StepName: p.StepStarted.StepName}},
			}); err != nil {
				return err
			}
		case *pb.AgentMessage_StepResult:
			f.results <- p.StepResult
			return stream.Send(&pb.DaemonMessage{Payload: &pb.DaemonMessage_Shutdown{Shutdown: &pb.Shutdown{}}})
		}
	}
}

func startParkingFakeServer(t *testing.T, srv *parkingFakeServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := grpc.NewServer()
	pb.RegisterClocheServiceServer(s, srv)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(func() { s.Stop() })
	return lis.Addr().String()
}

// TestSession_ParkStepKillsSubprocessAndReportsParked verifies that a
// ParkStep DaemonMessage kills the in-progress step subprocess and the agent
// replies with the reserved "parked" StepResult instead of "fail".
func TestSession_ParkStepKillsSubprocessAndReportsParked(t *testing.T) {
	srv := &parkingFakeServer{
		step: &pb.ExecuteStep{
			StepName:  "long-running",
			StepType:  "script",
			Config:    map[string]string{"run": "sleep 30"},
			RequestId: "req-park-1",
		},
		results: make(chan *pb.StepResult, 1),
	}
	addr := startParkingFakeServer(t, srv)

	dir := t.TempDir()
	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-park-1",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	start := time.Now()
	err := sess.Run(ctx)
	require.NoError(t, err)
	elapsed := time.Since(start)

	// The subprocess (sleep 30) must actually have been killed, not left to
	// run to completion.
	assert.Less(t, elapsed, 10*time.Second, "ParkStep should kill the subprocess well before its natural completion")

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-park-1", result.RequestId)
		assert.Equal(t, "parked", result.Result)
	default:
		t.Fatal("StepResult not received")
	}
}

func startLLMParkingFakeServer(t *testing.T, srv *llmParkingFakeServer) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := grpc.NewServer()
	pb.RegisterClocheServiceServer(s, srv)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(func() { s.Stop() })
	return lis.Addr().String()
}

// llmParkingFakeServer is like parkingFakeServer, but waits to observe a
// specific StepLog line before parking the step. This lets a test kill an
// agent step deterministically after it has produced some output, instead of
// racing ParkStep against the mock agent subprocess's first write.
type llmParkingFakeServer struct {
	pb.UnimplementedClocheServiceServer
	step        *pb.ExecuteStep
	awaitedLine string
	results     chan *pb.StepResult
}

func (f *llmParkingFakeServer) AgentSession(stream pb.ClocheService_AgentSessionServer) error {
	msg, err := stream.Recv()
	if err != nil {
		return err
	}
	if _, ok := msg.Payload.(*pb.AgentMessage_Ready); !ok {
		return nil
	}

	if err := stream.Send(&pb.DaemonMessage{
		Payload: &pb.DaemonMessage_ExecuteStep{ExecuteStep: f.step},
	}); err != nil {
		return err
	}

	for {
		agentMsg, err := stream.Recv()
		if err != nil {
			return err
		}
		switch p := agentMsg.Payload.(type) {
		case *pb.AgentMessage_StepLog:
			if p.StepLog.Line == f.awaitedLine {
				if err := stream.Send(&pb.DaemonMessage{
					Payload: &pb.DaemonMessage_ParkStep{ParkStep: &pb.ParkStep{StepName: p.StepLog.StepName}},
				}); err != nil {
					return err
				}
			}
		case *pb.AgentMessage_StepResult:
			f.results <- p.StepResult
			return stream.Send(&pb.DaemonMessage{Payload: &pb.DaemonMessage_Shutdown{Shutdown: &pb.Shutdown{}}})
		}
	}
}

// TestSession_ParkedAgentStepPersistsPartialLLMOutput verifies that an agent
// (prompt) step killed mid-flight (via ParkStep, exercising the same
// subprocess-kill path as a timeout/abort/container stop) leaves its partial
// transcript behind in llm-<step>.log and full.log, instead of the old
// behavior where nothing was ever persisted for a step that never reached
// its own post-completion log harvest.
func TestSession_ParkedAgentStepPersistsPartialLLMOutput(t *testing.T) {
	dir := t.TempDir()

	// A mock agent that streams a recognizable line then hangs until killed.
	mockAgent := filepath.Join(dir, "mock-agent.sh")
	// The final command uses "exec" so it replaces the shell process in place
	// (rather than running as a forked child); otherwise a killed parent shell
	// would leave the orphaned sleep still holding the stdout pipe open, and
	// the scanner reading it would never see EOF.
	script := "#!/bin/sh\n" +
		"cat > /dev/null\n" +
		"echo '{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"partial transcript line\"}]}}'\n" +
		"exec sleep 30\n"
	require.NoError(t, os.WriteFile(mockAgent, []byte(script), 0755))

	srv := &llmParkingFakeServer{
		step: &pb.ExecuteStep{
			StepName:  "implement",
			StepType:  "agent",
			Config:    map[string]string{"prompt": "Do something.", "agent_command": mockAgent},
			RequestId: "req-park-2",
		},
		awaitedLine: "partial transcript line",
		results:     make(chan *pb.StepResult, 1),
	}
	addr := startLLMParkingFakeServer(t, srv)

	sess := agent.NewSession(agent.SessionConfig{
		Addr:    addr,
		RunID:   "run-park-2",
		WorkDir: dir,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := sess.Run(ctx)
	require.NoError(t, err)

	select {
	case result := <-srv.results:
		assert.Equal(t, "req-park-2", result.RequestId)
		assert.Equal(t, "parked", result.Result)
	default:
		t.Fatal("StepResult not received")
	}

	llmLog, err := os.ReadFile(filepath.Join(dir, ".cloche", "output", "llm-implement.log"))
	require.NoError(t, err, "llm-implement.log should exist even though the step was killed mid-flight")
	assert.Contains(t, string(llmLog), "partial transcript line")

	fullLog, err := os.ReadFile(filepath.Join(dir, ".cloche", "output", "full.log"))
	require.NoError(t, err, "full.log should exist even though the step was killed mid-flight")
	assert.Contains(t, string(fullLog), "partial transcript line")
	assert.Contains(t, string(fullLog), "[llm]")
}

// verifyGRPC ensures the test binary can import grpc without issue.
func init() {
	_ = grpc.WithTransportCredentials(insecure.NewCredentials())
}

// TestSession_ExecuteAgentStep_SetsPrevOutput: the prompt an agent step gets
// carries the log of the first candidate predecessor that has one.
func TestSession_ExecuteAgentStep_SetsPrevOutput(t *testing.T) {
	dir := t.TempDir()
	outDir := filepath.Join(dir, ".cloche", "output")
	require.NoError(t, os.MkdirAll(outDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(outDir, "second.log"), []byte("SECOND-LOG\n"), 0644))

	captured := filepath.Join(dir, "stdin.txt")
	mockAgent := filepath.Join(dir, "mock-agent.sh")
	require.NoError(t, os.WriteFile(mockAgent, []byte("#!/bin/sh\ncat > "+captured+"\necho CLOCHE_RESULT:$CLOCHE_RESULT_NONCE:success\n"), 0755))

	srv := newFakeServer([]*pb.ExecuteStep{{
		StepName:     "fix",
		StepType:     "agent",
		Config:       map[string]string{"prompt": "Prev: {{ $prev_output }}", "agent_command": mockAgent},
		RequestId:    "req-prev",
		PrevStepName: "first,second",
		PrevStepKind: "script,script",
	}})
	addr := startFakeServer(t, srv)
	sess := agent.NewSession(agent.SessionConfig{Addr: addr, RunID: "run-prev", WorkDir: dir})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, sess.Run(ctx))

	got, err := os.ReadFile(captured)
	require.NoError(t, err)
	assert.Contains(t, string(got), "SECOND-LOG")
}
