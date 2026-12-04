package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/host"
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
// L1 steps run the real `cloche validate` binary, and run workflows through
// the real DaemonExecutor, engine and ContainerPool with only Docker faked
// (simgRuntime from step_level_images_test.go, which records every container
// start and step dispatch). The executor's KV lookup is the production L1
// stub, which reports every key as unset.
//
// Steps still marked pending belong to L2.

func init() { registerScenarios(initKVTemplatedImagesScenarios) }

func initKVTemplatedImagesScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		kvimg = &kvimgWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if kvimg != nil && kvimg.root != "" {
			os.RemoveAll(kvimg.root)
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

// kvimgWorld is one scenario's project and the outcome of its last run or
// validate.
type kvimgWorld struct {
	root string
	rt   *simgRuntime
	wf   string // workflow to run

	runErr         error
	stdout, stderr string
	exitCode       int
}

var kvimg *kvimgWorld

// project creates the project root with only .cloche/Dockerfile (the
// implicit default image) on first use.
func (w *kvimgWorld) project() error {
	if w.root != "" {
		return nil
	}
	root, err := os.MkdirTemp("", "kvimg-*")
	if err != nil {
		return err
	}
	w.root = root
	w.rt = newSimgRuntime()
	if err := os.MkdirAll(filepath.Join(root, ".cloche"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, ".cloche", "Dockerfile"), []byte("FROM alpine\n"), 0o644)
}

func (w *kvimgWorld) writeWorkflow(name, src string) error {
	if err := w.project(); err != nil {
		return err
	}
	w.wf = name
	return os.WriteFile(filepath.Join(w.root, ".cloche", name+".cloche"), []byte(src), 0o644)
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
	return godog.ErrPending // pending: L2
}

func kvimgProjectWithImages(a, b string) error {
	return godog.ErrPending // pending: L2
}

func kvimgDefaultOnlyProject() error {
	return kvimg.project()
}

func kvimgHostWorkflowRuns(cmd string) error {
	return godog.ErrPending // pending: L2
}

func kvimgWorkflowWithImage(wf, image string) error {
	return kvimg.writeWorkflow(wf, kvimgWorkflowSrc(wf, image, "build"))
}

func kvimgWorkflowStoppedPartway(wf, image string) error {
	return godog.ErrPending // pending: L2
}

func kvimgWorkflowStepImage(wf, step, image string) error {
	// A step on the default image runs first, so the scenario shows the
	// templated step fails when it starts, not when the workflow does.
	return kvimg.writeWorkflow(wf, kvimgWorkflowSrc(wf, "", "prepare", step+"="+image))
}

func kvimgKeySet(key, value string) error {
	return godog.ErrPending // pending: L2
}

func kvimgKeyUnset(key string) error {
	// The run's KV starts empty, and in L1 the executor's image KV lookup is
	// the production fail-closed stub, so nothing sets the key.
	// TODO(wrapped_cloche-9v3.2): assert against the run's real KV store.
	if key == "" {
		return fmt.Errorf("empty KV key")
	}
	return nil
}

// ── Actions ─────────────────────────────────────────────────────────────

func kvimgRunHostThenWorkflow(wf string) error {
	return godog.ErrPending // pending: L2
}

func kvimgRunWorkflow(wf string) error {
	allWFs, err := host.FindAllWorkflows(kvimg.root)
	if err != nil {
		return err
	}
	target, ok := allWFs[wf]
	if !ok {
		return fmt.Errorf("workflow %q not found", wf)
	}
	exec := adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool:           kvimg.rt.pool,
		ProjectDir:     kvimg.root,
		AttemptID:      "kvimg1",
		Image:          simgProjectImage,
		AllWFs:         allWFs,
		ExtractResults: kvimg.rt.fakeExtractResults,
	})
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

func kvimgRunWithKV(wf, key, value string) error {
	return godog.ErrPending // pending: L2
}

func kvimgResume() error {
	return godog.ErrPending // pending: L2
}

// ── Run outcomes ────────────────────────────────────────────────────────

func kvimgWorkflowRunsInBuilt(wf, image string) error {
	return godog.ErrPending // pending: L2
}

func kvimgNoStepFailed() error {
	return godog.ErrPending // pending: L2
}

func kvimgPulled(ref string) error {
	return godog.ErrPending // pending: L2
}

func kvimgWorkflowRunsInRef(wf, ref string) error {
	return godog.ErrPending // pending: L2
}

func kvimgStepRunsInBuilt(step, image string) error {
	return godog.ErrPending // pending: L2
}

func kvimgOtherStepsDefault(wf string) error {
	return godog.ErrPending // pending: L2
}

func kvimgFirstRunUsed(image string) error {
	return godog.ErrPending // pending: L2
}

func kvimgSecondRunUsed(image string) error {
	return godog.ErrPending // pending: L2
}

func kvimgResumedInPrestarted(image string) error {
	return godog.ErrPending // pending: L2
}

func kvimgNoSecondContainer(wf string) error {
	return godog.ErrPending // pending: L2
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
