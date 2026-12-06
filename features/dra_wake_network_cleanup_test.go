package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/drawaketest"
)

// Step definitions for features/dra_wake_network_cleanup.feature
// (wrapped_cloche-4qt). L1 implements the leak check (drawaketest
// NetworksLeft/LeakReport) steps; L2 drives the real wakes.

func init() { registerScenarios(initDRAWakeNetworkCleanupScenarios) }

func initDRAWakeNetworkCleanupScenarios(ctx *godog.ScenarioContext) {
	var (
		before    []string
		leaked    []string
		leakPath  string
		report    string
		availErr  error
		restorePT func()
	)
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		before, leaked, leakPath, report, availErr = nil, nil, "", "", nil
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if restorePT != nil {
			restorePT()
			restorePT = nil
		}
		return c, nil
	})
	ctx.Step(`^Docker and the DRA wake image are available$`, func() error {
		if drawaketest.Available() != nil {
			return godog.ErrSkip
		}
		return nil
	})
	ctx.Step(`^Docker or the DRA wake image is not available$`, func() error {
		// Hide the docker binary so Available reports ErrUnavailable.
		old, had := os.LookupEnv("PATH")
		if err := os.Setenv("PATH", ""); err != nil {
			return fmt.Errorf("hiding docker from PATH: %w", err)
		}
		restorePT = func() {
			// Restoring a value Setenv already accepted; cannot meaningfully fail.
			if had {
				_ = os.Setenv("PATH", old)
			} else {
				_ = os.Unsetenv("PATH")
			}
		}
		return nil
	})
	ctx.Step(`^the cloche-dra-drawake networks present before the test are recorded$`, func() error {
		var err error
		before, err = drawaketest.NetworksLeft(drawaketest.NetworkPrefix)
		return err
	})
	ctx.Step(`^a wake path leaves a cloche-dra-drawake network behind$`, func() error {
		// A simulated leak: the check's reporting is what is under test here,
		// not Docker, so no real network is created.
		before = []string{"cloche-dra-drawake-aaaa"}
		leaked = []string{"cloche-dra-drawake-bbbb", "cloche-dra-drawake-cccc"}
		leakPath = "failed Start"
		return nil
	})
	// runWake starts a wake, optionally stops its container, and closes it.
	runWake := func(c context.Context, stop bool) error {
		w, err := drawaketest.Start(c, "netclean", nil)
		if err != nil {
			return err
		}
		defer w.Close()
		if stop {
			if out, err := exec.CommandContext(c, "docker", "stop", "-t", "1", w.ContainerID).CombinedOutput(); err != nil {
				return fmt.Errorf("docker stop: %v: %s", err, out)
			}
		}
		return nil
	}
	ctx.Step(`^a DRA wake is started and then closed$`, func(c context.Context) error {
		leakPath = "normal Close"
		return runWake(c, false)
	})
	ctx.Step(`^a DRA wake fails to start$`, func(c context.Context) error {
		leakPath = "failed Start"
		if err := drawaketest.StartFailing(c, "netclean"); err == nil {
			return errors.New("wake started despite the invalid config")
		}
		return nil
	})
	ctx.Step(`^a DRA wake is started, its container is stopped and the wake is closed$`, func(c context.Context) error {
		leakPath = "normal Close"
		return runWake(c, true)
	})
	ctx.Step(`^a DRA wake is started and closed twice in a row$`, func(c context.Context) error {
		leakPath = "normal Close"
		for i := 0; i < 2; i++ {
			if err := runWake(c, false); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the leak check runs$`, func() error {
		if len(leaked) > 0 {
			now := append(append([]string(nil), before...), leaked...)
			report = drawaketest.LeakReport(leakPath, drawaketest.NewNetworks(before, now))
			return nil
		}
		availErr = drawaketest.Available()
		return nil
	})
	ctx.Step(`^no new cloche-dra-drawake network remains$`, func() error {
		now, err := drawaketest.NetworksLeft(drawaketest.NetworkPrefix)
		if err != nil {
			return err
		}
		if msg := drawaketest.LeakReport(leakPath, drawaketest.NewNetworks(before, now)); msg != "" {
			return errors.New(msg)
		}
		return nil
	})
	ctx.Step(`^the failure lists the leaked network names$`, func() error {
		for _, n := range leaked {
			if !strings.Contains(report, n) {
				return fmt.Errorf("report %q lacks leaked network %q", report, n)
			}
		}
		if strings.Contains(report, "cloche-dra-drawake-aaaa") {
			return fmt.Errorf("report %q lists a network present before the test", report)
		}
		return nil
	})
	ctx.Step(`^the failure names the path that leaked, "normal Close" or "failed Start"$`, func() error {
		if !strings.Contains(report, leakPath) {
			return fmt.Errorf("report %q does not name path %q", report, leakPath)
		}
		return nil
	})
	ctx.Step(`^the test is skipped rather than failed$`, func() error {
		if !errors.Is(availErr, drawaketest.ErrUnavailable) {
			return fmt.Errorf("Available() = %v, want ErrUnavailable (skip)", availErr)
		}
		return nil
	})
}
