package features_test

// Step definitions for startup_sweep_services.feature
// (wrapped_cloche-r02: startup sweep for orphaned services and networks).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initStartupSweepServicesScenarios) }

// fakeSweepDocker is the in-memory Docker used by the L1 scenarios.
// TODO(wrapped_cloche-r02/L2): the L2 scenarios run against the Docker CLI.
type fakeSweepDocker struct {
	containers []docker.ServiceContainer
	networks   map[string]string // name -> attempt
	attached   map[string]bool
	listErr    error
	failRemove map[string]bool // attempt -> container removal fails
	removedC   map[string]bool
	removedN   map[string]bool
}

func (f *fakeSweepDocker) ListServiceContainers(context.Context) ([]docker.ServiceContainer, error) {
	return f.containers, f.listErr
}
func (f *fakeSweepDocker) ListNetworks(context.Context) ([]docker.ServiceNetwork, error) {
	var out []docker.ServiceNetwork
	for n, a := range f.networks {
		out = append(out, docker.ServiceNetwork{Name: n, Attempt: a})
	}
	return out, nil
}
func (f *fakeSweepDocker) RemoveContainer(_ context.Context, name string) error {
	for _, c := range f.containers {
		if c.Name == name && f.failRemove[c.Attempt] {
			return errors.New("removal refused")
		}
	}
	f.removedC[name] = true
	return nil
}
func (f *fakeSweepDocker) RemoveNetworkIfEmpty(_ context.Context, name string) error {
	if !f.attached[name] {
		f.removedN[name] = true
	}
	return nil
}

type sweepCtx struct {
	d       *fakeSweepDocker
	running map[string]bool
	out     bytes.Buffer
	started bool

	// L2 (Docker CLI) state.
	fake    *fakedocker.Fake
	store   *sqlite.Store
	oldPath string
	pathSet bool
}

func newSweepCtx() *sweepCtx {
	return &sweepCtx{
		d: &fakeSweepDocker{networks: map[string]string{}, attached: map[string]bool{},
			failRemove: map[string]bool{}, removedC: map[string]bool{}, removedN: map[string]bool{}},
		running: map[string]bool{},
	}
}

func (s *sweepCtx) hasContainer(name string) bool {
	_, ok := s.fake.Container(name)
	return ok
}

func (s *sweepCtx) addServices(attempt, names string, keep bool) {
	for _, n := range strings.Split(names, `" and "`) {
		s.d.containers = append(s.d.containers, docker.ServiceContainer{Name: attempt + "-" + n, Attempt: attempt, Keep: keep})
	}
}

func (s *sweepCtx) servicesAndEmptyNet(a, n1, n2 string) error {
	s.addServices(a, n1, false)
	s.addServices(a, n2, false)
	s.d.networks["net-"+a] = a
	return nil
}
func (s *sweepCtx) servicesAndEmptyNet1(a, n1 string) error {
	s.addServices(a, n1, false)
	s.d.networks["net-"+a] = a
	return nil
}
func (s *sweepCtx) keptServices(a, n1 string) error {
	s.addServices(a, n1, true)
	s.d.networks["net-"+a] = a
	return nil
}
func (s *sweepCtx) attachedNet(a, n1 string) error {
	s.addServices(a, n1, false)
	s.d.networks["net-"+a] = a
	s.d.attached["net-"+a] = true
	return nil
}
func (s *sweepCtx) setRunning(a string, v bool) error { s.running[a] = v; return nil }
func (s *sweepCtx) removalFails(a string) error       { s.d.failRemove[a] = true; return nil }
func (s *sweepCtx) listFails() error                  { s.d.listErr = errors.New("docker unavailable"); return nil }
func (s *sweepCtx) nothingExists() error              { return nil }

func (s *sweepCtx) startUp() error {
	n, err := docker.SweepServices(context.Background(), s.d, func(a string) bool { return s.running[a] })
	docker.ReportServiceSweep(&s.out, n, err)
	s.started = true
	return nil
}

func (s *sweepCtx) servicesOf(a string, removed bool) error {
	if s.fake != nil {
		for _, c := range []string{a + "-db"} {
			if s.hasContainer(c) == removed {
				return fmt.Errorf("container %s removed=%v, want %v", c, !s.hasContainer(c), removed)
			}
		}
		return nil
	}
	found := false
	for _, c := range s.d.containers {
		if c.Attempt != a {
			continue
		}
		found = true
		if s.d.removedC[c.Name] != removed {
			return fmt.Errorf("container %s removed=%v, want %v", c.Name, s.d.removedC[c.Name], removed)
		}
	}
	if !found {
		return fmt.Errorf("no containers for attempt %s", a)
	}
	return nil
}
func (s *sweepCtx) servicesRemoved(a string) error { return s.servicesOf(a, true) }
func (s *sweepCtx) servicesSurvive(a string) error { return s.servicesOf(a, false) }
func (s *sweepCtx) networkRemoved(a string) error {
	if s.fake != nil {
		if s.fake.HasNetwork("net-" + a) {
			return fmt.Errorf("network of %s was not removed", a)
		}
		return nil
	}
	if !s.d.removedN["net-"+a] {
		return fmt.Errorf("network of %s was not removed", a)
	}
	return nil
}
func (s *sweepCtx) networkSurvives(a string) error {
	if s.fake != nil {
		if !s.fake.HasNetwork("net-" + a) {
			return fmt.Errorf("network of %s was removed", a)
		}
		return nil
	}
	if s.d.removedN["net-"+a] {
		return fmt.Errorf("network of %s was removed", a)
	}
	return nil
}
func (s *sweepCtx) outputContains(want string) error {
	if !strings.Contains(s.out.String(), want) {
		return fmt.Errorf("startup output %q does not contain %q", s.out.String(), want)
	}
	return nil
}
func (s *sweepCtx) outputWarns(want string) error {
	return s.outputContains("warning: " + want)
}
func (s *sweepCtx) outputQuiet() error {
	if strings.Contains(s.out.String(), "orphaned attempt") {
		return fmt.Errorf("unexpected output %q", s.out.String())
	}
	return nil
}
func (s *sweepCtx) finishes() error {
	if !s.started {
		return errors.New("startup did not complete")
	}
	return nil
}

func initStartupSweepServicesScenarios(ctx *godog.ScenarioContext) {
	s := newSweepCtx()
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		if s.pathSet {
			os.Setenv("PATH", s.oldPath)
		}
		*s = *newSweepCtx()
		return c, nil
	})
	ctx.Step(`^attempt "([^"]*)" has service containers "([^"]*)" and "([^"]*)" and an empty network$`, s.servicesAndEmptyNet)
	ctx.Step(`^attempt "([^"]*)" is not running in the store$`, func(a string) error { return s.setRunning(a, false) })
	ctx.Step(`^attempt "([^"]*)" is running in the store$`, func(a string) error { return s.setRunning(a, true) })
	ctx.Step(`^cloched starts up$`, s.startUp)
	ctx.Step(`^the services of attempt "([^"]*)" are removed$`, s.servicesRemoved)
	ctx.Step(`^the network of attempt "([^"]*)" is removed$`, s.networkRemoved)
	ctx.Step(`^the sweep startup output contains "([^"]*)"$`, s.outputContains)
	ctx.Step(`^attempt "([^"]*)" has service containers "([^"]*)" and an empty network$`, s.servicesAndEmptyNet1)
	ctx.Step(`^the services of attempt "([^"]*)" survive$`, s.servicesSurvive)
	ctx.Step(`^the network of attempt "([^"]*)" survives$`, s.networkSurvives)
	ctx.Step(`^attempt "([^"]*)" has service containers "([^"]*)" labelled keep=true and an empty network$`, s.keptServices)
	ctx.Step(`^attempt "([^"]*)" has service containers "([^"]*)" and a network with a stopped agent container attached$`, s.attachedNet)
	ctx.Step(`^removing containers of attempt "([^"]*)" fails$`, s.removalFails)
	ctx.Step(`^the sweep startup output warns "([^"]*)"$`, s.outputWarns)
	ctx.Step(`^Docker cannot list containers$`, s.listFails)
	ctx.Step(`^cloched finishes starting up$`, s.finishes)
	ctx.Step(`^no labelled containers or networks exist$`, s.nothingExists)
	ctx.Step(`^the sweep startup output does not mention orphaned attempts$`, s.outputQuiet)
	ctx.Step(`^the store has attempt "([^"]*)" left running by the previous daemon$`, s.storeRunning)
	ctx.Step(`^attempt "([^"]*)" has service containers "([^"]*)" and an empty network in Docker$`, s.cliServicesAndEmptyNet)
	ctx.Step(`^cloched starts up against the Docker CLI$`, s.startUpCLI)
	ctx.Step(`^attempt "([^"]*)" is failed in the store$`, s.failedInStore)
	ctx.Step(`^Docker holds a kept service of an orphaned attempt "([^"]*)"$`, s.cliKept)
	ctx.Step(`^Docker holds a network of orphaned attempt "([^"]*)" with a stopped agent container attached$`, s.cliAttached)
	ctx.Step(`^the kept service of attempt "([^"]*)" survives$`, func(a string) error {
		if !s.hasContainer(a + "-db") {
			return fmt.Errorf("kept service of %s was removed", a)
		}
		return nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if s.pathSet {
			os.Setenv("PATH", s.oldPath)
		}
		return c, nil
	})
}

// L2: the Docker CLI path runs the real lister against fakedocker and the
// real store-backed running check against an in-memory sqlite store.

func (s *sweepCtx) installFake() error {
	if s.fake != nil {
		return nil
	}
	dir, err := os.MkdirTemp("", "sweep-fake-docker")
	if err != nil {
		return err
	}
	if s.fake, err = fakedocker.Install(dir); err != nil {
		return err
	}
	s.oldPath = os.Getenv("PATH")
	s.pathSet = true
	return os.Setenv("PATH", s.fake.BinDir()+string(os.PathListSeparator)+s.oldPath)
}

func (s *sweepCtx) openStore() error {
	if s.store != nil {
		return nil
	}
	var err error
	s.store, err = sqlite.NewStore(":memory:")
	return err
}

func (s *sweepCtx) storeRunning(a string) error {
	if err := s.openStore(); err != nil {
		return err
	}
	at := domain.NewAttempt("task-" + a)
	at.ID = a
	return s.store.SaveAttempt(context.Background(), at)
}

func (s *sweepCtx) cliServicesAndEmptyNet(a, name string) error {
	if err := s.installFake(); err != nil {
		return err
	}
	if err := s.fake.AddContainer(a+"-"+name, "net-"+a, map[string]string{"cloche.attempt": a, "cloche.service": name}, true); err != nil {
		return err
	}
	return s.fake.AddNetwork("net-"+a, map[string]string{"cloche.attempt": a})
}

func (s *sweepCtx) cliKept(a string) error {
	if err := s.installFake(); err != nil {
		return err
	}
	if err := s.fake.AddContainer(a+"-db", "net-"+a, map[string]string{"cloche.attempt": a, "cloche.service": "db", "cloche.keep": "true"}, true); err != nil {
		return err
	}
	return s.fake.AddNetwork("net-"+a, map[string]string{"cloche.attempt": a})
}

func (s *sweepCtx) cliAttached(a string) error {
	if err := s.installFake(); err != nil {
		return err
	}
	if err := s.fake.AddNetwork("net-"+a, map[string]string{"cloche.attempt": a}); err != nil {
		return err
	}
	return s.fake.AddContainer(a+"-agent", "net-"+a, map[string]string{"cloche.agent": "true"}, false)
}

func (s *sweepCtx) startUpCLI() error {
	if err := s.openStore(); err != nil {
		return err
	}
	ctx := context.Background()
	if _, err := s.store.FailStaleAttempts(ctx); err != nil {
		return err
	}
	n, err := docker.SweepOrphanedServices(ctx, docker.StoreRunningCheck(ctx, s.store))
	docker.ReportServiceSweep(&s.out, n, err)
	s.started = true
	return nil
}

func (s *sweepCtx) failedInStore(a string) error {
	at, err := s.store.GetAttempt(context.Background(), a)
	if err != nil {
		return err
	}
	if at.Result != domain.AttemptResultFailed {
		return fmt.Errorf("attempt %s is %s, want failed", a, at.Result)
	}
	return nil
}
