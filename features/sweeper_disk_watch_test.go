package features_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/sweeper"
)

func init() { registerScenarios(initSweeperDiskWatchScenarios) }

const (
	watchDockerRoot = "/mnt/docker"
	watchDBDir      = "/var/lib/cloche"
)

// watchWorld drives the container sweeper scenarios' stand-in daemon (sweepShared:
// real run store, stand-in Docker, real sweeper) on a virtual clock. Mount
// fullness is a map from directory to percent.
type watchWorld struct {
	mounts   map[string]int
	dockerOK bool

	mu sync.Mutex

	asked  chan time.Duration // the sweeper is waiting for this long
	tick   chan time.Time
	cancel context.CancelFunc
	done   chan struct{}

	sinceDaily time.Duration
	section    string
}

func (w *watchWorld) reset() {
	if w.cancel != nil {
		w.cancel()
		<-w.done
	}
	*w = watchWorld{}
}

func (w *watchWorld) ensure() error {
	if w.mounts == nil {
		w.mounts = map[string]int{}
	}
	return sweepShared.ensure()
}

func (w *watchWorld) percent(dir string) int {
	if p, ok := w.mounts[dir]; ok {
		return p
	}
	return -1
}

func (w *watchWorld) dockerRoot(context.Context) (string, error) {
	if !w.dockerOK {
		return "", errors.New("docker is not reachable")
	}
	return watchDockerRoot, nil
}

func (w *watchWorld) stopped5h() error {
	return sweepShared.seed("5 hour", domain.RunStateCancelled, 5*hour)
}
func (w *watchWorld) oldFailed() error {
	return sweepShared.seed("failed", domain.RunStateFailed, 8*day)
}

// starts is "the daemon starts its container sweeper": the sweeper gets the
// disk measure the daemon wires, and sweeps once.
func (w *watchWorld) starts() error {
	if err := w.stopped5h(); err != nil {
		return err
	}
	sweepShared.sweeper.DiskPercent = sweeper.DiskPercentFunc(w.dockerRoot, watchDBDir, w.percent)
	_, err := sweepShared.sweeper.Sweep(context.Background())
	return err
}

// dailyRan starts the sweeper loop on a virtual clock with a disk that is not
// full, and waits until the first sweep is done and it waits for its next check.
func (w *watchWorld) dailyRan() error {
	if err := w.ensure(); err != nil {
		return err
	}
	sweepShared.disk = 40
	w.asked = make(chan time.Duration)
	w.tick = make(chan time.Time)
	sweepShared.sweeper.After = func(d time.Duration) <-chan time.Time {
		w.asked <- d
		return w.tick
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	w.done = make(chan struct{})
	go func() { defer close(w.done); sweepShared.sweeper.Run(ctx) }()
	_, err := w.waitAsked()
	return err
}

func (w *watchWorld) waitAsked() (time.Duration, error) {
	select {
	case d := <-w.asked:
		return d, nil
	case <-time.After(10 * time.Second):
		return 0, errors.New("the sweeper did not get back to waiting")
	}
}

// pass moves the virtual clock forward by what the sweeper waits for, one
// wait at a time, until total has passed.
func (w *watchWorld) pass(total time.Duration) error {
	if w.asked == nil {
		return errors.New("the sweeper loop is not running")
	}
	// The sweeper is already waiting: its pending wait is the first one to end.
	for passed := time.Duration(0); passed < total; {
		select {
		case w.tick <- time.Time{}:
		case <-time.After(10 * time.Second):
			return errors.New("the sweeper is not waiting")
		}
		// Time passes by the wait it asked for: 15 minutes between checks.
		step := sweeper.DiskCheckInterval
		if rest := sweeper.Interval - w.sinceDaily; rest < step {
			step = rest
		}
		passed += step
		w.sinceDaily += step
		if w.sinceDaily >= sweeper.Interval {
			w.sinceDaily = 0
		}
		sweepShared.now = sweepShared.now.Add(step) // the sweeper is parked in After
		if _, err := w.waitAsked(); err != nil {
			return err
		}
	}
	return nil
}

func (w *watchWorld) fillsAndQuarter() error {
	sweepShared.disk = 95
	return w.pass(15 * time.Minute)
}

func (w *watchWorld) quarter() error { return w.pass(15 * time.Minute) }

func (w *watchWorld) dayPassed() error { return w.pass(sweeper.Interval - w.sinceDaily) }

func (w *watchWorld) failedDeleted(want bool) error {
	exists := sweepShared.docker.Exists(sweepShared.ids["failed"])
	if exists == want {
		return fmt.Errorf("the old failed container exists=%v, want exists=%v", exists, !want)
	}
	return nil
}

func initSweeperDiskWatchScenarios(ctx *godog.ScenarioContext) {
	w := &watchWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.reset()
		return c, nil
	})
	ctx.Step(`^the daily sweep has run and the disk was not full$`, w.dailyRan)
	ctx.Step(`^a stopped container 5 hours old exists$`, w.stopped5h)
	ctx.Step(`^the disk becomes 95 percent full and 15 minutes pass$`, w.fillsAndQuarter)
	ctx.Step(`^a failed container older than the keep days exists$`, w.oldFailed)
	ctx.Step(`^15 minutes pass$`, w.quarter)
	ctx.Step(`^the old failed container is kept$`, func() error { return w.failedDeleted(false) })
	ctx.Step(`^a day has passed since the last daily sweep$`, w.dayPassed)
	ctx.Step(`^the old failed container is deleted$`, func() error { return w.failedDeleted(true) })
}
