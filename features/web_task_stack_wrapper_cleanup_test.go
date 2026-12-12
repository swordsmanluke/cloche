package features_test

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initWebTaskStackWrapperCleanupScenarios) }

type stackWrapperCleanupWorld struct {
	root    string
	tracked map[string]bool
	out     string
	err     error
}

func (w *stackWrapperCleanupWorld) loadTracked() error {
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return fmt.Errorf("locating repo root: %w", err)
	}
	w.root = strings.TrimSpace(string(top))
	cmd := exec.Command("git", "ls-files")
	cmd.Dir = w.root
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	w.tracked = map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		w.tracked[l] = true
	}
	return nil
}

func (w *stackWrapperCleanupWorld) noTracked(p string) error {
	if w.tracked[p] {
		return fmt.Errorf("%s is still tracked", p)
	}
	return nil
}

func (w *stackWrapperCleanupWorld) hasTracked(p string) error {
	if !w.tracked[p] {
		return fmt.Errorf("%s is not tracked", p)
	}
	return nil
}

func (w *stackWrapperCleanupWorld) run(command string) error {
	args := strings.Fields(command)
	if len(args) == 0 {
		return fmt.Errorf("empty command")
	}
	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return err
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = strings.TrimSpace(string(top))
	out, err := cmd.CombinedOutput()
	w.out, w.err = string(out), err
	return nil
}

func (w *stackWrapperCleanupWorld) succeeds() error {
	if w.err != nil {
		return fmt.Errorf("command failed: %v\n%s", w.err, w.out)
	}
	return nil
}

func initWebTaskStackWrapperCleanupScenarios(ctx *godog.ScenarioContext) {
	w := &stackWrapperCleanupWorld{}
	ctx.Step(`^the tracked files of the cloche repository for the stack-wrapper cleanup$`, w.loadTracked)
	ctx.Step(`^the stack-wrapper cleanup finds no tracked "([^"]*)"$`, w.noTracked)
	ctx.Step(`^the stack-wrapper cleanup finds a tracked "([^"]*)"$`, w.hasTracked)
	ctx.Step(`^the stack-wrapper cleanup runs "([^"]*)"$`, w.run)
	ctx.Step(`^the stack-wrapper cleanup command succeeds$`, w.succeeds)
}
