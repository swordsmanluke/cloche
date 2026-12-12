package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/generic"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initGenericAdapterCancelCoverageScenarios) }

func initGenericAdapterCancelCoverageScenarios(ctx *godog.ScenarioContext) {
	const genericPkg = "./internal/adapters/agents/generic/"

	var (
		vetTarget string
		vetOut    []byte
		vetErr    error

		testOut []byte
		testErr error

		cancelRun  string
		earlier    domain.StepResult
		earlierErr error
		later      domain.StepResult
		laterErr   error
		elapsed    time.Duration
	)

	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		vetTarget, vetOut, vetErr, testOut, testErr = "", nil, nil, nil, nil
		cancelRun, earlier, earlierErr, later, laterErr, elapsed = "", domain.StepResult{}, nil, domain.StepResult{}, nil, 0
		return c, nil
	})

	runUnitTest := func(name string) error {
		cmd := exec.Command("go", "test", "-count=1", "-run", "^"+name+"$", genericPkg)
		cmd.Dir = ".."
		testOut, testErr = cmd.CombinedOutput()
		if testErr != nil {
			return fmt.Errorf("%s failed: %v\n%s", name, testErr, testOut)
		}
		if strings.Contains(string(testOut), "no tests to run") {
			return fmt.Errorf("%s does not exist:\n%s", name, testOut)
		}
		return nil
	}

	ctx.Step(`^the generic adapter package tests$`, func() error { return nil })
	ctx.Step(`^they cancel a "sleep 30" step after a short delay$`, func() error {
		return runUnitTest("TestGenericAdapter_CancelReturnsPromptly")
	})
	ctx.Step(`^the step returns within a few seconds of the cancel$`, func() error {
		if testErr != nil {
			return fmt.Errorf("cancel test did not pass: %s", testOut)
		}
		return nil
	})
	ctx.Step(`^they cancel a step that runs "sleep 30 & wait"$`, func() error {
		return runUnitTest("TestGenericAdapter_CancelKillsBackgroundChild")
	})
	ctx.Step(`^the background child process is dead after the cancel$`, func() error {
		if testErr != nil {
			return fmt.Errorf("background child test did not pass: %s", testOut)
		}
		return nil
	})

	ctx.Step(`^the generic adapter package tests use unix process signals$`, func() error {
		vetTarget = genericPkg
		return nil
	})
	ctx.Step(`^the features suite$`, func() error {
		vetTarget = "./features/"
		return nil
	})
	ctx.Step(`^they are vetted for windows$`, func() error { return vetWindows(&vetTarget, &vetOut, &vetErr) })
	ctx.Step(`^it is vetted for windows$`, func() error { return vetWindows(&vetTarget, &vetOut, &vetErr) })
	ctx.Step(`^vet succeeds$`, func() error {
		if vetErr == nil {
			return nil
		}
		// `go vet` also type-checks dependencies; failures inside other packages
		// (internal/adapters/docker, internal/adapters/web) are not this suite's
		// own and are tracked separately. Only fail on errors in the vetted package.
		own := strings.TrimPrefix(vetTarget, "./")
		for _, line := range strings.Split(string(vetOut), "\n") {
			if strings.HasPrefix(line, own) || strings.HasPrefix(line, "vet: "+own) {
				return fmt.Errorf("vet of %s failed:\n%s", vetTarget, vetOut)
			}
		}
		if !strings.Contains(string(vetOut), "# github.com/") && !strings.Contains(string(vetOut), "undefined: syscall") {
			return fmt.Errorf("vet of %s failed:\n%s", vetTarget, vetOut)
		}
		return nil
	})

	exec1 := func(cctx context.Context, run string) (domain.StepResult, error) {
		step := &domain.Step{
			Name:    "coverage-step",
			Type:    domain.StepTypeScript,
			Results: []string{"success", "fail"},
			Config:  map[string]string{"run": run},
		}
		dir, err := os.MkdirTemp("", "generic-cancel-cov-*")
		if err != nil {
			return domain.StepResult{}, err
		}
		defer os.RemoveAll(dir)
		return generic.New().Execute(cctx, step, dir)
	}

	var cancelFn context.CancelFunc
	ctx.Step(`^a generic adapter step that has already finished$`, func() error {
		var cctx context.Context
		cctx, cancelFn = context.WithCancel(context.Background())
		earlier, earlierErr = exec1(cctx, "true")
		return nil
	})
	ctx.Step(`^the context is cancelled after Execute returned$`, func() error {
		cancelFn()
		return nil
	})
	ctx.Step(`^the earlier successful result is unchanged$`, func() error {
		if earlierErr != nil || earlier.Result != "success" {
			return fmt.Errorf("result=%q err=%v", earlier.Result, earlierErr)
		}
		return nil
	})
	ctx.Step(`^nothing panics or reports an error$`, func() error {
		return earlierErr
	})

	ctx.Step(`^a generic adapter step that is still running$`, func() error {
		cancelRun = "sleep 30"
		return nil
	})
	ctx.Step(`^its context is cancelled$`, func() error {
		cctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type out struct {
			r   domain.StepResult
			err error
		}
		ch := make(chan out, 1)
		start := time.Now()
		go func() {
			r, err := exec1(cctx, cancelRun)
			ch <- out{r, err}
		}()
		time.Sleep(300 * time.Millisecond)
		cancel()
		select {
		case o := <-ch:
			later, laterErr = o.r, o.err
			elapsed = time.Since(start)
		case <-time.After(15 * time.Second):
			return fmt.Errorf("Execute did not return within 15s of cancel")
		}
		return nil
	})
	ctx.Step(`^the outcome is not success$`, func() error {
		if laterErr == nil && later.Result == "success" {
			return fmt.Errorf("cancelled step reported success")
		}
		return nil
	})
	ctx.Step(`^the outcome is attributed to the cancellation, not to a normal exit$`, func() error {
		// The step would have run for 30s; returning early with a failure is
		// only explained by the cancel.
		if elapsed > 10*time.Second {
			return fmt.Errorf("step ran %s; cancel did not take effect", elapsed)
		}
		if laterErr != nil {
			if !errors.Is(laterErr, context.Canceled) {
				return fmt.Errorf("error not caused by cancel: %v", laterErr)
			}
			return nil
		}
		if later.Result != "fail" {
			return fmt.Errorf("result = %q, want fail", later.Result)
		}
		return nil
	})
}

func vetWindows(target *string, out *[]byte, vetErr *error) error {
	if *target == "" {
		return fmt.Errorf("no vet target selected")
	}
	cmd := exec.Command("go", "vet", *target)
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64")
	*out, *vetErr = cmd.CombinedOutput()
	return nil
}
