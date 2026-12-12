package features_test

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initWebTaskStackHelpersRemovalScenarios) }

type taskStackHelpersWorld struct {
	files []string
}

func (w *taskStackHelpersWorld) track(pathspecs ...string) error {
	out, err := gitOut(append([]string{"ls-files", "--"}, pathspecs...)...)
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	w.files = strings.Fields(out)
	return nil
}

func (w *taskStackHelpersWorld) noWrapperFiles() error {
	if err := w.track("features"); err != nil {
		return err
	}
	if len(w.files) == 0 {
		return fmt.Errorf("no tracked files under features/")
	}
	for _, f := range w.files {
		base := path.Base(f)
		if base == "web_task_stack_helpers.feature" || base == "web_task_stack_helpers_test.go" {
			return fmt.Errorf("wrapper file is still tracked: %s", f)
		}
	}
	return nil
}

func (w *taskStackHelpersWorld) trackedStepDefs() error {
	if err := w.track("features/*_test.go"); err != nil {
		return err
	}
	if len(w.files) == 0 {
		return fmt.Errorf("no tracked step definition files found")
	}
	return nil
}

var (
	reExecGoTest = regexp.MustCompile(`"go",\s*"test"`)
	reWebPkg     = regexp.MustCompile(`\./internal/adapters/web\b`)
	rePassGrep   = regexp.MustCompile(`--- PASS`)
)

func (w *taskStackHelpersWorld) noGoTestGreps() error {
	for _, f := range w.files {
		b, err := os.ReadFile(path.Join("..", f))
		if err != nil {
			return err
		}
		s := string(b)
		if reExecGoTest.MatchString(s) && reWebPkg.MatchString(s) && rePassGrep.MatchString(s) {
			return fmt.Errorf("%s runs go test on the web adapter package and greps for PASS lines", f)
		}
	}
	return nil
}

func (w *taskStackHelpersWorld) trackedWebTests() error {
	return w.track("internal/adapters/web/*_test.go")
}

const taskStackHelpersTestFile = "internal/adapters/web/handler_task_stack_helpers_test.go"

func (w *taskStackHelpersWorld) helpersFileTracked() error {
	for _, f := range w.files {
		if f == taskStackHelpersTestFile {
			return nil
		}
	}
	return fmt.Errorf("%s is not tracked", taskStackHelpersTestFile)
}

func (w *taskStackHelpersWorld) definesHelperTests() error {
	b, err := os.ReadFile(path.Join("..", taskStackHelpersTestFile))
	if err != nil {
		return err
	}
	for _, name := range []string{"TestAttemptNumber", "TestTaskDisplayTitle", "TestRunRepositories", "TestRepositoriesForRun", "TestRunStartTime", "TestCurrentStepStart"} {
		if !regexp.MustCompile(`(?m)^func ` + name + `\(t \*testing\.T\)`).Match(b) {
			return fmt.Errorf("%s does not define %s", taskStackHelpersTestFile, name)
		}
	}
	return nil
}

func initWebTaskStackHelpersRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &taskStackHelpersWorld{}
	ctx.Step(`^the repository's tracked files$`, func() error { return w.track("features") })
	ctx.Step(`^no tracked file is the task-stack helpers feature or its step definitions in features$`, w.noWrapperFiles)
	ctx.Step(`^the repository's tracked feature step definitions$`, w.trackedStepDefs)
	ctx.Step(`^none of them runs go test on the web adapter package and greps for PASS lines$`, w.noGoTestGreps)
	ctx.Step(`^the repository's tracked web adapter test files$`, w.trackedWebTests)
	ctx.Step(`^the task-stack helpers unit test file is tracked$`, w.helpersFileTracked)
	ctx.Step(`^it defines the tests for attempt number, display title, run repositories, repositories for run, run start time and current step start$`, w.definesHelperTests)
}
