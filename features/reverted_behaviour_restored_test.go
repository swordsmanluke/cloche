package features_test

// Step definitions for reverted_behaviour_restored.feature (wrapped_cloche-m3c).
// Starts run through the real Runtime and ContainerPool against the fake docker
// CLI. The lock-down scenarios reuse the harness of
// lockdown_symlinks_test.go (real find/chmod, stubbed chown/gosu).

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
	rbLocked = "rb-locked" // a locked run's container name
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

// ─── Lock-down ───────────────────────────────────────────────────────────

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

func lockedRunConfig(name string) ports.ContainerConfig {
	return ports.ContainerConfig{
		Image: "cloche-agent:latest", RunID: name, WorkflowName: "locked",
		Locked: &ports.LockedConfig{AllowHosts: []string{"api.anthropic.com"}},
	}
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
	if _, err := w.fake.EnableWorkspace(rbLocked); err != nil {
		return err
	}
	w.cfg = lockedRunConfig(rbLocked)
	w.cfg.ProjectDir, w.cfg.SeedPush = proj, seed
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

	ctx.Step(`^a run with support services and a network died with the previous daemon$`, w.orphanedRun)
	ctx.Step(`^the orphaned run's services and network are removed$`, func() error { return w.servicesPresent("rb-dead", false) })

}
