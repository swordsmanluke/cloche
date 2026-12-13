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

func (w *stackedWorld) failsNaming(name string) error {
	if w.cmdErr == nil || !strings.Contains(w.cmdErr.Error(), name) {
		return fmt.Errorf("command error = %v, want one naming %q", w.cmdErr, name)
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

	ctx.Step(`^the stacked branch "([^"]*)" is unchanged$`, w.unchanged)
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
