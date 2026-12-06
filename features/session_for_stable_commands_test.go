package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initSessionForStableCommandsScenarios) }

// All steps are pending until the owning layer implements them:
// L1 = deterministic repro and root-cause note, L2 = fix and stability proof.
func initSessionForStableCommandsScenarios(ctx *godog.ScenarioContext) {
	st := &flakeRepro{}
	ctx.Step(`^a container pool running on the fake docker$`, func() error { return godog.ErrPending })                                // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^a session is started 50 times in a row$`, func() error { return godog.ErrPending })                                     // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^every run recorded the same docker commands$`, func() error { return godog.ErrPending })                                // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^every run's commands include "([^"]*)" and "([^"]*)"$`, func(string, string) error { return godog.ErrPending })         // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^a session is started once with timing recording and once without$`, func() error { return godog.ErrPending })           // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^both starts recorded identical docker commands$`, func() error { return godog.ErrPending })                             // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^the agent\-ready notification is delivered before the session is requested$`, func() error { return godog.ErrPending }) // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^a session is requested$`, func() error { return godog.ErrPending })                                                     // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^the recorded docker commands include "([^"]*)" and "([^"]*)"$`, func(string, string) error { return godog.ErrPending }) // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^the agent\-ready notification is delivered after the session is requested$`, func() error { return godog.ErrPending })  // pending: L2 (retagged from L1: asserts fixed behaviour; L1 ships only the repro)
	ctx.Step(`^the flaky ordering is forced by a deterministic hook$`, st.forceFlakyOrdering)
	ctx.Step(`^the session\-commands check runs against the unfixed ordering$`, st.runRepro)
	ctx.Step(`^the check fails because "([^"]*)" and "([^"]*)" are missing$`, st.checkFails)
	ctx.Step(`^the reproduction has run$`, st.runRepro)
	ctx.Step(`^the bead notes name the exact racing goroutines$`, st.notesNameGoroutines)
	ctx.Step(`^the notes state whether the bug is in the test or in the pool$`, st.notesStateLocation)
	ctx.Step(`^the fix is applied$`, func() error { return godog.ErrPending })                                                // pending: L2
	ctx.Step(`^the session\-commands check runs 500 times with the race detector$`, func() error { return godog.ErrPending }) // pending: L2
	ctx.Step(`^every run passes$`, func() error { return godog.ErrPending })                                                  // pending: L2
	ctx.Step(`^the full docker package test suite runs repeatedly$`, func() error { return godog.ErrPending })                // pending: L2
	ctx.Step(`^a session is started on the fake docker$`, func() error { return godog.ErrPending })                           // pending: L2
	ctx.Step(`^the recorded docker commands match those issued before the fix$`, func() error { return godog.ErrPending })    // pending: L2
}

const flakeReproTest = "TestSessionFor_LeakedWatcherDoesNotTouchAnotherEnvsDocker"

// flakeRepro runs the committed repro in internal/adapters/docker. The repro
// asserts the invariant that the flake violates, so on unfixed code it fails.
// TODO(L2): once the fix lands, flip checkFails to expect a pass.
type flakeRepro struct {
	out []byte
	err error
	ran bool
}

func (f *flakeRepro) forceFlakyOrdering() error { return nil } // the repro itself leaks the watcher

func (f *flakeRepro) runRepro() error {
	if f.ran {
		return nil
	}
	f.ran = true
	cmd := exec.Command("go", "test", "../internal/adapters/docker", "-run", "^"+flakeReproTest+"$", "-count=1")
	f.out, f.err = cmd.CombinedOutput()
	return nil
}

func (f *flakeRepro) checkFails(_, _ string) error {
	if f.err == nil {
		return fmt.Errorf("repro passed; expected it to fail on unfixed code:\n%s", f.out)
	}
	if !strings.Contains(string(f.out), "leaked into this env") {
		return fmt.Errorf("repro failed for another reason:\n%s", f.out)
	}
	return nil
}

func reproSource() (string, error) {
	b, err := os.ReadFile("../internal/adapters/docker/start_timings_test.go")
	return string(b), err
}

func (f *flakeRepro) notesNameGoroutines() error {
	src, err := reproSource()
	if err != nil {
		return err
	}
	for _, w := range []string{"watchExit", "SessionFor", "exitGrace"} {
		if !strings.Contains(src, w) {
			return fmt.Errorf("root-cause note does not mention %s", w)
		}
	}
	return nil
}

func (f *flakeRepro) notesStateLocation() error {
	src, err := reproSource()
	if err != nil {
		return err
	}
	if !strings.Contains(src, "The bug is in the tests") {
		return fmt.Errorf("root-cause note does not say whether the bug is in the test or the pool")
	}
	return nil
}
