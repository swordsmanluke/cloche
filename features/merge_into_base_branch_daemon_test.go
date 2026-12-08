package features_test

// The L2 half of merge_into_base_branch.feature: the real cloche binary,
// daemon, sqlite store, extraction and vendored merge module. Containers are
// directories (runBaseRuntime), whose "agent" adds agent.txt.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
)

const mibDevelopAndMerge = `bind {
  merge-result = merge
}

workflow orchestrate {
  host {}

  step develop {
    workflow_name = "build"
    results       = [success, fail]
  }
  step probe {
    run     = "cloche get run_base_branch > .cloche/seen-base 2>&1 || true"
    results = [success, fail]
  }
  step merge {
    workflow_name = "merge-result"
    results       = [success, fail]
  }

  develop:success -> probe
  develop:fail    -> abort
  probe:success   -> merge
  probe:fail      -> abort
  merge:success   -> done
  merge:fail      -> abort
}
`

// landingProject builds a daemon project on branch head, with a second branch
// holding one commit head does not have.
func (w *mibWorld) landingProject(head, branch string) error {
	if err := w.reset(); err != nil {
		return err
	}
	d := &runBaseWorld{fake: &runBaseRuntime{}}
	d.runtime = d.fake
	w.daemon = d
	if err := d.newProject(nil); err != nil {
		return err
	}
	if err := baseBranchGit(d.project, "checkout", "-q", "-b", head); err != nil {
		return err
	}
	if err := commitFile(d.project, "base.txt"); err != nil {
		return err
	}
	if err := commitOnBranch(d.project, branch, runBaseFile(branch)); err != nil {
		return err
	}
	w.repos = []*gtmRepo{{dir: d.project, runFiles: []string{"agent.txt"}}}

	module := filepath.Join(d.project, ".cloche", "modules", "merge")
	if err := os.CopyFS(module, os.DirFS(filepath.Join(gtmRepoRoot(), ".cloche", "modules", "merge"))); err != nil {
		return err
	}
	if err := d.addWorkflow("orchestrate", mibDevelopAndMerge); err != nil {
		return err
	}

	// Host steps run in this process: give them the real CLI, this daemon and
	// a git identity.
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	if err := d.fake.install(d.dir); err != nil {
		return err
	}
	d.fake.setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	d.fake.setenv("CLOCHE_ADDR", d.addr)
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		d.fake.setenv("GIT_"+who+"_NAME", "t")
		d.fake.setenv("GIT_"+who+"_EMAIL", "t@example.com")
	}
	return nil
}

// developAndMerge runs the workflow to its end, whatever the outcome.
func (w *mibWorld) developAndMerge(args string) error {
	if err := w.takeSnapshots(); err != nil {
		return err
	}
	if err := w.daemon.run("orchestrate", args); err != nil {
		return err
	}
	return w.recordOutcome(w.daemon.runID)
}

func (w *mibWorld) recordOutcome(runID string) error {
	run, err := w.daemon.store.GetRun(context.Background(), runID)
	if err != nil {
		return err
	}
	w.runErr, w.outBuf = nil, ""
	if run.State != domain.RunStateSucceeded {
		w.runErr = fmt.Errorf("run %s is %s: %s", runID, run.State, run.ErrorMessage)
	}
	return nil
}

// failedAtMerge makes the merge refuse its target (another worktree has it),
// then removes the obstacle so that a resume can land.
func (w *mibWorld) failedAtMerge(args string) error {
	branch := strings.TrimPrefix(args, "--base ")
	other := filepath.Join(w.daemon.dir, "other")
	if err := baseBranchGit(w.daemon.project, "worktree", "add", "-q", other, branch); err != nil {
		return err
	}
	if err := w.developAndMerge(args); err != nil {
		return err
	}
	if w.runErr == nil {
		return fmt.Errorf("the run was meant to fail at its merge step")
	}
	seen, err := os.ReadFile(filepath.Join(w.daemon.project, ".cloche", "seen-base"))
	if err != nil {
		return fmt.Errorf("the run failed before its merge step: %w", w.runErr)
	}
	if strings.TrimSpace(string(seen)) != branch {
		return fmt.Errorf("run_base_branch before the merge = %q", seen)
	}
	return baseBranchGit(w.daemon.project, "worktree", "remove", "--force", other)
}

func (w *mibWorld) resumeAtMerge() error {
	if err := w.takeSnapshots(); err != nil {
		return err
	}
	attempt := strings.TrimSuffix(w.daemon.runID, "-orchestrate")
	out, err := w.daemon.cloche("resume", attempt+":orchestrate:merge")
	if err != nil {
		return err
	}
	_, rest, ok := strings.Cut(out, "Resumed run: ")
	if !ok {
		return fmt.Errorf("no resumed run reported:\n%s", out)
	}
	runID := strings.TrimSpace(rest)
	if err := w.daemon.waitForRunEnd(runID); err != nil {
		return err
	}
	return w.recordOutcome(runID)
}

// noRunBaseBranch reads what a host step saw during the run: the run context
// itself is deleted when a run succeeds.
func (w *mibWorld) noRunBaseBranch() error {
	seen, err := os.ReadFile(filepath.Join(w.daemon.project, ".cloche", "seen-base"))
	if err != nil {
		return err
	}
	if !strings.Contains(string(seen), "key not found") {
		return fmt.Errorf("run_base_branch = %q, want it unset", seen)
	}
	return nil
}

func initMergeIntoBaseBranchDaemonSteps(ctx *godog.ScenarioContext, w *mibWorld) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		w.daemon = nil
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.daemon != nil {
			w.daemon.teardown()
			w.daemon.fake.restoreEnv()
			w.daemon = nil
		}
		return c, nil
	})

	ctx.Step(`^a landing project with "([^"]*)" checked out and a branch "([^"]*)"$`, w.landingProject)
	ctx.Step(`^the user runs a develop-and-merge workflow with "([^"]*)"$`, w.developAndMerge)
	ctx.Step(`^a develop-and-merge run with "([^"]*)" that failed at its merge step$`, w.failedAtMerge)
	ctx.Step(`^the user resumes that landing run from the merge step$`, w.resumeAtMerge)
	ctx.Step(`^the user runs a develop-and-merge workflow without --base$`, func() error {
		return w.developAndMerge("")
	})
	ctx.Step(`^the landing run context has no run_base_branch$`, w.noRunBaseBranch)
}
