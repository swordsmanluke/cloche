package features_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	grpclib "google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	clochegrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dra"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for dra_wake_container_exit.feature (wrapped_cloche-02m).
//
// L1 (wrapped_cloche-02m.1) drives a real ClocheServer, ContainerPool, host
// runner, sqlite store and DRA session file over exitingRuntime, a fake
// container runtime (no Docker). L2 (wrapped_cloche-02m.2) implements the
// mid-step exit scenarios over the same fake and the @docker scenarios over
// dockerAgentRuntime (the real docker adapter). L3 settles wakes a daemon
// restart interrupted.

func init() { registerScenarios(initDRAWakeContainerExitScenarios) }

// wakeExitReadyTimeout stands in for the pool's 2-minute AgentReady timeout.
const wakeExitReadyTimeout = 300 * time.Millisecond

// How a fake agent container behaves after Start.
type wakeExitMode int

const (
	modeExitAtOnce   wakeExitMode = iota // container exits before the agent is ready
	modeNeverReady                       // container runs, agent never sends AgentReady
	modeAgentResult                      // agent is ready and reports a result
	modeAgentHangs                       // agent is ready and never reports a result
	modeAgentWorking                     // agent is ready; the scenario decides how the step ends
)

// exitingRuntime is a fake ports.ContainerRuntime standing in for Docker.
// Depending on mode its containers exit at once (code 97, canned logs), never
// become ready, or connect an agent to the pool. It records Stop, Remove,
// TeardownSidecar and RemoveEgressNetwork calls.
// The @docker scenarios use dockerAgentRuntime (the real docker adapter)
// instead.
type exitingRuntime struct {
	pool     *docker.ContainerPool
	mode     wakeExitMode
	exitCode int
	logs     string
	result   string // result the agent reports in modeAgentResult
	// holdStream keeps the agent's stream open when its container exits,
	// as the egress sidecar may; otherwise exit closes it, which (as in
	// AgentSession) fails the pending steps under the agent's short ID.
	holdStream bool
	requests   chan string // modeAgentWorking: ExecuteStep request ids

	mu       sync.Mutex
	n        int
	started  []string
	stopped  []string
	removed  []string
	torn     []string // TeardownSidecar
	networks []string // RemoveEgressNetwork
	exited   map[string]chan struct{}
	once     map[string]*sync.Once
}

func (r *exitingRuntime) Start(_ context.Context, _ ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	r.n++
	id := fmt.Sprintf("fake-dra-%d", r.n)
	r.started = append(r.started, id)
	if r.exited == nil {
		r.exited = map[string]chan struct{}{}
		r.once = map[string]*sync.Once{}
	}
	r.exited[id] = make(chan struct{})
	r.once[id] = &sync.Once{}
	r.mu.Unlock()

	switch r.mode {
	case modeExitAtOnce:
		r.exit(id)
	case modeAgentResult, modeAgentHangs, modeAgentWorking:
		go r.pool.NotifyReadyWithStream(id, func(msg *pb.DaemonMessage) error {
			es := msg.GetExecuteStep()
			switch {
			case es != nil && r.mode == modeAgentResult:
				go r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: r.result})
			case es != nil && r.mode == modeAgentWorking:
				r.requests <- es.RequestId
			}
			return nil
		})
	}
	return id, nil
}

func (r *exitingRuntime) exit(id string) {
	r.mu.Lock()
	ch, once := r.exited[id], r.once[id]
	r.mu.Unlock()
	if once != nil {
		once.Do(func() { close(ch) })
	}
}

// crash makes container id print output and exit with code on its own.
func (r *exitingRuntime) crash(id, output string, code int) {
	r.mu.Lock()
	r.exitCode = code
	r.logs += output
	r.mu.Unlock()
	r.exit(id)
	if !r.holdStream {
		r.pool.FailPendingRequests(id)
	}
}

func (r *exitingRuntime) Stop(_ context.Context, id string) error {
	r.mu.Lock()
	r.stopped = append(r.stopped, id)
	r.mu.Unlock()
	r.exit(id)
	return nil
}

func (r *exitingRuntime) Wait(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	ch := r.exited[id]
	r.mu.Unlock()
	if ch == nil {
		return -1, fmt.Errorf("no such container %s", id)
	}
	select {
	case <-ch:
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.exitCode, nil
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

func (r *exitingRuntime) Logs(context.Context, string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logs, nil
}

func (r *exitingRuntime) Remove(_ context.Context, id string) error {
	r.mu.Lock()
	r.removed = append(r.removed, id)
	r.mu.Unlock()
	return nil
}

// CopyFrom writes a container-side copy of any file asked for, so a copy of
// notes.md out of the container is visible on the host.
func (r *exitingRuntime) CopyFrom(_ context.Context, _, src, dst string) error {
	if strings.HasSuffix(src, "notes.md") {
		return os.WriteFile(dst, []byte("stale container notes\n"), 0o644)
	}
	return nil
}

func (r *exitingRuntime) Inspect(_ context.Context, id string) (*ports.ContainerStatus, error) {
	r.mu.Lock()
	ch := r.exited[id]
	r.mu.Unlock()
	select {
	case <-ch:
		r.mu.Lock()
		defer r.mu.Unlock()
		return &ports.ContainerStatus{Running: false, ExitCode: r.exitCode, FinishedAt: time.Now()}, nil
	default:
		return &ports.ContainerStatus{Running: true}, nil
	}
}

func (r *exitingRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (r *exitingRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("not supported")
}

func (r *exitingRuntime) TeardownSidecar(_ context.Context, id string) {
	r.mu.Lock()
	r.torn = append(r.torn, id)
	r.mu.Unlock()
}

func (r *exitingRuntime) RemoveEgressNetwork(_ context.Context, id string) {
	r.mu.Lock()
	r.networks = append(r.networks, id)
	r.mu.Unlock()
}

func (r *exitingRuntime) setPool(p *docker.ContainerPool) { r.pool = p }

func (r *exitingRuntime) calls() (started, stopped, removed, torn, networks []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := func(s []string) []string { return append([]string(nil), s...) }
	return cp(r.started), cp(r.stopped), cp(r.removed), cp(r.torn), cp(r.networks)
}

type draWakeExitCtx struct {
	dir    string
	dra    string
	rt     *exitingRuntime
	drt    *dockerAgentRuntime // @docker scenarios
	reqID  string              // the step the working agent was given
	exited time.Time           // when the working agent's container exited
	srv    *clochegrpc.ClocheServer
	store  *sqlite.Store
	ending string
	runID  string
	woken  time.Time
	extra  []string // run ids of later wakes, waited for at cleanup

	// Daemon-restart scenarios: a fake docker on PATH and what it holds.
	fakeDocker, oldPath                string
	leakedNet, leakedSidecar, keptMain string
}

// poolRuntime is a container runtime the scenario's pool is wired back into.
type poolRuntime interface {
	ports.ContainerRuntime
	setPool(*docker.ContainerPool)
}

func (c *draWakeExitCtx) setup(name string, rt *exitingRuntime) error {
	c.rt = rt
	return c.setupWith(name, rt)
}

func (c *draWakeExitCtx) setupWith(name string, rt poolRuntime) error {
	dir, err := os.MkdirTemp("", "cloche-dra-exit-")
	if err != nil {
		return err
	}
	c.dir, c.dra = dir, name
	d := filepath.Join(dir, ".cloche", "dras", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d, "charter.md"), []byte("# Games\n\nWatch the games.\n"), 0o644); err != nil {
		return err
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	c.store = store
	c.srv = clochegrpc.NewClocheServerWithCaptures(store, store, rt, "")
	pool := docker.NewContainerPool(rt)
	pool.SetAgentReadyTimeout(wakeExitReadyTimeout)
	rt.setPool(pool)
	c.srv.SetContainerPool(pool)
	return nil
}

func (c *draWakeExitCtx) cleanup() {
	if c.srv != nil {
		for _, id := range append([]string{c.runID}, c.extra...) {
			if id != "" {
				_ = c.waitEnded(id, 30*time.Second)
			}
		}
		// The session update follows the run's end; let it land.
		_ = waitFor(5*time.Second, func() bool { return c.sessionResult() != "running" })
	}
	if c.drt != nil {
		c.drt.removeAll()
	}
	if c.fakeDocker != "" {
		os.Setenv("PATH", c.oldPath)
		os.Unsetenv("FAKE_DOCKER_STATE")
		os.RemoveAll(c.fakeDocker)
	}
	if c.store != nil {
		c.store.Close()
	}
	if c.dir != "" {
		os.RemoveAll(c.dir)
	}
}

func waitFor(d time.Duration, cond func() bool) error {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("timed out after %s", d)
}

func (c *draWakeExitCtx) runState(runID string) domain.RunState {
	run, err := c.store.GetRun(context.Background(), runID)
	if err != nil || run == nil {
		return ""
	}
	return run.State
}

func terminal(s domain.RunState) bool {
	return s == domain.RunStateSucceeded || s == domain.RunStateFailed || s == domain.RunStateCancelled
}

// waitEnded waits until the run is terminal and the DRA's session file no
// longer says "running" (the wake goroutine writes it right after).
func (c *draWakeExitCtx) waitEnded(runID string, d time.Duration) error {
	if err := waitFor(d, func() bool { return terminal(c.runState(runID)) }); err != nil {
		return fmt.Errorf("run %s still %q: %w", runID, c.runState(runID), err)
	}
	return waitFor(5*time.Second, func() bool {
		s, _ := dra.LoadSessions(c.dir)
		return s[c.dra].LastRunID != runID || s[c.dra].LastResult != "running"
	})
}

func (c *draWakeExitCtx) sessionResult() string {
	if c.dir == "" {
		return ""
	}
	s, _ := dra.LoadSessions(c.dir)
	return s[c.dra].LastResult
}

// ─── Given ───────────────────────────────────────────────────────────────────

func (c *draWakeExitCtx) aDRAWhoseContainerExitsAtOnce(name string, code int) error {
	return c.setup(name, &exitingRuntime{mode: modeExitAtOnce, exitCode: code,
		logs: "cloche-dra: applying lock-down\nlock-down failed\n"})
}

func (c *draWakeExitCtx) aDRAWhoseContainerPrintsAndExitsAtOnce(name, output string, code int) error {
	return c.setup(name, &exitingRuntime{mode: modeExitAtOnce, exitCode: code,
		logs: "cloche-dra: applying lock-down\n" + output + "\n"})
}

func (c *draWakeExitCtx) theHostNotesContain(file, text string) error {
	p := filepath.Join(c.dir, ".cloche", "dras", c.dra, file)
	return os.WriteFile(p, []byte(text+"\n"), 0o644)
}

func (c *draWakeExitCtx) aDRAWhoseContainerNeverBecomesReady(name string) error {
	return c.setup(name, &exitingRuntime{mode: modeNeverReady, exitCode: 137, logs: "waiting for daemon...\n"})
}

func (c *draWakeExitCtx) aDRAWhoseWakeWillEndBy(name, ending string) error {
	c.ending = ending
	switch ending {
	case "agent success":
		return c.setup(name, &exitingRuntime{mode: modeAgentResult, result: "success"})
	case "user cancel":
		return c.setup(name, &exitingRuntime{mode: modeAgentHangs, exitCode: 137})
	}
	return fmt.Errorf("unknown ending %q", ending)
}

// aDRAWhoseAgentIsWorkingOnAStep wakes the DRA and waits until its agent has
// been sent the step.
func (c *draWakeExitCtx) aDRAWhoseAgentIsWorkingOnAStep(name string) error {
	rt := &exitingRuntime{mode: modeAgentWorking, requests: make(chan string, 4), logs: "cloche-agent: ready\n"}
	if err := c.setup(name, rt); err != nil {
		return err
	}
	if err := c.theDRAIsWoken(); err != nil {
		return err
	}
	select {
	case c.reqID = <-rt.requests:
		return nil
	case <-time.After(10 * time.Second):
		return fmt.Errorf("the agent was never sent a step")
	}
}

func (c *draWakeExitCtx) theAgentConnectionIsHeldOpen() error {
	c.rt.mu.Lock()
	c.rt.holdStream = true
	c.rt.mu.Unlock()
	return nil
}

func (c *draWakeExitCtx) dockerIsAvailable() error {
	if exec.Command("docker", "info").Run() != nil {
		return godog.ErrSkip
	}
	return dockerImageOrSkip()
}

func (c *draWakeExitCtx) aDRAWhoseContainerExitsWhen(name string, code int, when string) error {
	var script string
	switch when {
	case "at once":
		script = fmt.Sprintf("echo lock-down failed; exit %d", code)
	case "during a step":
		// Long enough for the stand-in agent to be ready and given the step.
		script = fmt.Sprintf("echo agent crashed; sleep 5; exit %d", code)
	default:
		return fmt.Errorf("unknown exit time %q", when)
	}
	rt, err := docker.NewRuntime()
	if err != nil {
		return err
	}
	c.drt = &dockerAgentRuntime{Runtime: rt, script: script, agent: when == "during a step"}
	return c.setupWith(name, c.drt)
}

// ─── When ────────────────────────────────────────────────────────────────────

func (c *draWakeExitCtx) theDRAIsWoken() error {
	c.woken = time.Now()
	runID, err := c.srv.WakeDRA(context.Background(), c.dir, c.dra, "a game finished", true)
	if err != nil {
		return err
	}
	c.runID = runID
	if c.ending == "user cancel" {
		// Cancel once the agent is at work, as `cloche stop` would.
		if err := waitFor(10*time.Second, func() bool {
			started, _, _, _, _ := c.rt.calls()
			return len(started) > 0
		}); err != nil {
			return fmt.Errorf("agent container never started: %w", err)
		}
		time.Sleep(100 * time.Millisecond)
		run, err := c.store.GetRun(context.Background(), runID)
		if err != nil {
			return err
		}
		if _, err := c.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID}); err != nil {
			return fmt.Errorf("stopping the wake: %w", err)
		}
	}
	return nil
}

func (c *draWakeExitCtx) theWakesRunHasEnded() error {
	return c.waitEnded(c.runID, 60*time.Second)
}

func (c *draWakeExitCtx) theReadyTimeoutPasses() error {
	time.Sleep(wakeExitReadyTimeout)
	return c.waitEnded(c.runID, 60*time.Second)
}

func (c *draWakeExitCtx) workingContainer() (string, error) {
	started, _, _, _, _ := c.rt.calls()
	if len(started) != 1 {
		return "", fmt.Errorf("want one agent container, started %v", started)
	}
	return started[0], nil
}

func (c *draWakeExitCtx) theContainerPrintsAndExitsMidStep(output string, code int) error {
	id, err := c.workingContainer()
	if err != nil {
		return err
	}
	c.exited = time.Now()
	c.rt.crash(id, output+"\n", code)
	return nil
}

func (c *draWakeExitCtx) theContainerExitsMidStep(code int) error {
	return c.theContainerPrintsAndExitsMidStep("", code)
}

func (c *draWakeExitCtx) theAgentReportsAndExits(result string, code int) error {
	id, err := c.workingContainer()
	if err != nil {
		return err
	}
	c.rt.pool.DeliverResult(id, &pb.StepResult{RequestId: c.reqID, Result: result})
	c.exited = time.Now()
	c.rt.crash(id, "", code)
	return nil
}

// ─── Then ────────────────────────────────────────────────────────────────────

func (c *draWakeExitCtx) theRunEndsAsWithin(status string, seconds int) error {
	limit := time.Duration(seconds) * time.Second
	if err := c.waitEnded(c.runID, limit-time.Since(c.woken)); err != nil {
		return err
	}
	return c.theRunEndsAs(status)
}

func (c *draWakeExitCtx) theRunEndsAs(status string) error {
	if err := c.waitEnded(c.runID, 60*time.Second); err != nil {
		return err
	}
	if got := c.runState(c.runID); string(got) != status {
		return fmt.Errorf("run %s ended %q, want %q", c.runID, got, status)
	}
	return nil
}

func (c *draWakeExitCtx) theWakesStepEndsAs(result string) error {
	// Step outcomes are persisted as captures: a start row (no result) and a
	// completion row per step.
	caps, err := c.store.GetCaptures(context.Background(), c.runID)
	if err != nil {
		return err
	}
	var done int
	for _, se := range caps {
		if se.Result == "" {
			continue
		}
		done++
		if se.Result != result {
			return fmt.Errorf("step %q ended %q, want %q", se.StepName, se.Result, result)
		}
	}
	if done == 0 {
		return fmt.Errorf("run %s recorded no completed steps", c.runID)
	}
	return nil
}

// logStream collects what StreamLogs (the handler behind `cloche logs`) sends.
type logStream struct {
	grpclib.ServerStream
	entries []*pb.LogEntry
}

func (l *logStream) Send(e *pb.LogEntry) error { l.entries = append(l.entries, e); return nil }
func (l *logStream) Context() context.Context  { return context.Background() }

func (c *draWakeExitCtx) clocheLogsContains(text string) error {
	ls := &logStream{}
	if err := c.srv.StreamLogs(&pb.StreamLogsRequest{RunId: c.runID}, ls); err != nil {
		return err
	}
	var all strings.Builder
	for _, e := range ls.entries {
		all.WriteString(e.Message)
		all.WriteString("\n")
	}
	if !strings.Contains(all.String(), text) {
		return fmt.Errorf("cloche logs for %s does not contain %q:\n%s", c.runID, text, all.String())
	}
	return nil
}

// everyStarted reports whether every container the wake started is in got.
func everyStarted(started, got []string) error {
	if len(started) == 0 {
		return fmt.Errorf("no container was started")
	}
	have := map[string]bool{}
	for _, id := range got {
		have[id] = true
	}
	for _, id := range started {
		if !have[id] {
			return fmt.Errorf("container %s: not torn down (got %v)", id, got)
		}
	}
	return nil
}

func (c *draWakeExitCtx) theSidecarHasBeenRemoved() error {
	started, _, _, torn, _ := c.rt.calls()
	if err := everyStarted(started, torn); err != nil {
		return fmt.Errorf("egress sidecar: %w", err)
	}
	return nil
}

func (c *draWakeExitCtx) theNetworkHasBeenRemoved() error {
	started, _, _, _, networks := c.rt.calls()
	if err := everyStarted(started, networks); err != nil {
		return fmt.Errorf("docker network: %w", err)
	}
	return nil
}

func (c *draWakeExitCtx) theAgentContainerIsKept() error {
	_, _, removed, _, _ := c.rt.calls()
	if len(removed) > 0 {
		return fmt.Errorf("agent containers were removed: %v", removed)
	}
	return nil
}

func (c *draWakeExitCtx) draListShowsLastResult(result string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	out, err := exec.Command(bin, "dra", "list", "--project", c.dir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("cloche dra list: %v\n%s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == c.dra {
			if strings.Contains(line, c.runID+" "+result) {
				return nil
			}
			return fmt.Errorf("cloche dra list row for %s lacks %q:\n%s", c.dra, c.runID+" "+result, out)
		}
	}
	return fmt.Errorf("cloche dra list has no row for %s:\n%s", c.dra, out)
}

func (c *draWakeExitCtx) sessionFileRecordsLastResult(result string) error {
	if got := c.sessionResult(); got != result {
		return fmt.Errorf("session last_result = %q, want %q", got, result)
	}
	return nil
}

func (c *draWakeExitCtx) aSecondWakeIsAccepted() error {
	runID, err := c.srv.WakeDRA(context.Background(), c.dir, c.dra, "another game finished", true)
	if err != nil {
		return fmt.Errorf("second wake refused: %w", err)
	}
	c.extra = append(c.extra, runID)
	return nil
}

func (c *draWakeExitCtx) theHostNotesStillContain(file, text string) error {
	data, err := os.ReadFile(filepath.Join(c.dir, ".cloche", "dras", c.dra, file))
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), text) {
		return fmt.Errorf("host %s = %q, want it to still contain %q", file, data, text)
	}
	return nil
}

func (c *draWakeExitCtx) theStepEndsAsWithin(result string, seconds int) error {
	limit := time.Duration(seconds)*time.Second - time.Since(c.exited)
	if err := c.waitEnded(c.runID, limit); err != nil {
		return err
	}
	return c.theWakesStepEndsAs(result)
}

func (c *draWakeExitCtx) theStepEndsAs(result string) error {
	if err := c.waitEnded(c.runID, 60*time.Second); err != nil {
		return err
	}
	return c.theWakesStepEndsAs(result)
}

// egressNetworks returns the egress network of each container the wake
// started, from the label docker keeps on the (kept) container.
func (c *draWakeExitCtx) egressNetworks() ([]string, error) {
	if c.drt == nil {
		return nil, fmt.Errorf("not a docker scenario")
	}
	ids := c.drt.startedIDs()
	if len(ids) == 0 {
		// A container that exits before reaching "running" fails Start, which
		// removes it, so there is no ID to inspect. Its egress names all start
		// with the run's prefix (a docker name filter is a regexp).
		if c.runID == "" {
			return nil, fmt.Errorf("the DRA was never woken")
		}
		return []string{"cloche-dra-" + regexp.QuoteMeta(c.runID) + ".*"}, nil
	}
	var nets []string
	for _, id := range ids {
		out, err := exec.Command("docker", "inspect", "-f",
			`{{index .Config.Labels "cloche.egress-network"}}`, id).Output()
		if err != nil {
			return nil, fmt.Errorf("inspecting kept container %s: %w", id, err)
		}
		n := strings.TrimSpace(string(out))
		if !strings.HasPrefix(n, "cloche-dra-") {
			return nil, fmt.Errorf("container %s has no egress network label (%q)", id, n)
		}
		nets = append(nets, n)
	}
	return nets, nil
}

func (c *draWakeExitCtx) dockerPsListsNoEgressContainer() error {
	nets, err := c.egressNetworks()
	if err != nil {
		return err
	}
	for _, n := range nets {
		out, err := exec.Command("docker", "ps", "-a", "-q", "--filter", "name=^"+n+"-egress$").Output()
		if err != nil {
			return fmt.Errorf("docker ps -a: %w", err)
		}
		if strings.TrimSpace(string(out)) != "" {
			return fmt.Errorf("egress container %s-egress is still there", n)
		}
	}
	return nil
}

func (c *draWakeExitCtx) dockerNetworkLsListsNoNetwork() error {
	nets, err := c.egressNetworks()
	if err != nil {
		return err
	}
	for _, n := range nets {
		out, err := exec.Command("docker", "network", "ls", "-q", "--filter", "name=^"+n+"$").Output()
		if err != nil {
			return fmt.Errorf("docker network ls: %w", err)
		}
		if strings.TrimSpace(string(out)) != "" {
			return fmt.Errorf("docker network %s is still there", n)
		}
	}
	return nil
}

// ─── L3: daemon restart ──────────────────────────────────────────────────────

// aSessionRunningForAStaleRun leaves what a daemon killed mid-wake leaves: a
// run row still "running" and a session file still saying "running".
func (c *draWakeExitCtx) aSessionRunningForAStaleRun(name string) error {
	if err := c.setupProject(name); err != nil {
		return err
	}
	c.runID = "dra-" + name + "-interrupted"
	run := domain.NewRun(c.runID, name)
	run.ProjectDir = c.dir
	run.State = domain.RunStateRunning
	run.StartedAt = time.Now().Add(-time.Hour)
	if err := c.store.CreateRun(context.Background(), run); err != nil {
		return err
	}
	return dra.UpdateSession(c.dir, name, func(s *dra.Session) {
		s.ID, s.LastRunID, s.LastWakeAt, s.LastResult = dra.NewSessionID(), c.runID, run.StartedAt, "running"
	})
}

// setupProject makes a project with one DRA and an empty store, without a
// server: the daemon has not started yet.
func (c *draWakeExitCtx) setupProject(name string) error {
	dir, err := os.MkdirTemp("", "cloche-dra-restart-")
	if err != nil {
		return err
	}
	c.dir, c.dra = dir, name
	d := filepath.Join(dir, ".cloche", "dras", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d, "charter.md"), []byte("# Games\n\nWatch the games.\n"), 0o644); err != nil {
		return err
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	c.store = store
	return nil
}

// fakeDockerScript is a stateful stand-in for the docker CLI covering what
// docker.SweepOrphanedEgress runs. Under $FAKE_DOCKER_STATE, networks/<n>
// is a network, containers/<c> holds "<state> <egress-network label>", and
// attached/<n>/<c> a container connected to a network. As with docker, a
// network with containers attached cannot be removed.
const fakeDockerScript = `#!/bin/sh
S="$FAKE_DOCKER_STATE"
echo "$*" >> "$S/calls.log"
case "$1 $2" in
"network ls") ls "$S/networks" ;;
"ps -a")
	case "$4" in
	label=cloche.egress-network=*)
		want="${4#label=cloche.egress-network=}"
		for f in "$S"/containers/*; do
			[ -f "$f" ] || continue
			set -- $(cat "$f")
			[ "$2" = "$want" ] && echo "$(basename "$f") $1"
		done ;;
	*) ls "$S/containers" ;;
	esac ;;
"network disconnect") rm -f "$S/attached/$4/$5" ;;
"network rm")
	if [ -n "$(ls "$S/attached/$3" 2>/dev/null)" ]; then
		echo "error: network $3 has active endpoints" >&2; exit 1
	fi
	rm -rf "$S/networks/$3" "$S/attached/$3" ;;
"rm -f") rm -f "$S/containers/$3" "$S"/attached/*/"$3" ;;
*) echo "fake docker: unsupported: $*" >&2; exit 1 ;;
esac
`

// leftBehindEgress installs the fake docker holding what a wake killed by a
// restart leaves: its internal network, the egress sidecar still running on
// it, and the stopped agent container still attached.
func (c *draWakeExitCtx) leftBehindEgress() error {
	dir, err := os.MkdirTemp("", "cloche-fake-docker-")
	if err != nil {
		return err
	}
	c.fakeDocker = dir
	c.leakedNet, c.leakedSidecar, c.keptMain = "cloche-dra-wake1", "cloche-dra-wake1-egress", "wake1"
	files := map[string]string{
		"docker":                                                fakeDockerScript,
		"state/networks/" + c.leakedNet:                         "",
		"state/containers/" + c.leakedSidecar:                   "running -",
		"state/containers/" + c.keptMain:                        "exited " + c.leakedNet,
		"state/attached/" + c.leakedNet + "/" + c.leakedSidecar: "",
		"state/attached/" + c.leakedNet + "/" + c.keptMain:      "",
	}
	for f, body := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			return err
		}
	}
	c.oldPath = os.Getenv("PATH")
	os.Setenv("PATH", dir+string(os.PathListSeparator)+c.oldPath)
	os.Setenv("FAKE_DOCKER_STATE", filepath.Join(dir, "state"))
	return nil
}

// theDaemonStartsUp runs cloched's startup sweeps (cmd/cloched/main.go) in
// order. The egress sweep only runs against the fake docker: against the
// real one it would sweep the developer's own leftovers.
func (c *draWakeExitCtx) theDaemonStartsUp() error {
	ctx := context.Background()
	if c.store != nil {
		if _, err := c.store.FailStaleRuns(ctx); err != nil {
			return err
		}
		if _, err := dra.SettleInterruptedWakes(ctx, c.store); err != nil {
			return err
		}
	}
	if c.fakeDocker != "" {
		if _, err := docker.SweepOrphanedEgress(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (c *draWakeExitCtx) fakeDockerHas(kind, name string) bool {
	_, err := os.Stat(filepath.Join(c.fakeDocker, "state", kind, name))
	return err == nil
}

func (c *draWakeExitCtx) leftBehindEgressRemoved() error {
	if c.fakeDockerHas("containers", c.leakedSidecar) {
		return fmt.Errorf("egress sidecar %s is still there", c.leakedSidecar)
	}
	if c.fakeDockerHas("networks", c.leakedNet) {
		calls, _ := os.ReadFile(filepath.Join(c.fakeDocker, "state", "calls.log"))
		return fmt.Errorf("network %s is still there; docker calls:\n%s", c.leakedNet, calls)
	}
	return nil
}

func (c *draWakeExitCtx) stoppedContainerStillThere() error {
	if !c.fakeDockerHas("containers", c.keptMain) {
		return fmt.Errorf("stopped agent container %s was removed", c.keptMain)
	}
	return nil
}

// ─── Scenario initializer ────────────────────────────────────────────────────

func initDRAWakeContainerExitScenarios(ctx *godog.ScenarioContext) {
	c := &draWakeExitCtx{}
	ctx.Before(func(cx context.Context, _ *godog.Scenario) (context.Context, error) {
		*c = draWakeExitCtx{}
		return cx, nil
	})
	ctx.After(func(cx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		c.cleanup()
		return cx, err
	})

	ctx.Step(`^a DRA "([^"]*)" whose agent container exits at once with code (\d+)$`, c.aDRAWhoseContainerExitsAtOnce)
	ctx.Step(`^a DRA "([^"]*)" whose agent container prints "([^"]*)" and exits at once with code (\d+)$`, c.aDRAWhoseContainerPrintsAndExitsAtOnce)
	ctx.Step(`^the host copy of the DRA's "([^"]*)" contains "([^"]*)"$`, c.theHostNotesContain)
	ctx.Step(`^a DRA "([^"]*)" whose agent container stays up but never becomes ready$`, c.aDRAWhoseContainerNeverBecomesReady)
	ctx.Step(`^a DRA "([^"]*)" whose wake will end by "([^"]*)"$`, c.aDRAWhoseWakeWillEndBy)
	ctx.Step(`^a DRA "([^"]*)" whose agent is ready and working on a step$`, c.aDRAWhoseAgentIsWorkingOnAStep)
	ctx.Step(`^the agent's connection to the daemon is held open by the egress sidecar$`, c.theAgentConnectionIsHeldOpen)
	ctx.Step(`^Docker is available$`, c.dockerIsAvailable)
	ctx.Step(`^a DRA "([^"]*)" whose agent container exits with code (\d+) "([^"]*)"$`, c.aDRAWhoseContainerExitsWhen)

	ctx.Step(`^the DRA is woken$`, c.theDRAIsWoken)
	ctx.Step(`^the wake's run has ended$`, c.theWakesRunHasEnded)
	ctx.Step(`^the agent ready timeout passes$`, c.theReadyTimeoutPasses)
	ctx.Step(`^the agent container prints "([^"]*)" and exits with code (\d+) before reporting a result$`, c.theContainerPrintsAndExitsMidStep)
	ctx.Step(`^the agent container exits with code (\d+) before reporting a result$`, c.theContainerExitsMidStep)
	ctx.Step(`^the agent reports the result "([^"]*)" and its container exits with code (\d+)$`, c.theAgentReportsAndExits)

	ctx.Step(`^the wake's run ends as "([^"]*)" within (\d+) seconds$`, c.theRunEndsAsWithin)
	ctx.Step(`^the wake's run ends as "([^"]*)"$`, c.theRunEndsAs)
	ctx.Step(`^the wake's step ends as "([^"]*)"$`, c.theWakesStepEndsAs)
	ctx.Step(`^"cloche logs" for the run contains "([^"]*)"$`, c.clocheLogsContains)
	ctx.Step(`^the run's egress sidecar has been removed$`, c.theSidecarHasBeenRemoved)
	ctx.Step(`^the run's docker network has been removed$`, c.theNetworkHasBeenRemoved)
	ctx.Step(`^the stopped agent container is kept for debugging$`, c.theAgentContainerIsKept)
	ctx.Step(`^"cloche dra list" shows the DRA's last result as "([^"]*)"$`, c.draListShowsLastResult)
	ctx.Step(`^the DRA session file records last_result "([^"]*)"$`, c.sessionFileRecordsLastResult)
	ctx.Step(`^a second wake of the DRA is accepted$`, c.aSecondWakeIsAccepted)
	ctx.Step(`^the host copy of "([^"]*)" still contains "([^"]*)"$`, c.theHostNotesStillContain)
	ctx.Step(`^the step ends as "([^"]*)" within (\d+) seconds$`, c.theStepEndsAsWithin)
	ctx.Step(`^the step ends as "([^"]*)"$`, c.theStepEndsAs)
	ctx.Step(`^"docker ps -a" lists no egress container for the run$`, c.dockerPsListsNoEgressContainer)
	ctx.Step(`^"docker network ls" lists no cloche-dra network for the run$`, c.dockerNetworkLsListsNoNetwork)

	ctx.Step(`^a DRA "([^"]*)" whose session file records last_result "running" for a run the store holds as running$`, c.aSessionRunningForAStaleRun)
	ctx.Step(`^an egress sidecar and network left behind by a wake whose agent container has stopped$`, c.leftBehindEgress)
	ctx.Step(`^the daemon starts up$`, c.theDaemonStartsUp)
	ctx.Step(`^the left-behind egress sidecar and network have been removed$`, c.leftBehindEgressRemoved)
	ctx.Step(`^the stopped agent container is still there$`, c.stoppedContainerStillThere)
}
