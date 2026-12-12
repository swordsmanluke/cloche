package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initSagaAskReuseContentScenarios) }

func initSagaAskReuseContentScenarios(ctx *godog.ScenarioContext) {
	w := &docsWorld{}
	var first map[string]string
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = docsWorld{}
		first = nil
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
		first = w.res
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
	ctx.Step(`^the reusecontent ask posts the questions again and returns new ids$`, func() error {
		if w.rc != nil {
			return fmt.Errorf("ask failed: %s", w.out)
		}
		if _, err := os.Stat(filepath.Join(w.dir, "state", "log")); err != nil {
			return fmt.Errorf("saga was not asked again: %v", err)
		}
		if strings.Contains(w.out, "nothing posted") {
			return fmt.Errorf("ask reused the old ids: %s", w.out)
		}
		if w.res["question_ids"] == "" {
			return fmt.Errorf("no ids returned")
		}
		return nil
	})
	ctx.Step(`^the reusecontent posted batch carries the edited doc$`, func() error {
		b, err := w.batch()
		if err != nil {
			return err
		}
		qs := b["questions"].([]any)
		if docs, _ := qs[0].(map[string]any)["docs"].([]any); len(docs) != 1 || docs[0] != docsQDoc {
			return fmt.Errorf("batch does not name the doc: %v", qs[0])
		}
		got, err := os.ReadFile(filepath.Join(w.dir, docsQDoc))
		if err != nil || !strings.HasPrefix(string(got), "EDITED") {
			return fmt.Errorf("doc on disk is not the edited one: %q %v", got, err)
		}
		return nil
	})
	ctx.Step(`^the reusecontent ask returns the first attempt's ids$`, func() error {
		if w.rc != nil {
			return fmt.Errorf("ask failed: %s", w.out)
		}
		if first["question_ids"] == "" || w.res["question_ids"] != first["question_ids"] {
			return fmt.Errorf("ids %q, want first attempt's %q", w.res["question_ids"], first["question_ids"])
		}
		return nil
	})
	ctx.Step(`^the reusecontent saga stub received no second post$`, func() error {
		if b, err := os.ReadFile(filepath.Join(w.dir, "state", "log")); err == nil {
			return fmt.Errorf("saga was called again: %s", b)
		}
		return nil
	})
	ctx.Step(`^the reusecontent ask fails with an error naming the missing file$`, func() error {
		return w.failsWith(docsQDoc)
	})
}
