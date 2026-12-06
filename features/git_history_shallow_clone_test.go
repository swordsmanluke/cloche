package features_test

import "github.com/cucumber/godog"

func init() { registerScenarios(initGitHistoryScenarios) }

// Every step is pending: L1 (git_history key: parse/validate/resolve/docs)
// and L2 (real shallow/full container clone and extraction) replace them.
func initGitHistoryScenarios(ctx *godog.ScenarioContext) {
	ctx.Step(`^a container has been started for the workflow at the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a container is started for the workflow at the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow where every step sets git_history = "shallow"$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow where one step sets git_history = "full"$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow whose steps set no git_history$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow with a "shallow" step and a "full" step$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a step commits a change inside the container$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a step writes a symlink to a host file in the container's output$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a workflow file where step "build" sets git_history = "bogus"$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a workflow file with steps setting git_history to "shallow" and "full"$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^it documents the git_history key with values "shallow" and "full"$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^it states that one step's "full" setting applies to the whole workflow's container$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the container's checked\-out commit is the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's history contains every commit up to the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's repository is not shallow$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's repository is not shallow for the "shallow" step as well$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's repository is shallow$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the error names the step "build" and the allowed values "shallow" and "full"$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the extracted branch contains the new commit on top of the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the extracted file contents match what the step committed$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the extraction reports the symlink was refused$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the project's tracked workflow documentation$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^the run's results are extracted$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the symlink target's contents are not published$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the user runs validate on it$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^validation fails$`, func() error {
		return godog.ErrPending // pending: L1
	})
	ctx.Step(`^validation succeeds$`, func() error {
		return godog.ErrPending // pending: L1
	})
}
