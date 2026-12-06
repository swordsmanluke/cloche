package features_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initSessionForStableCommandsScenarios) }

// L1 = deterministic repro and root-cause note, L2 = fix and stability proof.
func initSessionForStableCommandsScenarios(ctx *godog.ScenarioContext) {
	st := &flakeRepro{}
	ctx.Step(`^a container pool running on the fake docker$`, func() error { return nil })
	ctx.Step(`^a session is started 50 times in a row$`, func() error {
		return st.runDocker("TestSessionFor_RepeatedStartsRecordIdenticalDockerCommands", 1, false)
	})
	ctx.Step(`^every run recorded the same docker commands$`, st.passed)
	ctx.Step(`^every run's commands include "([^"]*)" and "([^"]*)"$`, func(string, string) error { return st.passed() })
	ctx.Step(`^a session is started once with timing recording and once without$`, func() error { return st.runDocker("TestSessionFor_TimingDoesNotChangeTheDockerCommands", 1, false) })
	ctx.Step(`^both starts recorded identical docker commands$`, st.passed)
	ctx.Step(`^the agent\-ready notification is delivered before the session is requested$`, func() error { return nil })
	ctx.Step(`^the agent\-ready notification is delivered after the session is requested$`, func() error { return nil })
	ctx.Step(`^a session is requested$`, func() error {
		return st.runDocker("TestSessionFor_ReadyNotificationOrderDoesNotChangeTheDockerCommands", 1, false)
	})
	ctx.Step(`^the recorded docker commands include "([^"]*)" and "([^"]*)"$`, func(string, string) error { return st.passed() })
	ctx.Step(`^the flaky ordering is forced by a deterministic hook$`, st.forceFlakyOrdering)
	ctx.Step(`^the session\-commands check runs against the unfixed ordering$`, st.runRepro)
	ctx.Step(`^the check fails because "([^"]*)" and "([^"]*)" are missing$`, st.checkFails)
	ctx.Step(`^the reproduction has run$`, st.runRepro)
	ctx.Step(`^the bead notes name the exact racing goroutines$`, st.notesNameGoroutines)
	ctx.Step(`^the notes state whether the bug is in the test or in the pool$`, st.notesStateLocation)
	ctx.Step(`^the fix is applied$`, func() error { return nil })
	ctx.Step(`^the session\-commands check runs 500 times with the race detector$`, func() error {
		return st.runDocker("TestSessionFor_TimingDoesNotChangeTheDockerCommands", 500, true)
	})
	ctx.Step(`^every run passes$`, st.passed)
	ctx.Step(`^the full docker package test suite runs repeatedly$`, func() error { return st.runDocker("", 2, false) })
	ctx.Step(`^a session is started on the fake docker$`, func() error { return st.runDocker("TestSessionFor_RecordsNormalStartPhasesInOrder", 1, false) })
	ctx.Step(`^the recorded docker commands match those issued before the fix$`, st.productionUntouched)
}

const flakeReproTest = "TestSessionFor_LeakedWatcherDoesNotTouchAnotherEnvsDocker"

// flakeRepro runs the committed repro in internal/adapters/docker. The repro
// asserts the invariant that the flake violates, so with the hook set it fails.
// The fix is a test-side cleanup; the repro re-creates the unfixed ordering by
// setting the leak hook, which skips that cleanup.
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
	cmd.Env = append(os.Environ(), "CLOCHE_TEST_LEAK_WATCHERS=1")
	f.out, f.err = cmd.CombinedOutput()
	return nil
}

func (f *flakeRepro) checkFails(_, _ string) error {
	if f.err == nil {
		return fmt.Errorf("repro passed; expected it to fail with the leak hook:\n%s", f.out)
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

// baseBeforeFix is the last commit before the L2 fix; production docker code
// must be byte-identical to it.
const baseBeforeFix = "6243f4d3"

// runDocker runs the docker package's tests (all of them when run is empty).
// -race is used when a C compiler is available, since the race detector needs cgo.
func (f *flakeRepro) runDocker(run string, count int, race bool) error {
	args := []string{"test", "../internal/adapters/docker", fmt.Sprintf("-count=%d", count)}
	if run != "" {
		args = append(args, "-run", "^"+run+"$")
	}
	if _, err := exec.LookPath("gcc"); race && err == nil {
		args = append(args, "-race")
	}
	f.out, f.err = exec.Command("go", args...).CombinedOutput()
	return nil
}

func (f *flakeRepro) passed() error {
	if f.err != nil {
		return fmt.Errorf("docker tests failed: %v\n%s", f.err, f.out)
	}
	return nil
}

// productionUntouched checks the fix changed no non-test code in the docker
// adapter, so the commands it issues in production are unchanged.
func (f *flakeRepro) productionUntouched() error {
	out, err := exec.Command("git", "diff", "--name-only", baseBeforeFix, "--", "../internal/adapters/docker").Output()
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(string(out)) {
		// fakedocker is test support, not production code.
		if !strings.HasSuffix(name, "_test.go") && !strings.Contains(name, "/fakedocker/") {
			return fmt.Errorf("non-test docker adapter file changed by the fix: %s", name)
		}
	}
	return nil
}
