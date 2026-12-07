package features_test

// Step definitions for list_tasks_base_branch.feature (wrapped_cloche-f6a:
// list-tasks carries base_branch). The L1 steps drive the daemon's task loop
// over a hand-written list-tasks line. The L2 steps run a shipped list-tasks
// script against a stub bd and give its output to the same loop.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/host"
)

func init() { registerScenarios(initListTasksBaseBranchScenarios) }

// listTasksLine writes a list-tasks line by hand. A nil field leaves
// base_branch off the line.
func listTasksLine(field *string, labels ...string) ([]byte, error) {
	task := map[string]any{"id": baseBranchTaskID, "status": "open", "title": "Listed work"}
	if field != nil {
		task["base_branch"] = *field
	}
	if len(labels) > 0 {
		task["labels"] = labels
	}
	return json.Marshal(task)
}

func initListTasksBaseBranchScenarios(ctx *godog.ScenarioContext) {
	w := &baseBranchWorld{}
	var line []byte // what list-tasks prints
	bd := &shippedList{w: w}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w, line = baseBranchWorld{}, nil
		*bd = shippedList{w: w}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.teardown()
		return c, nil
	})
	prints := func(field *string, labels ...string) (err error) {
		line, err = listTasksLine(field, labels...)
		return err
	}
	dispatch := func() error { return w.dispatchLine(line) }

	ctx.Step(`^a list-tasks project with the branch "([^"]*)"$`, func(b string) error {
		return w.newProject([]string{b})
	})
	ctx.Step(`^a list-tasks project with the branches "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		return w.newProject([]string{a, b})
	})
	ctx.Step(`^list-tasks prints a task with base_branch "([^"]*)" and no base label$`, func(field string) error {
		return prints(&field)
	})
	ctx.Step(`^list-tasks prints a task with base_branch "([^"]*)" and the label "([^"]*)"$`, func(field, label string) error {
		return prints(&field, label)
	})
	ctx.Step(`^list-tasks prints a task with base_branch "([^"]*)" and the labels "([^"]*)" and "([^"]*)"$`, func(field, a, b string) error {
		return prints(&field, a, b)
	})
	ctx.Step(`^a task already dispatched from a line with base_branch "([^"]*)"$`, func(field string) error {
		if err := prints(&field); err != nil {
			return err
		}
		if err := dispatch(); err != nil {
			return err
		}
		return w.statusPrints("Base:    " + field)
	})
	ctx.Step(`^list-tasks prints that task with no base_branch and no base label$`, func() error {
		return prints(nil)
	})
	ctx.Step(`^the loop dispatches the listed task$`, dispatch)
	ctx.Step(`^the listed task's run starts$`, w.runStarted)
	ctx.Step(`^cloche status for the listed task prints "([^"]*)"$`, w.statusPrints)
	ctx.Step(`^the listed task's dispatch fails with an error mentioning "([^"]*)\"$`, func(m string) error {
		return w.dispatchFailed(m)
	})
	ctx.Step(`^the listed task's dispatch fails with an error naming both "([^"]*)" and "([^"]*)\"$`, func(a, b string) error {
		return w.dispatchFailed(a, b)
	})
	ctx.Step(`^no step runs for the listed task$`, w.noStepRan)

	ctx.Step(`^a project with the branch "([^"]*)" that lists tasks with the (cloche init scaffold|beads-tasks module)$`, func(b, script string) error {
		bd.script = script
		return w.newProject([]string{b})
	})
	ctx.Step(`^a project with the branches "([^"]*)" and "([^"]*)" that lists tasks with the (cloche init scaffold|beads-tasks module)$`, func(a, b, script string) error {
		bd.script = script
		return w.newProject([]string{a, b})
	})
	ctx.Step(`^bd holds a ready task labelled "([^"]*)", a ready task with no base label and a task that is not ready$`, func(label string) error {
		// The last three are each held back by one readiness rule.
		return bd.hold(
			bdTask(baseBranchTaskID, "open", "task", "ready", label),
			bdTask(bdUnlabelledID, "open", "task", "ready"),
			bdTask(bdNotReadyID, "open", "task", "ready", label),
			bdTask("claimed-task", "in_progress", "task", "ready"),
			bdTask("epic-task", "open", "epic", "ready"),
		)
	})
	ctx.Step(`^bd holds a ready task labelled both "([^"]*)" and "([^"]*)"$`, func(a, b string) error {
		return bd.hold(bdTask(baseBranchTaskID, "open", "task", "ready", a, b))
	})
	ctx.Step(`^the user runs the shipped list-tasks script$`, bd.run)
	ctx.Step(`^the labelled bd task is listed with base_branch "([^"]*)"$`, func(b string) error {
		task, err := bd.listed(baseBranchTaskID)
		if err == nil && task.BaseBranch != b {
			err = fmt.Errorf("base_branch %q, want %q", task.BaseBranch, b)
		}
		return err
	})
	ctx.Step(`^the unlabelled bd task is listed with no base branch$`, func() error {
		task, err := bd.listed(bdUnlabelledID)
		if err == nil && task.BaseBranch != "" {
			err = fmt.Errorf("base_branch %q, want none", task.BaseBranch)
		}
		return err
	})
	ctx.Step(`^the bd task that is not ready is not offered for dispatch$`, func() error {
		tasks, err := host.ParseTasksJSONL(bd.output)
		if err != nil {
			return err
		}
		var ids []string
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		if want := []string{baseBranchTaskID, bdUnlabelledID}; !slices.Equal(ids, want) {
			return fmt.Errorf("listed %v, want %v", ids, want)
		}
		return nil
	})
	dispatchListed := func() error { return w.dispatchLine([]byte(strings.TrimSpace(bd.output))) }
	ctx.Step(`^the loop dispatches the labelled bd task$`, dispatchListed)
	ctx.Step(`^cloche status for the labelled bd task prints "([^"]*)"$`, w.statusPrints)
	ctx.Step(`^the doubly labelled bd task is listed with both labels and no base branch$`, func() error {
		task, err := bd.listed(baseBranchTaskID)
		if err != nil {
			return err
		}
		for _, l := range []string{"base:release/1.x", "base:release/2.x"} {
			if !slices.Contains(task.Labels, l) {
				return fmt.Errorf("labels %v lack %q", task.Labels, l)
			}
		}
		if strings.Contains(bd.output, `"base_branch"`) {
			return fmt.Errorf("base_branch was emitted: %s", bd.output)
		}
		return nil
	})
	ctx.Step(`^the loop dispatches the doubly labelled bd task$`, dispatchListed)
	ctx.Step(`^the bd task's dispatch fails with an error naming both "([^"]*)" and "([^"]*)\"$`, func(a, b string) error {
		return w.dispatchFailed(a, b)
	})
	ctx.Step(`^no step runs for the bd task$`, w.noStepRan)
}

const (
	bdUnlabelledID = "plain-task"
	bdNotReadyID   = "waiting-task" // depends on a task with no succeeded run
)

func bdTask(id, status, issueType string, labels ...string) map[string]any {
	return map[string]any{
		"id": id, "title": "Work " + id, "description": "d", "priority": 2,
		"status": status, "issue_type": issueType, "labels": labels,
	}
}

// shippedList runs one of the shipped list-tasks scripts over a stub bd.
type shippedList struct {
	w      *baseBranchWorld
	script string // "cloche init scaffold" or "beads-tasks module"
	output string // the JSONL the script listed
}

func (s *shippedList) stubDir() string { return filepath.Join(s.w.dir, "stub-bin") }

// hold writes a stub bd that reports tasks as ready, and a stub cloche that
// knows of no succeeded run.
func (s *shippedList) hold(tasks ...map[string]any) error {
	ready, err := json.Marshal(tasks)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.stubDir(), 0o755); err != nil {
		return err
	}
	bd := `#!/bin/sh
case "$1 $2" in
  "ready --json") cat "$(dirname "$0")/ready.json" ;;
  "show ` + bdNotReadyID + `") echo '[{"dependencies":[{"id":"unlanded","status":"closed"}]}]' ;;
  show*) echo '[{}]' ;;
esac
`
	for name, content := range map[string]string{"ready.json": string(ready), "bd": bd, "cloche": "#!/bin/sh\n"} {
		if err := os.WriteFile(filepath.Join(s.stubDir(), name), []byte(content), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// command prepares a command in dir that finds the stubs first on PATH.
func (s *shippedList) command(dir, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+s.w.dir, "PATH="+s.stubDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
	return cmd
}

func (s *shippedList) run() error {
	if s.script == "beads-tasks module" {
		script, err := filepath.Abs("../.cloche/modules/beads-tasks/scripts/list.sh")
		if err != nil {
			return err
		}
		if out, err := s.command(s.w.project, "bash", script).CombinedOutput(); err != nil {
			return fmt.Errorf("list.sh: %v\n%s", err, out)
		}
		out, err := os.ReadFile(filepath.Join(s.w.project, ".cloche", "runs", "list-tasks.jsonl"))
		s.output = string(out)
		return err
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	scaffold := filepath.Join(s.w.dir, "scaffold")
	if err := os.MkdirAll(scaffold, 0o755); err != nil {
		return err
	}
	if out, err := s.command(scaffold, bin, "init", "--new", "--no-llm", "--no-commit", "--non-interactive").CombinedOutput(); err != nil {
		return fmt.Errorf("cloche init: %v\n%s", err, out)
	}
	out, err := s.command(s.w.project, "python3", filepath.Join(scaffold, ".cloche", "scripts", "get-tasks.py")).Output()
	s.output = string(out)
	return err
}

func (s *shippedList) listed(id string) (host.Task, error) {
	tasks, err := host.ParseTasksJSONL(s.output)
	if err != nil {
		return host.Task{}, err
	}
	for _, t := range tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return host.Task{}, fmt.Errorf("task %s is not listed:\n%s", id, s.output)
}
