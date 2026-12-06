package features_test

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/dsl"
)

func init() { registerScenarios(initGitHistoryScenarios) }

// L1 (git_history key: parse/validate/resolve/docs) steps are real; the
// remaining steps stay pending for L2 (real shallow/full container clone and
// extraction).
func initGitHistoryScenarios(ctx *godog.ScenarioContext) {
	w := &gitHistoryWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = gitHistoryWorld{}
		return c, nil
	})
	ctx.Step(`^a container has been started for the workflow at the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a container is started for the workflow at the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow where every step sets git_history = "shallow"$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow where one step sets git_history = "full"$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow whose steps set no git_history$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a git repository with several commits and a workflow with a "shallow" step and a "full" step$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a step commits a change inside the container$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a step writes a symlink to a host file in the container's output$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a workflow file where step "build" sets git_history = "bogus"$`, func() error { return w.load("bogus") })
	ctx.Step(`^a workflow file with steps setting git_history to "shallow" and "full"$`, func() error { return w.load("shallow", "full") })
	ctx.Step(`^it documents the git_history key with values "shallow" and "full"$`, func() error {
		for _, want := range []string{"git_history", `"shallow"`, `"full"`} {
			if !strings.Contains(w.docs, want) {
				return fmt.Errorf("docs/workflows.md does not mention %s", want)
			}
		}
		return nil
	})
	ctx.Step(`^it states that one step's "full" setting applies to the whole workflow's container$`, func() error {
		if !strings.Contains(w.docs, `One step's `+"`\"full\"`"+` applies to the whole workflow's container`) {
			return fmt.Errorf("docs/workflows.md does not state the shared-container effect")
		}
		return nil
	})
	ctx.Step(`^the container's checked\-out commit is the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's history contains every commit up to the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's repository is not shallow$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's repository is not shallow for the "shallow" step as well$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the container's repository is shallow$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the error names the step "build" and the allowed values "shallow" and "full"$`, func() error {
		msg := strings.Join(w.errs, "\n")
		for _, want := range []string{`step "build"`, `"shallow"`, `"full"`} {
			if !strings.Contains(msg, want) {
				return fmt.Errorf("error %q does not contain %s", msg, want)
			}
		}
		return nil
	})
	ctx.Step(`^the extracted branch contains the new commit on top of the base commit$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the extracted file contents match what the step committed$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the extraction reports the symlink was refused$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the project's tracked workflow documentation$`, func() error { return w.readDocs() })
	ctx.Step(`^the run's results are extracted$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the symlink target's contents are not published$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the user runs validate on it$`, func() error { return w.validate() })
	ctx.Step(`^validation fails$`, func() error {
		if len(w.errs) == 0 {
			return fmt.Errorf("expected validation to fail")
		}
		return nil
	})
	ctx.Step(`^validation succeeds$`, func() error {
		if len(w.errs) > 0 {
			return fmt.Errorf("expected validation to succeed, got %v", w.errs)
		}
		return nil
	})
}

// gitHistoryWorld holds one scenario's workflow source, validation errors and
// the docs text.
type gitHistoryWorld struct {
	src  string
	errs []string
	docs string
}

// load builds a workflow with one step per given git_history value; a lone
// value goes on a step named "build".
func (w *gitHistoryWorld) load(values ...string) error {
	var b strings.Builder
	b.WriteString("workflow w {\n")
	for i, v := range values {
		name := "build"
		if len(values) > 1 {
			name = fmt.Sprintf("step%d", i)
		}
		fmt.Fprintf(&b, "  step %s {\n    run = \"true\"\n    git_history = %q\n    results = [success]\n  }\n", name, v)
	}
	last := "build"
	if len(values) > 1 {
		last = fmt.Sprintf("step%d", len(values)-1)
	}
	for i := 0; i < len(values)-1; i++ {
		fmt.Fprintf(&b, "  step%d:success -> step%d\n", i, i+1)
	}
	fmt.Fprintf(&b, "  %s:success -> done\n}\n", last)
	w.src = b.String()
	return nil
}

// validate parses the workflow and runs the git_history validation, the
// same checks `cloche validate` applies.
func (w *gitHistoryWorld) validate() error {
	wf, err := dsl.Parse(w.src)
	if err != nil {
		w.errs = []string{err.Error()}
		return nil
	}
	w.errs = wf.ValidateGitHistory()
	return nil
}

func (w *gitHistoryWorld) readDocs() error {
	b, err := os.ReadFile("../docs/workflows.md")
	if err != nil {
		return err
	}
	w.docs = string(b)
	return nil
}
