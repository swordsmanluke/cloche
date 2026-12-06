package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/drawaketest"
)

// Step definitions for features/dra_wake_network_cleanup.feature
// (wrapped_cloche-4qt). L1 implements the leak check (drawaketest
// NetworksLeft/LeakReport) steps; steps tagged pending: L2 drive the wakes
// and await the teardown fix.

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
	ctx.Step(`^a DRA wake is started and then closed$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a DRA wake fails to start$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a DRA wake is started, its container is stopped and the wake is closed$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a DRA wake is started and closed twice in a row$`, func() error {
		return godog.ErrPending // pending: L2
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
		return godog.ErrPending // pending: L2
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
