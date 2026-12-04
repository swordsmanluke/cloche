package features_test

import "github.com/cucumber/godog"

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
// Every step is pending until its layer replaces the stub with a real step.

func init() { registerScenarios(initKVTemplatedImagesScenarios) }

func initKVTemplatedImagesScenarios(ctx *godog.ScenarioContext) {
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

// ── Project and run setup ───────────────────────────────────────────────

func kvimgProjectWithImage(name string) error {
	return godog.ErrPending // pending: L2
}

func kvimgProjectWithImages(a, b string) error {
	return godog.ErrPending // pending: L2
}

func kvimgDefaultOnlyProject() error {
	return godog.ErrPending // pending: L1
}

func kvimgHostWorkflowRuns(cmd string) error {
	return godog.ErrPending // pending: L2
}

func kvimgWorkflowWithImage(wf, image string) error {
	return godog.ErrPending // pending: L1
}

func kvimgWorkflowStoppedPartway(wf, image string) error {
	return godog.ErrPending // pending: L2
}

func kvimgWorkflowStepImage(wf, step, image string) error {
	return godog.ErrPending // pending: L1
}

func kvimgKeySet(key, value string) error {
	return godog.ErrPending // pending: L2
}

func kvimgKeyUnset(key string) error {
	return godog.ErrPending // pending: L1
}

// ── Actions ─────────────────────────────────────────────────────────────

func kvimgRunHostThenWorkflow(wf string) error {
	return godog.ErrPending // pending: L2
}

func kvimgRunWorkflow(wf string) error {
	return godog.ErrPending // pending: L1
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
	return godog.ErrPending // pending: L1
}

func kvimgValidateStepImage(wf, step, image string) error {
	return godog.ErrPending // pending: L1
}

func kvimgRunValidate() error {
	return godog.ErrPending // pending: L1
}

func kvimgValidationSucceeds() error {
	return godog.ErrPending // pending: L1
}

func kvimgNoImageWarning() error {
	return godog.ErrPending // pending: L1
}

// ── Unset-key failures ──────────────────────────────────────────────────

func kvimgStepFailsWith(msg *godog.DocString) error {
	return godog.ErrPending // pending: L1
}

func kvimgNamedStepFailsWith(step string, msg *godog.DocString) error {
	return godog.ErrPending // pending: L1
}

func kvimgNoContainerForRun() error {
	return godog.ErrPending // pending: L1
}

func kvimgNoContainerForStep(step string) error {
	return godog.ErrPending // pending: L1
}
