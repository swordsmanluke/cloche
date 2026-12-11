// Package drawaketest runs a real DRA wake container for tests: the DRA image
// in the locked profile, its egress sidecar, and the daemon's real DRA API
// handler served on a host listener that stands in for the dashboard
// listener. Only the task tracker behind the API is fake (FakeTracker).
//
// It is shared by internal/adapters/docker's Docker-backed test and the
// features/dra_http_reach.feature scenarios. Both skip when Docker or the
// DRA image is unavailable (Available).
package drawaketest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// ErrUnavailable is returned by Available when Docker or the DRA image is
// missing; callers skip rather than fail.
var ErrUnavailable = errors.New("docker or the DRA image is not available")

// Available reports whether a wake can be started here.
func Available() error {
	if exec.Command("docker", "info").Run() != nil {
		return fmt.Errorf("%w: docker not available", ErrUnavailable)
	}
	if exec.Command("docker", "image", "inspect", docker.DRAImage).Run() != nil {
		return fmt.Errorf("%w: %s not built; run `make docker-dra`", ErrUnavailable, docker.DRAImage)
	}
	return nil
}

// Wake is a running DRA wake container wired to a host DRA API.
type Wake struct {
	Domain      string
	Tracker     *FakeTracker
	ContainerID string

	cfg     ports.ContainerConfig
	project string
	rt      *docker.Runtime
	srv     *http.Server
	store   *sqlite.Store
	mu      sync.Mutex
	status  map[string]int // "METHOD /path" -> last response status
}

// startMu serializes Start: the docker runtime reads the daemon's listen
// addresses from the process environment (CLOCHE_ADDR, CLOCHE_HTTP), as
// cloched sets them, so they are set only for the duration of a Start.
var startMu sync.Mutex

func randomID() string {
	b := make([]byte, 4)
	// crypto/rand.Read never returns an error since Go 1.24 (go.mod: 1.25).
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// freePort returns a TCP port that was free a moment ago.
func freePort() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	return port, err
}

// Start serves the DRA API on a host port and starts a DRA wake container
// for domain (DRA profile, egress sidecar, DRA credential) whose tracker
// holds tasks (task ID -> labels). The container idles until Close.
func Start(ctx context.Context, domainName string, tasks map[string][]string) (*Wake, error) {
	return start(ctx, domainName, tasks, nil, false)
}

// StartSeeded is Start with files (relative path -> content) committed in the
// wake's project, so the container's workspace is seeded with them.
func StartSeeded(ctx context.Context, domainName string, files map[string]string) (*Wake, error) {
	return start(ctx, domainName, nil, files, false)
}

// StartFailing is Start with a container config docker rejects after the
// egress sidecar and network are up, so it exercises Start's failure branch
// (which calls Close). It always returns an error.
func StartFailing(ctx context.Context, domainName string) error {
	w, err := start(ctx, domainName, nil, nil, true)
	if err == nil {
		w.Close()
		return errors.New("StartFailing: wake started despite the invalid config")
	}
	return err
}

func start(ctx context.Context, domainName string, tasks map[string][]string, files map[string]string, failAfterEgress bool) (*Wake, error) {
	w := &Wake{Domain: domainName, Tracker: NewFakeTracker(tasks), status: map[string]int{}}
	ok := false
	defer func() {
		if !ok {
			w.Close()
		}
	}()

	secret := []byte("drawaketest-" + randomID())
	project, err := os.MkdirTemp("", "cloche-drawake-")
	if err != nil {
		return nil, err
	}
	w.project = project
	runID := runIDPrefix + randomID()
	// A container is seeded from a committed base, never from the live tree.
	baseSHA, err := commitProject(project, files)
	if err != nil {
		return nil, err
	}

	httpPort, err := w.serveAPI(ctx, secret, project, runID)
	if err != nil {
		return nil, err
	}

	// A distinct gRPC port (the HTTP listener is still open, so freePort
	// cannot return it), so the HTTP port is reachable only through its own
	// sidecar forward (nothing listens on the gRPC one).
	grpcPort, err := freePort()
	if err != nil {
		return nil, err
	}

	w.rt, err = docker.NewRuntime()
	if err != nil {
		return nil, err
	}
	w.rt.SetMCPSecret(secret)

	cfg := ports.ContainerConfig{
		RunID: runID, ProjectDir: project, HostProjectDir: project, DRA: domainName,
		SeedPush: &ports.PushSeed{RepoDir: project, BaseSHA: baseSHA, Branch: "master"},
		Cmd:      []string{"sleep", "600"},
	}
	if failAfterEgress {
		// An empty variable name makes `docker run` fail after the egress
		// network and sidecar exist.
		cfg.Env = append(cfg.Env, "=invalid")
	}
	startMu.Lock()
	restore := setEnv(map[string]string{
		"CLOCHE_ADDR": "0.0.0.0:" + grpcPort,
		"CLOCHE_HTTP": "0.0.0.0:" + httpPort,
	})
	err = docker.ApplyProfile(&cfg, "dra-"+domainName, map[string]string{"container.profile": "dra"})
	if err == nil {
		w.ContainerID, err = w.rt.Start(ctx, cfg)
	}
	restore()
	startMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("starting DRA wake container: %w", err)
	}
	w.cfg = cfg
	ok = true
	return w, nil
}

// commitProject writes files into dir, makes it a git repository with one
// commit of them (empty if there are none) and returns its SHA.
func commitProject(dir string, files map[string]string) (string, error) {
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return "", err
		}
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "master"},
		{"add", "-A"},
		{"-c", "user.name=drawaketest", "-c", "user.email=drawaketest@localhost", "commit", "-q", "--allow-empty", "-m", "base"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("git %s: %s: %w", args[0], strings.TrimSpace(string(out)), err)
		}
	}
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	return strings.TrimSpace(string(out)), err
}

// serveAPI serves the real DRA API handler, backed by the fake tracker and a
// store holding the active run the credential names, on a host port.
func (w *Wake) serveAPI(ctx context.Context, secret []byte, project, runID string) (string, error) {
	var err error
	// The run the credential names must exist and be active in the store.
	w.store, err = sqlite.NewStore(":memory:")
	if err != nil {
		return "", err
	}
	run := domain.NewRun(runID, "dra-"+w.Domain)
	run.ProjectDir = project
	run.Start()
	if err := w.store.CreateRun(ctx, run); err != nil {
		return "", err
	}
	h, err := web.NewHandler(w.store, w.store, web.WithDRAAccess(secret), web.WithTaskProvider(w.Tracker))
	if err != nil {
		return "", err
	}

	// The sidecar reaches the host through Docker's host gateway, so the
	// listener binds every interface, like a daemon configured with
	// http = "0.0.0.0:<port>" (docs/dras.md, Network).
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return "", err
	}
	_, httpPort, _ := net.SplitHostPort(ln.Addr().String())
	w.srv = &http.Server{Handler: w.recordStatus(h), ReadHeaderTimeout: 10 * time.Second}
	go w.srv.Serve(ln)

	return httpPort, nil
}

// Exec runs argv inside the wake container as the agent user, returning its
// combined output and exit code.
func (w *Wake) Exec(ctx context.Context, argv ...string) (string, int, error) {
	args := append([]string{"exec", "-u", "agent", w.ContainerID}, argv...)
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out.String(), exitErr.ExitCode(), nil
	}
	if err != nil {
		return out.String(), -1, err
	}
	return out.String(), 0, nil
}

// ProjectDir is the wake's project on the host. Close removes it.
func (w *Wake) ProjectDir() string { return w.project }

// NotesPath is the wake's one writable path, relative to the project.
func (w *Wake) NotesPath() string { return w.cfg.Locked.WritablePaths[0] }

// adoptedRuntime lets a ContainerPool take over a container that is already
// running: its Start returns that container instead of creating one.
type adoptedRuntime struct {
	*docker.Runtime
	containerID string
}

func (a adoptedRuntime) Start(context.Context, ports.ContainerConfig) (string, error) {
	return a.containerID, nil
}

// Finish ends the wake the way a run does, through the container pool's
// cleanup: the container is stopped, notes.md is copied back to the host
// project and the container, sidecar and network are removed. It returns the
// container's logs, read before the removal. The project stays until Close.
func (w *Wake) Finish(ctx context.Context) (string, error) {
	pool := docker.NewContainerPool(adoptedRuntime{w.rt, w.ContainerID})
	// The container idles instead of running cloche-agent, so report it ready
	// on the agent's behalf.
	pool.NotifyReady(w.ContainerID)
	if _, err := pool.SessionFor(ctx, w.cfg.RunID, w.cfg); err != nil {
		return "", err
	}
	logs, err := w.rt.Logs(ctx, w.ContainerID)
	if err != nil {
		return "", err
	}
	if err := pool.CleanupAttempt(ctx, w.cfg.RunID, false, true); err != nil {
		return logs, err
	}
	w.ContainerID = ""
	return logs, nil
}

// UpdateTask runs `cloche tasks update <taskID> --add-label <label>` inside
// the container, as a DRA wake does.
func (w *Wake) UpdateTask(ctx context.Context, taskID, label string) (string, int, error) {
	return w.Exec(ctx, "cloche", "tasks", "update", taskID, "--add-label", label)
}

// ConnectDisallowed asks the egress sidecar's CONNECT proxy (HTTPS_PROXY in
// the container) for a host outside the allowlist and returns the proxy's
// status line.
func (w *Wake) ConnectDisallowed(ctx context.Context) (string, error) {
	const script = `p=${HTTPS_PROXY#http://}; p=${p%/}
exec 3<>"/dev/tcp/${p%:*}/${p##*:}" || exit 2
printf 'CONNECT not-allowlisted.invalid:443 HTTP/1.1\r\nHost: not-allowlisted.invalid:443\r\n\r\n' >&3
IFS= read -r line <&3; printf '%s\n' "$line"`
	out, code, err := w.Exec(ctx, "bash", "-c", script)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("probe exited %d: %s", code, strings.TrimSpace(out))
	}
	return strings.TrimSpace(out), nil
}

// LastStatus is the status the DRA API last answered for method and path
// (0 if it was never called), as seen at the daemon's listener.
func (w *Wake) LastStatus(method, path string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status[method+" "+path]
}

// Close removes the container, its sidecar and network, and stops the API.
// Cleanup is best-effort: errors are ignored because nothing can act on them
// at test teardown, and a failed step must not stop the remaining ones.
func (w *Wake) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if w.rt != nil && w.ContainerID != "" {
		_ = w.rt.Remove(ctx, w.ContainerID)
	}
	if w.srv != nil {
		_ = w.srv.Shutdown(ctx)
	}
	if w.store != nil {
		_ = w.store.Close()
	}
	if w.project != "" {
		_ = os.RemoveAll(w.project)
	}
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.code == 0 {
		s.code = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.code == 0 {
		s.code = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (w *Wake) recordStatus(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: rw}
		next.ServeHTTP(sw, r)
		w.mu.Lock()
		w.status[r.Method+" "+r.URL.Path] = sw.code
		w.mu.Unlock()
	})
}

// setEnv sets each variable and returns a func restoring the previous values.
func setEnv(vars map[string]string) func() {
	type prev struct {
		v  string
		ok bool
	}
	saved := map[string]prev{}
	for k, v := range vars {
		old, ok := os.LookupEnv(k)
		saved[k] = prev{old, ok}
		os.Setenv(k, v)
	}
	return func() {
		for k, p := range saved {
			if p.ok {
				os.Setenv(k, p.v)
			} else {
				os.Unsetenv(k)
			}
		}
	}
}
