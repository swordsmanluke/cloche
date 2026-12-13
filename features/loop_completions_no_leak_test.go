package features_test

// Step definitions for loop_completions_no_leak.feature: a loop whose cap was
// raised at runtime (SetMaxConcurrent) must not strand run goroutines when it
// stops. A real host.Loop runs against an in-memory store; each run blocks in
// its main phase until the scenario releases it with a chosen outcome.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

func init() { registerScenarios(initLoopCompletionsNoLeakScenarios) }

type lcnlCtx struct {
	loop       *host.Loop
	cfg        host.LoopConfig
	nTasks     atomic.Int32
	started    atomic.Int32
	release    map[string]chan domain.RunState
	mu         sync.Mutex
	logBuf     lcnlLog
	slotLimit  atomic.Int32
	slotWaited atomic.Bool
	trigger    bool
	raiseTo    int // cap requested by the scenario, applied when the loop starts or runs
	baseline   int // run goroutines other scenarios left behind
}

type lcnlLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lcnlLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lcnlLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (c *lcnlCtx) releaseChan(id string) chan domain.RunState {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.release[id]
	if !ok {
		ch = make(chan domain.RunState, 1)
		c.release[id] = ch
	}
	return ch
}

func (c *lcnlCtx) configure(max int, mutate func(*host.LoopConfig)) error {
	st, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	c.cfg = host.LoopConfig{ProjectDir: "/work/lcnl", MaxConcurrent: max, DedupTimeout: time.Minute}
	if mutate != nil {
		mutate(&c.cfg)
	}
	listTasks := func(context.Context, string) ([]host.Task, error) {
		var ts []host.Task
		if c.trigger {
			// Holds a slot of the small cap; finishing it wakes the loop to
			// rescan with the raised cap.
			ts = append(ts, host.Task{ID: "trigger", Status: "open", Title: "t"})
		}
		for i := 0; i < int(c.nTasks.Load()); i++ {
			ts = append(ts, host.Task{ID: fmt.Sprintf("task-%d", i), Status: "open", Title: "t"})
		}
		return ts, nil
	}
	mainFn := func(_ context.Context, _, taskID, _, _ string) (*host.RunResult, error) {
		c.started.Add(1)
		return &host.RunResult{State: <-c.releaseChan(taskID)}, nil
	}
	c.loop = host.NewPhaseLoop(c.cfg, st, listTasks, mainFn)
	c.loop.SetOnSlotWait(func(limit int, _ time.Duration) {
		c.slotLimit.Store(int32(limit))
		c.slotWaited.Store(true)
	})
	return nil
}

func (c *lcnlCtx) applyRaise() {
	if c.raiseTo > 0 {
		c.loop.SetMaxConcurrent(c.raiseTo)
	}
}

func waitFor(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

func lcnlRunGoroutines() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "(*Loop).runPhased.func") {
			n++
		}
	}
	return n
}

func initLoopCompletionsNoLeakScenarios(ctx *godog.ScenarioContext) {
	c := &lcnlCtx{}

	ctx.Before(func(cx context.Context, _ *godog.Scenario) (context.Context, error) {
		c = &lcnlCtx{release: map[string]chan domain.RunState{}, baseline: lcnlRunGoroutines()}
		log.SetOutput(io.MultiWriter(os.Stderr, &c.logBuf))
		return cx, nil
	})
	ctx.After(func(cx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		log.SetOutput(os.Stderr)
		if c.loop != nil {
			c.loop.Stop()
		}
		// Let any run still blocked finish so goroutines do not pile up.
		c.mu.Lock()
		for _, ch := range c.release {
			select {
			case ch <- domain.RunStateSucceeded:
			default:
			}
		}
		c.mu.Unlock()
		return cx, nil
	})

	ctx.Step(`^a loop configured with a maximum concurrency of (\d+)$`, func(n int) error {
		return c.configure(n, nil)
	})
	ctx.Step(`^a loop configured with a maximum concurrency of (\d+) and a consecutive\-failure limit$`, func(n int) error {
		return c.configure(n, func(cfg *host.LoopConfig) { cfg.MaxConsecutiveFailures = 1 })
	})
	ctx.Step(`^a loop configured with a maximum concurrency of (\d+) and stop on error enabled$`, func(n int) error {
		return c.configure(n, func(cfg *host.LoopConfig) { cfg.StopOnError = true })
	})
	ctx.Step(`^the concurrency is raised to (\d+) at runtime$`, func(n int) error {
		c.raiseTo = n
		return nil
	})
	ctx.Step(`^(\d+) runs are in flight$`, func(n int) error {
		// Start with the configured (small) cap and raise it only once the
		// first run is going: the completions buffer is sized at start, so a
		// raise before Start would hide a blocking completion send.
		c.nTasks.Store(int32(n))
		c.trigger = true
		c.loop.Start()
		if !waitFor(10*time.Second, func() bool { return c.started.Load() >= 1 }) {
			return fmt.Errorf("no run started")
		}
		c.applyRaise()
		// A full loop rescans only on a completion or its next tick: finish
		// the trigger run so the loop launches up to the raised cap.
		c.releaseChan("trigger") <- domain.RunStateSucceeded
		if want := n + 1; !waitFor(10*time.Second, func() bool { return int(c.started.Load()) == want }) {
			return fmt.Errorf("only %d of %d runs started", c.started.Load()-1, n)
		}
		return nil
	})
	ctx.Step(`^the loop is stopped and all (\d+) runs finish$`, func(n int) error {
		c.loop.Stop()
		for i := 0; i < n; i++ {
			c.releaseChan(fmt.Sprintf("task-%d", i)) <- domain.RunStateSucceeded
		}
		return nil
	})
	ctx.Step(`^all (\d+) runs fail and the loop stops$`, func(n int) error {
		// The first failure trips the limit and stops the loop; the rest fail
		// after it has gone.
		c.releaseChan("task-0") <- domain.RunStateFailed
		if !waitFor(10*time.Second, func() bool { return !c.loop.Running() }) {
			return fmt.Errorf("loop still running after a failure at the consecutive-failure limit")
		}
		for i := 1; i < n; i++ {
			c.releaseChan(fmt.Sprintf("task-%d", i)) <- domain.RunStateFailed
		}
		return nil
	})
	ctx.Step(`^one run fails and the others finish$`, func() error {
		n := int(c.nTasks.Load())
		c.releaseChan("task-0") <- domain.RunStateFailed
		if !waitFor(10*time.Second, func() bool { return !c.loop.Running() }) {
			return fmt.Errorf("loop still running after a failure with stop on error")
		}
		for i := 1; i < n; i++ {
			c.releaseChan(fmt.Sprintf("task-%d", i)) <- domain.RunStateSucceeded
		}
		return nil
	})
	ctx.Step(`^every run goroutine has exited$`, func() error {
		if !waitFor(5*time.Second, func() bool { return lcnlRunGoroutines() <= c.baseline }) {
			return fmt.Errorf("%d run goroutines are still alive after the loop stopped (baseline %d)", lcnlRunGoroutines(), c.baseline)
		}
		return nil
	})
	ctx.Step(`^the slot history is read$`, func() error {
		// A run getting its slot reports the cap it was granted under.
		c.nTasks.Store(1)
		c.applyRaise()
		c.loop.Start()
		if !waitFor(10*time.Second, c.slotWaited.Load) {
			return fmt.Errorf("no slot was granted")
		}
		return nil
	})
	ctx.Step(`^it reports (\d+) slots rather than (\d+)$`, func(want, notWant int) error {
		if got := int(c.slotLimit.Load()); got != want {
			return fmt.Errorf("slot history reports %d slots, want %d (not the configured %d)", got, want, notWant)
		}
		return nil
	})
	ctx.Step(`^the loop starts a scan and logs its concurrency$`, func() error {
		c.applyRaise()
		c.loop.Start()
		return nil
	})
	ctx.Step(`^the log line shows a maximum of (\d+) rather than (\d+)$`, func(want, notWant int) error {
		for _, line := range strings.Split(c.logBuf.String(), "\n") {
			if strings.Contains(line, "orchestration loop: started for") {
				if strings.Contains(line, fmt.Sprintf("max_concurrent=%d,", want)) {
					return nil
				}
				return fmt.Errorf("start log shows %q, want max_concurrent=%d (not %d)", line, want, notWant)
			}
		}
		return fmt.Errorf("no loop start line in the log: %q", c.logBuf.String())
	})
}
