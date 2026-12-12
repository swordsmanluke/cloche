package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	"github.com/swordsmanluke/cloche/internal/adapters/docker/fakedocker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for features/workflow_services.feature (bead wrapped_cloche-uhb,
// "Multi-image 4/5: workflow support services").
//
// L1 (wrapped_cloche-uhb.1): service block parsing, `cloche validate` errors
// (incl. locked-workflow rejection), and pool wiring behind the stub service starter.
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
	ctx.Step(`^a services project whose workflow "([^"]*)" declares:$`, svcProjectWorkflowDeclares)
	ctx.Step(`^a services project whose workflow "([^"]*)" declares a service "([^"]*)" with (.+)$`, svcProjectInvalidService)
	ctx.Step(`^the services user runs "cloche validate"$`, svcRunValidate)
	ctx.Step(`^the services validation succeeds$`, svcValidationSucceeds)
	ctx.Step(`^workflow "([^"]*)" declares service "([^"]*)" with image "([^"]*)" and ready_timeout "([^"]*)"$`, svcWorkflowDeclaresService)
	ctx.Step(`^the services validation fails with an error naming service "([^"]*)" and mentioning "([^"]*)"$`, svcValidationFailsService)
	ctx.Step(`^the services validation fails with an error naming workflow "([^"]*)" and mentioning "([^"]*)"$`, svcValidationFailsWorkflow)
	ctx.Step(`^a services project with a workflow "([^"]*)" declaring service "([^"]*)" and steps "([^"]*)" and "([^"]*)"$`, svcProjectWithServiceAndSteps)
	ctx.Step(`^the services user runs workflow "([^"]*)"$`, svcRunWorkflow)
	ctx.Step(`^the services run log mentions service "([^"]*)" exactly once for the attempt$`, svcRunLogMentionsOnce)
	ctx.Step(`^the service "([^"]*)" line comes before step "([^"]*)" starts$`, svcLineBeforeStep)
	ctx.Step(`^a services project with a workflow "([^"]*)" that declares no services$`, svcProjectNoServices)
	ctx.Step(`^the run succeeds with no service lines in the services run log$`, svcRunSucceedsNoServiceLines)
	ctx.Step(`^no cloche-<attempt> network is created for the run$`, svcNoNetworkCreated)

	// ── L2: Docker network, start, readiness, teardown ───────────────────
	ctx.Step(`^a services project with Docker available and a workflow "([^"]*)" declaring:$`, svcDockerWorkflowDeclares)
	ctx.Step(`^service "([^"]*)" is started on network "([^"]*)" with network alias "([^"]*)" and label "([^"]*)"$`, svcStartedOnNetwork)
	ctx.Step(`^service "([^"]*)" is ready before the agent container starts$`, svcReadyBeforeAgent)
	ctx.Step(`^the agent container joins network "([^"]*)"$`, svcAgentJoinsNetwork)
	ctx.Step(`^service "([^"]*)" publishes no host ports and mounts no project files, auth files or volumes$`, svcIsolated)
	ctx.Step(`^step "([^"]*)" succeeds$`, svcStepSucceeds)
	ctx.Step(`^a services project with Docker available and a workflow "([^"]*)" declaring service "([^"]*)"$`, svcDockerWorkflowWithService)
	ctx.Step(`^the services user runs workflow "([^"]*)" and it succeeds$`, svcRunWorkflowSucceeds)
	ctx.Step(`^no service container of the attempt remains$`, svcNoServiceContainers)
	ctx.Step(`^network "([^"]*)" no longer exists$`, svcNetworkGone)
	ctx.Step(`^step "([^"]*)" of workflow "([^"]*)" fails$`, svcStepFails)
	ctx.Step(`^the run fails$`, svcRunFails)
	ctx.Step(`^network "([^"]*)" still exists while the stopped agent container is kept$`, svcNetworkStillExists)
	ctx.Step(`^the attempt's last agent container is removed$`, svcRemoveLastAgentContainer)
	ctx.Step(`^a services project with Docker available and a workflow "([^"]*)" declaring service "([^"]*)" whose ready command never succeeds$`, svcDockerNeverReady)
	ctx.Step(`^service "([^"]*)" has ready_timeout "([^"]*)"$`, svcHasReadyTimeout)
	ctx.Step(`^the first step fails within the ready_timeout of service "([^"]*)"$`, svcFirstStepFailsWithinTimeout)
	ctx.Step(`^the services run log contains the last 50 lines of service "([^"]*)" docker logs$`, svcRunLogHasLogTail)
	ctx.Step(`^a services project with Docker available and a workflow "([^"]*)" declaring service "([^"]*)" whose container exits on start$`, svcDockerExitsOnStart)
	ctx.Step(`^the first step fails naming service "([^"]*)"$`, svcFirstStepFailsNaming)
	ctx.Step(`^the services user runs workflow "([^"]*)" with --keep-container$`, svcRunWorkflowKeep)
	ctx.Step(`^service "([^"]*)" is still running after the attempt ends$`, svcStillRunning)
	ctx.Step(`^service "([^"]*)" carries labels "([^"]*)" and "([^"]*)"$`, svcCarriesLabels)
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

func newSvcRuntime(w *svcWorld) *svcRuntime {
	r := &svcRuntime{world: w, stops: map[string]chan struct{}{}, logAtRun: map[string]string{}}
	r.pool = docker.NewContainerPool(r)
	return r
}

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

// svcStepsWorkflow renders a container workflow running steps in order,
// declaring service (when non-empty) as a postgres service.
func svcStepsWorkflow(name, service string, steps ...string) string {
	return svcWorkflowSrc(name, service, "", steps...)
}

// svcWorkflowSrc is svcStepsWorkflow with an optional ready_timeout. Every
// step may fail, which aborts the workflow.
func svcWorkflowSrc(name, service, readyTimeout string, steps ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "workflow %s {\n", name)
	if service != "" {
		fmt.Fprintf(&b, "  service %s {\n    image = \"postgres:16\"\n    env.POSTGRES_PASSWORD = \"dev\"\n    ready = \"pg_isready -U postgres\"\n", service)
		if readyTimeout != "" {
			fmt.Fprintf(&b, "    ready_timeout = %q\n", readyTimeout)
		}
		b.WriteString("  }\n")
	}
	for _, s := range steps {
		fmt.Fprintf(&b, "  step %s {\n    run = \"true\"\n    results = [success, fail]\n  }\n", s)
	}
	for i, s := range steps {
		next := "done"
		if i+1 < len(steps) {
			next = steps[i+1]
		}
		fmt.Fprintf(&b, "  %s:success -> %s\n  %s:fail -> abort\n", s, next, s)
	}
	b.WriteString("}")
	return b.String()
}

func svcProjectWorkflowDeclares(name string, body *godog.DocString) error {
	return svc.writeWorkflow(name, body.Content)
}

var svcBodyKey = regexp.MustCompile(`(\w+) "([^"]*)"`)

// svcProjectInvalidService renders body ("no image key", or `image "x" and
// ready_timeout "y"`) as the keys of the service block.
func svcProjectInvalidService(workflow, service, body string) error {
	var keys strings.Builder
	for _, m := range svcBodyKey.FindAllStringSubmatch(body, -1) {
		fmt.Fprintf(&keys, "    %s = %q\n", m[1], m[2])
	}
	if !strings.Contains(body, "no image key") && keys.Len() == 0 {
		return fmt.Errorf("cannot render service body %q", body)
	}
	return svc.writeWorkflow(workflow, fmt.Sprintf(`workflow %s {
  service %s {
    ready = "true"
%s  }
  step seed { run = "true" }
}`, workflow, service, keys.String()))
}

func svcRunValidate() error {
	if svc.dir == "" {
		return fmt.Errorf("no services project set up")
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "validate", "--project", svc.dir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	svc.stdout, svc.stderr, svc.exitCode = stdout.String(), stderr.String(), 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return fmt.Errorf("run cloche validate: %w", err)
		}
		svc.exitCode = exitErr.ExitCode()
	}
	return nil
}

func svcValidationSucceeds() error {
	if svc.exitCode != 0 || !strings.Contains(svc.stdout, "All configuration valid.") {
		return fmt.Errorf("expected validate to succeed, exit %d:\n%s%s", svc.exitCode, svc.stdout, svc.stderr)
	}
	return nil
}

func svcWorkflowDeclaresService(workflow, service, image, timeout string) error {
	wfs, err := host.FindAllWorkflows(svc.dir)
	if err != nil {
		return err
	}
	wf, ok := wfs[workflow]
	if !ok {
		return fmt.Errorf("workflow %q not found", workflow)
	}
	want, err := time.ParseDuration(timeout)
	if err != nil {
		return err
	}
	for _, s := range wf.Services {
		if s.Name != service {
			continue
		}
		if s.Image != image || s.ReadyTimeout != want {
			return fmt.Errorf("service %q has image %q and ready_timeout %s, want %q and %s", service, s.Image, s.ReadyTimeout, image, want)
		}
		return nil
	}
	return fmt.Errorf("workflow %q declares no service %q (services: %+v)", workflow, service, wf.Services)
}

// svcValidationFailsWith requires validate to fail with a stderr line
// containing every want.
func svcValidationFailsWith(wants ...string) error {
	if svc.exitCode == 0 {
		return fmt.Errorf("expected validate to fail, it succeeded:\n%s", svc.stdout)
	}
	for _, line := range strings.Split(svc.stderr, "\n") {
		all := true
		for _, w := range wants {
			all = all && strings.Contains(line, w)
		}
		if all {
			return nil
		}
	}
	return fmt.Errorf("no validate error line contains all of %q:\n%s", wants, svc.stderr)
}

func svcValidationFailsService(service, mention string) error {
	return svcValidationFailsWith(fmt.Sprintf("service %q", service), mention)
}

func svcValidationFailsWorkflow(workflow, mention string) error {
	return svcValidationFailsWith(fmt.Sprintf("workflow %q", workflow), mention)
}

func svcProjectWithServiceAndSteps(workflow, service, step1, step2 string) error {
	return svc.writeWorkflow(workflow, svcStepsWorkflow(workflow, service, step1, step2))
}

func svcRunWorkflow(workflow string) error { return svcRun(workflow, false) }

// svcRun runs workflow through the real DaemonExecutor, engine and pool,
// with the fake docker on PATH. keep is --keep-container.
func svcRun(workflow string, keep bool) error {
	if err := svc.withDocker(); err != nil {
		return err
	}
	allWFs, err := host.FindAllWorkflows(svc.dir)
	if err != nil {
		return err
	}
	wf, ok := allWFs[workflow]
	if !ok {
		return fmt.Errorf("workflow %q not found", workflow)
	}
	svc.rt = newSvcRuntime(svc)
	ex := adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool:          svc.rt.pool,
		ProjectDir:    svc.dir,
		TaskID:        svcTaskID,
		AttemptID:     svcAttemptID,
		Image:         "svc-proj:latest",
		AllWFs:        allWFs,
		KeepContainer: keep,
		ExtractResults: func(context.Context, docker.ExtractOptions) (docker.ExtractResult, error) {
			return docker.ExtractResult{}, nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	begin := time.Now()
	run, err := engine.New(ex).Run(ctx, wf)
	svc.elapsed = time.Since(begin)
	succeeded := err == nil && run.State == domain.RunStateSucceeded
	ex.Close(succeeded)
	switch {
	case err != nil:
		svc.runErr = err
	case !succeeded:
		svc.runErr = fmt.Errorf("workflow %s ended %s", workflow, run.State)
	}
	return nil
}

// svcServiceLines returns the run-log lines about service.
func svcServiceLines(log, service string) []string {
	var out []string
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "service "+service+":") {
			out = append(out, line)
		}
	}
	return out
}

func svcRunLogMentionsOnce(service string) error {
	if svc.runErr != nil {
		return fmt.Errorf("run failed: %w", svc.runErr)
	}
	lines := svcServiceLines(svc.runLog(), service)
	if len(lines) != 1 {
		return fmt.Errorf("run log has %d lines about service %q, want 1:\n%s", len(lines), service, svc.runLog())
	}
	if svc.rt.n < 1 {
		return fmt.Errorf("no container was started")
	}
	for _, cfg := range svc.rt.cfgs {
		if cfg.Network != "cloche-"+svcAttemptID || len(cfg.Services) != 1 || cfg.Services[0].Name != service {
			return fmt.Errorf("container config has network %q and services %+v, want cloche-%s and [%s]", cfg.Network, cfg.Services, svcAttemptID, service)
		}
	}
	return nil
}

func svcLineBeforeStep(service, step string) error {
	svc.rt.mu.Lock()
	logAt, ran := svc.rt.logAtRun[step]
	svc.rt.mu.Unlock()
	if !ran {
		return fmt.Errorf("step %q never ran", step)
	}
	if len(svcServiceLines(logAt, service)) == 0 {
		return fmt.Errorf("run log had no line about service %q when step %q started:\n%s", service, step, logAt)
	}
	return nil
}

func svcProjectNoServices(workflow string) error {
	return svc.writeWorkflow(workflow, svcStepsWorkflow(workflow, "", "build", "test"))
}

func svcRunSucceedsNoServiceLines() error {
	if svc.runErr != nil {
		return fmt.Errorf("run failed: %w", svc.runErr)
	}
	for _, line := range strings.Split(svc.runLog(), "\n") {
		if strings.Contains(line, "] service ") {
			return fmt.Errorf("run log has a service line: %s", line)
		}
	}
	return nil
}

// svcNoNetworkCreated checks the containers were asked for no attempt
// network and no services, and docker was never asked to create a network.
func svcNoNetworkCreated() error {
	if svc.rt == nil || svc.rt.n == 0 {
		return fmt.Errorf("no container was started")
	}
	for _, cfg := range svc.rt.cfgs {
		if cfg.Network != "" || len(cfg.Services) != 0 {
			return fmt.Errorf("container config has network %q and services %+v, want none", cfg.Network, cfg.Services)
		}
	}
	calls, err := svc.fake.Calls()
	if err != nil {
		return err
	}
	for _, c := range calls {
		if len(c) > 1 && c[0] == "network" && c[1] == "create" {
			return fmt.Errorf("docker was asked to create a network: %v", c)
		}
	}
	return nil
}

// ── L2 ──────────────────────────────────────────────────────────────────
//
// These run the workflow against fakedocker and check the docker command
// sequence and the state it leaves: the network, the service containers and
// their labels, and the agent container's network.

// svcExpand substitutes the scenario's <attempt> placeholder.
func svcExpand(s string) string { return strings.ReplaceAll(s, "<attempt>", svcAttemptID) }

// svcDBContainer is the fake docker name of service db's container.
func svcContainer(service string) string { return "cloche-" + svcAttemptID + "-" + service }

func svcServiceContainers() []fakedocker.Container {
	var out []fakedocker.Container
	for _, c := range svc.fake.Containers() {
		if c.Labels["cloche.attempt"] == svcAttemptID && c.Labels["cloche.service"] != "" {
			out = append(out, c)
		}
	}
	return out
}

var svcOneLineStep = regexp.MustCompile(`step (\w+) \{ (run = "[^"]*") \}`)

// svcDockerWorkflowDeclares writes the scenario's workflow. Its one-line
// steps declare no results, which a running agent's "success" would violate,
// so each gets results = [success, fail] and a wiring to the next step.
func svcDockerWorkflowDeclares(workflow string, body *godog.DocString) error {
	if err := svc.withDocker(); err != nil {
		return err
	}
	src := body.Content
	var steps []string
	src = svcOneLineStep.ReplaceAllStringFunc(src, func(m string) string {
		sub := svcOneLineStep.FindStringSubmatch(m)
		steps = append(steps, sub[1])
		return fmt.Sprintf("step %s {\n    %s\n    results = [success, fail]\n  }", sub[1], sub[2])
	})
	var wiring strings.Builder
	for i, st := range steps {
		next := "done"
		if i+1 < len(steps) {
			next = steps[i+1]
		}
		fmt.Fprintf(&wiring, "  %s:success -> %s\n  %s:fail -> abort\n", st, next, st)
	}
	if i := strings.LastIndex(src, "}"); i >= 0 && wiring.Len() > 0 {
		src = src[:i] + wiring.String() + src[i:]
	}
	return svc.writeWorkflow(workflow, src)
}

// svcDockerProject writes the generated workflow with service (when set).
func svcDockerProject(workflow, service string) error {
	if err := svc.withDocker(); err != nil {
		return err
	}
	svc.wfName, svc.wfService, svc.wfSteps = workflow, service, []string{"build", "test"}
	return svc.writeWorkflow(workflow, svcWorkflowSrc(workflow, service, svc.wfTimeout, svc.wfSteps...))
}

// svcDockerCalls returns the fake docker's calls with sub as first argument.
func svcDockerCalls(sub string) ([][]string, error) {
	calls, err := svc.fake.Calls()
	if err != nil {
		return nil, err
	}
	var out [][]string
	for _, c := range calls {
		if len(c) > 0 && c[0] == sub {
			out = append(out, c)
		}
	}
	return out, nil
}

// svcFlagValues returns the values of every occurrence of flag in args.
func svcFlagValues(args []string, flag string) []string {
	var out []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			out = append(out, args[i+1])
		}
	}
	return out
}

func svcHas(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// svcStartedOnNetwork checks the docker commands the run issued: the services
// are gone once the attempt ends, so the end state cannot show them.
func svcStartedOnNetwork(service, network, alias, label string) error {
	network, label = svcExpand(network), svcExpand(label)
	nets, err := svcDockerCalls("network")
	if err != nil {
		return err
	}
	created := false
	for _, c := range nets {
		if len(c) > 1 && c[1] == "create" && c[len(c)-1] == network {
			created = true
			if !svcHas(svcFlagValues(c, "--label"), label) {
				return fmt.Errorf("network %q created without label %q: %v", network, label, c)
			}
		}
	}
	if !created {
		return fmt.Errorf("network %q was never created (run error: %v)\n%s", network, svc.runErr, svc.runLog())
	}
	runs, err := svcDockerCalls("run")
	if err != nil {
		return err
	}
	for _, c := range runs {
		if !svcHas(svcFlagValues(c, "--name"), svcContainer(service)) {
			continue
		}
		if !svcHas(svcFlagValues(c, "--network"), network) {
			return fmt.Errorf("service %q not started on network %q: %v", service, network, c)
		}
		if !svcHas(svcFlagValues(c, "--network-alias"), alias) {
			return fmt.Errorf("service %q has no network alias %q: %v", service, alias, c)
		}
		if !svcHas(svcFlagValues(c, "--label"), label) {
			return fmt.Errorf("service %q has no label %q: %v", service, label, c)
		}
		if !svcHas(svcFlagValues(c, "-e"), "POSTGRES_PASSWORD=dev") {
			return fmt.Errorf("service %q has no POSTGRES_PASSWORD=dev env: %v", service, c)
		}
		return nil
	}
	return fmt.Errorf("service %q was never started with docker run (run error: %v)\n%s", service, svc.runErr, svc.runLog())
}

func svcReadyBeforeAgent(service string) error {
	if svc.rt == nil || svc.rt.n == 0 {
		return fmt.Errorf("no agent container started")
	}
	if len(svcServiceLines(svc.rt.logAtStart, service)) == 0 {
		return fmt.Errorf("run log had no ready line for service %q when the agent started:\n%s", service, svc.rt.logAtStart)
	}
	for _, c := range svc.rt.servicesAtStart {
		if c.Name == svcContainer(service) && c.Running {
			return nil
		}
	}
	return fmt.Errorf("service %q was not running when the agent container started (%+v)", service, svc.rt.servicesAtStart)
}

func svcAgentJoinsNetwork(network string) error {
	network = svcExpand(network)
	if svc.rt == nil || svc.rt.n == 0 {
		return fmt.Errorf("no agent container started")
	}
	for i, id := range svc.rt.ids {
		if got := svc.rt.cfgs[i].Network; got != network {
			return fmt.Errorf("agent container %s was started with network %q, want %q", id, got, network)
		}
	}
	return nil
}

func svcIsolated(service string) error {
	calls, err := svc.fake.Calls()
	if err != nil {
		return err
	}
	ran := false
	for _, c := range calls {
		if c[0] != "run" {
			continue
		}
		ran = true
		for _, a := range c[1:] {
			switch {
			case a == "-p", a == "-P", a == "--publish", a == "--publish-all", a == "-v", a == "--volume", a == "--mount", a == "--volumes-from":
				return fmt.Errorf("docker run for service %q has %s: %v", service, a, c)
			case strings.HasPrefix(a, "CLOCHE_"), strings.Contains(a, "/.claude"), strings.Contains(a, "/workspace"):
				return fmt.Errorf("docker run for service %q passes project, auth or KV state %q: %v", service, a, c)
			}
		}
	}
	if !ran {
		return fmt.Errorf("docker run was never called")
	}
	return nil
}

func svcStepSucceeds(step string) error {
	if svc.runErr != nil {
		return fmt.Errorf("run failed: %w", svc.runErr)
	}
	svc.rt.mu.Lock()
	defer svc.rt.mu.Unlock()
	if _, ran := svc.rt.logAtRun[step]; !ran {
		return fmt.Errorf("step %q never ran", step)
	}
	return nil
}

func svcDockerWorkflowWithService(workflow, service string) error {
	return svcDockerProject(workflow, service)
}

func svcRunWorkflowSucceeds(workflow string) error {
	if err := svcRunWorkflow(workflow); err != nil {
		return err
	}
	if svc.runErr != nil {
		return fmt.Errorf("run failed: %w", svc.runErr)
	}
	return nil
}

func svcNoServiceContainers() error {
	if left := svcServiceContainers(); len(left) > 0 {
		return fmt.Errorf("service containers remain: %+v", left)
	}
	return nil
}

func svcNetworkGone(network string) error {
	if network = svcExpand(network); svc.fake.HasNetwork(network) {
		return fmt.Errorf("network %q still exists", network)
	}
	return nil
}

func svcStepFails(step, workflow string) error {
	svc.failStep = step
	return nil
}

func svcRunFails() error {
	if svc.runErr == nil {
		return fmt.Errorf("expected the run to fail, it succeeded")
	}
	return nil
}

func svcNetworkStillExists(network string) error {
	network = svcExpand(network)
	if !svc.fake.HasNetwork(network) {
		return fmt.Errorf("network %q is gone while the agent container is kept", network)
	}
	for _, id := range svc.rt.ids {
		c, ok := svc.fake.Container(id)
		if !ok || c.Running {
			return fmt.Errorf("agent container %s should be kept and stopped (exists %v, %+v)", id, ok, c)
		}
	}
	return nil
}

func svcRemoveLastAgentContainer() error {
	for _, id := range svc.rt.ids {
		if err := (&docker.Runtime{}).Remove(context.Background(), id); err != nil {
			return err
		}
	}
	return nil
}

func svcDockerNeverReady(workflow, service string) error {
	if err := svcDockerProject(workflow, service); err != nil {
		return err
	}
	if err := svc.fake.SetExecExit(svcContainer(service), 1); err != nil {
		return err
	}
	return svc.fake.SetLogs(svcContainer(service), svcManyLines())
}

// svcManyLines is 60 numbered log lines, so a 50-line tail is visible.
func svcManyLines() string {
	var b strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&b, "postgres log line %d\n", i)
	}
	return b.String()
}

func svcHasReadyTimeout(service, timeout string) error {
	svc.wfTimeout = timeout
	return svc.writeWorkflow(svc.wfName, svcWorkflowSrc(svc.wfName, service, timeout, svc.wfSteps...))
}

func svcFirstStepFailsWithinTimeout(service string) error {
	if svc.runErr == nil {
		return fmt.Errorf("expected the first step to fail, the run succeeded")
	}
	if svc.rt.n != 0 || len(svc.rt.logAtRun) != 0 {
		return fmt.Errorf("a container started or a step ran before the service was ready")
	}
	timeout, err := time.ParseDuration(svc.wfTimeout)
	if err != nil {
		return err
	}
	// The 1s poll interval leaves room above ready_timeout.
	if svc.elapsed < timeout || svc.elapsed > timeout+2*time.Second {
		return fmt.Errorf("step failed after %s, want about %s", svc.elapsed, timeout)
	}
	if !strings.Contains(svc.runLog(), "service "+service+": not ready within") {
		return fmt.Errorf("run log does not say service %q was not ready:\n%s", service, svc.runLog())
	}
	return nil
}

func svcRunLogHasLogTail(service string) error {
	log := svc.runLog()
	prefix := "service " + service + " | postgres log line "
	n := strings.Count(log, prefix)
	if n != 50 {
		return fmt.Errorf("run log has %d log-tail lines for service %q, want 50:\n%s", n, service, log)
	}
	if !strings.Contains(log, prefix+"60") || !strings.Contains(log, prefix+"11\n") || strings.Contains(log, prefix+"10\n") {
		return fmt.Errorf("run log tail is not lines 11-60:\n%s", log)
	}
	return nil
}

func svcDockerExitsOnStart(workflow, service string) error {
	if err := svcDockerProject(workflow, service); err != nil {
		return err
	}
	if err := svc.fake.ExitOnStart(svcContainer(service)); err != nil {
		return err
	}
	return svc.fake.SetLogs(svcContainer(service), svcManyLines())
}

func svcFirstStepFailsNaming(service string) error {
	if svc.runErr == nil {
		return fmt.Errorf("expected the first step to fail, the run succeeded")
	}
	if !strings.Contains(svc.runLog(), "service "+service+": exited") {
		return fmt.Errorf("run log does not say service %q failed:\n%s", service, svc.runLog())
	}
	if svc.rt.n != 0 {
		return fmt.Errorf("an agent container started although service %q failed", service)
	}
	return nil
}

func svcRunWorkflowKeep(workflow string) error {
	if err := svcRun(workflow, true); err != nil {
		return err
	}
	if svc.runErr != nil {
		return fmt.Errorf("run failed: %w", svc.runErr)
	}
	return nil
}

func svcStillRunning(service string) error {
	c, ok := svc.fake.Container(svcContainer(service))
	if !ok || !c.Running {
		return fmt.Errorf("service %q is not running after the attempt (exists %v)", service, ok)
	}
	return nil
}

func svcCarriesLabels(service, label1, label2 string) error {
	c, ok := svc.fake.Container(svcContainer(service))
	if !ok {
		return fmt.Errorf("service %q is gone", service)
	}
	for _, l := range []string{label1, label2} {
		k, v, _ := strings.Cut(svcExpand(l), "=")
		if c.Labels[k] != v {
			return fmt.Errorf("service %q has labels %v, want %s=%s", service, c.Labels, k, v)
		}
	}
	return nil
}
