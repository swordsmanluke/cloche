package features_test

// Step definitions for reverted_behaviour_restored.feature (wrapped_cloche-m3c).
// Starts run through the real Runtime and ContainerPool against the fake docker
// CLI. The lock-down scenarios reuse the harness of
// dra_lockdown_symlinks_test.go (real find/chmod, stubbed chown/gosu).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initRevertedBehaviourRestoredScenarios) }

// revertedRestart handles "the daemon is restarted" for the scenarios here; the
// step itself is registered in loop_resume_gate_test.go.
var revertedRestart func() error

const (
	rbDRA    = "rb-dra"    // a locked run's container name
	rbNormal = "rb-normal" // a normal run's
	rbBase   = "rb-base:1" // the project image's base
	rbImage  = "rb-project:latest"
	// rbSettle is the locked settle window: 5 observations, 300ms apart.
	rbSettle = 1200 * time.Millisecond
)

type revertedWorld struct {
	fake    *fakedocker.Fake
	tmps    []string
	env     map[string]*string
	cleanup []func()

	outside     string // target of the outward symlink
	outsideLink string

	store *sqlite.Store
	db    string

	project string // image project
	runs    int

	normalTook, lockedTook time.Duration

	cfg     ports.ContainerConfig
	release func() error
	started chan error
	err     error
}

func (w *revertedWorld) tmp() (string, error) {
	d, err := os.MkdirTemp("", "reverted-")
	if err == nil {
		w.tmps = append(w.tmps, d)
	}
	return d, err
}

func (w *revertedWorld) setenv(k, v string) error {
	if w.env == nil {
		w.env = map[string]*string{}
	}
	if _, seen := w.env[k]; !seen {
		if old, ok := os.LookupEnv(k); ok {
			w.env[k] = &old
		} else {
			w.env[k] = nil
		}
	}
	return os.Setenv(k, v)
}

func (w *revertedWorld) close() {
	for i := len(w.cleanup) - 1; i >= 0; i-- {
		w.cleanup[i]()
	}
	for k, v := range w.env {
		// Restoring values Setenv already accepted cannot meaningfully fail.
		if v == nil {
			_ = os.Unsetenv(k)
		} else {
			_ = os.Setenv(k, *v)
		}
	}
	for _, d := range w.tmps {
		_ = os.RemoveAll(d)
	}
}

// docker installs the fake docker CLI once, with an empty HOME.
func (w *revertedWorld) docker() error {
	if w.fake != nil {
		return nil
	}
	dir, err := w.tmp()
	if err != nil {
		return err
	}
	if w.fake, err = fakedocker.Install(dir); err != nil {
		return err
	}
	home, err := w.tmp()
	if err != nil {
		return err
	}
	if err := w.setenv("HOME", home); err != nil {
		return err
	}
	return w.setenv("PATH", w.fake.BinDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// callIndex is the position of the first docker call matching want, or -1.
func (w *revertedWorld) callIndex(want func(call []string) bool) (int, error) {
	calls, err := w.fake.Calls()
	if err != nil {
		return -1, err
	}
	return slices.IndexFunc(calls, want), nil
}

func dockerCall(verb, arg string) func([]string) bool {
	return func(c []string) bool { return len(c) > 1 && c[0] == verb && slices.Contains(c[1:], arg) }
}

// ─── Lock-down ───────────────────────────────────────────────────────────

func (w *revertedWorld) projectWithDanglingLink() error {
	if err := lockdownProjectWithRegularFile(); err != nil {
		return err
	}
	return lockdownProjectDanglingSymlink("data/audio/x.wav")
}

func (w *revertedWorld) projectWithOutwardLink() error {
	if err := lockdownProjectWithRegularFile(); err != nil {
		return err
	}
	w.outside = filepath.Join(lockdownW.tmp, "outside.txt")
	if err := os.WriteFile(w.outside, []byte("not the project's\n"), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(w.outside, 0o666); err != nil { // past the umask
		return err
	}
	w.outsideLink = filepath.Join(lockdownW.root, "outward")
	return os.Symlink(w.outside, w.outsideLink)
}

func (w *revertedWorld) outsideTargetUntouched() error {
	if err := lockdownSucceeds(); err != nil {
		return err
	}
	fi, err := os.Stat(w.outside)
	if err != nil {
		return err
	}
	if got := fi.Mode().Perm(); got != 0o666 {
		return fmt.Errorf("outside target's mode is %o, want 666", got)
	}
	// chown is stubbed (the test is not root): ownership is kept when no
	// chown names the target, and the link is only ever chowned with -h.
	calls, err := lockdownW.calls("chown")
	if err != nil {
		return err
	}
	for _, call := range calls {
		if slices.Contains(call, w.outside) || (slices.Contains(call, w.outsideLink) && !slices.Contains(call, "-h")) {
			return fmt.Errorf("chown reaches the outside target: %v", call)
		}
	}
	return lockdownChownOnLinkItself("outward")
}

// ─── Startup sweep ───────────────────────────────────────────────────────

// attemptWithServices records a running attempt and gives docker its service
// container and network.
func (w *revertedWorld) attemptWithServices(id string) error {
	if err := w.docker(); err != nil {
		return err
	}
	if w.store == nil {
		dir, err := w.tmp()
		if err != nil {
			return err
		}
		w.db = filepath.Join(dir, "cloche.db")
		if w.store, err = sqlite.NewStore(w.db); err != nil {
			return err
		}
		w.cleanup = append(w.cleanup, func() { _ = w.store.Close() })
	}
	at := domain.NewAttempt("task-" + id)
	at.ID = id
	if err := w.store.SaveAttempt(context.Background(), at); err != nil {
		return err
	}
	net := "cloche-" + id
	if err := w.fake.AddNetwork(net, map[string]string{"cloche.attempt": id}); err != nil {
		return err
	}
	return w.fake.AddContainer(net+"-db", net, map[string]string{"cloche.attempt": id, "cloche.service": "db"}, true)
}

// restartRealDaemon starts a freshly built cloched on the store and fake
// docker, and stops it once it is listening: the startup sweeps are done then.
func (w *revertedWorld) restartRealDaemon() error {
	bin, err := clochedBinaryPath()
	if err != nil {
		return err
	}
	dir, err := w.tmp()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	p := &daemonProc{home: dir, addr: ln.Addr().String()}
	if err := ln.Close(); err != nil {
		return err
	}
	cmd := exec.Command(bin)
	cmd.Dir = dir
	cmd.Env = p.env("CLOCHE_DB="+w.db, "CLOCHE_RUNTIME=docker", "PATH="+os.Getenv("PATH"))
	var log lockedBuffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(log.String(), "cloched listening on"); {
		if time.Now().After(deadline) {
			return fmt.Errorf("cloched did not start listening:\n%s", log.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
	return nil
}

func (w *revertedWorld) orphanedRun() error {
	if err := w.attemptWithServices("rb-dead"); err != nil {
		return err
	}
	revertedRestart = w.restartRealDaemon
	return nil
}

// runningRun sets up an attempt the store still has as running when the sweep
// looks. A whole daemon start would first fail it (FailStaleAttempts), so this
// scenario runs the daemon's sweep call alone, with an orphan beside it to show
// the sweep really ran.
func (w *revertedWorld) runningRun() error {
	if err := w.attemptWithServices("rb-live"); err != nil {
		return err
	}
	if err := w.fake.AddNetwork("cloche-rb-gone", map[string]string{"cloche.attempt": "rb-gone"}); err != nil {
		return err
	}
	revertedRestart = func() error {
		ctx := context.Background()
		_, err := docker.SweepOrphanedServices(ctx, docker.StoreRunningCheck(ctx, w.store))
		if err == nil && w.fake.HasNetwork("cloche-rb-gone") {
			return errors.New("the sweep did not remove the unknown attempt's network")
		}
		return err
	}
	return nil
}

func (w *revertedWorld) servicesPresent(id string, want bool) error {
	_, container := w.fake.Container("cloche-" + id + "-db")
	network := w.fake.HasNetwork("cloche-" + id)
	if container != want || network != want {
		return fmt.Errorf("attempt %s: service present=%v network present=%v, want %v", id, container, network, want)
	}
	return nil
}

// ─── Starts ──────────────────────────────────────────────────────────────

// startFromImage starts one run's container through the pool, which checks the
// project image first.
func (w *revertedWorld) startFromImage() error {
	w.runs++
	run := fmt.Sprintf("rb-run%d", w.runs)
	if err := w.fake.ResetCalls(); err != nil {
		return err
	}
	pool := docker.NewContainerPool(&docker.Runtime{})
	pool.NotifyReady(run)
	key := run + ":develop:img"
	_, err := pool.SessionFor(context.Background(), key, ports.ContainerConfig{
		Image: rbImage, RunID: run, WorkflowName: "develop", HostProjectDir: w.project,
		ImageSpec: &ports.ImageSpec{
			Tag: rbImage, Name: domain.DefaultImageName,
			Dockerfile: filepath.Join(w.project, ".cloche", "Dockerfile"), Context: w.project,
		},
	})
	if err != nil {
		return err
	}
	// Ends the pool's exit watcher before the fake goes away.
	w.cleanup = append(w.cleanup, func() { _ = pool.CleanupAttempt(context.Background(), key, true, true) })
	return nil
}

func (w *revertedWorld) writeDockerfile(content string) error {
	p := filepath.Join(w.project, ".cloche", "Dockerfile")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func (w *revertedWorld) startedFromUpToDateImage() error {
	if err := w.docker(); err != nil {
		return err
	}
	var err error
	if w.project, err = w.tmp(); err != nil {
		return err
	}
	if err := w.fake.AddImage(rbBase, nil); err != nil {
		return err
	}
	if err := w.writeDockerfile("FROM " + rbBase + "\n"); err != nil {
		return err
	}
	return w.startFromImage()
}

func (w *revertedWorld) onlyBaseLookup() error {
	calls, err := w.fake.Calls()
	if err != nil {
		return err
	}
	var lookups []string
	for _, c := range calls {
		if len(c) > 1 && (c[0] == "inspect" || c[0] == "image" || c[0] == "build") &&
			(slices.Contains(c, rbBase) || slices.Contains(c, rbImage)) {
			lookups = append(lookups, strings.Join(c, " "))
		}
	}
	if len(lookups) != 1 || !strings.HasSuffix(lookups[0], " "+rbBase) {
		return fmt.Errorf("image lookups on the second start = %q, want one of the base image", lookups)
	}
	return nil
}

func (w *revertedWorld) rebuiltBeforeStart() error {
	build, err := w.callIndex(dockerCall("build", rbImage))
	if err != nil {
		return err
	}
	create, err := w.callIndex(dockerCall("create", "--name"))
	if err != nil {
		return err
	}
	if build < 0 || create < 0 || build > create {
		return fmt.Errorf("build at call %d, create at call %d: want a rebuild first", build, create)
	}
	return nil
}

func lockedRunConfig(name string) ports.ContainerConfig {
	return ports.ContainerConfig{
		Image: "cloche-dra:latest", RunID: name, WorkflowName: "dra",
		Locked: &ports.LockedConfig{AllowHosts: []string{"api.anthropic.com"}},
	}
}

func (w *revertedWorld) normalAndLockedRun() error {
	if err := w.docker(); err != nil {
		return err
	}
	// Slow enough that five looks 300ms apart (the old schedule) are spent.
	return w.fake.NotRunningFor(rbNormal, 6)
}

func (w *revertedWorld) startBoth() error {
	rt := &docker.Runtime{}
	t := time.Now()
	if _, err := rt.Start(context.Background(), ports.ContainerConfig{Image: "img", RunID: rbNormal, WorkflowName: "develop"}); err != nil {
		return fmt.Errorf("normal start: %w", err)
	}
	w.normalTook = time.Since(t)
	if err := w.fake.ResetCalls(); err != nil {
		return err
	}
	t = time.Now()
	if _, err := rt.Start(context.Background(), lockedRunConfig(rbDRA)); err != nil {
		return fmt.Errorf("locked start: %w", err)
	}
	w.lockedTook = time.Since(t)
	return nil
}

func (w *revertedWorld) normalConfirmedQuickly() error {
	if w.normalTook >= rbSettle {
		return fmt.Errorf("normal start took %s, at least the %s settle window", w.normalTook, rbSettle)
	}
	return nil
}

func (w *revertedWorld) lockedWatchedFully() error {
	calls, err := w.fake.Calls()
	if err != nil {
		return err
	}
	released, looks := false, 0
	for _, c := range calls {
		if slices.Contains(c, "touch") {
			released = true
		}
		if released && c[0] == "inspect" && slices.Contains(c, rbDRA) {
			looks++
		}
	}
	if looks < 5 || w.lockedTook < rbSettle {
		return fmt.Errorf("locked start: %d looks after release in %s, want 5 over %s", looks, w.lockedTook, rbSettle)
	}
	return nil
}

// lockedRunWithProject is a locked run with a committed project, an override
// and credentials: the host-side start preparation has something to stage.
func (w *revertedWorld) lockedRunWithProject() error {
	if err := w.docker(); err != nil {
		return err
	}
	proj, err := w.tmp()
	if err != nil {
		return err
	}
	for rel, content := range map[string]string{
		filepath.Join(proj, ".cloche", "overrides", "override.txt"):      "override\n",
		filepath.Join(os.Getenv("HOME"), ".claude", ".credentials.json"): "{}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(rel, []byte(content), 0o644); err != nil {
			return err
		}
	}
	seed, err := commitForSeed(proj)
	if err != nil {
		return err
	}
	if _, err := w.fake.EnableWorkspace(rbDRA); err != nil {
		return err
	}
	w.cfg = lockedRunConfig(rbDRA)
	w.cfg.ProjectDir, w.cfg.SeedPush = proj, seed
	return nil
}

func (w *revertedWorld) slowEgress() error {
	if err := w.lockedRunWithProject(); err != nil {
		return err
	}
	// Staging directories land here, where the scenario can see them.
	staging, err := w.tmp()
	if err != nil {
		return err
	}
	if err := w.setenv("TMPDIR", staging); err != nil {
		return err
	}
	network, _ := rbEgressNames()
	w.release, err = w.fake.HoldNetworkCreate(network)
	if err != nil {
		return err
	}
	// A failed scenario must not leave the fake docker blocked.
	w.cleanup = append(w.cleanup, func() { _ = w.release() })
	return nil
}

func rbEgressNames() (network, sidecar string) {
	return "cloche-dra-" + rbDRA, "cloche-dra-" + rbDRA + "-egress"
}

func (w *revertedWorld) failingEgress() error {
	if err := w.lockedRunWithProject(); err != nil {
		return err
	}
	_, sidecar := rbEgressNames()
	return w.fake.FailStart(sidecar)
}

func (w *revertedWorld) startDRAContainer() error {
	w.started = make(chan error, 1)
	cfg, done := w.cfg, w.started
	go func() {
		_, err := (&docker.Runtime{}).Start(context.Background(), cfg)
		done <- err
	}()
	if w.release != nil {
		return nil // egress is held; the Then steps release it
	}
	w.err = <-done
	return nil
}

func (w *revertedWorld) preparationProceeds() error {
	staged := func(pattern string) bool {
		m, err := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), pattern))
		return err == nil && len(m) > 0
	}
	for deadline := time.Now().Add(10 * time.Second); !staged("cloche-overrides*/override.txt") || !staged("cloche-auth*/.credentials.json"); {
		if time.Now().After(deadline) {
			return errors.New("overrides and credentials were not staged while egress was still being set up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

func (w *revertedWorld) agentWaitsForEgress() error {
	created := dockerCall("create", rbDRA)
	if i, err := w.callIndex(created); err != nil || i >= 0 {
		return fmt.Errorf("agent container created before egress was in place (call %d, err %v)", i, err)
	}
	select {
	case err := <-w.started:
		return fmt.Errorf("the start ended while egress was still held: %v", err)
	default:
	}
	if err := w.release(); err != nil {
		return err
	}
	if err := <-w.started; err != nil {
		return fmt.Errorf("start after egress was released: %w", err)
	}
	_, sidecar := rbEgressNames()
	up, err := w.callIndex(dockerCall("start", sidecar))
	if err != nil {
		return err
	}
	create, err := w.callIndex(created)
	if err != nil {
		return err
	}
	if up < 0 || create < up {
		return fmt.Errorf("sidecar started at call %d, agent created at call %d", up, create)
	}
	return nil
}

func (w *revertedWorld) startFailsAgentNeverRuns() error {
	if w.err == nil || !strings.Contains(w.err.Error(), "starting egress sidecar") {
		return fmt.Errorf("start error = %v, want the egress failure", w.err)
	}
	for _, verb := range []string{"create", "start"} {
		if i, err := w.callIndex(dockerCall(verb, rbDRA)); err != nil || i >= 0 {
			return fmt.Errorf("docker %s of the agent container ran (call %d, err %v)", verb, i, err)
		}
	}
	return nil
}

func (w *revertedWorld) nothingLeftBehind() error {
	network, sidecar := rbEgressNames()
	if _, ok := w.fake.Container(sidecar); ok {
		return fmt.Errorf("egress sidecar %s was left behind", sidecar)
	}
	if w.fake.HasNetwork(network) {
		return fmt.Errorf("egress network %s was left behind", network)
	}
	return nil
}

func initRevertedBehaviourRestoredScenarios(ctx *godog.ScenarioContext) {
	w := &revertedWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w, revertedRestart = revertedWorld{}, nil
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		revertedRestart = nil
		return c, nil
	})

	ctx.Step(`^a locked DRA project with a dangling symlink in a nested folder$`, w.projectWithDanglingLink)
	ctx.Step(`^the user starts the DRA on that project$`, lockdownRuns)
	ctx.Step(`^the DRA agent starts$`, func() error { return errors.Join(lockdownSucceeds(), lockdownAgentStarted()) })
	ctx.Step(`^a locked DRA project with a symlink pointing outside the workspace$`, w.projectWithOutwardLink)
	ctx.Step(`^the outside target of that symlink keeps its owner and mode$`, w.outsideTargetUntouched)

	ctx.Step(`^a run with support services and a network died with the previous daemon$`, w.orphanedRun)
	ctx.Step(`^the orphaned run's services and network are removed$`, func() error { return w.servicesPresent("rb-dead", false) })
	ctx.Step(`^a run with support services and a network is still running$`, w.runningRun)
	ctx.Step(`^the running run's services and network are still there$`, func() error { return w.servicesPresent("rb-live", true) })

	ctx.Step(`^a run has already started from an up-to-date project image$`, w.startedFromUpToDateImage)
	ctx.Step(`^another run starts from the same unchanged image$`, w.startFromImage)
	ctx.Step(`^the second start confirms freshness with only the base image lookup$`, w.onlyBaseLookup)
	ctx.Step(`^the user then changes the project's Dockerfile$`, func() error {
		return w.writeDockerfile("FROM " + rbBase + "\nRUN echo changed\n")
	})
	ctx.Step(`^another run starts for that project$`, w.startFromImage)
	ctx.Step(`^the image is rebuilt before the container starts$`, w.rebuiltBeforeStart)

	ctx.Step(`^a normal run and a locked DRA run$`, w.normalAndLockedRun)
	ctx.Step(`^both containers are started$`, w.startBoth)
	ctx.Step(`^the normal start is confirmed running without waiting out a settle window$`, w.normalConfirmedQuickly)
	ctx.Step(`^the locked start is still watched for the full settle window$`, w.lockedWatchedFully)

	ctx.Step(`^a locked DRA run whose egress setup is slow$`, w.slowEgress)
	ctx.Step(`^the DRA container is started$`, w.startDRAContainer)
	ctx.Step(`^the rest of the start preparation proceeds without waiting for egress$`, w.preparationProceeds)
	ctx.Step(`^the agent does not start until egress is in place$`, w.agentWaitsForEgress)
	ctx.Step(`^a locked DRA run whose egress setup fails$`, w.failingEgress)
	ctx.Step(`^the start fails and the agent never runs$`, w.startFailsAgentNeverRuns)
	ctx.Step(`^no egress sidecar or network is left behind$`, w.nothingLeftBehind)
}
