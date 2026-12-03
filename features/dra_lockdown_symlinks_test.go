package features_test

import "github.com/cucumber/godog"

// Step definitions for dra_lockdown_symlinks.feature (wrapped_cloche-h4p).
// Every step is pending until its layer lands:
//   L1 — lockedWrapperCmd fix, exercised with stubbed chown/gosu and real find/chmod.
//   L2 — real locked DRA container (skips without Docker / cloche-dra image).

func init() { registerScenarios(initDRALockdownSymlinkScenarios) }

func initDRALockdownSymlinkScenarios(ctx *godog.ScenarioContext) {
	// L1
	ctx.Step(`^a DRA project containing a regular file$`, lockdownProjectWithRegularFile)
	ctx.Step(`^the DRA project contains a dangling symlink "([^"]*)"$`, lockdownProjectDanglingSymlink)
	ctx.Step(`^a lock-down step fails for a reason other than a symlink$`, lockdownStepFails)
	ctx.Step(`^the locked-container lock-down runs$`, lockdownRuns)
	ctx.Step(`^the lock-down succeeds$`, lockdownSucceeds)
	ctx.Step(`^the lock-down exits with status (\d+)$`, lockdownExitsWith)
	ctx.Step(`^the agent command is started$`, lockdownAgentStarted)
	ctx.Step(`^the agent command is not started$`, lockdownAgentNotStarted)
	ctx.Step(`^the ownership change is applied to the symlink "([^"]*)" itself$`, lockdownChownOnLinkItself)
	ctx.Step(`^no permission change is applied to any symlink$`, lockdownNoChmodOnLinks)
	ctx.Step(`^every regular file and directory in the project is made root-owned$`, lockdownTreeRootOwned)
	ctx.Step(`^every regular file and directory in the project is made non-writable$`, lockdownTreeNonWritable)

	// L2
	ctx.Step(`^Docker and the cloche-dra image are available$`, lockdownDockerAvailable)
	ctx.Step(`^a DRA project with a regular file, a dangling symlink in a nested data folder and a symlink pointing outside the workspace$`, lockdownRealProject)
	ctx.Step(`^a locked DRA container is started on the project$`, lockdownStartRealContainer)
	ctx.Step(`^the container command exits with status (\d+)$`, lockdownContainerExit)
	ctx.Step(`^the regular file and the dangling symlink are owned by root$`, lockdownRealRootOwned)
	ctx.Step(`^the agent user cannot write to the regular file$`, lockdownAgentCannotWrite)
	ctx.Step(`^the agent user cannot replace the dangling symlink$`, lockdownAgentCannotReplaceLink)
	ctx.Step(`^the outward symlink's target keeps its original owner and mode$`, lockdownOutwardTargetUntouched)
}

func lockdownProjectWithRegularFile() error       { return godog.ErrPending } // pending: L1
func lockdownProjectDanglingSymlink(string) error { return godog.ErrPending } // pending: L1
func lockdownStepFails() error                    { return godog.ErrPending } // pending: L1
func lockdownRuns() error                         { return godog.ErrPending } // pending: L1
func lockdownSucceeds() error                     { return godog.ErrPending } // pending: L1
func lockdownExitsWith(int) error                 { return godog.ErrPending } // pending: L1
func lockdownAgentStarted() error                 { return godog.ErrPending } // pending: L1
func lockdownAgentNotStarted() error              { return godog.ErrPending } // pending: L1
func lockdownChownOnLinkItself(string) error      { return godog.ErrPending } // pending: L1
func lockdownNoChmodOnLinks() error               { return godog.ErrPending } // pending: L1
func lockdownTreeRootOwned() error                { return godog.ErrPending } // pending: L1
func lockdownTreeNonWritable() error              { return godog.ErrPending } // pending: L1
func lockdownDockerAvailable() error              { return godog.ErrPending } // pending: L2
func lockdownRealProject() error                  { return godog.ErrPending } // pending: L2
func lockdownStartRealContainer() error           { return godog.ErrPending } // pending: L2
func lockdownContainerExit(int) error             { return godog.ErrPending } // pending: L2
func lockdownRealRootOwned() error                { return godog.ErrPending } // pending: L2
func lockdownAgentCannotWrite() error             { return godog.ErrPending } // pending: L2
func lockdownAgentCannotReplaceLink() error       { return godog.ErrPending } // pending: L2
func lockdownOutwardTargetUntouched() error       { return godog.ErrPending } // pending: L2
