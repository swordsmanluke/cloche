package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// l2World is the per-scenario state of the freshness-cache, running-check and
// parallel-egress steps. Docker is the fakedocker command for freshness and
// named fakes (fakeEgress, fakePrep) for the DRA start; nothing needs a daemon.

type l2World struct {
	// freshness
	fake  *fakedocker.Fake
	dir   string
	spec  ports.ImageSpec
	built bool
	// running check
	locked  bool
	elapsed time.Duration
	runErr  error
	// egress
	cfgs      []ports.ContainerConfig
	egressErr error
	failWhat  string
	results   []egressResult
	prevPath  string
}

type egressResult struct {
	network, ip string
	err         error
	overlapped  bool
	allow       []string
}

func (w *l2World) callsOn(ref string) int {
	calls, _ := w.fake.Calls()
	n := 0
	for _, c := range calls {
		if len(c) > 0 && c[0] == "inspect" && c[len(c)-1] == ref {
			n++
		}
	}
	return n
}

func (w *l2World) ensure() error {
	var err error
	w.built, err = (&docker.Runtime{}).EnsureImageWithOutput(context.Background(), w.dir, w.spec, nil)
	return err
}

// fakeEgress and fakePrep stand in for the real sidecar/network creation and
// the host archive prep. Each signals when it starts and waits (bounded) for
// the other, so overlapped is true only if the two really ran concurrently.
// TODO(L3+): replace with the real startEgress against a Docker daemon.
func fakeEgressAndPrep(failWhat string, st *egressResult) (docker.EgressFunc, docker.PrepFunc) {
	egressUp, prepUp := make(chan struct{}), make(chan struct{})
	var once sync.Once
	wait := func(ch chan struct{}) bool {
		select {
		case <-ch:
			return true
		case <-time.After(3 * time.Second):
			return false
		}
	}
	egress := func(_ context.Context, name, _ string, lc *ports.LockedConfig) (string, string, error) {
		close(egressUp)
		st.overlapped = wait(prepUp)
		st.allow = lc.AllowHosts
		if failWhat != "" {
			return "", "", fmt.Errorf("%s could not be created", failWhat)
		}
		n, _ := docker.EgressNames(name)
		return n, "10.9.0." + fmt.Sprint(len(name)%200+2), nil
	}
	prep := func(ports.ContainerConfig, string) (docker.StartArchiveInput, func(), error) {
		once.Do(func() { close(prepUp) })
		wait(egressUp)
		return docker.StartArchiveInput{}, func() {}, nil
	}
	return egress, prep
}

func initStartupL2Steps(ctx *godog.ScenarioContext) {
	w := &l2World{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = l2World{prevPath: os.Getenv("PATH")}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.prevPath != "" {
			os.Setenv("PATH", w.prevPath)
		}
		return c, nil
	})

	// --- image freshness cache ---
	ctx.Step(`^a\ Dockerfile\ and\ base\ image\ that\ were\ already\ checked\ on\ this\ daemon$`, func() error {
		tmp, err := os.MkdirTemp("", "freshness-feature")
		if err != nil {
			return err
		}
		if w.fake, err = fakedocker.Install(filepath.Join(tmp, "fake-docker")); err != nil {
			return err
		}
		os.Setenv("PATH", w.fake.BinDir()+string(os.PathListSeparator)+w.prevPath)
		w.dir = filepath.Join(tmp, "proj")
		if err := os.MkdirAll(filepath.Join(w.dir, ".cloche"), 0o755); err != nil {
			return err
		}
		df := filepath.Join(w.dir, ".cloche", "Dockerfile")
		if err := os.WriteFile(df, []byte("FROM base-img:1\nRUN true\n"), 0o644); err != nil {
			return err
		}
		if err := w.fake.AddImage("base-img:1", nil); err != nil {
			return err
		}
		w.spec = ports.ImageSpec{Tag: "feat-img:latest", Name: "default", Dockerfile: df, Context: w.dir}
		if err := w.ensure(); err != nil { // builds and records the result
			return err
		}
		return w.fake.ResetCalls()
	})
	ctx.Step(`^another\ container\ is\ started\ from\ them$`, func() error { return w.ensure() })
	ctx.Step(`^no\ image\ freshness\ inspect\ checks\ run$`, func() error {
		if w.built {
			return errors.New("image was rebuilt")
		}
		if n := w.callsOn(w.spec.Tag); n != 0 {
			return fmt.Errorf("%d inspect checks of the project image ran, want 0", n)
		}
		return nil
	})
	ctx.Step(`^the\ Dockerfile\ changes\ or\ the\ base\ image\ is\ replaced$`, func() error {
		// The Dockerfile edit and the base replacement each invalidate the
		// cache alone (unit-tested); the scenario applies both.
		if err := os.WriteFile(w.spec.Dockerfile, []byte("FROM base-img:1\nRUN echo changed\n"), 0o644); err != nil {
			return err
		}
		if err := w.fake.SetImageID("base-img:1", "sha256:replaced"); err != nil {
			return err
		}
		return w.fake.ResetCalls()
	})
	ctx.Step(`^a\ container\ is\ started$`, func() error { return w.ensure() })
	ctx.Step(`^the\ image\ freshness\ checks\ run\ again$`, func() error {
		if !w.built {
			return errors.New("expected the changed image to be rebuilt")
		}
		if w.callsOn(w.spec.Tag) == 0 {
			return errors.New("no freshness inspect of the project image ran")
		}
		return nil
	})

	// --- running check ---
	notRunning := &ports.ContainerStatus{}
	running := &ports.ContainerStatus{Running: true}
	inspectAfterOne := func() func(context.Context, string) (*ports.ContainerStatus, error) {
		n := 0
		return func(context.Context, string) (*ports.ContainerStatus, error) {
			n++
			if w.locked || n > 1 {
				return running, nil
			}
			return notRunning, nil // a normal container not yet Running at the first look
		}
	}
	ctx.Step(`^a\ normal\ workflow\ container\ that\ is\ running$`, func() error { w.locked = false; return nil })
	ctx.Step(`^a\ locked\ DRA\ container\ that\ is\ running$`, func() error { w.locked = true; return nil })
	ctx.Step(`^the\ start\-up\ waits\ for\ it\ to\ be\ running$`, func() error {
		t := time.Now()
		w.runErr = docker.PollRunningVia(context.Background(), inspectAfterOne(), w.locked)
		w.elapsed = time.Since(t)
		return nil
	})
	ctx.Step(`^the\ wait\ ends\ well\ before\ the\ full\ settle\ window$`, func() error {
		if w.runErr != nil {
			return w.runErr
		}
		if w.elapsed > docker.SettleWindow()/2 {
			return fmt.Errorf("normal wait took %v, settle window is %v", w.elapsed, docker.SettleWindow())
		}
		return nil
	})
	ctx.Step(`^the\ full\ settle\ window\ is\ observed\ before\ the\ start\ succeeds$`, func() error {
		if w.runErr != nil {
			return w.runErr
		}
		if w.elapsed < docker.SettleWindow() {
			return fmt.Errorf("locked wait ended after %v, before the %v settle window", w.elapsed, docker.SettleWindow())
		}
		return nil
	})

	// --- parallel DRA egress ---
	ctx.Step(`^a\ locked\ DRA\ with\ an\ egress\ allowlist$`, func() error {
		w.cfgs = []ports.ContainerConfig{{RunID: "dra-run", Image: "dra:latest", Locked: docker.DRAProfile(".cloche/dras/x/notes.md")}}
		return nil
	})
	ctx.Step(`^the\ egress\ sidecar\ cannot\ be\ created$`, func() error { w.failWhat = "egress sidecar"; return nil })
	ctx.Step(`^the\ internal\ network\ cannot\ be\ created$`, func() error { w.failWhat = "internal network"; return nil })
	ctx.Step(`^two\ locked\ DRAs\ starting\ at\ the\ same\ time$`, func() error {
		for _, id := range []string{"attempt-a-dra", "attempt-b-dra"} {
			w.cfgs = append(w.cfgs, ports.ContainerConfig{RunID: id, Image: "dra:latest", Locked: docker.DRAProfile(".cloche/dras/x/notes.md")})
		}
		return nil
	})
	start := func() error {
		w.results = make([]egressResult, len(w.cfgs))
		var wg sync.WaitGroup
		for i, cfg := range w.cfgs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := &w.results[i]
				egress, prep := fakeEgressAndPrep(w.failWhat, r)
				r.network, r.ip, r.err = docker.PrepareStartVia(context.Background(), cfg, cfg.RunID, egress, prep)
			}()
		}
		wg.Wait()
		return nil
	}
	ctx.Step(`^the\ DRA\ container\ is\ started$`, start)
	ctx.Step(`^both\ containers\ are\ started$`, start)
	ctx.Step(`^the\ egress\ sidecar\ and\ internal\ network\ are\ created\ while\ the\ files\ are\ being\ copied$`, func() error {
		r := w.results[0]
		if r.err != nil {
			return r.err
		}
		if !r.overlapped {
			return errors.New("egress creation did not overlap the archive prep")
		}
		return nil
	})
	ctx.Step(`^the\ DRA\ starts\ with\ egress\ limited\ to\ the\ allowlist$`, func() error {
		r := w.results[0]
		args := strings.Join(docker.LockedNetworkArgs(r.network, r.ip), " ")
		if !strings.Contains(args, "--network "+r.network) || !strings.Contains(args, "HTTPS_PROXY=http://"+r.ip) {
			return fmt.Errorf("container not confined to its sidecar: %s", args)
		}
		if len(r.allow) == 0 || r.allow[0] != "api.anthropic.com" {
			return fmt.Errorf("sidecar allowlist = %v", r.allow)
		}
		return nil
	})
	ctx.Step(`^the\ start\ fails\ and\ no\ agent\ runs$`, func() error {
		r := w.results[0]
		if r.err == nil || !strings.Contains(r.err.Error(), w.failWhat) {
			return fmt.Errorf("start err = %v, want failure naming %q", r.err, w.failWhat)
		}
		// The stage returns before docker create, so no container (and no
		// agent) exists: there is no network/IP to start one with.
		if r.network != "" || r.ip != "" {
			return errors.New("a failed start still returned egress details")
		}
		return nil
	})
	ctx.Step(`^no\ container\ is\ left\ running\ without\ enforced\ egress$`, func() error {
		// Fail closed: the only path to docker create passes through a nil
		// error carrying a network; a failed start yields neither.
		if r := w.results[0]; r.err == nil || r.network != "" {
			return errors.New("start did not fail closed")
		}
		return nil
	})
	ctx.Step(`^each\ DRA\ has\ its\ own\ egress\ sidecar\ and\ its\ own\ internal\ network$`, func() error {
		a, b := w.results[0], w.results[1]
		if a.err != nil || b.err != nil {
			return fmt.Errorf("start errors: %v, %v", a.err, b.err)
		}
		if a.network == b.network || a.network == "" {
			return fmt.Errorf("DRAs share a network: %q %q", a.network, b.network)
		}
		return nil
	})
}
