package features_test

// Step definitions for features/step_level_images.feature (wrapped_cloche-xoc,
// Multi-image 2/5: step-level images with workspace sync).
//
// L1 steps parse real .cloche files (image blocks, workflow- and step-level
// container { image }) and run them through the real DaemonExecutor, engine
// and ContainerPool; the resume scenario goes through the daemon's resume
// RPC. Only the container runtime is faked (simgRuntime): each "container" is
// an in-process agent that answers every step with success and records which
// container ran it. The workspace sync is fakeWorkspaceSyncer, which records
// its calls in the same event log, so a scenario can see which step each
// sync preceded. L2 steps (real file contents, extraction, cleanup) are
// still pending.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"google.golang.org/grpc/metadata"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/images"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initStepLevelImagesScenarios) }

// simgProjectImage is the project's default image tag; declared images are
// tagged images.Tag(simgProjectImage, name).
const simgProjectImage = "simg-proj:latest"

// simgEvent is one entry of the ordered log the runtime and syncer share:
// a step dispatched to a container, or a workspace sync between two.
type simgEvent struct {
	step      string // step name; "" for a sync
	container string // container that ran the step
	resume    bool   // ExecuteStep asked to continue the previous session
	from, to  string // sync: owner -> target container
}

// simgRuntime is a fake container runtime. Start records the image and
// connects an agent that answers every step with "success".
type simgRuntime struct {
	pool *docker.ContainerPool

	mu     sync.Mutex
	n      int
	images map[string]string // container id -> image tag it started from
	order  []string          // container ids in start order
	stops  map[string]chan struct{}
	events []simgEvent
}

func newSimgRuntime() *simgRuntime {
	r := &simgRuntime{images: map[string]string{}, stops: map[string]chan struct{}{}}
	r.pool = docker.NewContainerPool(r)
	return r
}

func (r *simgRuntime) Start(_ context.Context, cfg ports.ContainerConfig) (string, error) {
	r.mu.Lock()
	r.n++
	id := fmt.Sprintf("simg-container-%d", r.n)
	r.images[id] = cfg.Image
	r.order = append(r.order, id)
	r.stops[id] = make(chan struct{})
	r.mu.Unlock()
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		r.mu.Lock()
		r.events = append(r.events, simgEvent{step: es.StepName, container: id, resume: es.Resume})
		r.mu.Unlock()
		go r.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: "success"})
		return nil
	})
	return id, nil
}

func (r *simgRuntime) Stop(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.stops[id]; ok {
		close(ch)
		delete(r.stops, id)
	}
	return nil
}

func (r *simgRuntime) Wait(ctx context.Context, id string) (int, error) {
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

func (r *simgRuntime) AttachOutput(context.Context, string) (io.ReadCloser, error) { return nil, nil }
func (r *simgRuntime) CopyFrom(context.Context, string, string, string) error      { return nil }
func (r *simgRuntime) Logs(context.Context, string) (string, error)                { return "", nil }
func (r *simgRuntime) Remove(context.Context, string) error                        { return nil }
func (r *simgRuntime) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{}, nil
}
func (r *simgRuntime) Attach(context.Context, string) (io.ReadWriteCloser, error) { return nil, nil }

// fakeWorkspaceSyncer records each sync in the runtime's event log instead of
// copying anything (the real copy is L2's).
type fakeWorkspaceSyncer struct{ rt *simgRuntime }

func (f fakeWorkspaceSyncer) Sync(_ context.Context, owner, target string) error {
	f.rt.mu.Lock()
	defer f.rt.mu.Unlock()
	f.rt.events = append(f.rt.events, simgEvent{from: owner, to: target})
	return nil
}

type simgWorld struct {
	root   string
	rt     *simgRuntime
	wfs    []string // workflow names to run, in order
	resume bool     // run the executor in resume mode (continue sessions)

	store      *sqlite.Store
	startsSeen int // containers started before the action under test
}

var simg *simgWorld

func (w *simgWorld) writeCloche(name, src string) error {
	return os.WriteFile(filepath.Join(w.root, ".cloche", name), []byte(src), 0o644)
}

// imageOf maps a scenario image name ("web") to the tag its container uses.
func simgTag(name string) string { return images.Tag(simgProjectImage, name) }

// simgStep is one step of a generated workflow.
type simgStep struct {
	name, image string // image "" = no step-level container { image }
	prompt      bool
}

// simgWorkflowSrc renders a container workflow whose steps run in order.
func simgWorkflowSrc(name, containerID, image string, steps []simgStep) string {
	var b strings.Builder
	fmt.Fprintf(&b, "workflow %s {\n  container {\n", name)
	if containerID != "" {
		fmt.Fprintf(&b, "    id = %q\n", containerID)
	}
	fmt.Fprintf(&b, "    image = %q\n  }\n", image)
	for _, s := range steps {
		fmt.Fprintf(&b, "  step %s {\n", s.name)
		if s.prompt {
			fmt.Fprintf(&b, "    prompt = %q\n", "do "+s.name)
		} else {
			b.WriteString("    run = \"true\"\n")
		}
		if s.image != "" {
			fmt.Fprintf(&b, "    container {\n      image = %q\n    }\n", s.image)
		}
		b.WriteString("    results = [success]\n  }\n")
	}
	for i, s := range steps {
		next := "done"
		if i+1 < len(steps) {
			next = steps[i+1].name
		}
		fmt.Fprintf(&b, "  %s:success -> %s\n", s.name, next)
	}
	b.WriteString("}\n")
	return b.String()
}

var simgStepOnImage = regexp.MustCompile(`"([^"]+)" on "([^"]+)"`)
var simgQuoted = regexp.MustCompile(`"([^"]+)"`)

func simgList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ── Setup ───────────────────────────────────────────────────────────────

func simgProjectDeclaringImages(a, b string) error {
	root, err := os.MkdirTemp("", "simg-*")
	if err != nil {
		return err
	}
	simg = &simgWorld{root: root, rt: newSimgRuntime()}
	if err := os.MkdirAll(filepath.Join(root, ".cloche"), 0o755); err != nil {
		return err
	}
	return simg.writeCloche("project.cloche", fmt.Sprintf(
		"image %s {\n  dockerfile = \".cloche/%s.Dockerfile\"\n}\n\nimage %s {\n  dockerfile = \".cloche/%s.Dockerfile\"\n}\n", a, a, b, b))
}

func simgWorkflowOnImageWithSteps(image, steps string) error {
	var parsed []simgStep
	if strings.Contains(steps, "no step-level image") {
		for _, m := range simgQuoted.FindAllStringSubmatch(steps, -1) {
			parsed = append(parsed, simgStep{name: m[1]})
		}
	} else {
		for _, m := range simgStepOnImage.FindAllStringSubmatch(steps, -1) {
			parsed = append(parsed, simgStep{name: m[1], image: m[2]})
		}
	}
	if len(parsed) == 0 {
		return fmt.Errorf("no steps parsed from %q", steps)
	}
	simg.wfs = []string{"develop"}
	return simg.writeCloche("develop.cloche", simgWorkflowSrc("develop", "", image, parsed))
}

func simgTwoWorkflowsSharingContainer(id, image string) error {
	simg.wfs = []string{"first", "second"}
	if err := simg.writeCloche("first.cloche", simgWorkflowSrc("first", id, image, []simgStep{{name: "one"}})); err != nil {
		return err
	}
	return simg.writeCloche("second.cloche", simgWorkflowSrc("second", id, image, []simgStep{{name: "two"}}))
}

// simgPromptStepsWorkflow runs in resume mode: the executor's resume flag is
// how an agent session carries over to the next prompt step (the in-container
// adapter continues its conversation), so it is what an image switch must
// turn off.
func simgPromptStepsWorkflow(first, firstImage, second, secondImage string) error {
	simg.wfs = []string{"develop"}
	simg.resume = true
	return simg.writeCloche("develop.cloche", simgWorkflowSrc("develop", "", firstImage, []simgStep{
		{name: first, image: firstImage, prompt: true},
		{name: second, image: secondImage, prompt: true},
	}))
}

// ── Actions ─────────────────────────────────────────────────────────────

// runAll runs every scenario workflow, in order, in one attempt.
func (w *simgWorld) runAll() error {
	allWFs, err := host.FindAllWorkflows(w.root)
	if err != nil {
		return err
	}
	exec := adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool:            w.rt.pool,
		ProjectDir:      w.root,
		AttemptID:       "simg1",
		Image:           simgProjectImage,
		AllWFs:          allWFs,
		ResumeMode:      w.resume,
		WorkspaceSyncer: fakeWorkspaceSyncer{rt: w.rt},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, name := range w.wfs {
		wf, ok := allWFs[name]
		if !ok {
			return fmt.Errorf("workflow %q not found", name)
		}
		run, err := engine.New(exec).Run(ctx, wf)
		if err != nil {
			return fmt.Errorf("running %s: %w", name, err)
		}
		if run.State != domain.RunStateSucceeded {
			return fmt.Errorf("workflow %s ended %s", name, run.State)
		}
	}
	exec.Close(true)
	return nil
}

func simgRunsWorkflowToCompletion() error { return simg.runAll() }
func simgRunsBothWorkflows() error        { return simg.runAll() }

// ── Checks ──────────────────────────────────────────────────────────────

func (w *simgWorld) snapshot() ([]simgEvent, map[string]string, []string) {
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	imgs := make(map[string]string, len(w.rt.images))
	for k, v := range w.rt.images {
		imgs[k] = v
	}
	return append([]simgEvent(nil), w.rt.events...), imgs, append([]string(nil), w.rt.order...)
}

// stepEvent returns the dispatch of step, or false.
func (w *simgWorld) stepEvent(step string) (simgEvent, bool) {
	events, _, _ := w.snapshot()
	for _, e := range events {
		if e.step == step {
			return e, true
		}
	}
	return simgEvent{}, false
}

func simgAttemptStartedContainers(n int) error {
	_, _, order := simg.snapshot()
	if len(order) != n {
		return fmt.Errorf("started %d containers %v, want %d", len(order), order, n)
	}
	return nil
}

func simgStepsRanInContainer(steps, image string) error {
	_, imgs, _ := simg.snapshot()
	want := simgTag(image)
	container := ""
	for _, s := range simgList(steps) {
		e, ok := simg.stepEvent(s)
		if !ok {
			return fmt.Errorf("step %q never ran", s)
		}
		if imgs[e.container] != want {
			return fmt.Errorf("step %q ran in %s (image %s), want image %s", s, e.container, imgs[e.container], want)
		}
		if container != "" && e.container != container {
			return fmt.Errorf("steps %s ran in different %s containers (%s, %s)", steps, image, container, e.container)
		}
		container = e.container
	}
	return nil
}

func simgNoSyncHappened() error {
	events, _, _ := simg.snapshot()
	for _, e := range events {
		if e.step == "" {
			return fmt.Errorf("unexpected workspace sync %s -> %s", e.from, e.to)
		}
	}
	return nil
}

// syncedBefore returns, for each sync, the sync and the step dispatched next.
func (w *simgWorld) syncedBefore() map[string]simgEvent {
	events, _, _ := w.snapshot()
	out := map[string]simgEvent{}
	for i, e := range events {
		if e.step != "" {
			continue
		}
		for _, next := range events[i+1:] {
			if next.step != "" {
				out[next.step] = e
				break
			}
		}
	}
	return out
}

func simgSyncsBeforeSteps(steps string) error {
	got := simg.syncedBefore()
	want := simgList(steps)
	if len(got) != len(want) {
		return fmt.Errorf("syncs happened before %d steps %v, want %v", len(got), got, want)
	}
	for _, s := range want {
		if _, ok := got[s]; !ok {
			return fmt.Errorf("no sync before step %q (syncs: %v)", s, got)
		}
	}
	return nil
}

func simgSyncDirection(step, from, to string) error {
	sync, ok := simg.syncedBefore()[step]
	if !ok {
		return fmt.Errorf("no sync before step %q", step)
	}
	_, imgs, _ := simg.snapshot()
	if imgs[sync.from] != simgTag(from) || imgs[sync.to] != simgTag(to) {
		return fmt.Errorf("sync before %q went %s (%s) -> %s (%s), want %s -> %s",
			step, sync.from, imgs[sync.from], sync.to, imgs[sync.to], from, to)
	}
	e, _ := simg.stepEvent(step)
	if e.container != sync.to {
		return fmt.Errorf("sync before %q targeted %s but the step ran in %s", step, sync.to, e.container)
	}
	return nil
}

func simgFreshSession(step, previous string) error {
	prev, ok := simg.stepEvent(previous)
	if !ok {
		return fmt.Errorf("step %q never ran", previous)
	}
	cur, ok := simg.stepEvent(step)
	if !ok {
		return fmt.Errorf("step %q never ran", step)
	}
	if !prev.resume {
		return fmt.Errorf("step %q was not sent resume=true; the scenario needs a session to carry over", previous)
	}
	if cur.container == prev.container {
		return fmt.Errorf("steps %q and %q ran in the same container %s", previous, step, cur.container)
	}
	if cur.resume {
		return fmt.Errorf("step %q in new container %s was sent resume=true (continued %q's session)", step, cur.container, previous)
	}
	return nil
}

// ── Resume (daemon resume RPC → resume pre-start in server.go) ──────────

// simgParkedRun records a budget-parked container run: step "a" (on "web")
// succeeded and the run parked before step (on image), which a resume
// re-runs from a pre-started container.
func simgParkedRun(step, image string) error {
	if err := simg.writeCloche("develop.cloche", simgWorkflowSrc("develop", "", "web", []simgStep{
		{name: "a", image: "web"},
		{name: step, image: image},
	})); err != nil {
		return err
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	simg.store = store
	ctx := context.Background()
	const taskID, attemptID = "simg-task", "simg0"
	if err := store.SaveTask(ctx, &domain.Task{ID: taskID, Title: "simg", ProjectDir: simg.root, CreatedAt: time.Now()}); err != nil {
		return err
	}
	if err := store.SaveAttempt(ctx, &domain.Attempt{ID: attemptID, TaskID: taskID, StartedAt: time.Now(), Result: domain.AttemptResultRunning}); err != nil {
		return err
	}
	run := domain.NewRun(domain.GenerateRunID("develop", attemptID), "develop")
	run.TaskID, run.AttemptID, run.ProjectDir = taskID, attemptID, simg.root
	run.State = domain.RunStateParked
	run.ParkedTitle = "budget" // budget-parked: resumable without a help thread
	if err := store.CreateRun(ctx, run); err != nil {
		return err
	}
	if err := store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "a", Result: "success", CompletedAt: time.Now()}); err != nil {
		return err
	}
	return store.SetContextKey(ctx, taskID, attemptID, run.ID, "_budget.park_step", step)
}

func simgResumesRun() error {
	ctx := context.Background()
	srv := adaptgrpc.NewClocheServerWithCaptures(simg.store, simg.store, simg.rt, simgProjectImage)
	srv.SetTaskStore(simg.store)
	srv.SetContainerPool(simg.rt.pool)
	runs, err := simg.store.ListRunsByProject(ctx, simg.root, time.Time{})
	if err != nil || len(runs) != 1 {
		return fmt.Errorf("finding parked run: %v (%d runs)", err, len(runs))
	}
	_, _, order := simg.snapshot()
	simg.startsSeen = len(order)
	md := metadata.Pairs("x-cloche-resume-run-id", runs[0].ID)
	resp, err := srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	if err != nil {
		return fmt.Errorf("resume: %w", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		run, err := simg.store.GetRun(ctx, resp.RunId)
		if err == nil && run.State != domain.RunStateRunning && run.State != domain.RunStatePending {
			if run.State != domain.RunStateSucceeded {
				return fmt.Errorf("resumed run ended %s: %s", run.State, run.ErrorMessage)
			}
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("resumed run %s did not finish", resp.RunId)
}

func simgRanInPreStarted(step, image string) error {
	_, imgs, order := simg.snapshot()
	if len(order) <= simg.startsSeen {
		return fmt.Errorf("the resume started no container")
	}
	preStarted := order[simg.startsSeen]
	if imgs[preStarted] != simgTag(image) {
		return fmt.Errorf("pre-started container %s has image %s, want %s", preStarted, imgs[preStarted], simgTag(image))
	}
	e, ok := simg.stepEvent(step)
	if !ok {
		return fmt.Errorf("step %q never ran", step)
	}
	if e.container != preStarted {
		return fmt.Errorf("step %q ran in %s, not the pre-started %s", step, e.container, preStarted)
	}
	return nil
}

func simgNoExtraContainer(image string) error {
	_, imgs, order := simg.snapshot()
	n := 0
	for _, id := range order[simg.startsSeen:] {
		if imgs[id] == simgTag(image) {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("the resume started %d %s containers, want 1 (the pre-started one)", n, image)
	}
	return nil
}

func initStepLevelImagesScenarios(ctx *godog.ScenarioContext) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if simg != nil {
			if simg.store != nil {
				simg.store.Close()
			}
			os.RemoveAll(simg.root)
			simg = nil
		}
		return c, nil
	})

	// ── Shared setup / actions (L1) ──────────────────────────────────────
	ctx.Step(`^a simg project declaring images "([^"]*)" and "([^"]*)"$`, simgProjectDeclaringImages)
	ctx.Step(`^a simg workflow on image "([^"]*)" with steps (.+)$`, simgWorkflowOnImageWithSteps)
	ctx.Step(`^the simg user runs the workflow to completion$`, simgRunsWorkflowToCompletion)

	// ── L1: per-image containers, sync hook, sessions, resume ───────────
	ctx.Step(`^the simg attempt started exactly (\d+) containers?$`, simgAttemptStartedContainers)
	ctx.Step(`^simg steps "([^"]*)" ran in the "([^"]*)" container$`, simgStepsRanInContainer)
	ctx.Step(`^no simg workspace sync happened$`, simgNoSyncHappened)
	ctx.Step(`^two simg workflows with container id "([^"]*)" on image "([^"]*)"$`, simgTwoWorkflowsSharingContainer)
	ctx.Step(`^the simg user runs both workflows in one attempt$`, simgRunsBothWorkflows)
	ctx.Step(`^simg workspace syncs happened exactly before steps "([^"]*)"$`, simgSyncsBeforeSteps)
	ctx.Step(`^the simg sync before step "([^"]*)" went from the "([^"]*)" container to the "([^"]*)" container$`, simgSyncDirection)
	ctx.Step(`^a simg workflow with prompt step "([^"]*)" on "([^"]*)" followed by prompt step "([^"]*)" on "([^"]*)"$`, simgPromptStepsWorkflow)
	ctx.Step(`^simg prompt step "([^"]*)" did not continue the agent session of step "([^"]*)"$`, simgFreshSession)
	ctx.Step(`^a simg run that parked at step "([^"]*)" on image "([^"]*)"$`, simgParkedRun)
	ctx.Step(`^the simg user resumes the run$`, simgResumesRun)
	ctx.Step(`^simg step "([^"]*)" ran in the pre-started "([^"]*)" container$`, simgRanInPreStarted)
	ctx.Step(`^no extra simg container was started for image "([^"]*)"$`, simgNoExtraContainer)

	// ── L2: real sync, owner-based extraction, failure, cleanup ─────────
	ctx.Step(`^a simg workflow where step "([^"]*)" on "([^"]*)" creates "([^"]*)" and deletes "([^"]*)"$`, simgWorkflowCreatesAndDeletes)
	ctx.Step(`^simg step "([^"]*)" on "([^"]*)" lists the workspace$`, simgStepListsWorkspace)
	ctx.Step(`^simg step "([^"]*)" on "([^"]*)" reads "([^"]*)" written by step "([^"]*)"$`, simgStepReadsFile)
	ctx.Step(`^simg step "([^"]*)" saw "([^"]*)" and did not see "([^"]*)"$`, simgStepSawNotSaw)
	ctx.Step(`^simg step "([^"]*)" saw "([^"]*)"$`, simgStepSaw)
	ctx.Step(`^a simg workflow whose last step "([^"]*)" runs on "([^"]*)" and writes "([^"]*)"$`, simgLastStepWrites)
	ctx.Step(`^the simg extracted branch contains "([^"]*)"$`, simgBranchContains)
	ctx.Step(`^the simg extracted branch matches the "([^"]*)" container's workspace$`, simgBranchMatchesOwner)
	ctx.Step(`^a simg workflow with step "([^"]*)" on "([^"]*)" followed by step "([^"]*)" on "([^"]*)"$`, simgTwoStepWorkflow)
	ctx.Step(`^the simg runtime fails "([^"]*)" during the sync before step "([^"]*)"$`, simgRuntimeFails)
	ctx.Step(`^the simg user runs the workflow$`, simgRunsWorkflow)
	ctx.Step(`^simg step "([^"]*)" fails with an error mentioning the workspace sync$`, simgStepFailsSync)
	ctx.Step(`^the simg "([^"]*)" container's workspace is unchanged$`, simgOwnerWorkspaceUnchanged)
	ctx.Step(`^the simg "([^"]*)" container is still the workspace owner$`, simgStillOwner)
	ctx.Step(`^no simg container for the attempt remains$`, simgNoContainerRemains)
}

// ── L2 stubs ────────────────────────────────────────────────────────────

func simgWorkflowCreatesAndDeletes(step, image, created, deleted string) error {
	return godog.ErrPending // pending: L2
}

func simgStepListsWorkspace(step, image string) error {
	return godog.ErrPending // pending: L2
}

func simgStepReadsFile(step, image, file, writer string) error {
	return godog.ErrPending // pending: L2
}

func simgStepSawNotSaw(step, seen, unseen string) error {
	return godog.ErrPending // pending: L2
}

func simgStepSaw(step, seen string) error {
	return godog.ErrPending // pending: L2
}

func simgLastStepWrites(step, image, file string) error {
	return godog.ErrPending // pending: L2
}

func simgBranchContains(file string) error {
	return godog.ErrPending // pending: L2
}

func simgBranchMatchesOwner(image string) error {
	return godog.ErrPending // pending: L2
}

func simgTwoStepWorkflow(first, firstImage, second, secondImage string) error {
	return godog.ErrPending // pending: L2
}

func simgRuntimeFails(operation, step string) error {
	return godog.ErrPending // pending: L2
}

func simgRunsWorkflow() error {
	return godog.ErrPending // pending: L2
}

func simgStepFailsSync(step string) error {
	return godog.ErrPending // pending: L2
}

func simgOwnerWorkspaceUnchanged(image string) error {
	return godog.ErrPending // pending: L2
}

func simgStillOwner(image string) error {
	return godog.ErrPending // pending: L2
}

func simgNoContainerRemains() error {
	return godog.ErrPending // pending: L2
}
