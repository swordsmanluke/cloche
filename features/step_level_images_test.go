package features_test

// BDD test plan for wrapped_cloche-xoc (Multi-image 2/5: step-level images
// with workspace sync). Every step is a pending stub; L1 and L2 replace them
// with real steps. See step_level_images.feature.

import "github.com/cucumber/godog"

func init() { registerScenarios(initStepLevelImagesScenarios) }

func initStepLevelImagesScenarios(ctx *godog.ScenarioContext) {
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

// ── L1 stubs ────────────────────────────────────────────────────────────

func simgProjectDeclaringImages(a, b string) error {
	return godog.ErrPending // pending: L1
}

func simgWorkflowOnImageWithSteps(image, steps string) error {
	return godog.ErrPending // pending: L1
}

func simgRunsWorkflowToCompletion() error {
	return godog.ErrPending // pending: L1
}

func simgAttemptStartedContainers(n int) error {
	return godog.ErrPending // pending: L1
}

func simgStepsRanInContainer(steps, image string) error {
	return godog.ErrPending // pending: L1
}

func simgNoSyncHappened() error {
	return godog.ErrPending // pending: L1
}

func simgTwoWorkflowsSharingContainer(id, image string) error {
	return godog.ErrPending // pending: L1
}

func simgRunsBothWorkflows() error {
	return godog.ErrPending // pending: L1
}

func simgSyncsBeforeSteps(steps string) error {
	return godog.ErrPending // pending: L1
}

func simgSyncDirection(step, from, to string) error {
	return godog.ErrPending // pending: L1
}

func simgPromptStepsWorkflow(first, firstImage, second, secondImage string) error {
	return godog.ErrPending // pending: L1
}

func simgFreshSession(step, previous string) error {
	return godog.ErrPending // pending: L1
}

func simgParkedRun(step, image string) error {
	return godog.ErrPending // pending: L1
}

func simgResumesRun() error {
	return godog.ErrPending // pending: L1
}

func simgRanInPreStarted(step, image string) error {
	return godog.ErrPending // pending: L1
}

func simgNoExtraContainer(image string) error {
	return godog.ErrPending // pending: L1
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
