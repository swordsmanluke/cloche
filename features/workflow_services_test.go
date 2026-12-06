package features_test

import "github.com/cucumber/godog"

// Step definitions for features/workflow_services.feature (bead wrapped_cloche-uhb).
//
// L1 (wrapped_cloche-uhb.1): service block parsing, `cloche validate` errors
// (including the DRA rejection), and ContainerPool wiring of the services
// starter before Runtime.Start.
// L2 (wrapped_cloche-uhb.2): docker/services.go — the cloche-<attempt> network,
// service start with alias/env/labels, readiness polling, log tail on failure,
// and teardown (CleanupAttempt + network removal in Runtime.Remove), exercised
// through the fakedocker harness.
//
// Every step is pending until its layer replaces the stub.

func init() { registerScenarios(initWorkflowServicesScenarios) }

func initWorkflowServicesScenarios(ctx *godog.ScenarioContext) {
	// ── L1: parsing, validate, pool wiring ───────────────────────────────
	ctx.Step(`^a services project with workflow "([^"]*)":$`, svcProjectWithWorkflow)
	ctx.Step(`^the services user runs "cloche validate"$`, svcRunValidate)
	ctx.Step(`^the services validation succeeds$`, svcValidationSucceeds)
	ctx.Step(`^workflow "([^"]*)" declares service "([^"]*)" with image "([^"]*)" and ready_timeout "([^"]*)"$`, svcWorkflowDeclaresService)
	ctx.Step(`^the services validation fails with an error naming workflow "([^"]*)" and service "([^"]*)"$`, svcValidationFailsNaming)
	ctx.Step(`^the services error says DRA workflows may not declare services$`, svcErrorDRA)
	ctx.Step(`^the services error mentions "([^"]*)"$`, svcErrorMentions)
	ctx.Step(`^a services project whose workflow "([^"]*)" declares service "([^"]*)" and steps "([^"]*)" and "([^"]*)"$`, svcProjectWithServiceAndSteps)
	ctx.Step(`^the services user runs workflow "([^"]*)"$`, svcRunWorkflow)
	ctx.Step(`^the run log mentions service "([^"]*)" exactly once, before step "([^"]*)" starts$`, svcRunLogMentionsOnce)
	ctx.Step(`^a services project whose workflow "([^"]*)" declares no services$`, svcProjectNoServices)
	ctx.Step(`^the services run succeeds$`, svcRunSucceeds)
	ctx.Step(`^the run log says nothing about services$`, svcRunLogSilent)
	ctx.Step(`^no cloche attempt network is created$`, svcNoNetworkCreated)

	// ── L2: docker network, start, readiness, teardown ───────────────────
	ctx.Step(`^Docker is available for a services project$`, svcDockerAvailable)
	ctx.Step(`^workflow "([^"]*)" declares service "([^"]*)" with image "([^"]*)" and env "([^"]*)"$`, svcWorkflowWithServiceEnv)
	ctx.Step(`^network "cloche-<attempt>" is created labelled "cloche\.attempt=<attempt>"$`, svcNetworkCreatedLabelled)
	ctx.Step(`^service "([^"]*)" is started on that network with alias "([^"]*)", env "([^"]*)" and label "cloche\.attempt=<attempt>"$`, svcServiceStartedWithAlias)
	ctx.Step(`^service "([^"]*)" publishes no host ports and mounts no project files, auth files or volumes$`, svcServiceIsolated)
	ctx.Step(`^the agent container joins network "cloche-<attempt>"$`, svcAgentJoinsNetwork)
	ctx.Step(`^service "([^"]*)" is ready before the agent container starts$`, svcReadyBeforeAgent)
	ctx.Step(`^the services user runs workflow "([^"]*)" and it succeeds$`, svcRunWorkflowSucceeds)
	ctx.Step(`^no container labelled "cloche\.attempt=<attempt>" remains$`, svcNoLabelledContainer)
	ctx.Step(`^network "cloche-<attempt>" no longer exists$`, svcNetworkGone)
	ctx.Step(`^workflow "([^"]*)" declares service "([^"]*)" and a step that fails$`, svcWorkflowWithFailingStep)
	ctx.Step(`^the services user runs workflow "([^"]*)" and it fails$`, svcRunWorkflowFails)
	ctx.Step(`^service "([^"]*)" is removed$`, svcServiceRemoved)
	ctx.Step(`^the stopped agent container is kept for debugging$`, svcAgentKept)
	ctx.Step(`^network "cloche-<attempt>" still exists$`, svcNetworkStillExists)
	ctx.Step(`^the attempt's last agent container is removed$`, svcRemoveLastAgent)
	ctx.Step(`^workflow "([^"]*)" declares service "([^"]*)" whose ready command never succeeds, with ready_timeout "([^"]*)"$`, svcWorkflowNeverReady)
	ctx.Step(`^the first step fails within about (\d+) seconds of service "([^"]*)" starting$`, svcStepFailsWithin)
	ctx.Step(`^the run log contains the last 50 lines of service "([^"]*)"'s docker logs$`, svcRunLogHasLogTail)
	ctx.Step(`^workflow "([^"]*)" declares service "([^"]*)" whose container fails to start$`, svcWorkflowStartFails)
	ctx.Step(`^the first step fails naming service "([^"]*)"$`, svcStepFailsNaming)
	ctx.Step(`^the run log contains service "([^"]*)"'s docker logs$`, svcRunLogHasLogs)
	ctx.Step(`^no service container labelled "cloche\.attempt=<attempt>" remains$`, svcNoServiceContainer)
	ctx.Step(`^the services user runs workflow "([^"]*)" with --keep-container and it succeeds$`, svcRunWorkflowKeep)
	ctx.Step(`^service "([^"]*)" is still running$`, svcServiceStillRunning)
	ctx.Step(`^service "([^"]*)" is labelled "cloche\.keep=true" and "cloche\.attempt=<attempt>"$`, svcServiceKeepLabelled)
}

// ── L1 stubs ────────────────────────────────────────────────────────────────

func svcProjectWithWorkflow(name string, body *godog.DocString) error {
	return godog.ErrPending // pending: L1
}

func svcRunValidate() error {
	return godog.ErrPending // pending: L1
}

func svcValidationSucceeds() error {
	return godog.ErrPending // pending: L1
}

func svcWorkflowDeclaresService(workflow, service, image, timeout string) error {
	return godog.ErrPending // pending: L1
}

func svcValidationFailsNaming(workflow, service string) error {
	return godog.ErrPending // pending: L1
}

func svcErrorDRA() error {
	return godog.ErrPending // pending: L1
}

func svcErrorMentions(text string) error {
	return godog.ErrPending // pending: L1
}

func svcProjectWithServiceAndSteps(workflow, service, step1, step2 string) error {
	return godog.ErrPending // pending: L1
}

func svcRunWorkflow(workflow string) error {
	return godog.ErrPending // pending: L1
}

func svcRunLogMentionsOnce(service, step string) error {
	return godog.ErrPending // pending: L1
}

func svcProjectNoServices(workflow string) error {
	return godog.ErrPending // pending: L1
}

func svcRunSucceeds() error {
	return godog.ErrPending // pending: L1
}

func svcRunLogSilent() error {
	return godog.ErrPending // pending: L1
}

func svcNoNetworkCreated() error {
	return godog.ErrPending // pending: L1
}

// ── L2 stubs ────────────────────────────────────────────────────────────────

func svcDockerAvailable() error {
	return godog.ErrPending // pending: L2
}

func svcWorkflowWithServiceEnv(workflow, service, image, env string) error {
	return godog.ErrPending // pending: L2
}

func svcNetworkCreatedLabelled() error {
	return godog.ErrPending // pending: L2
}

func svcServiceStartedWithAlias(service, alias, env string) error {
	return godog.ErrPending // pending: L2
}

func svcServiceIsolated(service string) error {
	return godog.ErrPending // pending: L2
}

func svcAgentJoinsNetwork() error {
	return godog.ErrPending // pending: L2
}

func svcReadyBeforeAgent(service string) error {
	return godog.ErrPending // pending: L2
}

func svcRunWorkflowSucceeds(workflow string) error {
	return godog.ErrPending // pending: L2
}

func svcNoLabelledContainer() error {
	return godog.ErrPending // pending: L2
}

func svcNetworkGone() error {
	return godog.ErrPending // pending: L2
}

func svcWorkflowWithFailingStep(workflow, service string) error {
	return godog.ErrPending // pending: L2
}

func svcRunWorkflowFails(workflow string) error {
	return godog.ErrPending // pending: L2
}

func svcServiceRemoved(service string) error {
	return godog.ErrPending // pending: L2
}

func svcAgentKept() error {
	return godog.ErrPending // pending: L2
}

func svcNetworkStillExists() error {
	return godog.ErrPending // pending: L2
}

func svcRemoveLastAgent() error {
	return godog.ErrPending // pending: L2
}

func svcWorkflowNeverReady(workflow, service, timeout string) error {
	return godog.ErrPending // pending: L2
}

func svcStepFailsWithin(seconds int, service string) error {
	return godog.ErrPending // pending: L2
}

func svcRunLogHasLogTail(service string) error {
	return godog.ErrPending // pending: L2
}

func svcWorkflowStartFails(workflow, service string) error {
	return godog.ErrPending // pending: L2
}

func svcStepFailsNaming(service string) error {
	return godog.ErrPending // pending: L2
}

func svcRunLogHasLogs(service string) error {
	return godog.ErrPending // pending: L2
}

func svcNoServiceContainer() error {
	return godog.ErrPending // pending: L2
}

func svcRunWorkflowKeep(workflow string) error {
	return godog.ErrPending // pending: L2
}

func svcServiceStillRunning(service string) error {
	return godog.ErrPending // pending: L2
}

func svcServiceKeepLabelled(service string) error {
	return godog.ErrPending // pending: L2
}
