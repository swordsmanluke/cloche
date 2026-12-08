package features_test

// Step definitions for stacked_branches.feature, on the task-loop harness of
// loop_task_base_branch: the real cloche binary, daemon, sqlite store, push
// seeding, extraction and vendored merge module, with directories for
// containers.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initStackedBranchesScenarios) }

type stackedWorld struct {
	loopBaseWorld
	cmdErr error  // from the `cloche run` expected to fail
	text   string // the help or guide being read

	seen      []map[string]bool // what each --base run's container was seeded with
	mainStart string            // main's commit before the first run of a stack
}

func (w *stackedWorld) mainAndOther(trunk, head string) error {
	if err := w.setup(head, trunk); err != nil {
		return err
	}
	return commitFile(w.project(), runBaseFile(head))
}

func (w *stackedWorld) noLocalMain(head, _, remote string) error {
	if err := w.setup(head, "spare"); err != nil {
		return err
	}
	if err := commitFile(w.project(), runBaseFile(head)); err != nil {
		return err
	}
	if err := commitOnBranch(w.project(), remote, runBaseFile(remote)); err != nil {
		return err
	}
	// Turn the local branch of that name into a remote-tracking ref only.
	if err := baseBranchGit(w.project(), "update-ref", "refs/remotes/"+remote, "refs/heads/"+remote); err != nil {
		return err
	}
	return baseBranchGit(w.project(), "branch", "-q", "-D", remote)
}

// addRepository declares a nested repository, which starts on branch trunk.
func (w *stackedWorld) addRepository(name, trunk string) (string, error) {
	dir := filepath.Join(w.project(), name)
	if err := baseBranchRepo(dir); err != nil {
		return "", err
	}
	if err := baseBranchGit(dir, "branch", "-m", trunk); err != nil {
		return "", err
	}
	if err := commitFile(dir, runBaseFile(trunk)); err != nil {
		return "", err
	}
	config, err := os.OpenFile(filepath.Join(w.project(), ".cloche", "config.toml"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, err = fmt.Fprintf(config, "\n[[repositories]]\nname = %q\npath = %q\n", name, name)
	if err := errors.Join(err, config.Close()); err != nil {
		return "", err
	}
	w.mib.repos = append(w.mib.repos, &gtmRepo{dir: dir, runFiles: []string{"agent.txt"}})
	return dir, nil
}

func (w *stackedWorld) repoWithMain(name, trunk, head string) error {
	if err := w.setup("main", "spare"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.project(), ".gitignore"), []byte("api/\nweb/\n"), 0o644); err != nil {
		return err
	}
	if err := baseBranchGit(w.project(), "add", ".gitignore"); err != nil {
		return err
	}
	if err := baseBranchGit(w.project(), "commit", "-q", "-m", "ignore repositories"); err != nil {
		return err
	}
	w.mib.repos = nil // only the declared repositories are landed in
	dir, err := w.addRepository(name, trunk)
	if err != nil {
		return err
	}
	if err := baseBranchGit(dir, "checkout", "-q", "-b", head); err != nil {
		return err
	}
	return commitFile(dir, runBaseFile(head))
}

// cloche run runs the loop's own main workflow, to its end.
func (w *stackedWorld) clocheRun(args string) error {
	if err := w.mib.takeSnapshots(); err != nil {
		return err
	}
	if err := w.mib.daemon.run("main", args); err != nil {
		return err
	}
	return w.mib.recordOutcome(w.mib.daemon.runID)
}

// runOnBase is one `cloche run` of a stack. Each adds its own file, so that a
// branch's tree tells which runs' work it holds.
func (w *stackedWorld) runOnBase(args string) error {
	file := stackedRunFile(len(w.seen) + 1)
	w.mib.daemon.fake.writes = file
	w.mib.single().runFiles = []string{file}
	if err := w.clocheRun(args); err != nil {
		return err
	}
	if err := w.mib.requireSuccess(); err != nil {
		return err
	}
	w.seen = append(w.seen, w.mib.daemon.fake.seen)
	return nil
}

func stackedRunFile(run int) string { return fmt.Sprintf("run-%d.txt", run) }

func (w *stackedWorld) stackOn(head, branch string) error {
	if err := w.setup(head, "spare"); err != nil {
		return err
	}
	var err error
	if w.mainStart, err = w.mib.git(w.project(), "rev-parse", "refs/heads/main"); err != nil {
		return err
	}
	return baseBranchGit(w.project(), "branch", branch, head)
}

// unchanged compares main against its commit before the whole stack, not only
// before the last run.
func (w *stackedWorld) unchanged(branch string) error {
	if branch != "main" || w.mainStart == "" {
		return w.mib.branchNotMoved(branch)
	}
	got, err := w.mib.git(w.project(), "rev-parse", "refs/heads/main")
	if err != nil {
		return err
	}
	if got != w.mainStart {
		return fmt.Errorf("main moved from %s to %s", w.mainStart, got)
	}
	return nil
}

func (w *stackedWorld) eachRunSawTheRunsBelow() error {
	if len(w.seen) != 3 {
		return fmt.Errorf("%d runs, want 3", len(w.seen))
	}
	for i, seen := range w.seen {
		for run := 1; run <= len(w.seen); run++ {
			if file := stackedRunFile(run); seen[file] != (run <= i) {
				return fmt.Errorf("run %d saw %s = %v (saw %v)", i+1, file, seen[file], seen)
			}
		}
	}
	return nil
}

// holdsRuns checks branch has the work of the first n runs of three, only.
func (w *stackedWorld) holdsRuns(branch string, n int) error {
	out, err := w.mib.git(w.project(), "ls-tree", "--name-only", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	files := strings.Fields(out)
	for run := 1; run <= 3; run++ {
		if file := stackedRunFile(run); slices.Contains(files, file) != (run <= n) {
			return fmt.Errorf("%s holds %v, want the work of the first %d runs", branch, files, n)
		}
	}
	return nil
}

func (w *stackedWorld) startWithoutBase(starter string) error {
	if starter == "cloche run" {
		return w.clocheRun("")
	}
	if err := w.readyTask("", ""); err != nil {
		return err
	}
	return w.developAndMerge()
}

// runAgain re-runs the task of the previous run. The stand-in agent always
// writes the same file, so it is removed first to give the run a change.
func (w *stackedWorld) runAgain() error {
	if err := w.mib.requireSuccess(); err != nil {
		return err
	}
	ctx := context.Background()
	previous, err := w.mib.daemon.store.GetRun(ctx, w.mib.daemon.runID)
	if err != nil {
		return err
	}
	if err := baseBranchGit(w.project(), "rm", "-q", "agent.txt"); err != nil {
		return err
	}
	if err := baseBranchGit(w.project(), "commit", "-q", "-m", "drop agent.txt"); err != nil {
		return err
	}
	if err := w.clocheRun("--issue " + previous.TaskID); err != nil {
		return err
	}
	// The run ID is per attempt, so an unchanged one means nothing new ran.
	if w.mib.daemon.runID == previous.ID {
		return fmt.Errorf("no second run started")
	}
	return nil
}

func (w *stackedWorld) storedBase(branch string) error {
	return w.mib.daemon.store.SaveTask(context.Background(), &domain.Task{
		ID: baseBranchTaskID, Title: "Stacked work", Source: domain.TaskSourceExternal,
		ProjectDir: w.project(), CreatedAt: time.Now(), BaseBranch: branch,
	})
}

func (w *stackedWorld) tryRunIssue() error {
	if err := w.mib.takeSnapshots(); err != nil {
		return err
	}
	_, w.cmdErr = w.mib.daemon.cloche("run", "main", "--issue", baseBranchTaskID)
	return nil
}

func (w *stackedWorld) failsNaming(name string) error {
	if w.cmdErr == nil || !strings.Contains(w.cmdErr.Error(), name) {
		return fmt.Errorf("command error = %v, want one naming %q", w.cmdErr, name)
	}
	return nil
}

func (w *stackedWorld) taskBaseIs(branch string) error {
	task, err := w.mib.daemon.store.GetTask(context.Background(), baseBranchTaskID)
	if err != nil {
		return err
	}
	if task.BaseBranch != branch {
		return fmt.Errorf("task base branch = %q, want %q", task.BaseBranch, branch)
	}
	return nil
}

func (w *stackedWorld) repo(name string) (*gtmRepo, error) {
	for _, r := range w.mib.repos {
		if filepath.Base(r.dir) == name {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no repository %q", name)
}

func (w *stackedWorld) repoGains(name, branch string) error {
	if err := w.mib.requireSuccess(); err != nil {
		return err
	}
	r, err := w.repo(name)
	if err != nil {
		return err
	}
	return w.mib.assertOneSquashed(r, branch, w.mib.before[r.dir]["refs/heads/"+branch])
}

func (w *stackedWorld) repoUnchanged(name, branch string) error {
	r, err := w.repo(name)
	if err != nil {
		return err
	}
	got, err := w.mib.git(r.dir, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if got != w.mib.before[r.dir]["refs/heads/"+branch] {
		return fmt.Errorf("%s: %s moved", name, branch)
	}
	return nil
}

func (w *stackedWorld) textMentions(terms ...string) error {
	for _, term := range terms {
		if !strings.Contains(w.text, term) {
			return fmt.Errorf("%q is not mentioned", term)
		}
	}
	return nil
}

func initStackedBranchesScenarios(ctx *godog.ScenarioContext) {
	w := &stackedWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.mib.daemon != nil {
			w.mib.daemon.teardown()
			w.mib.daemon.fake.restoreEnv()
		}
		if w.mib.root != "" {
			os.RemoveAll(w.mib.root)
		}
		*w = stackedWorld{}
		return c, nil
	})

	ctx.Step(`^a stacked project with local "([^"]*)" and "([^"]*)" checked out, each holding its own work$`, w.mainAndOther)
	ctx.Step(`^(cloche run|the task loop) develops and merges a task with no base branch$`, w.startWithoutBase)
	ctx.Step(`^the stacked run saw the work from "([^"]*)" and not the work from "([^"]*)"$`, func(saw, unseen string) error {
		if err := w.mib.daemon.containerSaw("", saw, true); err != nil {
			return err
		}
		return w.mib.daemon.containerSaw("", unseen, false)
	})
	ctx.Step(`^the stacked branch "([^"]*)" gains the run's changes$`, func(branch string) error {
		return w.mib.branchGainsOne(branch)
	})
	ctx.Step(`^the stacked branch "([^"]*)" is unchanged$`, w.unchanged)
	ctx.Step(`^a stacked project with "([^"]*)" checked out, no local "([^"]*)" and a differing "([^"]*)"$`, w.noLocalMain)
	ctx.Step(`^no local stacked branch "([^"]*)" exists$`, func(branch string) error {
		if err := baseBranchGit(w.project(), "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
			return fmt.Errorf("local branch %q exists", branch)
		}
		return nil
	})
	ctx.Step(`^the user develops and merges the same task again with cloche run --issue$`, w.runAgain)
	ctx.Step(`^a stacked project whose repository "([^"]*)" has local "([^"]*)" and "([^"]*)" checked out$`, w.repoWithMain)
	ctx.Step(`^whose repository "([^"]*)" has only "([^"]*)"$`, func(name, branch string) error {
		_, err := w.addRepository(name, branch)
		return err
	})
	ctx.Step(`^in repository "([^"]*)" the stacked branch "([^"]*)" gains the run's changes$`, w.repoGains)
	ctx.Step(`^in repository "([^"]*)" the stacked branch "([^"]*)" is unchanged$`, w.repoUnchanged)
	ctx.Step(`^a stacked project with "([^"]*)" checked out and a branch "([^"]*)" holding its own work$`, w.setup)
	ctx.Step(`^a stacked task whose stored base branch is "([^"]*)"$`, w.storedBase)
	ctx.Step(`^the user develops and merges that task with cloche run --issue$`, func() error {
		return w.clocheRun("--issue " + baseBranchTaskID)
	})
	ctx.Step(`^the stacked run saw the work from "([^"]*)"$`, func(branch string) error {
		return w.containerSaw(branch)
	})
	ctx.Step(`^a stacked project with "([^"]*)" checked out and the branches "([^"]*)" and "([^"]*)"$`, func(head, a, b string) error {
		if err := w.setup(head, a); err != nil {
			return err
		}
		return w.addBranch(b)
	})
	ctx.Step(`^the user develops and merges that task with cloche run --issue and "([^"]*)"$`, func(args string) error {
		return w.clocheRun("--issue " + baseBranchTaskID + " " + args)
	})
	ctx.Step(`^the stacked task's base branch is now "([^"]*)"$`, w.taskBaseIs)
	ctx.Step(`^a stacked project with "([^"]*)" checked out$`, func(head string) error {
		return w.setup(head, "spare")
	})
	ctx.Step(`^the user tries to run that task with cloche run --issue$`, w.tryRunIssue)
	ctx.Step(`^the stacked command fails with an error naming "([^"]*)"$`, w.failsNaming)
	ctx.Step(`^no stacked workflow step runs$`, w.noStepRuns)
	ctx.Step(`^the user asks for the help of "cloche ([^"]*)"$`, func(command string) error {
		bin, err := questionsBinary()
		if err != nil {
			return err
		}
		out, err := exec.Command(bin, "help", command).CombinedOutput()
		w.text = string(out)
		return err
	})
	ctx.Step(`^the stacked help text mentions "([^"]*)", "([^"]*)", "([^"]*)" and "([^"]*)"$`, func(a, b, c, d string) error {
		return w.textMentions(a, b, c, d)
	})
	ctx.Step(`^the stacked help text no longer says a bundled merge step lands on the checked-out branch$`, func() error {
		if strings.Contains(strings.Join(strings.Fields(w.text), " "), "merge step still lands") {
			return fmt.Errorf("the stale statement is still there:\n%s", w.text)
		}
		return nil
	})
	ctx.Step(`^the user reads the usage guide$`, func() error {
		data, err := os.ReadFile(filepath.Join(gtmRepoRoot(), "docs", "USAGE.md"))
		w.text = string(data)
		return err
	})
	ctx.Step(`^the usage guide mentions "([^"]*)", "([^"]*)" and "([^"]*)"$`, func(a, b, c string) error {
		return w.textMentions(a, b, c)
	})
	ctx.Step(`^the usage guide has a section on stacking$`, func() error {
		return w.textMentions("\n### Stacking branches\n")
	})
	ctx.Step(`^cloche run develops and merges with "([^"]*)"$`, w.runOnBase)
	ctx.Step(`^a stacked project with "([^"]*)" checked out and a branch "([^"]*)" cut from it$`, w.stackOn)
	ctx.Step(`^the user cuts "([^"]*)" from "([^"]*)"$`, func(branch, from string) error {
		return baseBranchGit(w.project(), "branch", branch, from)
	})
	ctx.Step(`^each stacked run saw the work of every run below it$`, w.eachRunSawTheRunsBelow)
	ctx.Step(`^the stacked branch "([^"]*)" holds only the first run's work$`, func(branch string) error {
		return w.holdsRuns(branch, 1)
	})
	ctx.Step(`^the stacked branch "([^"]*)" holds the first and second runs' work$`, func(branch string) error {
		return w.holdsRuns(branch, 2)
	})
	ctx.Step(`^the stacked branch "([^"]*)" holds all three runs' work$`, func(branch string) error {
		return w.holdsRuns(branch, 3)
	})
}
