package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/logstream"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// agentReadyTimeoutDefault is the maximum time SessionFor waits for an
// in-container agent to send AgentReady before tearing down the container
// and returning a fast failure.
const agentReadyTimeoutDefault = 2 * time.Minute

// requestCounter is used to generate unique request IDs for step dispatch.
var requestCounter atomic.Int64

// generateRequestID returns a unique string ID for an ExecuteStep request.
func generateRequestID() string {
	return fmt.Sprintf("req-%d-%d", requestCounter.Add(1), rand.Int63n(1<<32))
}

// ContainerSession holds the container ID for a running agent container and
// the gRPC send function for dispatching steps to the in-container agent.
type ContainerSession struct {
	ContainerID string

	// seed is what the container's /workspace was pushed from when this daemon
	// started it. Nil for a container started from a committed image.
	seed *ports.PushSeed

	// locked/hostProjectDir are set for locked-down (DRA) containers so the
	// writable paths can be copied back to the host when the attempt ends.
	locked         *ports.LockedConfig
	hostProjectDir string

	mu      sync.Mutex
	send    func(*pb.DaemonMessage) error
	pending map[string]chan *pb.StepResult
	stepIDs map[string]string // step name → call path it was last sent under
	// polling signals, per pending poll step name, that the agent has begun
	// polling (see ContainerPool.NotifyPolling).
	polling map[string]chan struct{}

	// exitedCh is closed once the container has exited on its own (not
	// through CleanupAttempt); exitErr then says how, with its last output.
	// A pending or later ExecuteStep fails at once instead of waiting for a
	// result an exited agent can never send — the agent's gRPC stream may
	// stay open through the egress sidecar, so its closing is no signal.
	exitOnce sync.Once
	exitedCh chan struct{}
	exitErr  error
	// stopWatch ends the container exit watcher; CleanupAttempt calls it
	// before stopping the container on purpose.
	stopWatch context.CancelFunc
}

// SeededCommit is the host commit the container was seeded with for the
// repository at subPath ("" = the project root), or "" when this daemon did not
// seed it. A reused session keeps the commit of its original start.
func (cs *ContainerSession) SeededCommit(subPath string) string {
	return cs.seed.CommitFor(subPath)
}

func (cs *ContainerSession) exitedChan() chan struct{} {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.exitedCh == nil {
		cs.exitedCh = make(chan struct{})
	}
	return cs.exitedCh
}

// markExited records that the container exited on its own and fails every
// pending ExecuteStep.
func (cs *ContainerSession) markExited(err error) {
	ch := cs.exitedChan()
	cs.exitOnce.Do(func() {
		cs.mu.Lock()
		cs.exitErr = err
		cs.mu.Unlock()
		close(ch)
	})
	cs.failAllPending()
}

// ExitErr reports why the container exited on its own while its session was
// in use (with the tail of its output), or nil if it has not.
func (cs *ContainerSession) ExitErr() error {
	select {
	case <-cs.exitedChan():
		cs.mu.Lock()
		defer cs.mu.Unlock()
		return cs.exitErr
	default:
		return nil
	}
}

// ExecuteStep sends an ExecuteStep command to the in-container agent and blocks
// until the StepResult is received or the context is cancelled. When resume is
// true, the ExecuteStep message carries the resume flag so the agent continues
// an existing LLM conversation rather than starting a fresh one.
//
// onPolling, if not nil, is called at most once, on this goroutine, when the
// agent reports that a poll step has begun polling: its skip command, if any,
// is over by then.
func (cs *ContainerSession) ExecuteStep(ctx context.Context, step *domain.Step, resume bool, onPolling func()) (domain.StepResult, error) {
	reqID := generateRequestID()
	ch := make(chan *pb.StepResult, 1)

	cs.mu.Lock()
	if cs.pending == nil {
		cs.pending = make(map[string]chan *pb.StepResult)
	}
	cs.pending[reqID] = ch
	if cs.stepIDs == nil {
		cs.stepIDs = make(map[string]string)
	}
	// Kept after the step returns: a cancelled step's last messages arrive
	// later and still belong to it.
	cs.stepIDs[step.Name] = step.Name
	if calls := step.Config[domain.StepCallPathKey]; calls != "" {
		cs.stepIDs[step.Name] = calls + domain.CallPathSep + step.Name
	}
	var polling chan struct{}
	waitsForPolling := onPolling != nil
	if waitsForPolling {
		polling = make(chan struct{}, 1)
		if cs.polling == nil {
			cs.polling = make(map[string]chan struct{})
		}
		cs.polling[step.Name] = polling
	}
	cs.mu.Unlock()

	defer func() {
		cs.mu.Lock()
		delete(cs.pending, reqID)
		if waitsForPolling {
			delete(cs.polling, step.Name)
		}
		cs.mu.Unlock()
	}()

	cs.mu.Lock()
	sendFn := cs.send
	cs.mu.Unlock()

	exited := cs.exitedChan()
	select {
	case <-exited:
		return domain.StepResult{Result: "fail"}, nil
	default:
	}

	if sendFn == nil {
		return domain.StepResult{}, fmt.Errorf("container session %s: send function not registered (agent not ready)", cs.ContainerID)
	}

	if err := sendFn(&pb.DaemonMessage{
		Payload: &pb.DaemonMessage_ExecuteStep{
			ExecuteStep: &pb.ExecuteStep{
				StepName:  step.Name,
				StepType:  string(step.Type),
				Config:    step.Config,
				RequestId: reqID,
				Resume:    resume,
			},
		},
	}); err != nil {
		return domain.StepResult{}, fmt.Errorf("sending ExecuteStep for step %q: %w", step.Name, err)
	}

	for {
		select {
		case <-polling:
			polling = nil
			onPolling()
		case <-ctx.Done():
			return domain.StepResult{}, ctx.Err()
		case <-exited:
			// A result the agent sent just before exiting wins.
			select {
			case result := <-ch:
				if result.Result != "fail" {
					return cs.stepResult(step, result), nil
				}
			default:
			}
			return domain.StepResult{Result: "fail"}, nil
		case result := <-ch:
			return cs.stepResult(step, result), nil
		}
	}
}

// stepResult converts the agent's StepResult to a domain.StepResult.
func (cs *ContainerSession) stepResult(step *domain.Step, result *pb.StepResult) domain.StepResult {
	var usage *domain.TokenUsage
	if result.TokenUsage != nil {
		agentName := result.TokenUsage.AgentName
		if agentName == "" {
			// Backward compatibility with older cloche-agent builds that
			// didn't report their own agent name over the wire.
			agentName = step.Config["agent_command"]
		}
		if agentName == "" {
			agentName = domain.UnattributedAgent
		}
		usage = &domain.TokenUsage{
			InputTokens:  result.TokenUsage.InputTokens,
			OutputTokens: result.TokenUsage.OutputTokens,
			AgentName:    agentName,
		}
	}
	return domain.StepResult{Result: result.Result, Usage: usage, Skipped: result.Skipped}
}

// failAllPending sends a synthetic "fail" StepResult to every pending channel,
// unblocking any ExecuteStep callers that are waiting for a result. This is
// called when the agent session disconnects unexpectedly.
func (cs *ContainerSession) failAllPending() {
	cs.mu.Lock()
	pending := cs.pending
	cs.pending = make(map[string]chan *pb.StepResult)
	cs.mu.Unlock()

	for reqID, ch := range pending {
		select {
		case ch <- &pb.StepResult{RequestId: reqID, Result: "fail"}:
		default:
		}
	}
}

// deliverResult routes a StepResult to the pending channel for its request ID.
func (cs *ContainerSession) deliverResult(result *pb.StepResult) {
	cs.mu.Lock()
	ch, ok := cs.pending[result.RequestId]
	if ok {
		delete(cs.pending, result.RequestId)
	}
	cs.mu.Unlock()

	if ok {
		select {
		case ch <- result:
		default:
		}
	}
}

// Shutdown sends a Shutdown message to the in-container agent.
func (cs *ContainerSession) Shutdown() error {
	cs.mu.Lock()
	sendFn := cs.send
	cs.mu.Unlock()

	if sendFn == nil {
		return nil
	}
	return sendFn(&pb.DaemonMessage{
		Payload: &pb.DaemonMessage_Shutdown{
			Shutdown: &pb.Shutdown{},
		},
	})
}

// poolEntry tracks all containers created for a single attempt and a channel
// that is closed when the agent inside the first container sends AgentReady.
type poolEntry struct {
	sessions []*ContainerSession
	// readyOnce ensures the ready channel is closed at most once.
	readyOnce sync.Once
	readyCh   chan struct{}
	// exitCh is closed when the container exits before AgentReady arrives,
	// allowing SessionFor to fail fast instead of waiting for the step timeout.
	// exitErr holds the diagnostic message (with container logs) written before
	// exitCh is closed and safe to read after receiving from exitCh.
	exitOnce sync.Once
	exitCh   chan struct{}
	exitErr  error
	// servicesAttempt is the attempt whose services this pool key holds
	// (see ContainerPool.services); "" when its workflow declares none.
	servicesAttempt string
}

func newPoolEntry() *poolEntry {
	return &poolEntry{
		readyCh: make(chan struct{}),
		exitCh:  make(chan struct{}),
	}
}

// ContainerPool manages container lifecycle per attempt.
//
// Key: attemptID → one or more ContainerSessions.
//
// SessionFor returns the existing session for an attempt or starts a new
// container and blocks until the agent inside signals AgentReady (via
// NotifyReadyWithStream). CleanupAttempt stops and removes all containers
// belonging to an attempt unless the containers should be kept (failure,
// --keep-container, or abort).
type ContainerPool struct {
	mu      sync.Mutex
	runtime ports.ContainerRuntime
	// attempts maps attemptID -> poolEntry
	attempts map[string]*poolEntry
	// containerAttempt maps containerID -> attemptID for NotifyReady lookups
	containerAttempt map[string]string
	// pendingReady stores AgentReady notifications that arrived before
	// SessionFor registered the container in containerAttempt. This handles
	// the race where the in-container agent connects faster than SessionFor
	// can register the mapping after runtime.Start returns.
	// Key: containerID (typically 12-char Docker hostname).
	// Value: send function (nil for NotifyReady without stream).
	pendingReady map[string]func(*pb.DaemonMessage) error
	// agentReadyTimeout is the maximum time to wait for the in-container agent
	// to send AgentReady. If the agent doesn't respond within this window,
	// SessionFor tears down the container and returns a fast failure with
	// the container's logs included. Defaults to agentReadyTimeoutDefault.
	agentReadyTimeout time.Duration
	// onExit is called when a ready container exits on its own (see
	// OnContainerExit).
	onExit func(containerID string)
	// now is the clock for start timings (time.Now unless SetClock).
	now func() time.Time
	// startRecorder persists each container start's phase timings (nil: not
	// recorded).
	startRecorder ports.StartTimingsRecorder
	// serviceStarter starts and tears down an attempt's support services.
	serviceStarter ServiceStarter
	// services maps an attempt ID (ContainerConfig.AttemptID, not the pool
	// key: one attempt may hold several pool keys, one per container id and
	// image) to its started services and the pool keys that use them.
	services map[string]*attemptServices
}

// ServiceStarter starts an attempt's support services (cfg.Services on
// network cfg.Network) and tears them down when the attempt ends. Start runs
// once per attempt, before the attempt's first container starts; runLog
// appends a line to the attempt's run log. Teardown must tolerate a
// partially started attempt.
type ServiceStarter interface {
	Start(ctx context.Context, cfg ports.ContainerConfig, runLog func(line string)) error
	Teardown(ctx context.Context, attemptID string) error
}

// attemptServices tracks one attempt's services. done is closed once Start
// has returned (err holds its result) so concurrent SessionFor calls for the
// same attempt wait for a single Start. keys are the pool keys whose
// sessions use the services; the last one to clean up tears them down.
type attemptServices struct {
	done chan struct{}
	err  error
	keys map[string]bool
}

// NewContainerPool creates a ContainerPool backed by the given runtime.
func NewContainerPool(runtime ports.ContainerRuntime) *ContainerPool {
	return &ContainerPool{
		runtime:           runtime,
		attempts:          make(map[string]*poolEntry),
		containerAttempt:  make(map[string]string),
		pendingReady:      make(map[string]func(*pb.DaemonMessage) error),
		agentReadyTimeout: agentReadyTimeoutDefault,
		serviceStarter:    newServiceStarter(runtime),
		services:          make(map[string]*attemptServices),
	}
}

// SetServiceStarter replaces the pool's service starter.
func (p *ContainerPool) SetServiceStarter(s ServiceStarter) {
	p.serviceStarter = s
}

// SetClock sets the clock used to time container-start phases.
func (p *ContainerPool) SetClock(now func() time.Time) { p.now = now }

// SetStartTimingsRecorder sets where each container start's phase timings are
// saved, keyed by cfg.RunID.
func (p *ContainerPool) SetStartTimingsRecorder(r ports.StartTimingsRecorder) {
	p.startRecorder = r
}

// recordStart saves the finished start record; a failure to save never
// affects the start itself.
func (p *ContainerPool) recordStart(ctx context.Context, cfg ports.ContainerConfig, t *domain.StartTimer) {
	rec := t.Finish()
	if p.startRecorder == nil || cfg.RunID == "" || len(rec.Phases) == 0 {
		return
	}
	if err := p.startRecorder.SaveStartTimings(context.WithoutCancel(ctx), cfg.RunID, rec); err != nil {
		log.Printf("pool: saving start timings for run %s: %v", cfg.RunID, err)
	}
}

// SetAgentReadyTimeout overrides the AgentReady timeout for this pool.
// The default is agentReadyTimeoutDefault (2 minutes). Pass a shorter value
// in tests or when operator configuration demands a tighter startup budget.
func (p *ContainerPool) SetAgentReadyTimeout(d time.Duration) {
	p.agentReadyTimeout = d
}

// resolveAttempt looks up the attemptID for a containerID. Falls back to prefix
// matching when an exact lookup misses — Docker hostnames are the short 12-char
// container ID while the pool stores the full 64-char ID. Must be called with
// p.mu held.
func (p *ContainerPool) resolveAttempt(containerID string) string {
	if aID, ok := p.containerAttempt[containerID]; ok {
		return aID
	}
	if len(containerID) >= 12 {
		for fullID, aID := range p.containerAttempt {
			if strings.HasPrefix(fullID, containerID) {
				return aID
			}
		}
	}
	return ""
}

// SessionFor returns the existing container session for the attempt, or starts
// a new container using cfg and blocks until the in-container agent sends
// AgentReady (signalled via NotifyReadyWithStream). Subsequent calls with the
// same attemptID return the existing session without starting another container.
func (p *ContainerPool) SessionFor(ctx context.Context, attemptID string, cfg ports.ContainerConfig) (*ContainerSession, error) {
	if attemptID == "" {
		return nil, fmt.Errorf("attemptID must not be empty")
	}

	p.mu.Lock()
	entry, exists := p.attempts[attemptID]
	if exists && len(entry.sessions) > 0 {
		sess := entry.sessions[0]
		p.mu.Unlock()
		return sess, nil
	}

	// Create (or reuse) the poolEntry before releasing the lock so concurrent
	// callers wait on the same ready channel.
	if !exists {
		entry = newPoolEntry()
		p.attempts[attemptID] = entry
	}
	p.mu.Unlock()

	// Time this start. The caller may already have begun the record (the
	// executor timed an earlier step before SessionFor); otherwise it starts here.
	timer := domain.StartTimerFrom(ctx)
	if timer == nil {
		timer = domain.NewStartTimer(p.now)
		ctx = domain.WithStartTimer(ctx, timer)
	}
	timer.End() // closes the snapshot phase, if the caller began one
	timer.SetLocked(cfg.Locked != nil)
	defer p.recordStart(ctx, cfg, timer)

	// Build (declared images, including the default .cloche/Dockerfile) or
	// pull (raw references) cfg.ImageSpec if missing or stale, mirroring the
	// standalone-run path. Build from the live project dir (the seed snapshot
	// may not contain an uncommitted Dockerfile). A failed build aborts the
	// attempt here rather than falling through to Start, whose "image not
	// found" error would otherwise mask the real build failure.
	// A locked profile's image (cloche-dra) is built by `make install`, not
	// from the project Dockerfile; ensuring it would overwrite it. A nil spec
	// (a committed resume image) is used as-is.
	if ensurer, ok := p.runtime.(ports.ImageEnsurer); ok && cfg.Locked == nil && cfg.ImageSpec != nil {
		buildDir := cfg.HostProjectDir
		if buildDir == "" {
			buildDir = cfg.ProjectDir
		}
		if buildDir != "" || !cfg.ImageSpec.Built() {
			timer.Begin(domain.PhaseFreshness)
			err := ensureImage(ctx, ensurer, buildDir, *cfg.ImageSpec, nil)
			timer.End()
			if err != nil {
				p.mu.Lock()
				delete(p.attempts, attemptID)
				p.mu.Unlock()
				return nil, err
			}
		}
	}

	// Support services start once per attempt, before its first container.
	if len(cfg.Services) > 0 {
		if err := p.acquireServices(ctx, attemptID, entry, cfg); err != nil {
			p.mu.Lock()
			delete(p.attempts, attemptID)
			p.mu.Unlock()
			return nil, fmt.Errorf("starting services for attempt %s: %w", serviceAttemptID(attemptID, cfg), err)
		}
	}

	// Start the container outside the lock to avoid blocking other attempts.
	containerID, err := p.runtime.Start(ctx, cfg)
	if err != nil {
		// Remove the entry so the caller may retry.
		p.mu.Lock()
		delete(p.attempts, attemptID)
		p.mu.Unlock()
		p.releaseServices(context.WithoutCancel(ctx), attemptID, entry, false)
		if cfg.Locked != nil && cfg.Image == DRAImage && strings.Contains(strings.ToLower(err.Error()), "no such image") {
			return nil, fmt.Errorf("starting container for attempt %s: image %s is missing; build it with `make docker-dra`: %w", attemptID, DRAImage, err)
		}
		return nil, fmt.Errorf("starting container for attempt %s: %w", attemptID, err)
	}

	// The runtime has started the container; what remains is the agent's
	// AgentReady (closed by the deferred recordStart on every exit).
	timer.Begin(domain.PhaseAgentReady)

	sess := &ContainerSession{ContainerID: containerID, seed: cfg.SeedPush, locked: cfg.Locked, hostProjectDir: cfg.HostProjectDir}
	if sess.hostProjectDir == "" {
		sess.hostProjectDir = cfg.ProjectDir
	}

	p.mu.Lock()
	entry.sessions = append(entry.sessions, sess)
	p.containerAttempt[containerID] = attemptID

	// Check if AgentReady arrived before we registered the container.
	// This handles the race where the agent connects faster than SessionFor
	// can populate containerAttempt after runtime.Start returns.
	var earlySend func(*pb.DaemonMessage) error
	earlyFound := false
	for pendingCID, sendFn := range p.pendingReady {
		if pendingCID == containerID || strings.HasPrefix(containerID, pendingCID) {
			earlySend = sendFn
			earlyFound = true
			delete(p.pendingReady, pendingCID)
			break
		}
	}
	if earlyFound && earlySend != nil {
		sess.mu.Lock()
		sess.send = earlySend
		if sess.pending == nil {
			sess.pending = make(map[string]chan *pb.StepResult)
		}
		sess.mu.Unlock()
	}
	p.mu.Unlock()

	if earlyFound {
		entry.readyOnce.Do(func() {
			close(entry.readyCh)
		})
	}

	// Watch the container for as long as its session lives, not just until
	// AgentReady: an agent that dies mid-step never sends its result, and its
	// gRPC stream may stay open through the egress sidecar, so the stream
	// closing cannot be relied on. The watch outlives ctx (one step's) and
	// ends in CleanupAttempt, before the container is stopped on purpose.
	watchCtx, stopWatch := context.WithCancel(context.WithoutCancel(ctx))
	sess.mu.Lock()
	sess.stopWatch = stopWatch
	sess.mu.Unlock()
	go p.watchExit(watchCtx, entry, sess)

	// Wait for the agent inside the container to call back with AgentReady.
	// Use a dedicated short timeout rather than blocking until the step's
	// full timeout fires (default 30 min) — startup failures are visible
	// in seconds and should surface quickly.
	readyTimer := time.NewTimer(p.agentReadyTimeout)
	defer readyTimer.Stop()

	select {
	case <-entry.readyCh:
		return sess, nil
	case <-entry.exitCh:
		p.mu.Lock()
		delete(p.attempts, attemptID)
		delete(p.containerAttempt, containerID)
		p.mu.Unlock()
		// The entry is gone, so no later CleanupAttempt will find this
		// container: release its egress here. The exited container is kept
		// for debugging, and nothing is copied out of it — its agent never
		// ran, so its notes.md is older than the host's.
		if cfg.Locked != nil {
			p.releaseEgress(context.WithoutCancel(ctx), containerID)
		}
		p.releaseServices(context.WithoutCancel(ctx), attemptID, entry, false)
		return nil, fmt.Errorf("session for attempt %s: %w", attemptID, entry.exitErr)
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for AgentReady for attempt %s: %w", attemptID, ctx.Err())
	case <-readyTimer.C:
		// Tear down the container and collect its logs for diagnostics.
		stopWatch()
		bgCtx := context.Background()
		logs, _ := p.runtime.Logs(bgCtx, containerID)
		if stopErr := p.runtime.Stop(bgCtx, containerID); stopErr != nil {
			log.Printf("pool: stopping timed-out container %s: %v", containerID, stopErr)
		}
		if cfg.Locked != nil {
			p.releaseEgress(bgCtx, containerID)
		}
		p.mu.Lock()
		delete(p.containerAttempt, containerID)
		delete(p.attempts, attemptID)
		p.mu.Unlock()
		p.releaseServices(bgCtx, attemptID, entry, false)

		msg := fmt.Sprintf("agent in container %s did not send AgentReady within %s (attempt %s)", containerID, p.agentReadyTimeout, attemptID)
		if logs != "" {
			msg += "\ncontainer logs:\n" + logs
		}
		return nil, fmt.Errorf("%s", msg)
	}
}

// exitGrace is how long the watcher waits, after a container exits 0, before
// failing its pending steps: a well-behaved agent sends its result and then
// exits, and the result may still be in flight.
var exitGrace = 2 * time.Second

// watchExit waits for sess's container to exit on its own. Before AgentReady
// it closes entry.exitCh so SessionFor fails fast; in either case it marks the
// session exited, which fails any pending or later ExecuteStep, and calls the
// exit hook so the server can settle the run's in-flight steps.
func (p *ContainerPool) watchExit(ctx context.Context, entry *poolEntry, sess *ContainerSession) {
	containerID := sess.ContainerID
	var code int
	for {
		var err error
		code, err = p.runtime.Wait(ctx, containerID)
		if ctx.Err() != nil {
			return // stopped on purpose, or SessionFor gave up waiting
		}
		if err == nil {
			break
		}
		// A failed `docker wait` is not an exit: only give up on the
		// container when docker says it is not running.
		st, ierr := p.runtime.Inspect(ctx, containerID)
		if ierr != nil || st == nil || !st.Running {
			code = -1
			if st != nil {
				code = st.ExitCode
			}
			break
		}
		log.Printf("pool: waiting on container %s: %v; retrying", containerID, err)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return
		}
	}

	ready := false
	select {
	case <-entry.readyCh:
		ready = true
	default:
	}
	if ready && code == 0 {
		select {
		case <-time.After(exitGrace):
		case <-ctx.Done():
			return
		}
	}

	// Logs are best-effort diagnostics: without them the exit is still
	// reported, just without the container's last output.
	logs, _ := p.runtime.Logs(context.Background(), containerID)
	when := "before agent was ready"
	if ready {
		when = "while its agent was running"
	}
	msg := fmt.Sprintf("container %s exited %s (exit code %d)", containerID, when, code)
	if logs != "" {
		const maxLog = 2000
		if len(logs) > maxLog {
			logs = "...\n" + logs[len(logs)-maxLog:]
		}
		msg += "\nContainer logs:\n" + logs
	}
	exitErr := errors.New(msg)
	if !ready {
		entry.exitOnce.Do(func() {
			entry.exitErr = exitErr
			close(entry.exitCh)
		})
	}
	// Marked even before AgentReady: if ready wins SessionFor's select
	// anyway, the step must still not wait on a dead agent.
	sess.markExited(exitErr)
	if ready {
		log.Printf("pool: %s", strings.SplitN(msg, "\n", 2)[0])
		p.mu.Lock()
		hook := p.onExit
		p.mu.Unlock()
		if hook != nil {
			hook(containerID)
		}
	}
}

// exitRecordWait bounds how long ExitErr waits for the watcher to record the
// exit of a container that is no longer running.
var exitRecordWait = 10 * time.Second

// ExitErr reports why sess's container exited on its own (with its last
// output), or nil if it is still running or was stopped on purpose. A step
// can fail on the agent's stream closing before the exit watcher has
// collected the logs, so for a container that is no longer running it waits
// briefly for the watcher.
func (p *ContainerPool) ExitErr(ctx context.Context, sess *ContainerSession) error {
	if err := sess.ExitErr(); err != nil {
		return err
	}
	// An Inspect failure leaves us unable to tell whether the container
	// exited; report no exit rather than block on one that may not come.
	st, err := p.runtime.Inspect(ctx, sess.ContainerID)
	if err != nil || st == nil || st.Running {
		return nil
	}
	select {
	case <-sess.exitedChan():
		return sess.ExitErr()
	case <-time.After(exitRecordWait):
		return nil
	case <-ctx.Done():
		return nil
	}
}

// OnContainerExit registers fn to be called with the container ID when a
// container exits on its own after its agent was ready. The server uses it
// to fail the run's in-flight steps without waiting for the agent's stream
// to close.
func (p *ContainerPool) OnContainerExit(fn func(containerID string)) {
	p.mu.Lock()
	p.onExit = fn
	p.mu.Unlock()
}

// NotifyReadyWithStream signals that the agent running in containerID has sent
// AgentReady. It registers the send function on the session so steps can be
// dispatched to the agent, then unblocks any SessionFor call waiting on the
// attempt. The send function must be safe to call concurrently.
func (p *ContainerPool) NotifyReadyWithStream(containerID string, send func(*pb.DaemonMessage) error) {
	p.mu.Lock()
	attemptID := p.resolveAttempt(containerID)
	var entry *poolEntry
	if attemptID != "" {
		entry = p.attempts[attemptID]
	}
	// Register the send function on all sessions for this attempt.
	if entry != nil {
		for _, sess := range entry.sessions {
			sess.mu.Lock()
			sess.send = send
			if sess.pending == nil {
				sess.pending = make(map[string]chan *pb.StepResult)
			}
			sess.mu.Unlock()
		}
	} else {
		// Agent connected before SessionFor registered the container in
		// containerAttempt. Stash for SessionFor to pick up.
		p.pendingReady[containerID] = send
	}
	p.mu.Unlock()

	if entry == nil {
		return
	}
	entry.readyOnce.Do(func() {
		close(entry.readyCh)
	})
}

// NotifyReady signals that the agent running in containerID has sent AgentReady,
// without registering a send function. This unblocks any SessionFor call waiting
// on that attempt. Prefer NotifyReadyWithStream when a gRPC send function is
// available.
func (p *ContainerPool) NotifyReady(containerID string) {
	p.mu.Lock()
	attemptID := p.resolveAttempt(containerID)
	var entry *poolEntry
	if attemptID != "" {
		entry = p.attempts[attemptID]
	}
	if entry == nil {
		// Agent connected before SessionFor registered the container.
		p.pendingReady[containerID] = nil
	}
	p.mu.Unlock()

	if entry == nil {
		return
	}
	entry.readyOnce.Do(func() {
		close(entry.readyCh)
	})
}

// DeliverResult routes a StepResult to the session that issued the matching
// ExecuteStep request. The containerID is used to find the attempt and session.
func (p *ContainerPool) DeliverResult(containerID string, result *pb.StepResult) {
	p.mu.Lock()
	attemptID := p.resolveAttempt(containerID)
	var entry *poolEntry
	if attemptID != "" {
		entry = p.attempts[attemptID]
	}
	p.mu.Unlock()

	if entry == nil || len(entry.sessions) == 0 {
		return
	}
	entry.sessions[0].deliverResult(result)
}

// FailPendingRequests sends a synthetic "fail" result to all pending ExecuteStep
// requests for the given container, unblocking any callers waiting on those
// channels. This is called when an agent session disconnects unexpectedly.
func (p *ContainerPool) FailPendingRequests(containerID string) {
	p.mu.Lock()
	attemptID := p.resolveAttempt(containerID)
	var sess *ContainerSession
	if attemptID != "" {
		if entry, ok := p.attempts[attemptID]; ok {
			for _, s := range entry.sessions {
				// containerID may be the 12-char hostname the agent
				// reports while sessions hold the full 64-char ID.
				if s.ContainerID == containerID || (len(containerID) >= 12 && strings.HasPrefix(s.ContainerID, containerID)) {
					sess = s
					break
				}
			}
		}
	}
	p.mu.Unlock()

	if sess != nil {
		sess.failAllPending()
	}
}

// containerResumer is an optional runtime capability for committing containers
// to images and removing images. Implemented by docker.Runtime for resume support.
type containerResumer interface {
	CommitContainer(ctx context.Context, containerID, attemptID string) (string, error)
	RemoveImage(ctx context.Context, imageTag string) error
}

// AttemptKeyForContainer returns the pool key (attemptID/poolKey) a container
// was registered under, or "" if the container is not known to the pool.
func (p *ContainerPool) AttemptKeyForContainer(containerID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.resolveAttempt(containerID)
}

// CommitForResume commits all containers associated with attemptID to Docker
// images, preserving their filesystem state for cross-attempt resume. Returns a
// map of containerID → imageTag. Returns nil, nil when no containers are
// registered for the attempt. Returns an error if the runtime does not support
// commit or if any commit fails.
func (p *ContainerPool) CommitForResume(ctx context.Context, attemptID string) (map[string]string, error) {
	p.mu.Lock()
	entry, exists := p.attempts[attemptID]
	p.mu.Unlock()

	if !exists {
		return nil, nil
	}

	resumer, ok := p.runtime.(containerResumer)
	if !ok {
		return nil, fmt.Errorf("container runtime does not support image commit for resume")
	}

	images := make(map[string]string, len(entry.sessions))
	for _, sess := range entry.sessions {
		tag, err := resumer.CommitContainer(ctx, sess.ContainerID, attemptID)
		if err != nil {
			return nil, fmt.Errorf("committing container %s: %w", sess.ContainerID, err)
		}
		images[sess.ContainerID] = tag
		log.Printf("pool: committed container %s to image %s for resume", sess.ContainerID, tag)
	}
	return images, nil
}

// StartFromImage starts a new container session for the given key from the
// specified committed image. Unlike SessionFor, the project directory is not
// copied into the new container — the committed image already contains the
// workspace state from the previous run. Blocks until the in-container agent
// sends AgentReady.
func (p *ContainerPool) StartFromImage(ctx context.Context, key, image string, cfg ports.ContainerConfig) (*ContainerSession, error) {
	cfg.Image = image
	cfg.ImageSpec = nil // a committed image is local; never build or pull it
	cfg.ProjectDir = "" // committed image already has workspace state
	cfg.SeedPush = nil
	return p.SessionFor(ctx, key, cfg)
}

// RemoveImages removes Docker images created for resume. This is best-effort:
// errors are logged but do not cause failure.
func (p *ContainerPool) RemoveImages(ctx context.Context, images map[string]string) {
	resumer, ok := p.runtime.(containerResumer)
	if !ok {
		return
	}
	for _, tag := range images {
		if err := resumer.RemoveImage(ctx, tag); err != nil {
			log.Printf("pool: failed to remove resume image %s: %v", tag, err)
		} else {
			log.Printf("pool: removed resume image %s", tag)
		}
	}
}

// GetSession returns the existing container session for attemptID without
// starting a new container. Returns nil if no session exists. Unlike
// SessionFor, this never blocks or starts a container.
func (p *ContainerPool) GetSession(attemptID string) *ContainerSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, exists := p.attempts[attemptID]
	if !exists || len(entry.sessions) == 0 {
		return nil
	}
	return entry.sessions[0]
}

// CopyFrom copies files from a container to the host filesystem, delegating to
// the underlying ContainerRuntime.
func (p *ContainerPool) CopyFrom(ctx context.Context, containerID, srcPath, dstPath string) error {
	return p.runtime.CopyFrom(ctx, containerID, srcPath, dstPath)
}

// tarCopier is an optional runtime capability for streaming tar archives in and
// out of a container. Used to snapshot and re-apply the workspace on resume.
type tarCopier interface {
	CopyTarFrom(ctx context.Context, containerID, srcPath string, w io.Writer) error
	CopyTarTo(ctx context.Context, containerID string, r io.Reader, dst string) error
}

// CopyTarFrom streams a tar archive of srcPath from the container to w,
// delegating to the underlying runtime if it supports tar streaming.
func (p *ContainerPool) CopyTarFrom(ctx context.Context, containerID, srcPath string, w io.Writer) error {
	tc, ok := p.runtime.(tarCopier)
	if !ok {
		return fmt.Errorf("container runtime does not support tar copy")
	}
	return tc.CopyTarFrom(ctx, containerID, srcPath, w)
}

// CopyTarTo streams a tar archive from r into the container at dst, delegating
// to the underlying runtime if it supports tar streaming.
func (p *ContainerPool) CopyTarTo(ctx context.Context, containerID string, r io.Reader, dst string) error {
	tc, ok := p.runtime.(tarCopier)
	if !ok {
		return fmt.Errorf("container runtime does not support tar copy")
	}
	return tc.CopyTarTo(ctx, containerID, r, dst)
}

// dirResetter is an optional runtime capability used by the workspace sync
// between a container id's per-image containers: empty the target's
// directory before copying in (so deletions carry over), then give the
// copied files the directory's owner.
type dirResetter interface {
	EmptyDir(ctx context.Context, containerID, dir string) error
	MatchDirOwner(ctx context.Context, containerID, dir string) error
}

// EmptyDir removes the contents of dir (not dir itself) in the container,
// delegating to the runtime if it supports it.
func (p *ContainerPool) EmptyDir(ctx context.Context, containerID, dir string) error {
	dr, ok := p.runtime.(dirResetter)
	if !ok {
		return fmt.Errorf("container runtime does not support emptying a directory")
	}
	return dr.EmptyDir(ctx, containerID, dir)
}

// MatchDirOwner chowns everything under dir to dir's owner in the
// container, delegating to the runtime if it supports it.
func (p *ContainerPool) MatchDirOwner(ctx context.Context, containerID, dir string) error {
	dr, ok := p.runtime.(dirResetter)
	if !ok {
		return fmt.Errorf("container runtime does not support changing file owners")
	}
	return dr.MatchDirOwner(ctx, containerID, dir)
}

// SessionSnapshot summarizes a single container session for debug introspection.
type SessionSnapshot struct {
	AttemptID    string
	ContainerID  string
	PendingSteps int
}

// Snapshot returns a point-in-time summary of all active container sessions.
func (p *ContainerPool) Snapshot() []SessionSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]SessionSnapshot, 0, len(p.attempts))
	for attemptID, entry := range p.attempts {
		for _, sess := range entry.sessions {
			sess.mu.Lock()
			pending := len(sess.pending)
			sess.mu.Unlock()
			out = append(out, SessionSnapshot{
				AttemptID:    attemptID,
				ContainerID:  sess.ContainerID,
				PendingSteps: pending,
			})
		}
	}
	return out
}

// sidecarTearer is an optional runtime capability for removing a locked
// container's egress sidecar without touching the container itself.
type sidecarTearer interface {
	TeardownSidecar(ctx context.Context, containerID string)
}

// egressNetworkRemover is an optional runtime capability for removing a
// locked container's egress network while the (stopped) container is kept.
// Each wake gets its own network; leaking them exhausts docker's address pools.
type egressNetworkRemover interface {
	RemoveEgressNetwork(ctx context.Context, containerID string)
}

// releaseEgress removes a locked container's egress sidecar and network once
// the container has stopped, leaving the container itself alone. Safe to call
// more than once.
func (p *ContainerPool) releaseEgress(ctx context.Context, containerID string) {
	if t, ok := p.runtime.(sidecarTearer); ok {
		t.TeardownSidecar(ctx, containerID)
	}
	if n, ok := p.runtime.(egressNetworkRemover); ok {
		n.RemoveEgressNetwork(ctx, containerID)
	}
}

// CleanupAttempt stops and optionally removes all containers for attemptID.
// Containers are always stopped on terminal states. They are only removed
// when succeeded is true (the workflow reached done). On failure or abort
// the container is stopped but kept for debugging.
// When keepContainer is true (--keep-container flag), containers are neither
// stopped nor removed.
func (p *ContainerPool) CleanupAttempt(ctx context.Context, attemptID string, keepContainer, succeeded bool) error {
	p.mu.Lock()
	entry, exists := p.attempts[attemptID]
	if !exists {
		p.mu.Unlock()
		return nil
	}
	sessions := entry.sessions
	for _, sess := range sessions {
		delete(p.containerAttempt, sess.ContainerID)
	}
	delete(p.attempts, attemptID)
	p.mu.Unlock()

	var errs []error
	// Services go once the attempt's last pool key using them is cleaned
	// up, after its containers; --keep-container keeps them.
	defer p.releaseServices(context.WithoutCancel(ctx), attemptID, entry, keepContainer)
	for _, sess := range sessions {
		// Containers stopped from here on are stopped on purpose.
		sess.mu.Lock()
		stopWatch := sess.stopWatch
		sess.mu.Unlock()
		if stopWatch != nil {
			stopWatch()
		}
		if keepContainer {
			log.Printf("pool: keeping container %s for attempt %s (--keep-container)", sess.ContainerID, attemptID)
			// The run is over: a locked container's egress proxy must not
			// outlive it even though the main container is kept.
			if t, ok := p.runtime.(sidecarTearer); ok {
				t.TeardownSidecar(context.WithoutCancel(ctx), sess.ContainerID)
			}
			continue
		}
		// Always stop on terminal states.
		if err := p.runtime.Stop(ctx, sess.ContainerID); err != nil {
			log.Printf("pool: stopping container %s: %v", sess.ContainerID, err)
		}
		// A DRA's notes.md is its memory: copy it back out before the
		// container can be removed. The stopped container needs no egress.
		if sess.locked != nil {
			if err := copyWritableOut(ctx, p.runtime, sess); err != nil {
				log.Printf("pool: copying writable paths out of %s: %v", sess.ContainerID, err)
				errs = append(errs, err)
			}
			p.releaseEgress(context.WithoutCancel(ctx), sess.ContainerID)
		}
		// Only remove on success; keep stopped containers for debugging on failure.
		if succeeded {
			if err := p.runtime.Remove(ctx, sess.ContainerID); err != nil {
				log.Printf("pool: removing container %s: %v", sess.ContainerID, err)
				errs = append(errs, fmt.Errorf("removing container %s: %w", sess.ContainerID, err))
			}
		} else {
			log.Printf("pool: stopped container %s for attempt %s (kept for debugging)", sess.ContainerID, attemptID)
		}
	}

	return errors.Join(errs...)
}

// serviceAttemptID is the attempt whose services a SessionFor call uses:
// cfg.AttemptID, or the pool key when the config names no attempt.
func serviceAttemptID(poolKey string, cfg ports.ContainerConfig) string {
	if cfg.AttemptID != "" {
		return cfg.AttemptID
	}
	return poolKey
}

// acquireServices starts cfg.Services for the attempt unless an earlier pool
// key of the same attempt already started them, and records poolKey as a
// user of them. A failed Start is torn down and forgotten, so a retry starts
// the services again.
func (p *ContainerPool) acquireServices(ctx context.Context, poolKey string, entry *poolEntry, cfg ports.ContainerConfig) error {
	attempt := serviceAttemptID(poolKey, cfg)
	p.mu.Lock()
	st, started := p.services[attempt]
	if !started {
		st = &attemptServices{done: make(chan struct{}), keys: map[string]bool{}}
		p.services[attempt] = st
	}
	p.mu.Unlock()

	if !started {
		st.err = p.serviceStarter.Start(ctx, cfg, runLogFunc(cfg.RunLogDir))
		if st.err != nil {
			if tdErr := p.serviceStarter.Teardown(context.WithoutCancel(ctx), attempt); tdErr != nil {
				log.Printf("pool: tearing down services for attempt %s after a failed start: %v", attempt, tdErr)
			}
			p.mu.Lock()
			delete(p.services, attempt)
			p.mu.Unlock()
		}
		close(st.done)
	} else {
		select {
		case <-st.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if st.err != nil {
		return st.err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.services[attempt] != st {
		// Torn down by the attempt's last other key while this one waited.
		return fmt.Errorf("services for attempt %s were torn down while starting", attempt)
	}
	st.keys[poolKey] = true
	entry.servicesAttempt = attempt
	return nil
}

// releaseServices drops poolKey's hold on its attempt's services and, when
// it was the last key holding them, tears them down (unless keep, for
// --keep-container runs). A no-op for keys whose workflows declare none.
// Teardown errors are logged here: every caller is a cleanup path that is
// already returning its own result (or another error).
func (p *ContainerPool) releaseServices(ctx context.Context, poolKey string, entry *poolEntry, keep bool) {
	p.mu.Lock()
	attempt := entry.servicesAttempt
	entry.servicesAttempt = ""
	st := p.services[attempt]
	if attempt == "" || st == nil {
		p.mu.Unlock()
		return
	}
	delete(st.keys, poolKey)
	last := len(st.keys) == 0
	if last {
		delete(p.services, attempt)
	}
	p.mu.Unlock()

	if !last {
		return
	}
	if keep {
		log.Printf("pool: keeping services for attempt %s (--keep-container)", attempt)
		return
	}
	if err := p.serviceStarter.Teardown(ctx, attempt); err != nil {
		log.Printf("pool: tearing down services for attempt %s: %v", attempt, err)
	}
}

// runLogFunc returns a writer for one line of an attempt's run log (full.log
// in dir). With no dir the line goes to the daemon log only.
func runLogFunc(dir string) func(string) {
	return func(line string) {
		if dir == "" {
			log.Printf("pool: %s", line)
			return
		}
		w, err := logstream.NewAtDir(dir)
		if err != nil {
			log.Printf("pool: %s (run log unavailable: %v)", line, err)
			return
		}
		defer w.Close()
		w.Log(logstream.TypeStatus, line)
	}
}

// NotifyPolling records that the agent in containerID has begun polling for
// the poll step stepName, for a pending ExecuteStep that asked to know.
func (p *ContainerPool) NotifyPolling(containerID, stepName string) {
	session := p.GetSession(p.AttemptKeyForContainer(containerID))
	if session == nil {
		return
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	select {
	case session.polling[stepName] <- struct{}{}:
	default: // nothing is waiting to hear it
	}
}

// StepID returns the identity (call path, see domain.CallPathSep) of the step
// that containerID's agent knows as stepName, or stepName itself when no such
// step was dispatched to it.
func (p *ContainerPool) StepID(containerID, stepName string) string {
	session := p.GetSession(p.AttemptKeyForContainer(containerID))
	if session == nil {
		return stepName
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if id, ok := session.stepIDs[stepName]; ok {
		return id
	}
	return stepName
}
