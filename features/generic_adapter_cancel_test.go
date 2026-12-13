//go:build !windows

package features_test

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/generic"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initGenericAdapterCancelScenarios) }

func initGenericAdapterCancelScenarios(ctx *godog.ScenarioContext) {
	var (
		run     string
		workDir string
		pidFile string
		result  domain.StepResult
		execErr error
		// cancelStep cancels the context of the most recent execute call.
		cancelStep context.CancelFunc
	)

	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		run, pidFile, result, execErr = "", "", domain.StepResult{}, nil
		var err error
		workDir, err = os.MkdirTemp("", "generic-cancel-*")
		return c, err
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if pidFile != "" {
			if pid := readPid(pidFile); pid > 0 {
				killPID(pid)
			}
		}
		_ = os.RemoveAll(workDir)
		return c, nil
	})

	execute := func(cancelAfter time.Duration) error {
		step := &domain.Step{
			Name:    "feature-step",
			Type:    domain.StepTypeScript,
			Results: []string{"success", "fail"},
			Config:  map[string]string{"run": run},
		}
		cctx, cancel := context.WithCancel(context.Background())
		cancelStep = cancel
		defer cancel()
		type out struct {
			r   domain.StepResult
			err error
		}
		ch := make(chan out, 1)
		_ = time.Now()
		go func() {
			r, err := generic.New().Execute(cctx, step, workDir)
			ch <- out{r, err}
		}()
		if cancelAfter >= 0 {
			time.Sleep(cancelAfter)
			cancel()
		}
		select {
		case o := <-ch:
			result, execErr = o.r, o.err
		case <-time.After(15 * time.Second):
			return fmt.Errorf("Execute did not return within 15s")
		}
		return nil
	}

	ctx.Step(`^a generic adapter step that finishes immediately$`, func() error {
		run = "true"
		return nil
	})
	ctx.Step(`^the step's context is cancelled after it has exited$`, func() error {
		if err := execute(-1); err != nil {
			return err
		}
		// Execute has already returned; cancelling now must be harmless.
		cancelStep()
		return nil
	})
	ctx.Step(`^no "([^"]*)" error is reported$`, func(msg string) error {
		if execErr != nil {
			return fmt.Errorf("unexpected error (%s): %v", msg, execErr)
		}
		if result.Result != "success" {
			return fmt.Errorf("result = %q, want success", result.Result)
		}
		return nil
	})

}

func readPid(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

// processAlive reports whether pid is running (a zombie counts as dead).
func processAlive(pid int) bool {
	if !pidExists(pid) {
		return false
	}
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		if i := strings.LastIndex(string(data), ") "); i >= 0 && strings.HasPrefix(string(data)[i+2:], "Z") {
			return false
		}
	}
	return true
}
