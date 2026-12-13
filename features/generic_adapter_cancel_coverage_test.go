package features_test

import (
	"context"
	"fmt"
	"os"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/generic"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initGenericAdapterCancelCoverageScenarios) }

func initGenericAdapterCancelCoverageScenarios(ctx *godog.ScenarioContext) {
	const genericPkg = "./internal/adapters/agents/generic/"

	var (
		earlier    domain.StepResult
		earlierErr error
	)

	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		earlier, earlierErr = domain.StepResult{}, nil
		return c, nil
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

}
