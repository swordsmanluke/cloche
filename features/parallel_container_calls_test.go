package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// BDD contract for wrapped_cloche-of0i. The real executor, pool, push seeding
// and extraction run against a real git repository; only the container is
// fake (a directory per container, an agent that writes one file per step).

func init() { registerScenarios(initParallelContainerCallsScenarios) }

type pccWorld struct {
	tmp, repo string
	attempt   string
	exec      *adaptgrpc.DaemonExecutor
	pool      *docker.ContainerPool

	mu         sync.Mutex
	workspaces map[string]string // container ID -> its /workspace
	removed    map[string]bool   // containers removed by cleanup
	runIDs     []string          // run id of each extraction
	arrived    int               // steps received by agents so far
	expected   int               // steps to hold until all have arrived

	wfNames []string // container workflows under test
	stepWF  []string // per host step: the container workflow it calls
	results []domain.StepResult
	errs    []error
	panics  []any
	logs    *bytes.Buffer
	prevLog io.Writer
}

func pccGit(dir string, args ...string) (string, error) {
	out, err := simgGit(dir, args...)
	return strings.TrimSpace(out), err
}

func (w *pccWorld) setup(wfNames []string, calls []string) error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "pcc-"); err != nil {
		return err
	}
	w.repo = filepath.Join(w.tmp, "project")
	if _, err = pccGit(w.tmp, "init", "-q", "-b", "main", w.repo); err != nil {
		return err
	}
	if _, err = pccGit(w.repo, "config", "commit.gpgsign", "false"); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(w.repo, "base.txt"), []byte("base\n"), 0o644); err != nil {
		return err
	}
	if _, err = pccGit(w.repo, "add", "."); err != nil {
		return err
	}
	if _, err = pccGit(w.repo, "commit", "-q", "-m", "base"); err != nil {
		return err
	}
	seeded, err := pccGit(w.repo, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	w.workspaces, w.removed = map[string]string{}, map[string]bool{}
	w.pool = docker.NewContainerPool(w)
	w.attempt = "att1"
	w.stepWF = calls
	w.expected = len(calls)

	all := map[string]*domain.Workflow{}
	for i, name := range wfNames {
		cfg := map[string]string{}
		if len(wfNames) > 1 {
			cfg["container.id"] = fmt.Sprintf("box%d", i+1) // distinct ids: no sharing
		}
		all[name] = &domain.Workflow{
			Name: name, Location: domain.LocationContainer, Config: cfg,
			Steps: map[string]*domain.Step{
				"work": {Name: "work", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}},
			},
			Wiring:    []domain.Wire{{From: "work", Result: "success", To: domain.StepDone}},
			EntryStep: "work",
		}
	}
	w.exec = adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool: w.pool, ProjectDir: w.repo, TaskID: "task1", AttemptID: w.attempt,
		AllWFs:        all,
		ContainerSeed: adaptgrpc.RepoSeed{SHA: seeded, Branch: "main"},
		ExtractResults: func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			w.mu.Lock()
			ws := w.workspaces[opts.ContainerID]
			w.runIDs = append(w.runIDs, opts.RunID)
			w.mu.Unlock()
			return docker.ExtractFromLocalWorkspace(ctx, opts, ws)
		},
	})
	return nil
}

func (w *pccWorld) givenFanOut(name string) error {
	calls := make([]string, 6)
	for i := range calls {
		calls[i] = name
	}
	return w.setup([]string{name}, calls)
}

func (w *pccWorld) givenOne(name string) error { return w.setup([]string{name}, []string{name}) }

// start runs every call at once, as the engine does for a step with several
// outgoing wires, and waits for them all.
func (w *pccWorld) start() error {
	w.logs, w.prevLog = &bytes.Buffer{}, log.Writer()
	log.SetOutput(&syncWriter{w: w.logs})
	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	n := len(w.stepWF)
	w.results, w.errs = make([]domain.StepResult, n), make([]error, n)
	var wg sync.WaitGroup
	for i, wf := range w.stepWF {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					w.mu.Lock()
					w.panics = append(w.panics, r)
					w.mu.Unlock()
				}
			}()
			step := &domain.Step{
				Name: fmt.Sprintf("scan-%d", i+1), Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
				Config: map[string]string{"workflow_name": wf},
			}
			w.results[i], w.errs[i] = w.exec.Execute(engine.WithWorkflow(context.Background(), host), step)
		}()
	}
	wg.Wait()
	log.SetOutput(w.prevLog)
	return nil
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func (w *pccWorld) daemonRunning() error {
	if len(w.panics) > 0 {
		return fmt.Errorf("executor panicked: %v", w.panics[0])
	}
	return nil
}

func (w *pccWorld) allSucceeded() error {
	if err := w.daemonRunning(); err != nil {
		return err
	}
	for i := range w.results {
		if w.errs[i] != nil {
			return fmt.Errorf("step scan-%d: %v", i+1, w.errs[i])
		}
		if w.results[i].Result != "success" {
			return fmt.Errorf("step scan-%d result = %q, want success\nlog:\n%s", i+1, w.results[i].Result, w.logs.String())
		}
	}
	return nil
}

func (w *pccWorld) distinctContainers() error {
	if err := w.allSucceeded(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.workspaces) != 6 {
		return fmt.Errorf("%d containers started, want 6", len(w.workspaces))
	}
	return nil
}

func (w *pccWorld) distinctRunIDs() error {
	if err := w.allSucceeded(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := map[string]bool{}
	for _, id := range w.runIDs {
		seen[id] = true
	}
	if len(w.runIDs) != 6 || len(seen) != 6 {
		return fmt.Errorf("child run ids = %v, want 6 distinct", w.runIDs)
	}
	return nil
}

func (w *pccWorld) noLogError(msg string) error {
	if strings.Contains(w.logs.String(), msg) {
		return fmt.Errorf("log contains %q:\n%s", msg, w.logs.String())
	}
	return nil
}

func (w *pccWorld) distinctBranches() error {
	if err := w.allSucceeded(); err != nil {
		return err
	}
	out, err := pccGit(w.repo, "for-each-ref", "--format=%(refname)", "refs/heads/cloche/")
	if err != nil {
		return err
	}
	branches := strings.Fields(out)
	sort.Strings(branches)
	if len(branches) != 6 {
		return fmt.Errorf("extract branches = %v, want 6 distinct", branches)
	}
	return nil
}

func (w *pccWorld) usualRunID() error {
	if err := w.allSucceeded(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if want := domain.GenerateRunID("dream", w.attempt); len(w.runIDs) != 1 || w.runIDs[0] != want {
		return fmt.Errorf("child run ids = %v, want [%s]", w.runIDs, want)
	}
	return nil
}

func (w *pccWorld) givenConcurrentSteps() error {
	names := make([]string, 8)
	for i := range names {
		names[i] = fmt.Sprintf("wf%d", i+1)
	}
	return w.setup(names, names)
}

// poolKeysTracked: each step's pool key must have been registered, or Close
// cannot clean its container up.
func (w *pccWorld) poolKeysTracked() error {
	if err := w.allSucceeded(); err != nil {
		return err
	}
	w.exec.Close(true)
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.workspaces) != len(w.stepWF) || len(w.removed) != len(w.stepWF) {
		return fmt.Errorf("%d containers started, %d cleaned up on Close, want %d each", len(w.workspaces), len(w.removed), len(w.stepWF))
	}
	return nil
}

// ports.ContainerRuntime.
func (w *pccWorld) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	w.mu.Lock()
	id := fmt.Sprintf("pcc-%d", len(w.workspaces)+1)
	ws := filepath.Join(w.tmp, id)
	w.workspaces[id] = ws
	w.mu.Unlock()
	if cfg.SeedPush == nil {
		return "", errors.New("no seed")
	}
	if err := docker.SeedWorkspace(ctx, localSeedTransport{ws}, *cfg.SeedPush, nil); err != nil {
		return "", err
	}
	go w.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		// Hold every agent until all calls are in flight, so they overlap.
		w.mu.Lock()
		w.arrived++
		w.mu.Unlock()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			w.mu.Lock()
			ok := w.arrived >= w.expected
			w.mu.Unlock()
			if ok {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		result := "success"
		if err := os.WriteFile(filepath.Join(ws, "out-"+id+".txt"), []byte("agent\n"), 0o644); err != nil {
			result = "fail"
		}
		go w.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: result})
		return nil
	})
	return id, nil
}

func (w *pccWorld) Stop(context.Context, string) error { return nil }
func (w *pccWorld) Remove(_ context.Context, id string) error {
	w.mu.Lock()
	w.removed[id] = true
	w.mu.Unlock()
	return nil
}
func (w *pccWorld) CopyFrom(context.Context, string, string, string) error { return nil }
func (w *pccWorld) Logs(context.Context, string) (string, error)           { return "", nil }
func (w *pccWorld) Wait(ctx context.Context, _ string) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}
func (w *pccWorld) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{Running: true}, nil
}
func (w *pccWorld) AttachOutput(context.Context, string) (io.ReadCloser, error) { return nil, nil }
func (w *pccWorld) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("not supported")
}

func initParallelContainerCallsScenarios(ctx *godog.ScenarioContext) {
	w := &pccWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = pccWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.prevLog != nil {
			log.SetOutput(w.prevLog)
		}
		if w.exec != nil {
			w.exec.Close(true)
			os.RemoveAll(w.tmp)
		}
		return c, err
	})

	ctx.Step(`^a host workflow whose step fans out to six steps that each call container workflow "([^"]*)"$`, w.givenFanOut)
	ctx.Step(`^the host run is started and the six calls run at the same time$`, w.start)
	ctx.Step(`^the daemon is still running$`, w.daemonRunning)
	ctx.Step(`^the host run finishes with all six steps succeeded$`, w.allSucceeded)
	ctx.Step(`^six distinct containers were started, one per call$`, w.distinctContainers)
	ctx.Step(`^the six child runs have six distinct run ids$`, w.distinctRunIDs)
	ctx.Step(`^the log has no "([^"]*)" error$`, w.noLogError)
	ctx.Step(`^six distinct extract branches exist$`, w.distinctBranches)
	ctx.Step(`^a host workflow with one step calling container workflow "([^"]*)"$`, w.givenOne)
	ctx.Step(`^the host run is started$`, w.start)
	ctx.Step(`^the child run id is the usual one without any added suffix$`, w.usualRunID)
	ctx.Step(`^a daemon executor running several container steps of one run concurrently$`, w.givenConcurrentSteps)
	ctx.Step(`^the steps register their pool keys at the same time under the race detector$`, w.start)
	ctx.Step(`^no data race is reported and every pool key is tracked$`, w.poolKeysTracked)
}
