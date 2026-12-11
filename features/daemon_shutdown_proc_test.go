package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// L2 (wrapped_cloche-aa6.2) harness: a real cloched process, built from
// cmd/cloched, with its own HOME, database and port. Host runs are real host
// workflows started with the real `cloche run`; their steps record their pid
// and markers in the project directory so the scenario can tell which steps
// started and whether they were killed.

// procHostRunGrace shortens cloched's host-run grace period
// (CLOCHE_SHUTDOWN_GRACE) so the "step ignores cancellation" scenario does not
// take the production 15s. procShutdownBound is that grace plus cloched's
// fixed 5s gRPC stop bound plus slack; it stays well under make install's
// 30s SIGKILL.
const (
	procHostRunGrace  = 3 * time.Second
	procShutdownBound = procHostRunGrace + 5*time.Second + 2*time.Second
)

var (
	clochedBuildOnce sync.Once
	clochedBinary    string
	clochedBuildErr  error
)

func clochedBinaryPath() (string, error) {
	clochedBuildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "cloched-bin-")
		if err != nil {
			clochedBuildErr = err
			return
		}
		clochedBinary = filepath.Join(dir, "cloched")
		out, err := exec.Command("go", "build", "-o", clochedBinary, "github.com/swordsmanluke/cloche/cmd/cloched").CombinedOutput()
		if err != nil {
			clochedBuildErr = fmt.Errorf("build cloched: %v\n%s", err, out)
		}
	})
	return clochedBinary, clochedBuildErr
}

// lockedBuffer is the daemon's log (stderr), written by the process and read
// by the scenario.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type daemonProc struct {
	dir     string // project dir (also holds step markers)
	home    string
	db      string
	addr    string
	cmd     *exec.Cmd
	log     lockedBuffer
	exited  chan struct{}
	exitAt  time.Time
	state   *os.ProcessState
	stopAt  time.Time
	runIDs  map[string]string
	loopRun int // lines in loop.runs when shutdown began
}

func startDaemonProc() (*daemonProc, error) { return startDaemonProcWith(nil) }

// startDaemonProcWith is startDaemonProc with a hook that runs after the
// project and HOME exist but before cloched starts (e.g. to write a config).
func startDaemonProcWith(prep func(p *daemonProc) error) (*daemonProc, error) {
	bin, err := clochedBinaryPath()
	if err != nil {
		return nil, err
	}
	cli, err := questionsBinary()
	if err != nil {
		return nil, err
	}
	p := &daemonProc{exited: make(chan struct{}), runIDs: map[string]string{}}
	if p.dir, err = os.MkdirTemp("", "daemon-proc-"); err != nil {
		return nil, err
	}
	p.home = filepath.Join(p.dir, ".home")
	if err := os.MkdirAll(filepath.Join(p.dir, ".cloche"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p.home, 0o755); err != nil {
		return nil, err
	}
	p.db = filepath.Join(p.home, "cloche.db")
	if prep != nil {
		if err := prep(p); err != nil {
			return p, err
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p.addr = ln.Addr().String()
	_ = ln.Close()

	p.cmd = exec.Command(bin)
	p.cmd.Dir = p.dir
	p.cmd.Env = p.env(
		"CLOCHE_DB="+p.db,
		"CLOCHE_RUNTIME=local",
		"CLOCHE_SHUTDOWN_GRACE="+procHostRunGrace.String(),
		// Host steps find the freshly built `cloche` first.
		"PATH="+filepath.Dir(cli)+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	p.cmd.Stdout, p.cmd.Stderr = &p.log, &p.log
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		_ = p.cmd.Wait()
		p.exitAt, p.state = time.Now(), p.cmd.ProcessState
		close(p.exited)
	}()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(p.log.String(), "cloched listening on") {
		select {
		case <-p.exited:
			return p, fmt.Errorf("cloched exited during startup:\n%s", p.log.String())
		default:
		}
		if time.Now().After(deadline) {
			return p, fmt.Errorf("cloched did not start listening:\n%s", p.log.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
	return p, nil
}

// env is the daemon's and the CLI's environment: the test's, minus any
// CLOCHE_* settings, with this daemon's HOME and address.
func (p *daemonProc) env(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CLOCHE_") || strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "PATH=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+p.home, "CLOCHE_ADDR="+p.addr)
	hasPath := false
	for _, kv := range extra {
		hasPath = hasPath || strings.HasPrefix(kv, "PATH=")
	}
	if !hasPath {
		env = append(env, "PATH="+os.Getenv("PATH"))
	}
	return append(env, extra...)
}

// cli runs the real cloche binary in the project dir against this daemon.
func (p *daemonProc) cli(args ...string) (stdout, stderr string, code int, err error) {
	bin, err := questionsBinary()
	if err != nil {
		return "", "", 0, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = p.dir
	cmd.Env = p.env()
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	runErr := cmd.Run()
	var ee *exec.ExitError
	switch {
	case errors.As(runErr, &ee):
		code = ee.ExitCode()
	case runErr != nil:
		return "", "", 0, runErr
	}
	return out.String(), errOut.String(), code, nil
}

var startedRunRE = regexp.MustCompile(`Started run: (\S+)`)

// startHostRun writes host workflow name with the given steps and wiring and
// starts it with `cloche run`.
func (p *daemonProc) startHostRun(name, body string) error {
	src := fmt.Sprintf("workflow %s {\n  host {}\n%s}\n", name, body)
	if err := os.WriteFile(filepath.Join(p.dir, ".cloche", name+".cloche"), []byte(src), 0o644); err != nil {
		return err
	}
	out, errOut, code, err := p.cli("run", name)
	if err != nil {
		return err
	}
	m := startedRunRE.FindStringSubmatch(out)
	if code != 0 || m == nil {
		return fmt.Errorf("cloche run %s exited %d\nstdout: %s\nstderr: %s", name, code, out, errOut)
	}
	p.runIDs[name] = m[1]
	return nil
}

// busyStep is a long-running step that records its pid (exec: the pid is the
// sleep itself, so cancelling the step kills it). Every result goes to next,
// including timeout, which is what a host script step reports when its
// context is cancelled: only the daemon's shutdown handling may stop next
// from starting.
func busyStep(name, next string) string {
	return fmt.Sprintf(`  step busy {
    run = "echo $$ > %s.busy.pid; exec sleep 30"
    results = [success, fail, timeout]
  }
  busy:success -> %s
  busy:fail -> %s
  busy:timeout -> %s
`, name, next, next, next)
}

func (p *daemonProc) marker(name string) string { return filepath.Join(p.dir, name) }

func (p *daemonProc) readPid(file string) (int, error) {
	b, err := os.ReadFile(p.marker(file))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

func pidAlive(pid int) bool {
	_, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
	return err == nil
}

// waitPidFile waits for a step to write its pid and returns it.
func (p *daemonProc) waitPidFile(file string) (int, error) {
	deadline := time.Now().Add(15 * time.Second)
	for {
		if pid, err := p.readPid(file); err == nil && pid > 0 {
			return pid, nil
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("step did not write %s; daemon log:\n%s", file, p.log.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (p *daemonProc) waitPidGone(file string, timeout time.Duration) error {
	pid, err := p.readPid(file)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for pidAlive(pid) {
		if time.Now().After(deadline) {
			return fmt.Errorf("step process %d (%s) still running after %v", pid, file, timeout)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return nil
}

// shutdown runs `cloche shutdown --force` against the daemon.
func (p *daemonProc) shutdown() (stdout, stderr string, code int, err error) {
	p.markShutdownStart()
	return p.cli("shutdown", "--force")
}

func (p *daemonProc) sigterm() error {
	p.markShutdownStart()
	return p.cmd.Process.Signal(syscall.SIGTERM)
}

func (p *daemonProc) markShutdownStart() {
	p.stopAt = time.Now()
	p.loopRun = p.loopRuns()
}

// waitExit waits for the daemon to exit within procShutdownBound of the
// shutdown starting.
func (p *daemonProc) waitExit() error {
	if p.stopAt.IsZero() {
		return errors.New("shutdown was never started")
	}
	select {
	case <-p.exited:
	case <-time.After(time.Until(p.stopAt.Add(procShutdownBound))):
		return fmt.Errorf("daemon still running %v after shutdown began; log:\n%s", procShutdownBound, p.log.String())
	}
	if took := p.exitAt.Sub(p.stopAt); took > procShutdownBound {
		return fmt.Errorf("daemon took %v to exit; bound is %v", took, procShutdownBound)
	}
	return nil
}

func (p *daemonProc) exitedCleanly() error {
	if err := p.waitExit(); err != nil {
		return err
	}
	ws, ok := p.state.Sys().(syscall.WaitStatus)
	if ok && ws.Signaled() {
		return fmt.Errorf("daemon was killed by a signal (%v)", p.state)
	}
	if !p.state.Success() {
		return fmt.Errorf("daemon exited with %v; log:\n%s", p.state, p.log.String())
	}
	return nil
}

// runState reads a run's final state from the daemon's database once the
// daemon has exited.
func (p *daemonProc) runState(name string) (domain.RunState, error) {
	if err := p.waitExit(); err != nil {
		return "", err
	}
	id, ok := p.runIDs[name]
	if !ok {
		return "", fmt.Errorf("no run named %q in this scenario", name)
	}
	store, err := sqlite.NewStore(p.db)
	if err != nil {
		return "", err
	}
	defer store.Close()
	run, err := store.GetRun(context.Background(), id)
	if err != nil {
		return "", err
	}
	return run.State, nil
}

// loopRuns counts the main runs the orchestration loop has started: each
// appends a line to loop.runs.
func (p *daemonProc) loopRuns() int {
	b, err := os.ReadFile(p.marker("loop.runs"))
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

// cleanup kills anything a failed scenario left behind: the daemon itself
// and step processes (a step that ignores cancellation outlives it).
func (p *daemonProc) cleanup() {
	select {
	case <-p.exited:
	default:
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
	if entries, err := os.ReadDir(p.dir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".pid") {
				if pid, err := p.readPid(e.Name()); err == nil && pid > 0 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		}
	}
	_ = os.RemoveAll(p.dir)
}
