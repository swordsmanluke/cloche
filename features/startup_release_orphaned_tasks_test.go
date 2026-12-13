package features_test

// Step definitions for startup_release_orphaned_tasks.feature
// (wrapped_cloche-r3q: daemon restart must release task claims of orphaned
// auto runs).
//
// Startup is driven the way cmd/cloched/main.go does it: FailStaleRuns, then
// host.ReleaseOrphanedTasks with a real ClocheServer as the releaser, so every
// release runs the project's release-task host workflow. Each scenario
// project path ("/work/alpha") maps to a temp project whose release-task
// script flips a file-backed tracker entry to open and logs the call.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

func init() { registerScenarios(initStartupReleaseOrphanedTasksScenarios) }

// orphanRecordingReleaser records every release call as "projectDir|taskID"
// and passes it on to the real ClocheServer.ReleaseTask, against the temp
// project the scenario path maps to.
type orphanRecordingReleaser struct {
	c     *orphanCtx
	calls []string
}

func (f *orphanRecordingReleaser) ReleaseTask(ctx context.Context, projectDir, taskID string) error {
	f.calls = append(f.calls, projectDir+"|"+taskID)
	dir, err := f.c.ensureProject(projectDir)
	if err != nil {
		return err
	}
	return f.c.srv.ReleaseTask(ctx, dir, taskID)
}

type orphanCtx struct {
	store          *sqlite.Store
	srv            *adaptgrpc.ClocheServer
	releaser       *orphanRecordingReleaser
	log            bytes.Buffer
	root           string            // temp dir holding the scenario projects
	projects       map[string]string // scenario path -> temp project dir
	failing        map[string]bool   // scenario paths whose release-task fails
	startErr       error             // error from the last startup
	runProject     map[string]string // task id -> scenario project of its run
	loopDispatched []string          // task ids the loop's main phase was started for
	loopMu         sync.Mutex
}

func (c *orphanCtx) ensureStore() error {
	if c.store != nil {
		return nil
	}
	st, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	c.store = st
	c.srv = adaptgrpc.NewClocheServerWithCaptures(st, st, nil, "")
	return nil
}

// orphanReleaseScript is the project's release-task step: it logs the call
// and sets the task's tracker entry to open.
const orphanReleaseScript = `#!/bin/sh
echo "$CLOCHE_TASK_ID" >> "$(dirname "$0")/../releases.log"
echo open > "$(dirname "$0")/../tracker/$CLOCHE_TASK_ID"
`

const orphanFailingReleaseScript = `#!/bin/sh
echo "$CLOCHE_TASK_ID" >> "$(dirname "$0")/../releases.log"
exit 1
`

// ensureProject returns the temp project dir for a scenario project path,
// creating it with a release-task host workflow on first use.
func (c *orphanCtx) ensureProject(project string) (string, error) {
	if dir, ok := c.projects[project]; ok {
		return dir, nil
	}
	if c.root == "" {
		root, err := os.MkdirTemp("", "orphan-release-")
		if err != nil {
			return "", err
		}
		c.root = root
	}
	dir := filepath.Join(c.root, filepath.FromSlash(project))
	if err := os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, "tracker"), 0o755); err != nil {
		return "", err
	}
	script := orphanReleaseScript
	if c.failing[project] {
		script = orphanFailingReleaseScript
	}
	scriptPath := filepath.Join(dir, ".cloche", "release.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		return "", err
	}
	wf := fmt.Sprintf(`workflow release-task {
  host {}

  step release {
    run     = "sh %s"
    results = [success, fail]
  }

  release:success -> done
  release:fail    -> abort
}
`, scriptPath)
	if err := os.WriteFile(filepath.Join(dir, ".cloche", "host.cloche"), []byte(wf), 0o644); err != nil {
		return "", err
	}
	c.projects[project] = dir
	return dir, nil
}

// trackerStatus reads a task's status from the project's file tracker.
func (c *orphanCtx) trackerStatus(project, taskID string) (string, error) {
	dir, err := c.ensureProject(project)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, "tracker", taskID))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// releasePhaseRuns counts the release-task runs the project logged for taskID.
func (c *orphanCtx) releasePhaseRuns(project, taskID string) (int, error) {
	dir, err := c.ensureProject(project)
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "releases.log"))
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == taskID {
			n++
		}
	}
	return n, nil
}

func (c *orphanCtx) addRun(project, state, origin, runID, taskID string) error {
	if err := c.ensureStore(); err != nil {
		return err
	}
	r := domain.NewRun(runID, "main")
	r.State = domain.RunState(state)
	r.ProjectDir = project
	r.TaskID = taskID
	r.IsHost = true
	r.UserInitiated = origin == "manual"
	if taskID != "" {
		c.runProject[taskID] = project
	}
	return c.store.CreateRun(context.Background(), r)
}

func initStartupReleaseOrphanedTasksScenarios(ctx *godog.ScenarioContext) {
	c := &orphanCtx{}
	ctx.Before(func(cx context.Context, _ *godog.Scenario) (context.Context, error) {
		*c = orphanCtx{
			projects:   map[string]string{},
			failing:    map[string]bool{},
			runProject: map[string]string{},
		}
		c.releaser = &orphanRecordingReleaser{c: c}
		return cx, nil
	})
	ctx.After(func(cx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if c.store != nil {
			c.store.Close()
		}
		if c.root != "" {
			os.RemoveAll(c.root)
		}
		return cx, err
	})

	// ─── Given ───
	ctx.Step(`^project "([^"]*)" has a (running|waiting|pending) (auto|manual) run "([^"]*)" claiming task "([^"]*)"$`, c.orphanProjectHasActiveRunWithTask)
	ctx.Step(`^task "([^"]*)" is in_progress in the task tracker$`, c.orphanTaskIsInProgress)

	// ─── When ───
	ctx.Step(`^cloched starts up after an unclean shutdown$`, c.orphanClochedStartsUp)

	// ─── Then ───
	ctx.Step(`^the "release-task" phase of project "([^"]*)" runs once for task "([^"]*)"$`, c.orphanReleasePhaseRanOnce)
	ctx.Step(`^task "([^"]*)" is open in the task tracker$`, c.orphanTaskIsOpen)
}

func (c *orphanCtx) orphanProjectHasActiveRunWithTask(project, state, origin, runID, taskID string) error {
	return c.addRun(project, state, origin, runID, taskID)
}

// orphanClochedStartsUp runs cloched's stale-run sweep and task release the
// way cmd/cloched/main.go does. The releaser records the call and runs the
// real ClocheServer.ReleaseTask.
func (c *orphanCtx) orphanClochedStartsUp() error {
	if err := c.ensureStore(); err != nil {
		return err
	}
	ctx := context.Background()
	failed, err := c.store.FailStaleRuns(ctx)
	if err != nil {
		c.startErr = err
		return err
	}
	host.ReleaseOrphanedTasks(ctx, failed, c.releaser, &c.log)
	return nil
}

// orphanTaskIsInProgress marks taskID in_progress in the file tracker of the
// project whose run claims it.
func (c *orphanCtx) orphanTaskIsInProgress(taskID string) error {
	project, ok := c.runProject[taskID]
	if !ok {
		return fmt.Errorf("no run claims task %s", taskID)
	}
	dir, err := c.ensureProject(project)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "tracker", taskID), []byte("in_progress\n"), 0o644)
}

// orphanLoopRunsNextPass runs one pass of a real orchestration loop (Once)
// over each project. list-tasks reads the file tracker; main records the
// dispatched task instead of starting a workflow.
func (c *orphanCtx) orphanLoopRunsNextPass() error {
	for _, dir := range c.projects {
		dir := dir
		listTasks := func(_ context.Context, _ string) ([]host.Task, error) {
			entries, err := os.ReadDir(filepath.Join(dir, "tracker"))
			if err != nil {
				return nil, err
			}
			var tasks []host.Task
			for _, e := range entries {
				data, err := os.ReadFile(filepath.Join(dir, "tracker", e.Name()))
				if err != nil {
					return nil, err
				}
				tasks = append(tasks, host.Task{ID: e.Name(), Title: e.Name(), Status: strings.TrimSpace(string(data))})
			}
			return tasks, nil
		}
		mainFn := func(_ context.Context, _, taskID, _, _ string) (*host.RunResult, error) {
			c.loopMu.Lock()
			c.loopDispatched = append(c.loopDispatched, taskID)
			c.loopMu.Unlock()
			return &host.RunResult{State: domain.RunStateSucceeded}, nil
		}
		loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: dir, MaxConcurrent: 1, Once: true}, c.store, listTasks, mainFn)
		c.loopMu.Lock()
		before := len(c.loopDispatched)
		c.loopMu.Unlock()
		loop.Start()
		// Once stops the loop as soon as it launches; main runs after, so
		// wait for the dispatch itself (or give up after a few seconds).
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			c.loopMu.Lock()
			n := len(c.loopDispatched)
			c.loopMu.Unlock()
			if n > before {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		loop.Stop()
	}
	return nil
}

func (c *orphanCtx) orphanReleasePhaseRanOnce(project, taskID string) error {
	n, err := c.releasePhaseRuns(project, taskID)
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("release-task of %s ran %d times for %s, want 1; log:\n%s", project, n, taskID, c.log.String())
	}
	return nil
}

func (c *orphanCtx) orphanTaskIsOpen(taskID string) error {
	project, ok := c.runProject[taskID]
	if !ok {
		return fmt.Errorf("no run claims task %s", taskID)
	}
	status, err := c.trackerStatus(project, taskID)
	if err != nil {
		return err
	}
	if status != "open" {
		return fmt.Errorf("task %s is %q in the tracker, want open", taskID, status)
	}
	return nil
}

// orphanClochedFinishesStartup checks the startup sweep returned normally
// (a failed release did not abort it).
func (c *orphanCtx) orphanClochedFinishesStartup() error {
	return c.startErr
}
