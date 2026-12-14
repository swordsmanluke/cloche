package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/agents/generic"
	"github.com/swordsmanluke/cloche/internal/adapters/agents/prompt"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/protocol"
	"github.com/swordsmanluke/cloche/internal/stepinput"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// SessionConfig holds configuration for the bidirectional session handler.
type SessionConfig struct {
	Addr      string // daemon gRPC address (CLOCHE_ADDR)
	RunID     string
	AttemptID string
	TaskID    string
	WorkDir   string
}

// Session handles the bidirectional AgentSession gRPC stream.
// It connects to the daemon, sends AgentReady, then loops receiving
// ExecuteStep commands, dispatching them to the appropriate adapter
// and streaming results back.
type Session struct {
	cfg            SessionConfig
	stepLogOffsets map[string]int64 // tracks bytes already written to full.log per step
	// sendInput reports a step's input to the daemon (set up in Run once the
	// stream exists; see domain.StepInput).
	sendInput func(stepName string, kind domain.StepInputKind, content string)
}

// kvKeys lists the KV keys visible to this run's steps, for recording which
// `cloche get` lookups a script step could make. Best-effort: an error just
// yields no keys.
func (s *Session) kvKeys(kv pb.ClocheServiceClient) []string {
	if kv == nil || s.cfg.TaskID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := kv.ListContextKeys(ctx, &pb.ListContextKeysRequest{
		TaskId: s.cfg.TaskID, AttemptId: s.cfg.AttemptID, RunId: s.cfg.RunID,
	})
	if err != nil {
		return nil
	}
	return resp.Keys
}

// NewSession creates a new Session with the given config.
func NewSession(cfg SessionConfig) *Session {
	return &Session{cfg: cfg}
}

// Run connects to the daemon, opens the AgentSession stream, sends
// AgentReady, and handles commands until a Shutdown is received or
// the context is cancelled.
func (s *Session) Run(ctx context.Context) error {
	conn, err := grpc.NewClient(s.cfg.Addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("dialing daemon at %s: %w", s.cfg.Addr, err)
	}
	defer conn.Close()

	client := pb.NewClocheServiceClient(conn)
	stream, err := client.AgentSession(ctx)
	if err != nil {
		return fmt.Errorf("opening AgentSession: %w", err)
	}

	// Send AgentReady to signal the daemon we are up. RunId identifies this
	// agent to the pool. Always use the container's hostname, which Docker sets
	// to the short container ID so the pool can match via prefix lookup.
	runID, _ := os.Hostname()
	if err := stream.Send(&pb.AgentMessage{
		Payload: &pb.AgentMessage_Ready{
			Ready: &pb.AgentReady{
				RunId:     runID,
				AttemptId: s.cfg.AttemptID,
			},
		},
	}); err != nil {
		return fmt.Errorf("sending AgentReady: %w", err)
	}

	// Unified log for this session.
	ulog, err := logstream.New(s.cfg.WorkDir)
	if err != nil {
		return fmt.Errorf("creating unified log: %w", err)
	}
	defer ulog.Close()

	// Thread-safe send over the stream.
	var sendMu sync.Mutex
	send := func(msg *pb.AgentMessage) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(msg)
	}

	// currentLLMStep names the agent (prompt) step currently streaming output,
	// so grpcStatusWriter knows which MsgLog lines are llm output to persist
	// incrementally (see appendLLMLogLine) rather than "" when no agent step
	// is in flight (e.g. a script step's live lines, which are persisted in
	// one shot by sessionLogStepOutput once the step completes).
	var currentLLMStep atomic.Value
	currentLLMStep.Store("")

	// grpcStatusWriter translates StatusWriter MsgLog entries into StepLog gRPC messages.
	gsw := newGRPCStatusWriter(send, ulog, s.cfg.WorkDir, &currentLLMStep)
	sw := protocol.NewStatusWriter(gsw)

	// Set up adapters, wiring them to the gRPC status writer for live log streaming.
	// OutputDir is pinned to the workspace's .cloche/output: that layout is the
	// container's public surface (daemon extraction, feedback flag, this
	// session's own streaming offsets), and it is already isolated per run
	// because each run gets a fresh container. Without the pin the adapters
	// would derive a per-attempt dir from TaskID/AttemptID, where none of the
	// container-side readers look.
	containerOutputDir := filepath.Join(s.cfg.WorkDir, ".cloche", "output")

	genericAdapter := generic.New()
	genericAdapter.RunID = s.cfg.RunID
	genericAdapter.OutputDir = containerOutputDir
	genericAdapter.StatusWriter = sw

	promptAdapter := prompt.New()
	promptAdapter.RunID = s.cfg.RunID
	promptAdapter.TaskID = s.cfg.TaskID
	promptAdapter.AttemptID = s.cfg.AttemptID
	promptAdapter.OutputDir = containerOutputDir
	promptAdapter.StatusWriter = sw

	// Apply agent command override from environment.
	if cmd, ok := os.LookupEnv("CLOCHE_AGENT_COMMAND"); ok {
		promptAdapter.Commands = prompt.ParseCommands(cmd)
	}

	// KV client reuses the existing connection.
	kvClient := pb.NewClocheServiceClient(conn)

	// Wire the real KVReader so {{ $var }} directives can resolve KV-store values.
	promptAdapter.KV = &grpcKVReader{
		client:    kvClient,
		taskID:    s.cfg.TaskID,
		attemptID: s.cfg.AttemptID,
		runID:     s.cfg.RunID,
	}
	promptAdapter.KVWriter = &grpcKVWriter{
		client:    kvClient,
		taskID:    s.cfg.TaskID,
		attemptID: s.cfg.AttemptID,
		runID:     s.cfg.RunID,
	}

	// Report each step's input to the daemon before it runs (recorded as run
	// metadata, see domain.StepInput): the rendered prompt for agent steps,
	// a command/environment summary for script steps. Poll steps report
	// theirs from executePollStep.
	sendInput := func(stepName string, kind domain.StepInputKind, content string) {
		_ = send(&pb.AgentMessage{
			Payload: &pb.AgentMessage_StepInput{
				StepInput: &pb.StepInput{StepName: stepName, Kind: string(kind), Content: content},
			},
		})
	}
	promptAdapter.OnInput = func(stepName, fullPrompt string) {
		sendInput(stepName, domain.StepInputPrompt, fullPrompt)
	}
	genericAdapter.OnInput = func(stepName, command string, env []string) {
		sendInput(stepName, domain.StepInputScript, stepinput.Script(command, env, s.kvKeys(kvClient)))
	}
	s.sendInput = sendInput

	// Per-step context for cancellation support.
	var stepMu sync.Mutex
	var stepCancel context.CancelFunc
	var stepParked atomic.Bool

	for {
		msg, err := stream.Recv()
		if err != nil {
			// The daemon propagates our context's deadline to its own handler
			// (via the grpc-timeout header), so a step that times out locally
			// can also cause the server to independently tear down the stream
			// around the same instant. Under scheduling delays, the resulting
			// RST_STREAM can reach us fractionally before our local ctx.Err()
			// flips non-nil, so also treat Canceled/DeadlineExceeded status
			// codes as the expected, clean-exit teardown.
			code := status.Code(err)
			if ctx.Err() != nil || code == codes.Canceled || code == codes.DeadlineExceeded {
				return nil // context cancelled, clean exit
			}
			return fmt.Errorf("receiving from AgentSession: %w", err)
		}

		switch payload := msg.Payload.(type) {
		case *pb.DaemonMessage_ExecuteStep:
			cmd := payload.ExecuteStep

			stepCtx, cancel := context.WithCancel(ctx)
			stepParked.Store(false)
			stepMu.Lock()
			if stepCancel != nil {
				// Safety: cancel any previously active step (shouldn't happen per protocol).
				stepCancel()
			}
			stepCancel = cancel
			stepMu.Unlock()

			// Execute in a goroutine so we can receive StepCancelled/ParkStep concurrently.
			go func(c *pb.ExecuteStep, sCtx context.Context, sCancel context.CancelFunc) {
				defer sCancel()
				s.executeStep(sCtx, c, genericAdapter, promptAdapter, kvClient, ulog, send, &stepParked, &currentLLMStep)
			}(cmd, stepCtx, cancel)

		case *pb.DaemonMessage_StepCancelled:
			stepMu.Lock()
			if stepCancel != nil {
				log.Printf("agent: cancelling step (request_id=%s)", payload.StepCancelled.RequestId)
				stepCancel()
			}
			stepMu.Unlock()

		case *pb.DaemonMessage_ParkStep:
			stepParked.Store(true)
			stepMu.Lock()
			if stepCancel != nil {
				log.Printf("agent: parking step %q (park requested)", payload.ParkStep.StepName)
				stepCancel()
			}
			stepMu.Unlock()

		case *pb.DaemonMessage_Shutdown:
			log.Printf("agent: received Shutdown from daemon, exiting")
			stepMu.Lock()
			if stepCancel != nil {
				stepCancel()
			}
			stepMu.Unlock()
			return nil

		default:
			// Ignore unrecognised messages (HostWorkflowResult etc.).
		}
	}
}

// executeStep runs a single step as directed by an ExecuteStep command,
// streaming StepStarted, StepLog, and StepResult messages back to the daemon.
func (s *Session) executeStep(
	ctx context.Context,
	cmd *pb.ExecuteStep,
	genericAdapter *generic.Adapter,
	promptAdapter *prompt.Adapter,
	kvClient pb.ClocheServiceClient,
	ulog *logstream.Writer,
	send func(*pb.AgentMessage) error,
	parked *atomic.Bool,
	currentLLMStep *atomic.Value,
) {
	// Signal step start.
	_ = send(&pb.AgentMessage{
		Payload: &pb.AgentMessage_StepStarted{
			StepStarted: &pb.StepStarted{
				RequestId: cmd.RequestId,
				StepName:  cmd.StepName,
			},
		},
	})

	step := &domain.Step{
		Name:   cmd.StepName,
		Type:   domain.StepType(cmd.StepType),
		Config: cmd.Config,
	}
	// Step logs stay where steps and prompts expect them; each call's share is
	// also kept apart, and must be in place before the result is sent.
	keepCallLogs := logstream.StartCallLogs(filepath.Join(s.cfg.WorkDir, ".cloche", "output"), cmd.Config, cmd.StepName)

	// Apply per-step agent overrides from config.
	if agentCmd := cmd.Config["agent_command"]; agentCmd != "" {
		promptAdapter.Commands = prompt.ParseCommands(agentCmd)
	}
	if agentArgs := cmd.Config["agent_args"]; agentArgs != "" {
		promptAdapter.ExplicitArgs = strings.Fields(agentArgs)
	}

	// {{ $prev_output }}: the log of the predecessor the daemon named.
	promptAdapter.PrevOutput = loadFirstPrevOutput(
		filepath.Join(s.cfg.WorkDir, ".cloche", "output"),
		prompt.DecodePrevCandidates(cmd.PrevStepName, cmd.PrevStepKind), prompt.MaxPrevOutputBytes)

	// Handle conversation resume flag.
	if cmd.Resume {
		promptAdapter.ResumeConversation = true
		defer func() { promptAdapter.ResumeConversation = false }()
	}

	// Skip check: if the step declares a skip command, run it first.
	// Exit 0 → skip the step; non-zero / timeout → run normally.
	if skipCmd, hasSkip := cmd.Config["skip"]; hasSkip && skipCmd != "" {
		if wire, skipped := s.runSkipScript(ctx, skipCmd, cmd.StepName, ulog); skipped {
			var tokenUsage *pb.TokenUsage
			keepCallLogs()
			_ = send(&pb.AgentMessage{
				Payload: &pb.AgentMessage_StepResult{
					StepResult: &pb.StepResult{
						RequestId:  cmd.RequestId,
						Result:     wire,
						Skipped:    true,
						TokenUsage: tokenUsage,
					},
				},
			})
			return
		}
	}

	var sr domain.StepResult
	var execErr error

	switch step.Type {
	case domain.StepTypeScript:
		sr, execErr = genericAdapter.Execute(ctx, step, s.cfg.WorkDir)
		s.sessionLogStepOutput(s.cfg.WorkDir, step.Name, ulog, logstream.TypeScript)
	case domain.StepTypeAgent:
		if _, ok := step.Config["run"]; ok {
			sr, execErr = genericAdapter.Execute(ctx, step, s.cfg.WorkDir)
			s.sessionLogStepOutput(s.cfg.WorkDir, step.Name, ulog, logstream.TypeScript)
		} else {
			// Mark this step as the one streaming llm output so grpcStatusWriter's
			// processLine persists each line to full.log and llm-<step>.log as it
			// arrives (see appendLLMLogLine), instead of only writing a snapshot
			// once Execute returns — a step killed mid-flight (timeout, abort,
			// container stop) never reaches that point, so it left zero llm
			// output behind under the old post-completion-only harvest.
			currentLLMStep.Store(step.Name)
			sr, execErr = promptAdapter.Execute(ctx, step, s.cfg.WorkDir)
			currentLLMStep.Store("")
		}
	case domain.StepTypePoll:
		sr, execErr = s.executePollStep(ctx, step, s.cfg.WorkDir)
		s.sessionLogStepOutput(s.cfg.WorkDir, step.Name, ulog, logstream.TypeScript)
	default:
		execErr = fmt.Errorf("unknown step type: %s", step.Type)
	}

	// Record step result in KV store.
	if execErr == nil && sr.Result != "" && kvClient != nil && s.cfg.TaskID != "" {
		key := fmt.Sprintf("session:%s:result", step.Name)
		rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, _ = kvClient.SetContextKey(rCtx, &pb.SetContextKeyRequest{
			TaskId:    s.cfg.TaskID,
			AttemptId: s.cfg.AttemptID,
			RunId:     s.cfg.RunID,
			Key:       key,
			Value:     sr.Result,
		})
	}

	// Determine final result and send StepResult. A ParkStep signal overrides
	// whatever the adapter returned (typically a context-cancellation error,
	// since parking kills the step subprocess) with the reserved "parked"
	// result so the daemon suspends the run instead of failing it.
	result := sr.Result
	if parked != nil && parked.Load() {
		result = domain.StepParked
	} else if execErr != nil {
		if result == "" {
			result = "fail"
		}
		log.Printf("agent: step %q error: %v", cmd.StepName, execErr)
	}

	var tokenUsage *pb.TokenUsage
	if sr.Usage != nil {
		tokenUsage = &pb.TokenUsage{
			InputTokens:  sr.Usage.InputTokens,
			OutputTokens: sr.Usage.OutputTokens,
			AgentName:    sr.Usage.AgentName,
		}
	}

	keepCallLogs()
	_ = send(&pb.AgentMessage{
		Payload: &pb.AgentMessage_StepResult{
			StepResult: &pb.StepResult{
				RequestId:  cmd.RequestId,
				Result:     result,
				TokenUsage: tokenUsage,
			},
		},
	})
}

// loadFirstPrevOutput returns the output of the first candidate whose log
// exists in outputDir (see loadPrevOutput), or "" when none does.
func loadFirstPrevOutput(outputDir string, cands []prompt.PrevCandidate, maxBytes int) string {
	for _, c := range cands {
		if !prevLogExists(outputDir, c.Name) {
			continue
		}
		return loadPrevOutput(outputDir, c.Name, c.Kind, maxBytes)
	}
	return ""
}

func prevLogExists(outputDir, name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return false
	}
	_, err := os.Stat(filepath.Join(outputDir, name+".log"))
	return err == nil
}

// loadPrevOutput returns the text of the named predecessor's log in outputDir,
// condensed and capped for a prompt (see prompt.CondensePrevOutput). It is
// empty when there is no predecessor, the log is missing, or name is not a
// plain step name (it must not reach outside outputDir).
func loadPrevOutput(outputDir, name string, kind prompt.PrevKind, maxBytes int) string {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(outputDir, name+".log"))
	if err != nil {
		return ""
	}
	return prompt.CondensePrevOutput(data, kind, maxBytes)
}

// sessionLogStepOutput reads the per-step log file and writes only new bytes
// (since the last call for this step) to the unified log. This ensures each
// iteration's output appears exactly once in full.log even when the step log
// accumulates across multiple loop iterations.
func (s *Session) sessionLogStepOutput(workDir, stepName string, ulog *logstream.Writer, typ logstream.EntryType) {
	logPath := filepath.Join(workDir, ".cloche", "output", stepName+".log")
	data, err := os.ReadFile(logPath)
	if err != nil || len(data) == 0 {
		return
	}
	if s.stepLogOffsets == nil {
		s.stepLogOffsets = make(map[string]int64)
	}
	offset := s.stepLogOffsets[stepName]
	if offset > int64(len(data)) {
		// The step rewrote its log shorter than before: read it from the start.
		offset = 0
	}
	newData := data[offset:]
	if len(newData) == 0 {
		return
	}
	ulog.Log(typ, string(newData))
	s.stepLogOffsets[stepName] = int64(len(data))
}

// appendLLMLogLine appends a single line of extracted agent output to
// llm-<stepName>.log immediately, so that a step killed mid-flight (timeout,
// abort, container stop) leaves its partial transcript on disk. This replaces
// the old sessionCopyToLLMLog, which only ever ran once promptAdapter.Execute
// returned — a point a killed step never reaches.
func appendLLMLogLine(workDir, stepName, line string) {
	outputDir := filepath.Join(workDir, ".cloche", "output")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(outputDir, "llm-"+stepName+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintln(f, line)
}

// executePollStep runs a poll step inside the container using a standalone
// polling loop. Modeled on the host executor's executePollStepStandalone.
func (s *Session) executePollStep(ctx context.Context, step *domain.Step, workDir string) (domain.StepResult, error) {
	intervalStr := step.Config["interval"]
	if s.sendInput != nil {
		s.sendInput(step.Name, domain.StepInputPoll, stepinput.Poll(intervalStr, step.Config["poll"]))
	}
	interval, err := time.ParseDuration(intervalStr)
	if err != nil {
		return domain.StepResult{}, fmt.Errorf("poll step %q: invalid interval %q: %w", step.Name, intervalStr, err)
	}

	// Maximum time allowed for a single invocation before the step is failed.
	maxInvocationTime := 4 * interval

	const defaultCheckInterval = 30 * time.Second
	checkInterval := defaultCheckInterval
	if interval < checkInterval {
		checkInterval = interval / 2
		if checkInterval < time.Second {
			checkInterval = time.Second
		}
	}

	type pollResult struct {
		result string
		err    error
	}

	// Buffered so the goroutine never blocks if we exit early.
	pollCh := make(chan pollResult, 1)
	invocationRunning := false
	var invocationStart time.Time

	// Set last poll to interval ago so the first poll fires immediately.
	lastPoll := time.Now().Add(-interval)

	for {
		now := time.Now()

		if invocationRunning {
			select {
			case pr := <-pollCh:
				invocationRunning = false
				lastPoll = now
				if pr.err != nil {
					return domain.StepResult{}, pr.err
				}
				if pr.result != "" {
					return domain.StepResult{Result: pr.result}, nil
				}
				// Empty result = pending; keep polling.
			default:
				// Still running — check for 4× overage.
				elapsed := now.Sub(invocationStart)
				if elapsed > maxInvocationTime {
					log.Printf("poll step %q: invocation running for %v (>4× interval %v), failing step",
						step.Name, elapsed.Round(time.Second), interval)
					return domain.StepResult{Result: "fail"}, nil
				}
			}
		} else if now.Sub(lastPoll) >= interval {
			// Time to start a new poll invocation.
			invocationRunning = true
			invocationStart = now
			log.Printf("poll step %q: polling (last=%s interval=%s)", step.Name, lastPoll.Format(time.RFC3339), interval)
			go func() {
				r, pollErr := runPollCommand(ctx, step.Config["poll"], step.Name, s.cfg.RunID, workDir)
				pollCh <- pollResult{result: r, err: pollErr}
			}()
		}

		select {
		case <-ctx.Done():
			return domain.StepResult{Result: "timeout"}, nil
		case <-time.After(checkInterval):
		}
	}
}

// runPollCommand runs a single invocation of a poll step's polling script.
// Returns the result name (empty if pending) and any error.
func runPollCommand(ctx context.Context, pollCmd, stepName, runID, workDir string) (string, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", pollCmd)
	cmd.Dir = workDir

	var baseEnv []string
	for _, ev := range os.Environ() {
		if !strings.HasPrefix(ev, "CLOCHE_RUN_ID=") {
			baseEnv = append(baseEnv, ev)
		}
	}
	cmd.Env = append(baseEnv,
		"CLOCHE_PROJECT_DIR="+workDir,
	)
	if runID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_RUN_ID="+runID)
	}

	output, err := cmd.CombinedOutput()
	markerResult, cleanOutput, found := protocol.ExtractResult(output)

	// Append cleaned output to log file, preserving history across poll invocations.
	outputDir := filepath.Join(workDir, ".cloche", "output")
	if mkErr := os.MkdirAll(outputDir, 0755); mkErr == nil {
		f, fErr := os.OpenFile(filepath.Join(outputDir, stepName+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if fErr == nil {
			_, _ = f.Write(cleanOutput)
			_ = f.Close()
		}
	}

	if err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			if found {
				return markerResult, nil
			}
			return "fail", nil
		}
		return "", err
	}

	if found {
		return markerResult, nil
	}
	// Exit 0, no marker: pending.
	return "", nil
}

// agentSkipTimeout is the maximum time a skip script is allowed to run in the
// container before it is killed and the step proceeds normally.
const agentSkipTimeout = 90 * time.Second

// runSkipScript runs a skip shell command inside the container. It returns
// (wire, true) when the step should be skipped, or ("", false) when the step
// should run normally. Any failure (non-zero exit, timeout, crash) returns false.
func (s *Session) runSkipScript(ctx context.Context, skipCmd, stepName string, ulog *logstream.Writer) (string, bool) {
	skipCtx, cancel := context.WithTimeout(ctx, agentSkipTimeout)
	defer cancel()

	cmd := exec.CommandContext(skipCtx, "sh", "-c", skipCmd)
	cmd.Dir = s.cfg.WorkDir

	var baseEnv []string
	for _, ev := range os.Environ() {
		if !strings.HasPrefix(ev, "CLOCHE_RUN_ID=") {
			baseEnv = append(baseEnv, ev)
		}
	}
	cmd.Env = append(baseEnv, "CLOCHE_PROJECT_DIR="+s.cfg.WorkDir)
	if s.cfg.RunID != "" {
		cmd.Env = append(cmd.Env, "CLOCHE_RUN_ID="+s.cfg.RunID)
	}

	output, err := cmd.CombinedOutput()
	markerResult, cleanOutput, found := protocol.ExtractResult(output)

	// Capture skip output to step.<name>.skip.log.
	outputDir := filepath.Join(s.cfg.WorkDir, ".cloche", "output")
	if mkErr := os.MkdirAll(outputDir, 0755); mkErr == nil {
		f, fErr := os.OpenFile(filepath.Join(outputDir, stepName+".skip.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if fErr == nil {
			_, _ = f.Write(cleanOutput)
			_ = f.Close()
		}
	}

	if err != nil {
		return "", false
	}

	wire := "success"
	if found {
		wire = markerResult
	}
	return wire, true
}

// grpcKVReader adapts a ClocheServiceClient into the prompt.KVReader port.
// It is bound to a specific task/attempt/run triple at construction time.
type grpcKVReader struct {
	client    pb.ClocheServiceClient
	taskID    string
	attemptID string
	runID     string
}

func (g *grpcKVReader) Get(ctx context.Context, key string) (string, bool, error) {
	resp, err := g.client.GetContextKey(ctx, &pb.GetContextKeyRequest{
		TaskId:    g.taskID,
		AttemptId: g.attemptID,
		RunId:     g.runID,
		Key:       key,
	})
	if err != nil {
		return "", false, fmt.Errorf("GetContextKey %q: %w", key, err)
	}
	return resp.Value, resp.Found, nil
}

// grpcKVWriter adapts a ClocheServiceClient into the prompt.KVWriter port.
// It is bound to a specific task/attempt/run triple at construction time.
type grpcKVWriter struct {
	client    pb.ClocheServiceClient
	taskID    string
	attemptID string
	runID     string
}

func (g *grpcKVWriter) Set(ctx context.Context, key, value string) error {
	_, err := g.client.SetContextKey(ctx, &pb.SetContextKeyRequest{
		TaskId:    g.taskID,
		AttemptId: g.attemptID,
		RunId:     g.runID,
		Key:       key,
		Value:     value,
	})
	if err != nil {
		return fmt.Errorf("SetContextKey %q: %w", key, err)
	}
	return nil
}

// grpcStatusWriter is an io.Writer that buffers lines from a protocol.StatusWriter
// and forwards MsgLog entries to the daemon as StepLog gRPC messages. It also
// persists llm MsgLog lines incrementally (full.log + llm-<step>.log) as they
// arrive, so a killed step's partial transcript survives on disk even though
// the step never returns to run its own post-completion log harvest.
type grpcStatusWriter struct {
	send           func(*pb.AgentMessage) error
	ulog           *logstream.Writer
	workDir        string
	currentLLMStep *atomic.Value // string; name of the step currently streaming llm output, "" if none
	buf            []byte
}

func newGRPCStatusWriter(send func(*pb.AgentMessage) error, ulog *logstream.Writer, workDir string, currentLLMStep *atomic.Value) *grpcStatusWriter {
	return &grpcStatusWriter{send: send, ulog: ulog, workDir: workDir, currentLLMStep: currentLLMStep}
}

// Write buffers incoming bytes and processes complete newline-terminated JSON lines.
func (w *grpcStatusWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		idx := bytes.IndexByte(w.buf, '\n')
		if idx < 0 {
			break
		}
		line := w.buf[:idx]
		w.buf = w.buf[idx+1:]
		w.processLine(line)
	}
	return len(p), nil
}

// processLine parses a single JSON-encoded StatusMessage and, if it is a
// MsgLog or MsgUsage entry, sends a corresponding StepLog message over the
// gRPC stream (usage piggybacks on StepLog via its optional Usage field
// rather than a Line, since it's not a log line).
func (w *grpcStatusWriter) processLine(line []byte) {
	if len(bytes.TrimSpace(line)) == 0 {
		return
	}
	var msg protocol.StatusMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return
	}
	switch msg.Type {
	case protocol.MsgLog:
		if step, _ := w.currentLLMStep.Load().(string); step != "" && step == msg.StepName {
			if w.ulog != nil {
				w.ulog.Log(logstream.TypeLLM, msg.Message)
			}
			appendLLMLogLine(w.workDir, msg.StepName, msg.Message)
		}
		_ = w.send(&pb.AgentMessage{
			Payload: &pb.AgentMessage_StepLog{
				StepLog: &pb.StepLog{
					StepName:  msg.StepName,
					Line:      msg.Message,
					Timestamp: msg.Timestamp.UnixNano(),
				},
			},
		})
	case protocol.MsgUsage:
		_ = w.send(&pb.AgentMessage{
			Payload: &pb.AgentMessage_StepLog{
				StepLog: &pb.StepLog{
					StepName:  msg.StepName,
					Timestamp: msg.Timestamp.UnixNano(),
					Usage: &pb.TokenUsage{
						InputTokens:  msg.InputTokens,
						OutputTokens: msg.OutputTokens,
						AgentName:    msg.AgentName,
					},
				},
			},
		})
	}
}
