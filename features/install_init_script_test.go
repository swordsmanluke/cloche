package features_test

import "github.com/cucumber/godog"

// BDD contract for wrapped_cloche-0jz: make install registers cloched to start
// on boot (systemd or init.d), skippable via NO_INIT_SCRIPT=1, never fails.
//
// Every step is pending until its layer lands:
//   L1 - make install surface, opt-out, messages, never-fail (dry-run backend)
//   L2 - real unit/init.d install + enable, restart via the service manager

func init() { registerScenarios(initInstallInitScriptScenarios) }

func initInstallInitScriptScenarios(ctx *godog.ScenarioContext) {
	// --- Given ---
	ctx.Step(`^a systemd host with no cloched service installed$`, installSystemdHostNoUnit)
	ctx.Step(`^a non-systemd host with no cloched service installed$`, installInitdHostNoUnit)
	ctx.Step(`^a systemd host with an existing "([^"]*)"$`, installSystemdHostExistingUnit)
	ctx.Step(`^a systemd host with cloched\.service installed and cloched running under it$`, installSystemdHostUnitRunning)
	ctx.Step(`^the installing user can sudo$`, installUserCanSudo)
	ctx.Step(`^sudo is denied at the password prompt$`, installSudoDenied)
	ctx.Step(`^sudo is not on the PATH$`, installSudoAbsent)
	ctx.Step(`^enabling the cloched service fails$`, installEnableFails)

	// --- When ---
	ctx.Step(`^the installing user runs "([^"]*)"$`, installUserRuns)
	ctx.Step(`^the reader opens docs/INSTALL\.md$`, installReaderOpensDocs)

	// --- Then ---
	ctx.Step(`^make install exits 0 with the cloche binaries installed$`, installExitsZeroWithBinaries)
	ctx.Step(`^sudo is first requested after the binaries are installed$`, installSudoRequestedAfterBinaries)
	ctx.Step(`^sudo is never requested$`, installSudoNeverRequested)
	ctx.Step(`^"([^"]*)" is installed and enabled to start on boot$`, installUnitInstalledAndEnabled)
	ctx.Step(`^"([^"]*)" is installed, executable and enabled to start on boot$`, installInitdScriptInstalledAndEnabled)
	ctx.Step(`^"([^"]*)" is byte-for-byte unchanged$`, installUnitUnchanged)
	ctx.Step(`^the make install output names "([^"]*)" as the boot mechanism$`, installOutputNamesMechanism)
	ctx.Step(`^the cloched service runs as the installing user, not root$`, installServiceRunsAsUser)
	ctx.Step(`^the cloched service uses the installing user's HOME and PATH$`, installServiceUsesUserEnv)
	ctx.Step(`^the make install output says the cloched service is already installed and left untouched$`, installOutputSaysUntouched)
	ctx.Step(`^the make install output has one line saying the init script step was skipped$`, installOutputSaysSkipped)
	ctx.Step(`^no cloched service file is written or changed$`, installNoServiceFileWritten)
	ctx.Step(`^the make install output has a WARNING naming "([^"]*)" as not installed$`, installOutputWarnsNotInstalled)
	ctx.Step(`^the cloched daemon is running as it was started before this feature$`, installDaemonStartedViaNohup)
	ctx.Step(`^cloched was stopped and started through the service manager$`, installRestartedViaServiceManager)
	ctx.Step(`^exactly one cloched process is running afterwards$`, installExactlyOneCloched)
	ctx.Step(`^it describes registering cloched to start on boot during make install$`, installDocsDescribeStep)
	ctx.Step(`^it documents the NO_INIT_SCRIPT=1 opt-out$`, installDocsDescribeOptOut)
}

// --- Given ---

func installSystemdHostNoUnit() error {
	return godog.ErrPending // pending: L1
}

func installInitdHostNoUnit() error {
	return godog.ErrPending // pending: L1
}

func installSystemdHostExistingUnit(path string) error {
	return godog.ErrPending // pending: L1
}

func installSystemdHostUnitRunning() error {
	return godog.ErrPending // pending: L2
}

func installUserCanSudo() error {
	return godog.ErrPending // pending: L1
}

func installSudoDenied() error {
	return godog.ErrPending // pending: L1
}

func installSudoAbsent() error {
	return godog.ErrPending // pending: L1
}

func installEnableFails() error {
	return godog.ErrPending // pending: L2
}

// --- When ---

func installUserRuns(cmd string) error {
	return godog.ErrPending // pending: L1
}

func installReaderOpensDocs() error {
	return godog.ErrPending // pending: L1
}

// --- Then ---

func installExitsZeroWithBinaries() error {
	return godog.ErrPending // pending: L1
}

func installSudoRequestedAfterBinaries() error {
	return godog.ErrPending // pending: L1
}

func installSudoNeverRequested() error {
	return godog.ErrPending // pending: L1
}

func installUnitInstalledAndEnabled(path string) error {
	return godog.ErrPending // pending: L2
}

func installInitdScriptInstalledAndEnabled(path string) error {
	return godog.ErrPending // pending: L2
}

func installUnitUnchanged(path string) error {
	return godog.ErrPending // pending: L1
}

func installOutputNamesMechanism(mechanism string) error {
	return godog.ErrPending // pending: L1
}

func installServiceRunsAsUser() error {
	return godog.ErrPending // pending: L1
}

func installServiceUsesUserEnv() error {
	return godog.ErrPending // pending: L1
}

func installOutputSaysUntouched() error {
	return godog.ErrPending // pending: L1
}

func installOutputSaysSkipped() error {
	return godog.ErrPending // pending: L1
}

func installNoServiceFileWritten() error {
	return godog.ErrPending // pending: L1
}

func installOutputWarnsNotInstalled(path string) error {
	return godog.ErrPending // pending: L1
}

func installDaemonStartedViaNohup() error {
	return godog.ErrPending // pending: L1
}

func installRestartedViaServiceManager() error {
	return godog.ErrPending // pending: L2
}

func installExactlyOneCloched() error {
	return godog.ErrPending // pending: L2
}

func installDocsDescribeStep() error {
	return godog.ErrPending // pending: L1
}

func installDocsDescribeOptOut() error {
	return godog.ErrPending // pending: L1
}
