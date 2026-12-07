package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for features/kv_templated_images.feature
// (bead wrapped_cloche-9v3, "Multi-image 3/5: KV-templated image names").
//
// Layer split:
//   L1 (wrapped_cloche-9v3.1): cloche validate accepts templated images; the
//      production KV lookup is a fail-closed stub, so unset-key scenarios pass.
//   L2 (wrapped_cloche-9v3.2): the run's real KV (hostKVReader) feeds the
//      resolver; resolved values follow the declared/raw image rules, and the
//      resolved name is used in pool keys (including the resume pre-start).
//
// Validate steps run the real `cloche validate` binary. Run steps go through
// the real DaemonExecutor, engine, ContainerPool and the run's real KV store
// (SQLite, read through host.NewKVReader), with only Docker faked:
// kvimgRuntime wraps simgRuntime (step_level_images_test.go, which records
// every container start and step dispatch) and records every image it is
// asked to build or pull. The host-workflow scenario runs the real `cloche
// set` binary against a real daemon gRPC server; the resume scenario goes
// through the daemon's resume RPC.

func init() { registerScenarios(initKVTemplatedImagesScenarios) }

func initKVTemplatedImagesScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		kvimg = &kvimgWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if kvimg != nil {
			kvimg.close()
		}
		return c, nil
	})

	// ── Project and run setup ────────────────────────────────────────────
	ctx.Step(`^a templated-image project with Docker available and image "([^"]*)" declared$`, kvimgProjectWithImage)
	ctx.Step(`^a templated-image project with Docker available and images "([^"]*)" and "([^"]*)" declared$`, kvimgProjectWithImages)
	ctx.Step(`^a templated-image project with Docker available and only a \.cloche/Dockerfile$`, kvimgDefaultOnlyProject)
	ctx.Step(`^a host workflow whose step runs "([^"]*)"$`, kvimgHostWorkflowRuns)
	ctx.Step(`^a templated-image workflow "([^"]*)" with container image "([^"]*)"$`, kvimgWorkflowWithImage)
	ctx.Step(`^a templated-image workflow "([^"]*)" with container image "([^"]*)" that stopped partway$`, kvimgWorkflowStoppedPartway)
	ctx.Step(`^a templated-image workflow "([^"]*)" whose step "([^"]*)" has container image "([^"]*)"$`, kvimgWorkflowStepImage)
	ctx.Step(`^the run's KV key "([^"]*)" is set to "([^"]*)"$`, kvimgKeySet)
	ctx.Step(`^the run's KV key "([^"]*)" is not set$`, kvimgKeyUnset)

	// ── Actions ──────────────────────────────────────────────────────────
	ctx.Step(`^the templated-image user runs the host workflow and then "([^"]*)" in the same run$`, kvimgRunHostThenWorkflow)
	ctx.Step(`^the templated-image user runs workflow "([^"]*)"$`, kvimgRunWorkflow)
	ctx.Step(`^the templated-image user runs "([^"]*)" in a run whose KV key "([^"]*)" is "([^"]*)"$`, kvimgRunWithKV)
	ctx.Step(`^the templated-image user resumes the run$`, kvimgResume)

	// ── Run outcomes ─────────────────────────────────────────────────────
	ctx.Step(`^workflow "([^"]*)" runs in the image built for "([^"]*)"$`, kvimgWorkflowRunsInBuilt)
	ctx.Step(`^no templated-image step failed$`, kvimgNoStepFailed)
	ctx.Step(`^"([^"]*)" is pulled for the templated image$`, kvimgPulled)
	ctx.Step(`^workflow "([^"]*)" runs in templated image "([^"]*)"$`, kvimgWorkflowRunsInRef)
	ctx.Step(`^step "([^"]*)" runs in the image built for "([^"]*)"$`, kvimgStepRunsInBuilt)
	ctx.Step(`^the other steps of "([^"]*)" run in the workflow's default image$`, kvimgOtherStepsDefault)
	ctx.Step(`^the first templated-image run used the image built for "([^"]*)"$`, kvimgFirstRunUsed)
	ctx.Step(`^the second templated-image run used the image built for "([^"]*)"$`, kvimgSecondRunUsed)
	ctx.Step(`^the resumed steps run in the pre-started "([^"]*)" container$`, kvimgResumedInPrestarted)
	ctx.Step(`^no second container is created for "([^"]*)"$`, kvimgNoSecondContainer)

	// ── Validate ─────────────────────────────────────────────────────────
	ctx.Step(`^a templated-image project whose workflow "([^"]*)" has container image "([^"]*)"$`, kvimgValidateWorkflowImage)
	ctx.Step(`^a templated-image project whose workflow "([^"]*)" step "([^"]*)" has container image "([^"]*)"$`, kvimgValidateStepImage)
	ctx.Step(`^the templated-image user runs "cloche validate"$`, kvimgRunValidate)
	ctx.Step(`^the templated-image validation succeeds$`, kvimgValidationSucceeds)
	ctx.Step(`^the templated-image validate output has no image-name warning$`, kvimgNoImageWarning)

	// ── Unset-key failures ───────────────────────────────────────────────
	ctx.Step(`^the templated-image step fails with message:$`, kvimgStepFailsWith)
	ctx.Step(`^step "([^"]*)" fails with message:$`, kvimgNamedStepFailsWith)
	ctx.Step(`^no container was created for the templated-image run$`, kvimgNoContainerForRun)
	ctx.Step(`^no container was created for step "([^"]*)"$`, kvimgNoContainerForStep)
}

// kvimgTaskID is the task every scenario run belongs to; KV is scoped by
// it, the attempt and the host run.
const kvimgTaskID = "kvimg-task"

// kvimgWorld is one scenario's project, KV store and the outcome of its
// last run or validate.
type kvimgWorld struct {
	root  string
	rt    *kvimgRuntime
	store *sqlite.Store
	wf    string // workflow to run

	hostCmd      string   // the host workflow step's command
	templated    []string // steps with a step-level templated image
	runs         int      // runs started, numbering attempts
	attemptID    string   // attempt of the last run
	hostRunID    string   // host run of the last run (where KV is read)
	runImages    []string // image of the container each run's first step ran in
	startsBefore int      // containers started before the resume

	runErr         error
	stdout, stderr string
	exitCode       int
}

var kvimg *kvimgWorld

// kvimgRuntime is simgRuntime plus an image ensurer that records the spec
// of every image the pool or daemon asks it to build or pull.
type kvimgRuntime struct {
	*simgRuntime
	ensureMu sync.Mutex
	ensured  []ports.ImageSpec
}

func newKVImgRuntime() *kvimgRuntime {
	r := &kvimgRuntime{simgRuntime: newSimgRuntime()}
	r.simgRuntime.pool = docker.NewContainerPool(r)
	return r
}

func (r *kvimgRuntime) EnsureImage(_ context.Context, _ string, spec ports.ImageSpec) error {
	r.ensureMu.Lock()
	defer r.ensureMu.Unlock()
	r.ensured = append(r.ensured, spec)
	return nil
}

func (w *kvimgWorld) close() {
	if w.store != nil {
		w.store.Close()
	}
	if w.root != "" {
		os.RemoveAll(w.root)
	}
}

// project creates the project root (a git repo with only
// .cloche/Dockerfile, the implicit default image) and its KV store on
// first use.
func (w *kvimgWorld) project() error {
	if w.root != "" {
		return nil
	}
	root, err := os.MkdirTemp("", "kvimg-*")
	if err != nil {
		return err
	}
	w.root = root
	w.rt = newKVImgRuntime()
	if err := os.MkdirAll(filepath.Join(root, ".cloche"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, ".cloche", "Dockerfile"), []byte("FROM alpine\n"), 0o644); err != nil {
		return err
	}
	if _, err := simgGit(root, "init", "-q", "-b", "main"); err != nil {
		return err
	}
	if _, err := simgGit(root, "add", "-A"); err != nil {
		return err
	}
	if _, err := simgGit(root, "commit", "-q", "-m", "init"); err != nil {
		return err
	}
	store, err := sqlite.NewStore(filepath.Join(root, ".cloche", "kvimg.db"))
	if err != nil {
		return err
	}
	w.store = store
	if err := store.SaveTask(context.Background(), &domain.Task{ID: kvimgTaskID, Title: "kvimg", ProjectDir: root, CreatedAt: time.Now()}); err != nil {
		return err
	}
	return w.nextRun()
}

// nextRun starts a new attempt and host run: the KV scope of the next run.
func (w *kvimgWorld) nextRun() error {
	w.runs++
	w.attemptID = fmt.Sprintf("kvimg%d", w.runs)
	w.hostRunID = "kvimg-host-" + w.attemptID
	return w.store.SaveAttempt(context.Background(), &domain.Attempt{
		ID: w.attemptID, TaskID: kvimgTaskID, StartedAt: time.Now(), Result: domain.AttemptResultRunning,
	})
}

func (w *kvimgWorld) writeWorkflow(name, src string) error {
	if err := w.project(); err != nil {
		return err
	}
	w.wf = name
	return os.WriteFile(filepath.Join(w.root, ".cloche", name+".cloche"), []byte(src), 0o644)
}

// declareImages writes project.cloche declaring each image name, built
// from .cloche/<name>.Dockerfile.
func (w *kvimgWorld) declareImages(names ...string) error {
	if err := w.project(); err != nil {
		return err
	}
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "image %s {\n  dockerfile = \".cloche/%s.Dockerfile\"\n}\n\n", n, n)
		if err := os.WriteFile(filepath.Join(w.root, ".cloche", n+".Dockerfile"), []byte("FROM alpine\n"), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(w.root, ".cloche", "project.cloche"), []byte(b.String()), 0o644)
}

// setKV writes key into the current run's KV, at the host run scope a host
// step's `cloche set` writes to.
func (w *kvimgWorld) setKV(key, value string) error {
	return w.store.SetContextKey(context.Background(), kvimgTaskID, w.attemptID, w.hostRunID, key, value)
}

// kvimgWorkflowSrc renders a container workflow with a workflow-level
// image (wfImage, may be "") whose steps run in order. Each step is
// "name" or "name=image" for a step-level container { image }.
func kvimgWorkflowSrc(name, wfImage string, steps ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "workflow %s {\n", name)
	if wfImage != "" {
		fmt.Fprintf(&b, "  container {\n    image = %q\n  }\n", wfImage)
	}
	var names []string
	for _, st := range steps {
		n, img, _ := strings.Cut(st, "=")
		names = append(names, n)
		fmt.Fprintf(&b, "  step %s {\n    run = \"true\"\n", n)
		if img != "" {
			fmt.Fprintf(&b, "    container {\n      image = %q\n    }\n", img)
		}
		b.WriteString("    results = [success]\n  }\n")
	}
	for i, n := range names {
		next := "done"
		if i+1 < len(names) {
			next = names[i+1]
		}
		fmt.Fprintf(&b, "  %s:success -> %s\n", n, next)
	}
	b.WriteString("}\n")
	return b.String()
}

// ── Project and run setup ───────────────────────────────────────────────

func kvimgProjectWithImage(name string) error {
	return kvimg.declareImages(name)
}

func kvimgProjectWithImages(a, b string) error {
	return kvimg.declareImages(a, b)
}

func kvimgDefaultOnlyProject() error {
	return kvimg.project()
}

// kvimgHostWorkflowRuns records the host step's command; the host workflow
// is written when the user runs it, naming the container workflow to call.
func kvimgHostWorkflowRuns(cmd string) error {
	if err := kvimg.project(); err != nil {
		return err
	}
	kvimg.hostCmd = cmd
	return nil
}

func kvimgWorkflowWithImage(wf, image string) error {
	return kvimg.writeWorkflow(wf, kvimgWorkflowSrc(wf, image, "build"))
}

// kvimgWorkflowStoppedPartway records a budget-parked container
// sub-workflow run of the scenario's host run: step "build" succeeded and
// the run parked before "test", which a resume re-runs from a pre-started
// container.
func kvimgWorkflowStoppedPartway(wf, image string) error {
	if err := kvimg.writeWorkflow(wf, kvimgWorkflowSrc(wf, image, "build", "test")); err != nil {
		return err
	}
	ctx := context.Background()
	run := domain.NewRun(domain.GenerateRunID(wf, kvimg.attemptID), wf)
	run.TaskID, run.AttemptID, run.ProjectDir = kvimgTaskID, kvimg.attemptID, kvimg.root
	run.ParentRunID = kvimg.hostRunID
	run.State = domain.RunStateParked
	run.ParkedTitle = "budget" // budget-parked: resumable without a help thread
	if err := kvimg.store.CreateRun(ctx, run); err != nil {
		return err
	}
	if err := kvimg.store.SaveCapture(ctx, run.ID, &domain.StepExecution{StepName: "build", Result: "success", CompletedAt: time.Now()}); err != nil {
		return err
	}
	return kvimg.store.SetContextKey(ctx, kvimgTaskID, kvimg.attemptID, run.ID, "_budget.park_step", "test")
}

func kvimgWorkflowStepImage(wf, step, image string) error {
	// A step on the default image runs first, so the scenario shows the
	// templated step fails when it starts, not when the workflow does.
	kvimg.templated = append(kvimg.templated, step)
	return kvimg.writeWorkflow(wf, kvimgWorkflowSrc(wf, "", "prepare", step+"="+image))
}

func kvimgKeySet(key, value string) error {
	if err := kvimg.project(); err != nil {
		return err
	}
	return kvimg.setKV(key, value)
}

func kvimgKeyUnset(key string) error {
	if err := kvimg.project(); err != nil {
		return err
	}
	v, ok, err := host.NewKVReader(kvimg.store, kvimgTaskID, kvimg.attemptID, kvimg.hostRunID).Get(context.Background(), key)
	if err != nil {
		return err
	}
	if ok {
		return fmt.Errorf("KV key %q is set to %q", key, v)
	}
	return nil
}

// ── Actions ─────────────────────────────────────────────────────────────

// newExecutor returns a DaemonExecutor for the current run, reading KV from
// the real store.
func (w *kvimgWorld) newExecutor(allWFs map[string]*domain.Workflow) *adaptgrpc.DaemonExecutor {
	return adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool:           w.rt.pool,
		Store:          w.store,
		ProjectDir:     w.root,
		TaskID:         kvimgTaskID,
		AttemptID:      w.attemptID,
		Image:          simgProjectImage,
		AllWFs:         allWFs,
		ExtractResults: w.rt.fakeExtractResults,
		ContainerSeed:  simgSeed(w.root),
	})
}

// kvimgRunHostThenWorkflow runs a host workflow whose first step runs the
// recorded command (with the real `cloche` binary on PATH, talking to a
// real daemon gRPC server over the scenario's store) and whose second step
// calls wf — one host run, so wf reads what the first step set.
func kvimgRunHostThenWorkflow(wf string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	gsrv := grpclib.NewServer()
	pb.RegisterClocheServiceServer(gsrv, adaptgrpc.NewClocheServerWithCaptures(kvimg.store, kvimg.store, kvimg.rt, simgProjectImage))
	go func() { _ = gsrv.Serve(ln) }()
	defer gsrv.Stop()

	hostSrc := fmt.Sprintf("workflow main {\n  host {}\n  step choose {\n    run = %q\n    results = [success]\n  }\n"+
		"  step dev {\n    workflow_name = %q\n    results = [success, fail]\n  }\n"+
		"  choose:success -> dev\n  dev:success -> done\n  dev:fail -> abort\n}\n", kvimg.hostCmd, wf)
	if err := os.WriteFile(filepath.Join(kvimg.root, ".cloche", "main.cloche"), []byte(hostSrc), 0o644); err != nil {
		return err
	}
	allWFs, err := host.FindAllWorkflows(kvimg.root)
	if err != nil {
		return err
	}
	runner := &host.Runner{
		Store:       kvimg.store,
		Executor:    kvimg.newExecutor(allWFs),
		TaskID:      kvimgTaskID,
		AttemptID:   kvimg.attemptID,
		KeepContext: true,
		ExtraEnv: []string{
			"CLOCHE_ADDR=" + ln.Addr().String(),
			"PATH=" + filepath.Dir(bin) + string(os.PathListSeparator) + os.Getenv("PATH"),
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := runner.RunNamedWithID(ctx, kvimg.root, "main", kvimg.hostRunID)
	switch {
	case err != nil:
		kvimg.runErr = err
	case res.State != domain.RunStateSucceeded:
		kvimg.runErr = fmt.Errorf("host workflow ended %s (failed step %q)", res.State, res.FailedStep)
	}
	return nil
}

// kvimgRunWorkflow runs wf in the current run, as a container sub-workflow
// of its host run.
func kvimgRunWorkflow(wf string) error {
	allWFs, err := host.FindAllWorkflows(kvimg.root)
	if err != nil {
		return err
	}
	target, ok := allWFs[wf]
	if !ok {
		return fmt.Errorf("workflow %q not found", wf)
	}
	exec := kvimg.newExecutor(allWFs)
	exec.SetHostExecutor(&host.Executor{HostRunID: kvimg.hostRunID})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	run, err := engine.New(exec).Run(ctx, target)
	exec.Close(err == nil && run != nil && run.State == domain.RunStateSucceeded)
	switch {
	case err != nil:
		kvimg.runErr = err
	case run.State != domain.RunStateSucceeded:
		kvimg.runErr = fmt.Errorf("workflow %s ended %s", wf, run.State)
	}
	return nil
}

// kvimgRunWithKV runs wf in a new run (attempt and host run) whose KV has
// key = value, and records the image its first step ran in.
func kvimgRunWithKV(wf, key, value string) error {
	if kvimg.runImages != nil || kvimg.runErr != nil {
		if err := kvimg.nextRun(); err != nil {
			return err
		}
	}
	if err := kvimg.setKV(key, value); err != nil {
		return err
	}
	if err := kvimgRunWorkflow(wf); err != nil {
		return err
	}
	if kvimg.runErr != nil {
		return kvimg.runErr
	}
	c, ok := kvimgLastDispatch("build")
	if !ok {
		return fmt.Errorf("step build of %s never ran", wf)
	}
	kvimg.runImages = append(kvimg.runImages, kvimgContainerImage(c))
	return nil
}

func kvimgResume() error {
	ctx := context.Background()
	srv := adaptgrpc.NewClocheServerWithCaptures(kvimg.store, kvimg.store, kvimg.rt, simgProjectImage)
	srv.SetTaskStore(kvimg.store)
	srv.SetContainerPool(kvimg.rt.pool)
	runs, err := kvimg.store.ListRunsByProject(ctx, kvimg.root, time.Time{})
	if err != nil || len(runs) != 1 {
		return fmt.Errorf("finding parked run: %v (%d runs)", err, len(runs))
	}
	kvimg.rt.mu.Lock()
	kvimg.startsBefore = len(kvimg.rt.order)
	kvimg.rt.mu.Unlock()
	md := metadata.Pairs("x-cloche-resume-run-id", runs[0].ID)
	resp, err := srv.RunWorkflow(metadata.NewIncomingContext(ctx, md), &pb.RunWorkflowRequest{})
	if err != nil {
		return fmt.Errorf("resume: %w", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		run, err := kvimg.store.GetRun(ctx, resp.RunId)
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

// ── Run outcomes ────────────────────────────────────────────────────────

// kvimgContainerImage returns the image container c started from.
func kvimgContainerImage(c string) string {
	kvimg.rt.mu.Lock()
	defer kvimg.rt.mu.Unlock()
	return kvimg.rt.images[c]
}

// kvimgLastDispatch returns the container step was last dispatched to.
func kvimgLastDispatch(step string) (string, bool) {
	kvimg.rt.mu.Lock()
	defer kvimg.rt.mu.Unlock()
	for i := len(kvimg.rt.events) - 1; i >= 0; i-- {
		if e := kvimg.rt.events[i]; e.step == step {
			return e.container, true
		}
	}
	return "", false
}

// kvimgEnsured reports whether the runtime was asked to ensure an image
// tagged tag, built from a declared name (built) or pulled (!built).
func kvimgEnsured(tag string, built bool) bool {
	kvimg.rt.ensureMu.Lock()
	defer kvimg.rt.ensureMu.Unlock()
	for _, s := range kvimg.rt.ensured {
		if s.Tag == tag && s.Built() == built {
			return true
		}
	}
	return false
}

// kvimgStepRanIn checks step ran in a container started from tag.
func kvimgStepRanIn(step, tag string) error {
	if kvimg.runErr != nil {
		return fmt.Errorf("run failed: %w", kvimg.runErr)
	}
	c, ok := kvimgLastDispatch(step)
	if !ok {
		return fmt.Errorf("step %q never ran", step)
	}
	if got := kvimgContainerImage(c); got != tag {
		return fmt.Errorf("step %q ran in %s (image %s), want image %s", step, c, got, tag)
	}
	return nil
}

// kvimgCheckBuilt checks image name was ensured as a build of its declared
// Dockerfile, not pulled.
func kvimgCheckBuilt(image string) error {
	if !kvimgEnsured(simgTag(image), true) {
		return fmt.Errorf("image %q (%s) was not built from its declaration; ensured %v", image, simgTag(image), kvimg.rt.ensured)
	}
	return nil
}

func kvimgWorkflowRunsInBuilt(wf, image string) error {
	if err := kvimgStepRanIn("build", simgTag(image)); err != nil {
		return fmt.Errorf("workflow %s: %w", wf, err)
	}
	return kvimgCheckBuilt(image)
}

func kvimgNoStepFailed() error {
	if kvimg.runErr != nil {
		return fmt.Errorf("a step failed: %w", kvimg.runErr)
	}
	return nil
}

func kvimgPulled(ref string) error {
	if !kvimgEnsured(ref, false) {
		return fmt.Errorf("%q was not pulled; ensured %v", ref, kvimg.rt.ensured)
	}
	return nil
}

func kvimgWorkflowRunsInRef(wf, ref string) error {
	if err := kvimgStepRanIn("build", ref); err != nil {
		return fmt.Errorf("workflow %s: %w", wf, err)
	}
	return nil
}

func kvimgStepRunsInBuilt(step, image string) error {
	if err := kvimgStepRanIn(step, simgTag(image)); err != nil {
		return err
	}
	return kvimgCheckBuilt(image)
}

func kvimgOtherStepsDefault(wf string) error {
	allWFs, err := host.FindAllWorkflows(kvimg.root)
	if err != nil {
		return err
	}
	target, ok := allWFs[wf]
	if !ok {
		return fmt.Errorf("workflow %q not found", wf)
	}
	n := 0
	for name := range target.Steps {
		if containsString(kvimg.templated, name) {
			continue
		}
		if err := kvimgStepRanIn(name, simgProjectImage); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("workflow %s has no non-templated steps", wf)
	}
	return nil
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func kvimgRunUsed(i int, image string) error {
	if len(kvimg.runImages) <= i {
		return fmt.Errorf("only %d runs recorded", len(kvimg.runImages))
	}
	if got := kvimg.runImages[i]; got != simgTag(image) {
		return fmt.Errorf("run %d used image %s, want %s", i+1, got, simgTag(image))
	}
	return kvimgCheckBuilt(image)
}

func kvimgFirstRunUsed(image string) error  { return kvimgRunUsed(0, image) }
func kvimgSecondRunUsed(image string) error { return kvimgRunUsed(1, image) }

// kvimgResumedInPrestarted checks the resume pre-started one container on
// the resolved image, and the resumed step ran in it (the executor's pool
// key matched the pre-start's).
func kvimgResumedInPrestarted(image string) error {
	kvimg.rt.mu.Lock()
	order := append([]string(nil), kvimg.rt.order...)
	kvimg.rt.mu.Unlock()
	if len(order) <= kvimg.startsBefore {
		return fmt.Errorf("the resume started no container")
	}
	pre := order[kvimg.startsBefore]
	if got := kvimgContainerImage(pre); got != simgTag(image) {
		return fmt.Errorf("pre-started container %s has image %s, want %s", pre, got, simgTag(image))
	}
	c, ok := kvimgLastDispatch("test")
	if !ok {
		return fmt.Errorf("resumed step \"test\" never ran")
	}
	if c != pre {
		return fmt.Errorf("resumed step \"test\" ran in %s, not the pre-started %s", c, pre)
	}
	if _, ran := kvimgLastDispatch("build"); ran {
		return fmt.Errorf("step \"build\" re-ran on resume")
	}
	return nil
}

func kvimgNoSecondContainer(wf string) error {
	kvimg.rt.mu.Lock()
	defer kvimg.rt.mu.Unlock()
	if n := len(kvimg.rt.order) - kvimg.startsBefore; n != 1 {
		return fmt.Errorf("the resume of %s started %d containers %v, want 1 (the pre-started one)", wf, n, kvimg.rt.order[kvimg.startsBefore:])
	}
	return nil
}

// ── Validate ────────────────────────────────────────────────────────────

func kvimgValidateWorkflowImage(wf, image string) error {
	return kvimg.writeWorkflow(wf, kvimgWorkflowSrc(wf, image, "build"))
}

func kvimgValidateStepImage(wf, step, image string) error {
	return kvimg.writeWorkflow(wf, kvimgWorkflowSrc(wf, "", step+"="+image))
}

func kvimgRunValidate() error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "validate", "--project", kvimg.root)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	kvimg.stdout, kvimg.stderr, kvimg.exitCode = stdout.String(), stderr.String(), 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return fmt.Errorf("run cloche validate: %w", err)
		}
		kvimg.exitCode = exitErr.ExitCode()
	}
	return nil
}

func kvimgValidationSucceeds() error {
	if kvimg.exitCode != 0 || !strings.Contains(kvimg.stdout, "All configuration valid.") {
		return fmt.Errorf("expected validate to succeed, exit %d:\n%s%s", kvimg.exitCode, kvimg.stdout, kvimg.stderr)
	}
	return nil
}

func kvimgNoImageWarning() error {
	out := kvimg.stdout + kvimg.stderr
	for _, bad := range []string{"container image", "not a declared image", "{{ $"} {
		if strings.Contains(out, bad) {
			return fmt.Errorf("validate output mentions %q:\n%s", bad, out)
		}
	}
	return nil
}

// ── Unset-key failures ──────────────────────────────────────────────────

func kvimgStepFailsWith(msg *godog.DocString) error {
	if kvimg.runErr == nil {
		return fmt.Errorf("workflow %s succeeded; want a step to fail", kvimg.wf)
	}
	if want := strings.TrimSpace(msg.Content); !strings.Contains(kvimg.runErr.Error(), want) {
		return fmt.Errorf("error %q does not contain %q", kvimg.runErr, want)
	}
	return nil
}

func kvimgNamedStepFailsWith(step string, msg *godog.DocString) error {
	if err := kvimgStepFailsWith(msg); err != nil {
		return err
	}
	if !strings.Contains(kvimg.runErr.Error(), fmt.Sprintf("step %q", step)) {
		return fmt.Errorf("error %q does not name step %q", kvimg.runErr, step)
	}
	// The steps before it ran: the key is read when the step starts.
	if _, ran := kvimgDispatched("prepare"); !ran {
		return fmt.Errorf("step \"prepare\" did not run before %q failed", step)
	}
	return nil
}

func kvimgNoContainerForRun() error {
	kvimg.rt.mu.Lock()
	defer kvimg.rt.mu.Unlock()
	if len(kvimg.rt.order) > 0 {
		return fmt.Errorf("containers were created: %v", kvimg.rt.order)
	}
	return nil
}

func kvimgNoContainerForStep(step string) error {
	if c, ran := kvimgDispatched(step); ran {
		return fmt.Errorf("step %q was dispatched to container %s", step, c)
	}
	// Every container started ran some other step: none was created for
	// step's unresolved image.
	kvimg.rt.mu.Lock()
	defer kvimg.rt.mu.Unlock()
	used := map[string]bool{}
	for _, e := range kvimg.rt.events {
		used[e.container] = true
	}
	for _, id := range kvimg.rt.order {
		if !used[id] {
			return fmt.Errorf("container %s (image %s) was created but ran no step", id, kvimg.rt.images[id])
		}
	}
	return nil
}

// kvimgDispatched reports whether step was dispatched, and to which
// container.
func kvimgDispatched(step string) (string, bool) {
	kvimg.rt.mu.Lock()
	defer kvimg.rt.mu.Unlock()
	for _, e := range kvimg.rt.events {
		if e.step == step {
			return e.container, true
		}
	}
	return "", false
}
