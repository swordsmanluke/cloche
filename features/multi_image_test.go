package features_test

import "github.com/cucumber/godog"

// Step definitions for features/multi_image.feature (wrapped_cloche-2yr).
// Every step is pending until the layer named in its comment implements it:
// L1 = image blocks in the DSL + cloche validate; L2 = per-image builds, tags
// and container image resolution.

func init() { registerScenarios(initMultiImageScenarios) }

func initMultiImageScenarios(ctx *godog.ScenarioContext) {
	// ── L1: DSL + validate ──
	ctx.Step(`^a mimg project declaring image "([^"]*)" with dockerfile "([^"]*)" and arg (\w+) "([^"]*)"$`, mimgProjectDeclaringImageWithArg)
	ctx.Step(`^the mimg project declares image "([^"]*)" with dockerfile "([^"]*)"$`, mimgProjectDeclaresImage)
	ctx.Step(`^a mimg project whose project\.cloche contains (.+)$`, mimgProjectContains)
	ctx.Step(`^a mimg project with no image blocks$`, mimgProjectWithNoImageBlocks)
	ctx.Step(`^a mimg Cloche-built image tagged "([^"]*)" exists locally$`, mimgClocheBuiltTagExists)
	ctx.Step(`^a mimg workflow with container image "([^"]*)"$`, mimgWorkflowWithImage)
	ctx.Step(`^the mimg user runs "cloche validate"$`, mimgRunsValidate)
	ctx.Step(`^the mimg validation succeeds$`, mimgValidationSucceeds)
	ctx.Step(`^the mimg validation fails with an error naming "([^"]*)" and image "([^"]*)"$`, mimgValidationFailsNaming)
	ctx.Step(`^the mimg error message mentions "([^"]*)"$`, mimgErrorMentions)
	ctx.Step(`^the mimg validate output notes that prewarm has no effect yet$`, mimgPrewarmNoEffectNote)
	ctx.Step(`^the mimg validation succeeds with a warning telling the user to declare "([^"]*)"$`, mimgWarnsToDeclare)
	ctx.Step(`^the mimg validation succeeds with no image warnings$`, mimgNoImageWarnings)

	// ── L2: builds, tags, resolution ──
	ctx.Step(`^a mimg project declaring images "([^"]*)" and "([^"]*)"$`, mimgProjectDeclaringImages)
	ctx.Step(`^a mimg workflow using image "([^"]*)" and a mimg workflow using image "([^"]*)"$`, mimgWorkflowsUsingImages)
	ctx.Step(`^the mimg user runs both workflows$`, mimgRunsBothWorkflows)
	ctx.Step(`^the mimg images "([^"]*)" and "([^"]*)" are each built once$`, mimgImagesBuiltOnce)
	ctx.Step(`^the mimg runs use tags "([^"]*)" and "([^"]*)"$`, mimgRunsUseTags)
	ctx.Step(`^the mimg user has already run workflows using "([^"]*)" and "([^"]*)"$`, mimgAlreadyRanWorkflows)
	ctx.Step(`^the mimg user runs both workflows again$`, mimgRunsBothWorkflowsAgain)
	ctx.Step(`^no mimg image is rebuilt$`, mimgNoImageRebuilt)
	ctx.Step(`^the mimg user changes arg (\w+) on image "([^"]*)" to "([^"]*)"$`, mimgChangesArg)
	ctx.Step(`^only mimg image "([^"]*)" is rebuilt, with (\w+) "([^"]*)" passed as a build arg$`, mimgOnlyImageRebuilt)
	ctx.Step(`^a mimg project declaring image "([^"]*)" with args (\w+) "([^"]*)" and (\w+) "([^"]*)"$`, mimgProjectImageWithTwoArgs)
	ctx.Step(`^the mimg user has already run a workflow using "([^"]*)"$`, mimgAlreadyRanWorkflow)
	ctx.Step(`^the mimg user rewrites image "([^"]*)" with args (\w+) "([^"]*)" and (\w+) "([^"]*)"$`, mimgRewritesImageArgs)
	ctx.Step(`^the mimg user runs the workflow using "([^"]*)" again$`, mimgRunsWorkflowAgain)
	ctx.Step(`^mimg image "([^"]*)" is not present locally$`, mimgImageNotPresent)
	ctx.Step(`^the mimg user runs the workflow$`, mimgRunsWorkflow)
	ctx.Step(`^mimg image "([^"]*)" is pulled$`, mimgImagePulled)
	ctx.Step(`^nothing is built from \.cloche/Dockerfile for the mimg run$`, mimgNothingBuilt)
	ctx.Step(`^the mimg run uses image "([^"]*)"$`, mimgRunUsesImage)
	ctx.Step(`^a mimg workflow with no container image set$`, mimgWorkflowNoImage)
	ctx.Step(`^the mimg run uses the project's existing image tag built from \.cloche/Dockerfile$`, mimgRunUsesDefaultTag)
}

// ── L1 stubs ──

func mimgProjectDeclaringImageWithArg(name, dockerfile, arg, val string) error {
	return godog.ErrPending // pending: L1
}
func mimgProjectDeclaresImage(name, dockerfile string) error {
	return godog.ErrPending // pending: L1
}
func mimgProjectContains(block string) error {
	return godog.ErrPending // pending: L1
}
func mimgProjectWithNoImageBlocks() error {
	return godog.ErrPending // pending: L1
}
func mimgClocheBuiltTagExists(tag string) error {
	return godog.ErrPending // pending: L1 (fake localImageTags; L2 swaps in the real Docker lookup)
}
func mimgWorkflowWithImage(image string) error {
	return godog.ErrPending // pending: L1
}
func mimgRunsValidate() error {
	return godog.ErrPending // pending: L1
}
func mimgValidationSucceeds() error {
	return godog.ErrPending // pending: L1
}
func mimgValidationFailsNaming(file, image string) error {
	return godog.ErrPending // pending: L1
}
func mimgErrorMentions(reason string) error {
	return godog.ErrPending // pending: L1
}
func mimgPrewarmNoEffectNote() error {
	return godog.ErrPending // pending: L1
}
func mimgWarnsToDeclare(image string) error {
	return godog.ErrPending // pending: L1
}
func mimgNoImageWarnings() error {
	return godog.ErrPending // pending: L1
}

// ── L2 stubs ──

func mimgProjectDeclaringImages(a, b string) error {
	return godog.ErrPending // pending: L2
}
func mimgWorkflowsUsingImages(a, b string) error {
	return godog.ErrPending // pending: L2
}
func mimgRunsBothWorkflows() error {
	return godog.ErrPending // pending: L2
}
func mimgImagesBuiltOnce(a, b string) error {
	return godog.ErrPending // pending: L2
}
func mimgRunsUseTags(a, b string) error {
	return godog.ErrPending // pending: L2
}
func mimgAlreadyRanWorkflows(a, b string) error {
	return godog.ErrPending // pending: L2
}
func mimgRunsBothWorkflowsAgain() error {
	return godog.ErrPending // pending: L2
}
func mimgNoImageRebuilt() error {
	return godog.ErrPending // pending: L2
}
func mimgChangesArg(arg, image, val string) error {
	return godog.ErrPending // pending: L2
}
func mimgOnlyImageRebuilt(image, arg, val string) error {
	return godog.ErrPending // pending: L2
}
func mimgProjectImageWithTwoArgs(image, k1, v1, k2, v2 string) error {
	return godog.ErrPending // pending: L2
}
func mimgAlreadyRanWorkflow(image string) error {
	return godog.ErrPending // pending: L2
}
func mimgRewritesImageArgs(image, k1, v1, k2, v2 string) error {
	return godog.ErrPending // pending: L2
}
func mimgRunsWorkflowAgain(image string) error {
	return godog.ErrPending // pending: L2
}
func mimgImageNotPresent(image string) error {
	return godog.ErrPending // pending: L2
}
func mimgRunsWorkflow() error {
	return godog.ErrPending // pending: L2
}
func mimgImagePulled(image string) error {
	return godog.ErrPending // pending: L2
}
func mimgNothingBuilt() error {
	return godog.ErrPending // pending: L2
}
func mimgRunUsesImage(image string) error {
	return godog.ErrPending // pending: L2
}
func mimgWorkflowNoImage() error {
	return godog.ErrPending // pending: L2
}
func mimgRunUsesDefaultTag() error {
	return godog.ErrPending // pending: L2
}
