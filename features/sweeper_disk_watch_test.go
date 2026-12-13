package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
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

func (w *watchWorld) dockerMount(p int) error {
	if err := w.ensure(); err != nil {
		return err
	}
	w.dockerOK = true
	w.mounts[watchDockerRoot] = p
	return nil
}

func (w *watchWorld) dbMount(p int) error {
	if err := w.ensure(); err != nil {
		return err
	}
	w.mounts[watchDBDir] = p
	return nil
}

func (w *watchWorld) noDockerRoot() error {
	if err := w.ensure(); err != nil {
		return err
	}
	w.dockerOK = false
	return nil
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

func (w *watchWorld) treatsAsFull() error {
	if sweepShared.docker.Exists(sweepShared.ids["5 hour"]) {
		return errors.New("the sweeper did not treat the disk as full: the 5 hour old container is still there")
	}
	return nil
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

func (w *watchWorld) twoHoursHalfFull() error {
	sweepShared.disk = 50
	return w.pass(2 * hour)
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

func (w *watchWorld) readDocs() error {
	b, err := os.ReadFile("../docs/web-dashboard.md")
	if err != nil {
		return err
	}
	s := string(b)
	i := strings.Index(s, "## Container cleanup")
	if i < 0 {
		return errors.New("docs/web-dashboard.md has no \"Container cleanup\" section")
	}
	rest := s[i+3:]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	w.section = strings.ToLower(strings.Join(strings.Fields(rest), " "))
	return nil
}

func (w *watchWorld) docSays(what string, anyOf ...string) error {
	for _, s := range anyOf {
		if strings.Contains(w.section, s) {
			return nil
		}
	}
	return fmt.Errorf("the Container cleanup section does not say %s (looked for %q)", what, anyOf)
}

func initSweeperDiskWatchScenarios(ctx *godog.ScenarioContext) {
	w := &watchWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.reset()
		return c, nil
	})
	ctx.Step(`^Docker reports its root directory on a mount that is 95 percent full$`, func() error { return w.dockerMount(95) })
	ctx.Step(`^the daemon database lives on a mount that is 10 percent full$`, func() error { return w.dbMount(10) })
	ctx.Step(`^the daemon starts its container sweeper$`, w.starts)
	ctx.Step(`^the sweeper treats the disk as full$`, w.treatsAsFull)
	ctx.Step(`^Docker cannot report its root directory$`, w.noDockerRoot)
	ctx.Step(`^the daemon database lives on a mount that is 95 percent full$`, func() error { return w.dbMount(95) })
	ctx.Step(`^the daily sweep has run and the disk was not full$`, w.dailyRan)
	ctx.Step(`^a stopped container 5 hours old exists$`, w.stopped5h)
	ctx.Step(`^the disk becomes 95 percent full and 15 minutes pass$`, w.fillsAndQuarter)
	ctx.Step(`^2 hours pass in 15 minute steps with the disk at 50 percent$`, w.twoHoursHalfFull)
	ctx.Step(`^a failed container older than the keep days exists$`, w.oldFailed)
	ctx.Step(`^15 minutes pass$`, w.quarter)
	ctx.Step(`^the old failed container is kept$`, func() error { return w.failedDeleted(false) })
	ctx.Step(`^a day has passed since the last daily sweep$`, w.dayPassed)
	ctx.Step(`^the old failed container is deleted$`, func() error { return w.failedDeleted(true) })
	ctx.Step(`^the owner reads the Container cleanup section of the dashboard documentation$`, w.readDocs)
	ctx.Step(`^it says the disk measured is the one holding Docker's data$`, func() error {
		return w.docSays("the disk holding Docker's data is measured", "holding docker's data")
	})
	ctx.Step(`^it says the disk fullness is checked every 10 to 15 minutes$`, func() error {
		return w.docSays("fullness is checked every 10 to 15 minutes", "every 15 minutes", "every 10 minutes", "every 10 to 15 minutes")
	})
	ctx.Step(`^it says the failed\-container rule still runs daily$`, func() error {
		return w.docSays("the failed-container rule runs daily", "failed-container rule still runs daily")
	})
}
