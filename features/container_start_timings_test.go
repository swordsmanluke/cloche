package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initContainerStartTimingsScenarios) }

type startTimingsCtx struct {
	store   *sqlite.Store
	starts  []domain.StartTimings // fixtures saved before viewing (scenarios 1-5)
	start   func() error          // a real start to run before viewing (scenarios 6-8)
	runID   string
	status  int
	body    string
	section []startView

	recorded []domain.StartTimings // what the pool saved (real starts)
	started  *realStart
	savedEnv map[string]*string
	tmpDirs  []string
}

type startView struct {
	Kind   string `json:"kind"`
	Phases []struct {
		Name     string `json:"name"`
		Duration string `json:"duration"`
	} `json:"phases"`
}

func (c *startTimingsCtx) givenRun(starts ...domain.StartTimings) error {
	c.runID = "main-st01-develop"
	c.starts = starts
	return nil
}

// sampleStart is a recorded start with every phase of its kind.
func sampleStart(locked bool) domain.StartTimings {
	ms := time.Millisecond
	phases := []domain.PhaseTiming{
		{Phase: domain.PhaseSnapshot, Duration: 420 * ms},
		{Phase: domain.PhaseFreshness, Duration: 85 * ms},
	}
	if locked {
		phases = append(phases, domain.PhaseTiming{Phase: domain.PhaseEgress, Duration: 1300 * ms})
	}
	phases = append(phases,
		domain.PhaseTiming{Phase: domain.PhaseCreate, Duration: 210 * ms},
		domain.PhaseTiming{Phase: domain.PhaseCopy, Duration: 2400 * ms},
		domain.PhaseTiming{Phase: domain.PhaseOverrides, Duration: 60 * ms},
		domain.PhaseTiming{Phase: domain.PhaseStart, Duration: 350 * ms},
		domain.PhaseTiming{Phase: domain.PhaseRunning, Duration: 150 * ms},
		domain.PhaseTiming{Phase: domain.PhaseAgentReady, Duration: 900 * ms},
	)
	return domain.StartTimings{Locked: locked, Phases: phases}
}

func (c *startTimingsCtx) viewMetrics() error {
	store := c.store
	if store == nil {
		var err error
		if store, err = sqlite.NewStore(":memory:"); err != nil {
			return err
		}
		c.store = store
	}
	if c.start != nil {
		if err := c.start(); err != nil {
			return err
		}
		c.start = nil
	}
	for _, st := range c.starts {
		if err := store.SaveStartTimings(context.Background(), c.runID, st); err != nil {
			return err
		}
	}
	run := domain.NewRun(c.runID, "develop")
	run.Start()
	run.Complete(domain.RunStateSucceeded)
	if err := store.CreateRun(context.Background(), run); err != nil {
		return err
	}
	h, err := web.NewHandler(store, store, web.WithStartTimingsSource(store))
	if err != nil {
		return err
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/runs/"+c.runID, nil))
	c.status, c.body = w.Code, w.Body.String()
	var d struct {
		Starts []startView `json:"container_starts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		return fmt.Errorf("decode metrics: %w", err)
	}
	c.section = d.Starts
	return nil
}

func (c *startTimingsCtx) names(i int) []string {
	var out []string
	for _, p := range c.section[i].Phases {
		out = append(out, p.Name)
	}
	return out
}

func (c *startTimingsCtx) lists(n int) error {
	if len(c.section) != n {
		return fmt.Errorf("want %d starts, got %d", n, len(c.section))
	}
	return nil
}

func (c *startTimingsCtx) label(kind string) error {
	if err := c.lists(1); err != nil {
		return err
	}
	if c.section[0].Kind != kind {
		return fmt.Errorf("kind = %q, want %q", c.section[0].Kind, kind)
	}
	return nil
}

func (c *startTimingsCtx) order(want string) error {
	if err := c.lists(1); err != nil {
		return err
	}
	if got := strings.Join(c.names(0), ", "); got != want {
		return fmt.Errorf("phases = %q, want %q", got, want)
	}
	return nil
}

func (c *startTimingsCtx) durations() error {
	for _, s := range c.section {
		for _, p := range s.Phases {
			if p.Duration == "" {
				return fmt.Errorf("phase %q has no duration", p.Name)
			}
		}
	}
	return nil
}

func (c *startTimingsCtx) noEgress() error {
	for _, n := range c.names(0) {
		if n == "egress" {
			return fmt.Errorf("normal start has an egress phase")
		}
	}
	return nil
}

func (c *startTimingsCtx) egressPosition() error {
	n := c.names(0)
	for i, name := range n {
		if name == "egress" {
			if i == 0 || n[i-1] != "freshness" || i+1 >= len(n) || n[i+1] != "create" {
				return fmt.Errorf("egress misplaced in %v", n)
			}
			return nil
		}
	}
	return fmt.Errorf("no egress phase in %v", n)
}

func (c *startTimingsCtx) noSection() error {
	if len(c.section) != 0 || strings.Contains(c.body, "container_starts") {
		return fmt.Errorf("unexpected start-up section: %s", c.body)
	}
	return nil
}

func (c *startTimingsCtx) succeeds() error {
	if c.status != http.StatusOK {
		return fmt.Errorf("status %d", c.status)
	}
	return nil
}

func initContainerStartTimingsScenarios(ctx *godog.ScenarioContext) {
	c := &startTimingsCtx{}
	ctx.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		*c = startTimingsCtx{}
		return ctx, nil
	})
	ctx.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if c.store != nil {
			c.store.Close()
		}
		c.restoreEnv()
		return ctx, nil
	})
	ctx.Step(`^a finished run whose container started normally$`, func() error {
		return c.givenRun(sampleStart(false))
	})
	ctx.Step(`^the user views the run's metrics$`, c.viewMetrics)
	ctx.Step(`^a \"container start\-up\" section lists one start$`, func() error { return c.lists(1) })
	ctx.Step(`^the start is labelled as a normal start$`, func() error { return c.label("normal") })
	ctx.Step(`^the phases appear in order: snapshot, freshness, create, copy, overrides/auth, start, running check, AgentReady$`, func() error {
		return c.order("snapshot, freshness, create, copy, overrides/auth, start, running check, AgentReady")
	})
	ctx.Step(`^every phase shows a duration$`, c.durations)
	ctx.Step(`^the start\-up section has no \"egress\" phase$`, c.noEgress)
	ctx.Step(`^a finished run whose container started in locked DRA mode$`, func() error {
		return c.givenRun(sampleStart(true))
	})
	ctx.Step(`^the start is labelled as a locked start$`, func() error { return c.label("locked") })
	ctx.Step(`^the \"egress\" phase appears after \"freshness\" and before \"create\"$`, c.egressPosition)
	ctx.Step(`^a finished run that started two containers$`, func() error {
		return c.givenRun(sampleStart(false), sampleStart(true))
	})
	ctx.Step(`^the \"container start\-up\" section lists two separate starts$`, func() error { return c.lists(2) })
	ctx.Step(`^a finished run recorded before start\-up timings existed$`, func() error { return c.givenRun() })
	ctx.Step(`^no \"container start\-up\" section is shown$`, c.noSection)
	ctx.Step(`^the metrics view succeeds without error$`, c.succeeds)
	ctx.Step(`^the run finishes and the user later views its metrics$`, c.viewMetrics)
	ctx.Step(`^the start completes$`, c.completeStart)
	ctx.Step(`^a run whose container is started through the Docker start path$`, func() error {
		return c.givenRealStart(false)
	})
	ctx.Step(`^the phase durations shown come from the recorded start, not placeholder data$`, func() error {
		// The placeholder durations were 420ms, 85ms, ...; the real start ran
		// on a 10ms-per-reading clock, so every phase must show exactly that.
		if err := c.lists(1); err != nil {
			return err
		}
		for _, p := range c.section[0].Phases {
			if p.Duration != "10ms" {
				return fmt.Errorf("phase %q shows %q, want the recorded 10ms", p.Name, p.Duration)
			}
		}
		return nil
	})
	ctx.Step(`^a run whose container is started with a controlled clock$`, func() error {
		return c.givenRealStart(false)
	})
	ctx.Step(`^each phase's duration equals the time that phase took on the controlled clock$`, func() error {
		if len(c.recorded) != 1 {
			return fmt.Errorf("want 1 recorded start, got %d", len(c.recorded))
		}
		for _, p := range c.recorded[0].Phases {
			if p.Duration != 10*time.Millisecond {
				return fmt.Errorf("phase %s took %s on the controlled clock, want 10ms", p.Phase, p.Duration)
			}
		}
		return nil
	})
	ctx.Step(`^the recorded phases are in start\-up order$`, func() error {
		want := []domain.StartPhase{domain.PhaseFreshness, domain.PhaseCreate, domain.PhaseStart,
			domain.PhaseRunning, domain.PhaseSeed, domain.PhaseOverrides, domain.PhaseAgentReady}
		return c.recordedOrder(want)
	})
	ctx.Step(`^a run whose container start fails during the seed phase$`, func() error {
		return c.givenRealStart(true)
	})
	ctx.Step(`^the phases up to and including \"seed\" are shown with durations$`, func() error {
		if err := c.lists(1); err != nil {
			return err
		}
		if got := strings.Join(c.names(0), ", "); got != "freshness, create, start, running check, seed" {
			return fmt.Errorf("phases = %q, want freshness, create, start, running check, seed", got)
		}
		return c.durations()
	})
	ctx.Step(`^the phases after \"seed\" are not shown$`, func() error {
		for _, n := range c.names(0) {
			switch n {
			case "overrides/auth", "AgentReady":
				return fmt.Errorf("phase %q after seed is shown", n)
			}
		}
		return nil
	})
	ctx.Step(`^a run whose container is started with timing recording enabled$`, func() error {
		return c.givenRealStart(false)
	})
	ctx.Step(`^the copied files, mounts and locked settle window are identical to a start without timing$`, c.sameDockerCommands)
}

// realStart is one container start through ContainerPool, Runtime and the
// fake docker CLI.
type realStart struct {
	pool *docker.ContainerPool
	fake *fakedocker.Fake
	cfg  ports.ContainerConfig
}

func (c *startTimingsCtx) setenv(k, v string) {
	if c.savedEnv == nil {
		c.savedEnv = map[string]*string{}
	}
	if _, seen := c.savedEnv[k]; !seen {
		if old, ok := os.LookupEnv(k); ok {
			c.savedEnv[k] = &old
		} else {
			c.savedEnv[k] = nil
		}
	}
	os.Setenv(k, v)
}

func (c *startTimingsCtx) restoreEnv() {
	for k, v := range c.savedEnv {
		if v == nil {
			os.Unsetenv(k)
		} else {
			os.Setenv(k, *v)
		}
	}
	for _, d := range c.tmpDirs {
		os.RemoveAll(d)
	}
}

func (c *startTimingsCtx) newRealStart(rec ports.StartTimingsRecorder) (*realStart, error) {
	tmp := func() (string, error) {
		d, err := os.MkdirTemp("", "start-timings")
		if err == nil {
			c.tmpDirs = append(c.tmpDirs, d)
		}
		return d, err
	}
	fakeDir, err := tmp()
	if err != nil {
		return nil, err
	}
	fake, err := fakedocker.Install(fakeDir)
	if err != nil {
		return nil, err
	}
	home, err := tmp()
	if err != nil {
		return nil, err
	}
	proj, err := tmp()
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\n"), 0o644); err != nil {
		return nil, err
	}
	for _, args := range [][]string{{"init", "-q", "-b", "master"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "base"}} {
		if out, err := exec.Command("git", append([]string{"-C", proj}, args...)...).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git %v: %s: %w", args, out, err)
		}
	}
	sha, err := exec.Command("git", "-C", proj, "rev-parse", "HEAD").Output()
	if err != nil {
		return nil, err
	}
	// The container's /workspace is a directory, so the seed push really runs.
	if _, err := fake.EnableWorkspace("att1-develop"); err != nil {
		return nil, err
	}
	if err := fake.AddImage("cloche-agent:latest", nil); err != nil {
		return nil, err
	}
	c.setenv("PATH", fake.BinDir()+":"+os.Getenv("PATH"))
	c.setenv("HOME", home)

	pool := docker.NewContainerPool(&docker.Runtime{})
	var mu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	pool.SetClock(func() time.Time { // controlled clock: 10ms per reading
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(10 * time.Millisecond)
		return now
	})
	if rec != nil {
		pool.SetStartTimingsRecorder(rec)
	}
	return &realStart{pool: pool, fake: fake, cfg: ports.ContainerConfig{
		Image:        "cloche-agent:latest",
		ImageSpec:    &ports.ImageSpec{Tag: "cloche-agent:latest"},
		WorkflowName: "develop",
		ProjectDir:   proj,
		SeedPush:     &ports.PushSeed{RepoDir: proj, BaseSHA: strings.TrimSpace(string(sha)), Branch: "master"},
		RunID:        c.runID,
		AttemptID:    "att1",
		TaskID:       "task1",
		Cmd:          []string{"cloche-agent"},
	}}, nil
}

func (r *realStart) run() error {
	r.pool.NotifyReady("att1-develop") // the agent connects once the container exists
	_, err := r.pool.SessionFor(context.Background(), "att1:develop:img", r.cfg)
	return err
}

// storeRecorder saves into the scenario's sqlite store and keeps a copy for
// direct inspection.
type storeRecorder struct {
	c *startTimingsCtx
}

func (r storeRecorder) SaveStartTimings(ctx context.Context, runID string, t domain.StartTimings) error {
	r.c.recorded = append(r.c.recorded, t)
	return r.c.store.SaveStartTimings(ctx, runID, t)
}

// givenRealStart arranges a start through the Docker start path, run when
// the scenario completes the start or views the metrics. failCopy makes the
// seed push fail.
func (c *startTimingsCtx) givenRealStart(failCopy bool) error {
	c.runID = "main-st02-develop"
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	c.store = store
	rs, err := c.newRealStart(storeRecorder{c})
	if err != nil {
		return err
	}
	if failCopy {
		if err := rs.fake.FailPush("att1-develop"); err != nil {
			return err
		}
	}
	c.started = rs
	c.start = func() error {
		err := rs.run()
		if failCopy && err == nil {
			return fmt.Errorf("start should have failed during the seed phase")
		}
		if !failCopy && err != nil {
			return err
		}
		return nil
	}
	return nil
}

func (c *startTimingsCtx) completeStart() error {
	if c.start == nil {
		return nil
	}
	err := c.start()
	c.start = nil
	return err
}

func (c *startTimingsCtx) recordedOrder(want []domain.StartPhase) error {
	if len(c.recorded) != 1 {
		return fmt.Errorf("want 1 recorded start, got %d", len(c.recorded))
	}
	var got []domain.StartPhase
	for _, p := range c.recorded[0].Phases {
		got = append(got, p.Phase)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		return fmt.Errorf("phases = %v, want %v", got, want)
	}
	return nil
}

// sameDockerCommands starts the same container with and without a recorder
// and compares every docker command (copies, mounts, flags, settle polling).
func (c *startTimingsCtx) sameDockerCommands() error {
	if err := c.completeStart(); err != nil {
		return err
	}
	withCalls, err := c.started.fake.Calls()
	if err != nil {
		return err
	}
	bare, err := c.newRealStart(nil)
	if err != nil {
		return err
	}
	if err := bare.run(); err != nil {
		return err
	}
	bareCalls, err := bare.fake.Calls()
	if err != nil {
		return err
	}
	tmp := regexp.MustCompile(`/tmp/[^ /]+(/[^ /]+)?`)
	norm := func(calls [][]string) string {
		var out []string
		for _, call := range calls {
			// The pool's exit watcher issues `wait`/`logs` on its own
			// goroutine, so whether they were recorded yet is timing.
			if len(call) > 0 && (call[0] == "wait" || call[0] == "logs") {
				continue
			}
			out = append(out, tmp.ReplaceAllString(strings.Join(call, " "), "TMP"))
		}
		return strings.Join(out, "\n")
	}
	if a, b := norm(withCalls), norm(bareCalls); a != b {
		return fmt.Errorf("docker commands differ with timing:\n%s\n--- without:\n%s", a, b)
	}
	return nil
}
