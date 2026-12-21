package features_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for features/workflow_services.feature (bead wrapped_cloche-uhb,
// "Multi-image 4/5: workflow support services").
//
// L1 (wrapped_cloche-uhb.1): service block parsing, `cloche validate` errors
// (incl. network_allow-workflow rejection), and pool wiring behind the stub service starter.
// L2 (wrapped_cloche-uhb.2): docker/services.go — real network, service start,
// readiness, log tail on failure, teardown and --keep-container labels,
// exercised against the fakedocker harness.
//
// Every run goes through the real DaemonExecutor, engine, ContainerPool and
// docker service starter. Only the `docker` command is faked (fakedocker on
// PATH) and the agent container is an in-process fake (svcRuntime) that
// mirrors itself into fakedocker the way Runtime.Start would.

func init() { registerScenarios(initWorkflowServicesScenarios) }

func initWorkflowServicesScenarios(ctx *godog.ScenarioContext) {
	svcHooks(ctx)

	// ── L1: parsing, validate, run wiring ────────────────────────────────

	// ── L2: Docker network, start, readiness, teardown ───────────────────
}

// ── L1 ──────────────────────────────────────────────────────────────────
//
// Validate steps run the real `cloche validate` binary against a temp
// project. Run steps parse the project's real .cloche files and run the
// workflow through the real DaemonExecutor, engine and ContainerPool with
// the pool's default service starter; only Docker is faked (fakedocker and
// svcRuntime). The run log is the attempt's real
// .cloche/logs/<task>/<attempt>/full.log.

const (
	svcTaskID    = "svc-task"
	svcAttemptID = "svc1"
)

type svcWorld struct {
	dir            string
	stdout, stderr string
	exitCode       int

	rt     *svcRuntime
	runErr error

	// fake is the fake docker on PATH (installed on first use); oldPath is
	// restored after the scenario.
	fake    *fakedocker.Fake
	oldPath string
	pathSet bool

	// The workflow the Docker scenarios generate, so a later step can change
	// it (ready_timeout) before the run.
	wfName, wfService, wfTimeout string
	wfSteps                      []string
	failStep                     string // step the fake agent answers "fail"
	elapsed                      time.Duration
}

var svc *svcWorld

func svcHooks(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		svc = &svcWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if svc != nil && svc.pathSet {
			os.Setenv("PATH", svc.oldPath)
		}
		if svc != nil && svc.dir != "" {
			os.RemoveAll(svc.dir)
		}
		return c, nil
	})
}

func (w *svcWorld) writeWorkflow(name, src string) error {
	if w.dir == "" {
		dir, err := os.MkdirTemp("", "cloche-svc-")
		if err != nil {
			return err
		}
		w.dir = dir
		if err := os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(w.dir, ".cloche", name+".cloche"), []byte(src+"\n"), 0o644)
}

// withDocker installs the fake docker command first on PATH.
func (w *svcWorld) withDocker() error {
	if w.fake != nil {
		return nil
	}
	if w.dir == "" {
		if err := w.writeWorkflow("_init", ""); err != nil {
			return err
		}
		os.Remove(filepath.Join(w.dir, ".cloche", "_init.cloche"))
	}
	fake, err := fakedocker.Install(filepath.Join(w.dir, "fake-docker"))
	if err != nil {
		return err
	}
	w.fake = fake
	w.oldPath, w.pathSet = os.Getenv("PATH"), true
	return os.Setenv("PATH", fake.BinDir()+string(os.PathListSeparator)+w.oldPath)
}

func (w *svcWorld) runLogPath() string {
	return filepath.Join(w.dir, ".cloche", "logs", svcTaskID, svcAttemptID, "full.log")
}

func (w *svcWorld) runLog() string {
	data, _ := os.ReadFile(w.runLogPath())
	return string(data)
}

// svcRuntime is a fake container runtime: each started "container" is an
// in-process agent that answers every step with success. When a step is
// dispatched it snapshots the attempt's run log, so a scenario can tell
// which lines were written before that step started.
type svcRuntime struct {
	pool  *docker.ContainerPool
	world *svcWorld

	mu       sync.Mutex
	n        int
	cfgs     []ports.ContainerConfig
	stops    map[string]chan struct{}
	logAtRun map[string]string // step name -> run log when it was dispatched
	ids      []string          // started agent container ids
	// logAtStart and servicesAtStart snapshot the run log and the fake
	// docker's service containers when the first agent container started.
	logAtStart      string
	servicesAtStart []fakedocker.Container
}

// svcServiceNetLabel is the label Runtime.Start puts on an agent container of
// an attempt with services, which Runtime.Remove reads to drop the network.
const svcServiceNetLabel = "cloche.service-network"

func (r *svcRuntime) Start(_ context.Context, cfg ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	r.n++
	id := fmt.Sprintf("svc-container-%d", r.n)
	r.cfgs = append(r.cfgs, cfg)
	r.ids = append(r.ids, id)
	r.stops[id] = make(chan struct{})
	if r.n == 1 {
		r.logAtStart = r.world.runLog()
		if r.world.fake != nil {
			r.servicesAtStart = r.world.fake.Containers()
		}
	}
	r.mu.Unlock()
	if r.world.fake != nil {
		// What Runtime.Start's `docker create --network` leaves behind.
		labels := map[string]string{}
		if cfg.Network != "" {
			labels[svcServiceNetLabel] = cfg.Network
		}
		if err := r.world.fake.AddContainer(id, cfg.Network, labels, true); err != nil {
			return "", err
		}
	}
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		r.mu.Lock()
		r.logAtRun[es.StepName] = r.world.runLog()
		r.mu.Unlock()
		result := "success"
		if es.StepName == r.world.failStep {
			result = "fail"
		}
		go r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: result})
		return nil
	})
	return id, nil
}

func (r *svcRuntime) Stop(ctx context.Context, id string) error {
	r.mu.Lock()
	if ch, ok := r.stops[id]; ok {
		close(ch)
		delete(r.stops, id)
	}
	r.mu.Unlock()
	if r.world.fake != nil {
		return exec.CommandContext(ctx, "docker", "stop", id).Run()
	}
	return nil
}

func (r *svcRuntime) Wait(ctx context.Context, id string) (int, error) {
	r.mu.Lock()
	ch := r.stops[id]
	r.mu.Unlock()
	if ch == nil {
		return 0, nil
	}
	select {
	case <-ch:
		return 0, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (r *svcRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) { return nil, nil }
func (r *svcRuntime) CopyFrom(context.Context, string, string, string) error      { return nil }
func (r *svcRuntime) Logs(context.Context, string) (string, error)                { return "", nil }

// Remove is the real Runtime.Remove against the fake docker, so the network
// goes with the attempt's last agent container.
func (r *svcRuntime) Remove(ctx context.Context, id string) error {
	if r.world.fake == nil {
		return nil
	}
	return (&docker.Runtime{}).Remove(ctx, id)
}
func (r *svcRuntime) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{Running: true}, nil
}
func (r *svcRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) { return nil, nil }

// ── L2 ──────────────────────────────────────────────────────────────────
//
// These run the workflow against fakedocker and check the docker command
// sequence and the state it leaves: the network, the service containers and
// their labels, and the agent container's network.
