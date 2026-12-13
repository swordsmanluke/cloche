package features_test

import (
	"context"
	"fmt"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initElapsedAttemptStartScenarios) }

// seedAttempts saves the task and one attempt per start time (oldest first)
// and returns the last attempt's ID.
func (w *elapsedWorld) seedAttempts(starts ...time.Duration) (string, error) {
	if err := w.setup(); err != nil {
		return "", err
	}
	ctx := context.Background()
	now := time.Now()
	task := &domain.Task{ID: "t-1", Title: "Elapsed task", Source: domain.TaskSourceExternal, ProjectDir: w.dir, CreatedAt: now.Add(-2 * time.Hour)}
	if err := w.store.SaveTask(ctx, task); err != nil {
		return "", err
	}
	var id string
	for i, ago := range starts {
		id = fmt.Sprintf("t-1-att%d", i+1)
		if err := w.store.SaveAttempt(ctx, &domain.Attempt{ID: id, TaskID: "t-1", StartedAt: now.Add(-ago), Result: domain.AttemptResultRunning}); err != nil {
			return "", err
		}
	}
	return id, nil
}

// startRun records the running run (in a slot) for attemptID, started runAgo ago.
func (w *elapsedWorld) startRun(attemptID string, runAgo time.Duration) error {
	ctx := context.Background()
	w.runID = "run-t-1"
	r := domain.NewRun(w.runID, "develop")
	r.ProjectDir, r.TaskID, r.AttemptID, r.State, r.StartedAt = w.dir, "t-1", attemptID, domain.RunStateRunning, time.Now().Add(-runAgo)
	r.ActiveSteps = []string{"s2"}
	if err := w.store.CreateRun(ctx, r); err != nil {
		return err
	}
	w.occ.occ.Slots = append(w.occ.occ.Slots, web.OccupancySlot{RunID: w.runID, TaskID: "t-1", CurrentStep: "s2"})
	return nil
}

func initElapsedAttemptStartScenarios(ctx *godog.ScenarioContext) {
	var attemptID string
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		attemptID = ""
		return c, nil
	})
	ctx.Step(`^a project with a task with an older attempt from 1 hour ago and a current attempt from 10 minutes ago$`, func() (err error) {
		attemptID, err = activeTasksTableElapsed.seedAttempts(time.Hour, 10*time.Minute)
		return err
	})
	ctx.Step(`^the running run belongs to the current attempt and started 1 minute ago$`, func() error {
		return activeTasksTableElapsed.startRun(attemptID, time.Minute)
	})
	ctx.Step(`^the task's Elapsed cell shows about (\d+) minutes$`, func(n int) error {
		return activeTasksTableElapsed.cellIs("Elapsed", fmt.Sprintf("%dm", n))
	})
}
