package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	grpclib "google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for features/daemon_shutdown.feature (wrapped_cloche-aa6).
//
// L1 steps drive the shutdown command surface end to end: the real `cloche`
// binary talks over gRPC to the real daemon server (in-process), whose host
// runs are real host workflows blocked in a long `exec sleep` step. The
// container run goes through RunWorkflow too; only its container runtime is
// faked (shutdownFakeRuntime: Start succeeds, output stays open until the
// scenario ends). The daemon's shutdown func only records that it was
// called — process exit is L2's.
// L2 steps drive a real daemon shutdown against a cloched process
// (daemon_shutdown_proc_test.go): host runs cancelled and awaited, no new
// step started, gRPC server stopped with a timeout, process exits within the
// bound, and SIGTERM taking the same path. Steps shared with L1 ("the user
// runs ...", "host runs ... are cancelled") act on the process when one is
// running.

func init() { registerScenarios(initDaemonShutdownScenarios) }

// shutdownFakeRuntime is a container runtime whose containers start at once
// and produce no output until the scenario ends (close). Shutdown does not
// stop container runs in L1, so Stop is never expected but harmless.
type shutdownFakeRuntime struct {
	mu      sync.Mutex
	n       int
	writers map[string]*io.PipeWriter
	readers map[string]*io.PipeReader
}

func newShutdownFakeRuntime() *shutdownFakeRuntime {
	return &shutdownFakeRuntime{writers: map[string]*io.PipeWriter{}, readers: map[string]*io.PipeReader{}}
}

func (r *shutdownFakeRuntime) Start(_ context.Context, _ ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	id := fmt.Sprintf("shutdown-fake-%d", r.n)
	pr, pw := io.Pipe()
	r.readers[id], r.writers[id] = pr, pw
	return id, nil
}

func (r *shutdownFakeRuntime) finish(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.writers[id]; w != nil {
		_ = w.Close()
		delete(r.writers, id)
	}
}

func (r *shutdownFakeRuntime) close() {
	r.mu.Lock()
	ids := make([]string, 0, len(r.writers))
	for id := range r.writers {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		r.finish(id)
	}
}

func (r *shutdownFakeRuntime) Stop(_ context.Context, id string) error { r.finish(id); return nil }
func (r *shutdownFakeRuntime) AttachOutput(_ context.Context, id string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pr, ok := r.readers[id]
	if !ok {
		return nil, fmt.Errorf("no container %s", id)
	}
	return pr, nil
}
func (r *shutdownFakeRuntime) Wait(_ context.Context, _ string) (int, error) { return 0, nil }
func (r *shutdownFakeRuntime) CopyFrom(_ context.Context, _, _, _ string) error {
	return nil
}
func (r *shutdownFakeRuntime) Logs(_ context.Context, _ string) (string, error) { return "", nil }
func (r *shutdownFakeRuntime) Remove(_ context.Context, _ string) error         { return nil }
func (r *shutdownFakeRuntime) Inspect(_ context.Context, _ string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{Running: true}, nil
}
func (r *shutdownFakeRuntime) Attach(_ context.Context, _ string) (io.ReadWriteCloser, error) {
	return nil, errors.New("attach not supported")
}

// daemonShutdownCtx is one scenario's daemon: server, store, project, and
// the run IDs behind the scenario's short names ("jgtk" -> "<attempt>-jgtk").
type daemonShutdownCtx struct {
	dir      string
	store    *sqlite.Store
	rt       *shutdownFakeRuntime
	srv      *adaptgrpc.ClocheServer
	gsrv     *grpclib.Server
	addr     string
	runIDs   map[string]string
	shutdown chan struct{}

	// proc is the L2 scenarios' real cloched process (daemon_shutdown_proc_test.go).
	proc *daemonProc

	stdout, stderr string
	exitCode       int
}

func (d *daemonShutdownCtx) cleanup() {
	if d.proc != nil {
		d.proc.cleanup()
	}
	if d.srv != nil {
		// Cancel any host run still sleeping so its process does not outlive
		// the scenario. Best-effort teardown: the scenario's verdict is
		// already decided, so a failure here has nothing to report to.
		_, _ = d.srv.Shutdown(context.Background(), &pb.ShutdownRequest{Force: true})
	}
	if d.rt != nil {
		d.rt.close()
	}
	if d.gsrv != nil {
		d.gsrv.Stop()
	}
	if d.store != nil {
		// Give cancelled host runs a moment to record their end.
		time.Sleep(100 * time.Millisecond)
		_ = d.store.Close()
	}
	if d.dir != "" {
		_ = os.RemoveAll(d.dir)
	}
	*d = daemonShutdownCtx{}
}

func (d *daemonShutdownCtx) start() error {
	if d.srv != nil {
		return nil
	}
	dir, err := os.MkdirTemp("", "daemon-shutdown-")
	if err != nil {
		return err
	}
	d.dir = dir
	if err := os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
		return err
	}
	store, err := sqlite.NewStore(filepath.Join(dir, "cloche.db"))
	if err != nil {
		return err
	}
	d.store = store
	d.rt = newShutdownFakeRuntime()
	d.srv = adaptgrpc.NewClocheServerWithCaptures(store, store, d.rt, "shutdown-test:latest")
	d.srv.SetTaskStore(store)
	d.shutdown = make(chan struct{}, 1)
	// The L1 scenarios check the shutdown command's surface against an
	// in-process server, so the shutdown func only records that the daemon
	// would exit. The L2 scenarios run a real cloched (startProc).
	d.srv.SetShutdownFunc(func() { d.shutdown <- struct{}{} })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	d.addr = ln.Addr().String()
	d.gsrv = grpclib.NewServer()
	pb.RegisterClocheServiceServer(d.gsrv, d.srv)
	go func() { _ = d.gsrv.Serve(ln) }()
	d.runIDs = map[string]string{}
	return nil
}

// startRun writes workflow name (host or container) and starts it through
// RunWorkflow, as `cloche run` would, then waits until the run is running.
func (d *daemonShutdownCtx) startRun(name string, hostRun bool) error {
	if err := d.start(); err != nil {
		return err
	}
	hostBlock := ""
	if hostRun {
		hostBlock = "  host {}\n"
	}
	// exec so cancelling the step's context kills the sleep itself.
	src := fmt.Sprintf("workflow %s {\n%s  step busy {\n    run = \"exec sleep 30\"\n    results = [success]\n  }\n  busy:success -> done\n}\n", name, hostBlock)
	if err := os.WriteFile(filepath.Join(d.dir, ".cloche", name+".cloche"), []byte(src), 0o644); err != nil {
		return err
	}
	resp, err := d.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{WorkflowName: name, ProjectDir: d.dir})
	if err != nil {
		return fmt.Errorf("starting run %s: %w", name, err)
	}
	d.runIDs[name] = resp.RunId
	return d.waitState(name, 10*time.Second, func(s domain.RunState) bool { return s == domain.RunStateRunning })
}

func (d *daemonShutdownCtx) runState(name string) (domain.RunState, error) {
	id, ok := d.runIDs[name]
	if !ok {
		return "", fmt.Errorf("no run named %q in this scenario", name)
	}
	run, err := d.store.GetRun(context.Background(), id)
	if err != nil {
		return "", err
	}
	return run.State, nil
}

func (d *daemonShutdownCtx) waitState(name string, timeout time.Duration, ok func(domain.RunState) bool) error {
	deadline := time.Now().Add(timeout)
	var last domain.RunState
	var lastErr error
	for time.Now().Before(deadline) {
		// The run record can appear a moment after RunWorkflow returns.
		s, err := d.runState(name)
		if err == nil && ok(s) {
			return nil
		}
		last, lastErr = s, err
		time.Sleep(25 * time.Millisecond)
	}
	if lastErr != nil {
		return fmt.Errorf("run %s (%s) after %v: %w", name, d.runIDs[name], timeout, lastErr)
	}
	return fmt.Errorf("run %s (%s) still %s after %v", name, d.runIDs[name], last, timeout)
}

// cli runs the real cloche binary against the scenario's daemon.
func (d *daemonShutdownCtx) cli(args ...string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR="+d.addr)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	runErr := cmd.Run()
	d.stdout, d.stderr, d.exitCode = out.String(), errOut.String(), 0
	var ee *exec.ExitError
	switch {
	case errors.As(runErr, &ee):
		d.exitCode = ee.ExitCode()
	case runErr != nil:
		return runErr
	}
	return nil
}

func (d *daemonShutdownCtx) cancelled(name string) error {
	return d.waitState(name, 10*time.Second, func(s domain.RunState) bool {
		return s != domain.RunStateRunning && s != domain.RunStatePending
	})
}

func initDaemonShutdownScenarios(ctx *godog.ScenarioContext) {
	d := &daemonShutdownCtx{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		d.cleanup()
		return c, nil
	})

	// ---- L1: shutdown command surface ----

	ctx.Step(`^the user runs "(cloche shutdown(?: --force)?)"$`, func(cmd string) error {
		if d.proc != nil {
			if cmd != "cloche shutdown --force" {
				return fmt.Errorf("daemon-process scenarios only force shutdown, got %q", cmd)
			}
			return d.procShutdown()
		}
		return d.cli(strings.Fields(cmd)[1:]...)
	})
	ctx.Step(`^host runs "([^"]*)" and "([^"]*)" are cancelled$`, func(a, b string) error {
		if d.proc != nil {
			for _, name := range []string{a, b} {
				if err := d.procRunCancelled(name); err != nil {
					return err
				}
			}
			return nil
		}
		if err := d.cancelled(a); err != nil {
			return err
		}
		return d.cancelled(b)
	})

	// ---- L2: bounded daemon shutdown ----

	ctx.Step(`^the daemon process is running with active host runs "([^"]*)" and "([^"]*)" each in a long-running step$`, func(a, b string) error {
		for _, name := range []string{a, b} {
			if err := d.procHostRun(name, busyStep(name, "done")); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the daemon process is running a host run "([^"]*)" whose step ignores cancellation$`, func(id string) error {
		// Killing the step's shell leaves the background sleep holding the
		// step's output pipe, so the step does not return until it exits.
		body := fmt.Sprintf(`  step stubborn {
    run = "sleep 30 & echo $! > %s.stubborn.pid; wait"
    results = [success, fail]
  }
  stubborn:success -> done
  stubborn:fail -> done
`, id)
		if err := d.startProc(); err != nil {
			return err
		}
		if err := d.proc.startHostRun(id, body); err != nil {
			return err
		}
		_, err := d.proc.waitPidFile(id + ".stubborn.pid")
		return err
	})
	ctx.Step(`^an orchestration loop is running in the daemon process$`, func() error {
		if err := d.startProc(); err != nil {
			return err
		}
		mainWF := `workflow main {
  host {}
  step work {
    run = "echo started >> loop.runs; echo $$ > loop.busy.pid; exec sleep 30"
    results = [success, fail]
  }
  work:success -> done
  work:fail -> done
}
`
		if err := os.WriteFile(d.proc.marker(filepath.Join(".cloche", "main.cloche")), []byte(mainWF), 0o644); err != nil {
			return err
		}
		// The loop counts the scenario's busy host runs against its
		// capacity; 3 leaves one slot for main.
		if out, errOut, code, err := d.proc.cli("loop", "--max", "3"); err != nil {
			return err
		} else if code != 0 {
			return fmt.Errorf("cloche loop exited %d\nstdout: %s\nstderr: %s", code, out, errOut)
		}
		_, err := d.proc.waitPidFile("loop.busy.pid")
		return err
	})
	ctx.Step(`^the daemon process receives SIGTERM$`, func() error {
		if d.proc == nil {
			return errors.New("no daemon process")
		}
		return d.proc.sigterm()
	})
	ctx.Step(`^the daemon process exits within the shutdown bound$`, func() error {
		return d.proc.waitExit()
	})
	ctx.Step(`^the daemon process did not need SIGKILL$`, func() error {
		return d.proc.exitedCleanly()
	})
	ctx.Step(`^the orchestration loop starts no new runs$`, func() error {
		if err := d.proc.waitExit(); err != nil {
			return err
		}
		if n := d.proc.loopRuns(); n != d.proc.loopRun {
			return fmt.Errorf("the loop started %d main run(s) after shutdown began", n-d.proc.loopRun)
		}
		return nil
	})
}

// nextStep is the step after busy; it leaves a marker as its first action.
func nextStep(id, then string) string {
	return fmt.Sprintf(`  step next {
    run = "touch %s.next.started%s"
    results = [success, fail]
  }
  next:success -> done
  next:fail -> done
`, id, then)
}

func (d *daemonShutdownCtx) startProc() error {
	if d.proc != nil {
		return nil
	}
	p, err := startDaemonProc()
	d.proc = p
	return err
}

// procHostRun starts host run name on the daemon process and waits for its
// busy step to be running.
func (d *daemonShutdownCtx) procHostRun(name, body string) error {
	if err := d.startProc(); err != nil {
		return err
	}
	if err := d.proc.startHostRun(name, body); err != nil {
		return err
	}
	_, err := d.proc.waitPidFile(name + ".busy.pid")
	return err
}

func (d *daemonShutdownCtx) procShutdown() error {
	out, errOut, code, err := d.proc.shutdown()
	d.stdout, d.stderr, d.exitCode = out, errOut, code
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("cloche shutdown --force exited %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	return nil
}

// procRunCancelled: the run's step process is killed and the run ends
// cancelled or failed.
func (d *daemonShutdownCtx) procRunCancelled(name string) error {
	if err := d.proc.waitPidGone(name+".busy.pid", 10*time.Second); err != nil {
		return err
	}
	return d.procRunEnded(name)
}

func (d *daemonShutdownCtx) procRunEnded(name string) error {
	s, err := d.proc.runState(name)
	if err != nil {
		return err
	}
	if s != domain.RunStateCancelled && s != domain.RunStateFailed {
		return fmt.Errorf("host run %s ended %s, want cancelled or failed", name, s)
	}
	return nil
}
