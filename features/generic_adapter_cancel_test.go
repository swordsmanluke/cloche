//go:build !windows

package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/generic"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initGenericAdapterCancelScenarios) }

func initGenericAdapterCancelScenarios(ctx *godog.ScenarioContext) {
	var (
		run       string
		workDir   string
		pidFile   string
		elapsed   time.Duration
		cancelled bool
		result    domain.StepResult
		execErr   error
		// cancelStep cancels the context of the most recent execute call.
		cancelStep context.CancelFunc
	)

	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		run, pidFile, elapsed, cancelled, result, execErr = "", "", 0, false, domain.StepResult{}, nil
		var err error
		workDir, err = os.MkdirTemp("", "generic-cancel-*")
		return c, err
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if pidFile != "" {
			if pid := readPid(pidFile); pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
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
		start := time.Now()
		go func() {
			r, err := generic.New().Execute(cctx, step, workDir)
			ch <- out{r, err}
		}()
		if cancelAfter >= 0 {
			time.Sleep(cancelAfter)
			cancel()
			cancelled = true
		}
		select {
		case o := <-ch:
			result, execErr = o.r, o.err
			elapsed = time.Since(start)
		case <-time.After(15 * time.Second):
			return fmt.Errorf("Execute did not return within 15s")
		}
		return nil
	}

	ctx.Step(`^a generic adapter step that runs "([^"]*)"$`, func(cmd string) error {
		run = cmd
		return nil
	})
	ctx.Step(`^a generic adapter step whose shell spawns a background sleeper$`, func() error {
		pidFile = filepath.Join(workDir, "sleeper.pid")
		run = fmt.Sprintf("sleep 30 & echo $! > %q; wait", pidFile)
		return nil
	})
	ctx.Step(`^a generic adapter step that finishes immediately$`, func() error {
		run = "true"
		return nil
	})
	ctx.Step(`^the step's context is cancelled after it has started$`, func() error {
		return execute(500 * time.Millisecond)
	})
	ctx.Step(`^the step's context is cancelled after it has exited$`, func() error {
		if err := execute(-1); err != nil {
			return err
		}
		// Execute has already returned; cancelling now must be harmless.
		cancelStep()
		cancelled = true
		return nil
	})
	ctx.Step(`^the step runs to completion$`, func() error { return execute(-1) })
	ctx.Step(`^Execute returns within a few seconds$`, func() error {
		if elapsed > 5*time.Second {
			return fmt.Errorf("Execute took %s", elapsed)
		}
		return nil
	})
	ctx.Step(`^Execute reports a cancellation outcome$`, func() error {
		if !cancelled {
			return fmt.Errorf("context was not cancelled")
		}
		// A killed shell surfaces as an ExitError (result "fail") or, if the
		// context error wins, as a context.Canceled-wrapping error.
		if execErr != nil {
			if !errors.Is(execErr, context.Canceled) {
				return fmt.Errorf("unexpected error for cancelled step: %v", execErr)
			}
			return nil
		}
		if result.Result != "fail" {
			return fmt.Errorf("cancelled step result = %q, want %q", result.Result, "fail")
		}
		return nil
	})
	ctx.Step(`^the background sleeper process is no longer running$`, func() error {
		pid := readPid(pidFile)
		if pid <= 0 {
			return fmt.Errorf("sleeper pid file missing or invalid")
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if !processAlive(pid) {
				return nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return fmt.Errorf("sleeper process %d still running", pid)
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
	ctx.Step(`^Execute succeeds with output containing "([^"]*)"$`, func(want string) error {
		if execErr != nil || result.Result != "success" {
			return fmt.Errorf("result=%q err=%v", result.Result, execErr)
		}
		data, err := os.ReadFile(filepath.Join(workDir, ".cloche", "output", "feature-step.log"))
		if err != nil {
			return err
		}
		if !strings.Contains(string(data), want) {
			return fmt.Errorf("output %q does not contain %q", data, want)
		}
		return nil
	})

	var buildOut []byte
	var buildErr error
	ctx.Step(`^the generic adapter package is cross-compiled for windows$`, func() error {
		cmd := exec.Command("go", "build", "-o", os.DevNull, "github.com/swordsmanluke/cloche/internal/adapters/agents/generic")
		cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64")
		buildOut, buildErr = cmd.CombinedOutput()
		return nil
	})
	ctx.Step(`^the build succeeds$`, func() error {
		if buildErr != nil {
			return fmt.Errorf("build failed: %v\n%s", buildErr, buildOut)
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
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		if i := strings.LastIndex(string(data), ") "); i >= 0 && strings.HasPrefix(string(data)[i+2:], "Z") {
			return false
		}
	}
	return true
}
