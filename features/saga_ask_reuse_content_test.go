package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initSagaAskReuseContentScenarios) }

func initSagaAskReuseContentScenarios(ctx *godog.ScenarioContext) {
	w := &docsWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = docsWorld{}
		if err := w.setup(); err != nil {
			return c, err
		}
		return c, w.fresh()
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		os.RemoveAll(w.dir)
		return c, nil
	})

	attempt := func(n string) { w.extraEnv = []string{"CLOCHE_TASK_ID=rc-1", "CLOCHE_ATTEMPT_ID=" + n} }
	ask := func(n string) error {
		attempt(n)
		w.args = []string{"--reuse"}
		return w.call("ask.sh")
	}
	firstAsk := func(doc, att bool) error {
		if doc {
			w.q(0)["docs"] = []any{docsQDoc}
		}
		if att {
			w.q(0)["attach"] = docsAttach
		}
		if err := w.createFiles(docsQDoc, docsAttach); err != nil {
			return err
		}
		if err := ask("a1"); err != nil {
			return err
		}
		if w.rc != nil {
			return fmt.Errorf("first ask failed: %s", w.out)
		}
		return os.Remove(filepath.Join(w.dir, "state", "log"))
	}
	edit := func(p string) error {
		return os.WriteFile(filepath.Join(w.dir, p), []byte("EDITED "+p), 0o644)
	}

	ctx.Step(`^a reusecontent task whose first attempt asked with --reuse a question file naming a doc$`,
		func() error { return firstAsk(true, false) })
	ctx.Step(`^a reusecontent task whose first attempt asked with --reuse a question file naming an attachment$`,
		func() error { return firstAsk(false, true) })
	ctx.Step(`^a reusecontent task whose first attempt asked with --reuse a question file naming a doc and an attachment$`,
		func() error { return firstAsk(true, true) })
	ctx.Step(`^the reusecontent doc is edited and a later attempt asks --reuse with the identical question file$`,
		func() error {
			if err := edit(docsQDoc); err != nil {
				return err
			}
			return ask("a2")
		})
	ctx.Step(`^the reusecontent attachment is edited and a later attempt asks --reuse with the identical question file$`,
		func() error {
			if err := edit(docsAttach); err != nil {
				return err
			}
			return ask("a2")
		})
	ctx.Step(`^a later attempt asks --reuse with the identical question file and untouched files$`,
		func() error { return ask("a2") })
	ctx.Step(`^the reusecontent doc is deleted and a later attempt asks --reuse with the identical question file$`,
		func() error {
			if err := os.Remove(filepath.Join(w.dir, docsQDoc)); err != nil {
				return err
			}
			return ask("a2")
		})
}
