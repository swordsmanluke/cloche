package features_test

// Step definitions for loop_task_base_branch.feature: the real cloche binary,
// daemon task loop, sqlite store, push seeding, extraction and vendored merge
// module, on the landing harness of merge_into_base_branch. Containers are
// directories (runBaseRuntime). The L2 scripts are host steps that read and
// write the base keys with the real CLI, as the vertical scripts do.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

func init() { registerScenarios(initLoopTaskBaseBranchScenarios) }

const loopBaseTrackerWorkflows = `workflow list-tasks {
  host {}
  step list {
    run     = "cat .cloche/tasks.jsonl"
    results = [success, fail]
  }
  list:success -> done
  list:fail    -> abort
}

workflow claim-task {
  host {}
  step claim {
    run     = "echo claimed >> .cloche/claimed.log"
    results = [success, fail]
  }
  claim:success -> done
  claim:fail    -> abort
}
`

// loopBaseMain is the main workflow: develop in a container, record the run
// context's base keys, then merge.
const loopBaseMain = `bind {
  merge-result = merge
}

workflow main {
  host {}

  step develop {
    workflow_name = "build"
    results       = [success, fail]
  }
  step probe {
    run     = "for k in run_base_branch vertical_base_branch current_base_branch; do echo \"$k=$(cloche get $k 2>&1)\"; done > .cloche/seen-keys"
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

type loopBaseWorld struct {
	mib  mibWorld
	task host.Task // what list-tasks reports
}

func (w *loopBaseWorld) project() string { return w.mib.daemon.project }

func (w *loopBaseWorld) setup(head, branch string) error {
	if err := w.mib.landingProject(head, branch); err != nil {
		return err
	}
	// The loop runs "main"; drop the harness's by-hand workflow.
	if err := os.Remove(filepath.Join(w.project(), ".cloche", "orchestrate.cloche")); err != nil {
		return err
	}
	for name, source := range map[string]string{"host": loopBaseTrackerWorkflows, "main": loopBaseMain, "build": runBaseBuildWorkflow} {
		if err := w.mib.daemon.addWorkflow(name, source); err != nil {
			return err
		}
	}
	return nil
}

func (w *loopBaseWorld) addBranch(branch string) error {
	return commitOnBranch(w.project(), branch, runBaseFile(branch))
}

func (w *loopBaseWorld) readyTask(source, branch string) error {
	w.task = host.Task{ID: baseBranchTaskID, Status: "open", Title: "Stacked work"}
	switch source {
	case "base_branch field":
		w.task.BaseBranch = branch
	case "base: label":
		w.task.Labels = []string{host.BaseBranchLabelPrefix + branch}
	}
	return nil
}

// dispatch runs the task loop once over the task, whatever the outcome, and
// records the main run it left.
func (w *loopBaseWorld) dispatch() error {
	if err := w.mib.takeSnapshots(); err != nil {
		return err
	}
	line, err := json.Marshal(w.task)
	if err != nil {
		return err
	}
	d := w.mib.daemon
	if err := d.dispatchLine(line); err != nil {
		return err
	}
	attempts, err := d.store.ListAttempts(context.Background(), baseBranchTaskID)
	if err != nil {
		return err
	}
	if len(attempts) != 1 {
		return fmt.Errorf("%d attempts, want 1", len(attempts))
	}
	d.runID = domain.GenerateRunID("main", attempts[0].ID)
	return w.mib.recordOutcome(d.runID)
}

func (w *loopBaseWorld) developAndMerge() error {
	if err := w.dispatch(); err != nil {
		return err
	}
	// Proves the claim marker works, so its absence means something elsewhere.
	if _, err := os.Stat(filepath.Join(w.project(), ".cloche", "claimed.log")); err != nil {
		return fmt.Errorf("claim-task did not run (%v): %v", err, w.mib.runErr)
	}
	return nil
}

func (w *loopBaseWorld) containerSaw(branch string) error {
	return w.mib.daemon.containerSaw("", branch, true)
}

func (w *loopBaseWorld) seenKey(key string) (string, error) {
	data, err := os.ReadFile(filepath.Join(w.project(), ".cloche", "seen-keys"))
	if err != nil {
		return "", fmt.Errorf("the run never reached its probe step: %w (%v)", err, w.mib.runErr)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, key+"="); ok {
			return value, nil
		}
	}
	return "", fmt.Errorf("%s was not probed:\n%s", key, data)
}

// hasNoKey reads what a host step saw: the run context itself is deleted when
// a run succeeds.
func (w *loopBaseWorld) hasNoKey(key string) error {
	value, err := w.seenKey(key)
	if err != nil {
		return err
	}
	if !strings.Contains(value, "key not found") {
		return fmt.Errorf("%s = %q, want it unset", key, value)
	}
	return nil
}

func (w *loopBaseWorld) absent(file string) error {
	if _, err := os.Stat(filepath.Join(w.project(), ".cloche", file)); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s exists (%v)", file, err)
	}
	return nil
}

// failedAtMerge makes the merge refuse its target (another worktree has it),
// then removes the obstacle so that a resume can land.
func (w *loopBaseWorld) failedAtMerge(branch string) error {
	if err := w.readyTask("base_branch field", branch); err != nil {
		return err
	}
	other := filepath.Join(w.mib.daemon.dir, "other")
	if err := baseBranchGit(w.project(), "worktree", "add", "-q", other, branch); err != nil {
		return err
	}
	if err := w.developAndMerge(); err != nil {
		return err
	}
	if w.mib.runErr == nil {
		return fmt.Errorf("the run was meant to fail at its merge step")
	}
	seen, err := w.seenKey("run_base_branch")
	if err != nil {
		return err
	}
	if seen != branch {
		return fmt.Errorf("run_base_branch before the merge = %q", seen)
	}
	return baseBranchGit(w.project(), "worktree", "remove", "--force", other)
}

// baseChanged moves the task to another base, in the tracker and on its record.
func (w *loopBaseWorld) baseChanged(branch string) error {
	w.task.BaseBranch = branch
	line, err := json.Marshal(w.task)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.project(), ".cloche", "tasks.jsonl"), append(line, '\n'), 0o644); err != nil {
		return err
	}
	ctx := context.Background()
	task, err := w.mib.daemon.store.GetTask(ctx, baseBranchTaskID)
	if err != nil {
		return err
	}
	task.BaseBranch = branch
	return w.mib.daemon.store.SaveTask(ctx, task)
}

func (w *loopBaseWorld) resume() error {
	if err := w.mib.takeSnapshots(); err != nil {
		return err
	}
	d := w.mib.daemon
	attempt := strings.TrimSuffix(d.runID, "-main")
	out, err := d.cloche("resume", attempt+":main:merge")
	if err != nil {
		return err
	}
	_, rest, ok := strings.Cut(out, "Resumed run: ")
	if !ok {
		return fmt.Errorf("no resumed run reported:\n%s", out)
	}
	runID := strings.TrimSpace(rest)
	if err := d.waitForRunEnd(runID); err != nil {
		return err
	}
	return w.mib.recordOutcome(runID)
}

func initLoopTaskBaseBranchScenarios(ctx *godog.ScenarioContext) {
	w := &loopBaseWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.mib.daemon != nil {
			w.mib.daemon.teardown()
			w.mib.daemon.fake.restoreEnv()
		}
		if w.mib.root != "" {
			os.RemoveAll(w.mib.root)
		}
		*w = loopBaseWorld{}
		return c, nil
	})

	// "spare" only satisfies the harness, which always makes a second branch.
	ctx.Step(`^a loop-base project with "([^"]*)" checked out$`, func(head string) error {
		return w.setup(head, "spare")
	})
	ctx.Step(`^the loop-base branch "([^"]*)" holds work that "([^"]*)" does not have$`, func(branch, _ string) error {
		return w.addBranch(branch)
	})
	ctx.Step(`^a ready loop-base task whose (base_branch field|base: label) names "([^"]*)"$`, w.readyTask)
	ctx.Step(`^the task loop runs the loop-base task through develop and merge$`, w.developAndMerge)
	ctx.Step(`^the loop-base container saw the work from "([^"]*)"$`, w.containerSaw)
	ctx.Step(`^the loop-base branch "([^"]*)" gains exactly one commit with the run's changes$`, func(branch string) error {
		return w.mib.branchGainsOne(branch)
	})
	ctx.Step(`^the loop-base branch "([^"]*)" is unchanged$`, func(branch string) error {
		return w.mib.branchNotMoved(branch)
	})

	// ─── L2 ───
}

// loopBaseVerticalScript does what the vertical scripts do with the base keys:
// each phase cuts its branch where the keys say, and land fast-forwards the
// base to the top of the stack.
const loopBaseVerticalScript = `set -eu
base() { cloche get vertical_base_branch 2>/dev/null || echo main; }
cut() { # branch parent
  tmp=$(mktemp -d)
  git worktree add -q -B "$1" "$tmp/wt" "$2"
  echo "$1" > "$tmp/wt/$(basename "$1").txt"
  git -C "$tmp/wt" add .
  git -C "$tmp/wt" commit -qm "$1"
  git worktree remove --force "$tmp/wt"
  rmdir "$tmp"
}
case "$1" in
  plan)
    b=$(base)
    cut vertical/test-plan "$b"
    cloche set current_base_branch "$b" ;;
  layer)
    cloche set current_base_branch vertical/test-plan
    cut vertical/layer "$(cloche get current_base_branch)"
    cloche set current_base_branch "" ;;
  docs)
    cloche set current_base_branch vertical/layer
    cut vertical/docs "$(cloche get current_base_branch)" ;;
  land)
    b=$(base)
    git merge-base --is-ancestor "$b" vertical/docs
    git update-ref "refs/heads/$b" vertical/docs
    cloche set vertical_base_branch "" ;;
esac
`

// loopBaseReadScript records what step $1 reads from the two keys, then sets
// key $2 to $3 if given.
const loopBaseReadScript = `for k in vertical_base_branch current_base_branch; do
  echo "$1 $k=$(cloche get $k 2>&1)" >> .cloche/reads
done
if [ $# -gt 1 ]; then cloche set "$2" "$3"; fi
`

// hostChain is a host workflow that runs the commands in order, as steps s1...
func hostChain(name string, commands ...string) string {
	src := "workflow " + name + " {\n  host {}\n"
	for i, command := range commands {
		src += fmt.Sprintf("  step s%d {\n    run     = %q\n    results = [success, fail]\n  }\n", i+1, command)
	}
	for i := range commands {
		next := "done"
		if i+1 < len(commands) {
			next = fmt.Sprintf("s%d", i+2)
		}
		src += fmt.Sprintf("  s%d:success -> %s\n  s%d:fail -> abort\n", i+1, next, i+1)
	}
	return src + "}\n"
}

// useWorkflow replaces the loop's main workflow with one running script.
func (w *loopBaseWorld) useWorkflow(name, script string, args ...string) error {
	if err := os.WriteFile(filepath.Join(w.project(), ".cloche", "phase.sh"), []byte(script), 0o644); err != nil {
		return err
	}
	commands := make([]string, len(args))
	for i, a := range args {
		commands[i] = "sh .cloche/phase.sh " + a
	}
	return w.mib.daemon.addWorkflow(name, hostChain(name, commands...))
}

// setByHand is `CLOCHE_TASK_ID=<task> cloche set <key> <value>`, run before
// the task is dispatched.
func (w *loopBaseWorld) setByHand(key, value string) error {
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "set", key, value)
	cmd.Dir = w.project()
	// Empty IDs: this test may itself run inside a Cloche run.
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR="+w.mib.daemon.addr, "CLOCHE_TASK_ID="+baseBranchTaskID,
		"CLOCHE_ATTEMPT_ID=", "CLOCHE_RUN_ID=")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cloche set %s: %v\n%s", key, err, out)
	}
	return nil
}

// reads returns the recorded values of key, by step.
func (w *loopBaseWorld) reads(key string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(w.project(), ".cloche", "reads"))
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		step, rest, _ := strings.Cut(line, " ")
		if value, ok := strings.CutPrefix(rest, key+"="); ok {
			values[step] = value
		}
	}
	return values, nil
}
