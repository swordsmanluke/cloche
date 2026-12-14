package host

import (
	"context"
	"fmt"
	"io"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// StaleTaskReleaser releases the task claim of a run that the daemon failed
// at startup because it was still active when the previous daemon stopped.
// The signature matches ClocheServer.ReleaseTask (the release-task phase the
// Web UI's manual release uses), so that server can satisfy it directly.
type StaleTaskReleaser interface {
	ReleaseTask(ctx context.Context, projectDir, taskID string) error
}

// ShutdownMarkerClearer clears the shutdown-cancel marker of runs whose task
// the startup sweep has dealt with. The sqlite store satisfies it.
type ShutdownMarkerClearer interface {
	ClearShutdownMarker(ctx context.Context, runIDs []string) error
}

// ReleaseOrphanedTasks releases the task of every run in failed that the
// orchestration loop started (not user-initiated) and that has a task id.
// failed is the list FailStaleRuns and TakeShutdownCancelledRuns returned.
// Without a release the task stays in_progress with no run behind it, and the
// loop, which only dispatches open tasks, never picks it up again.
//
// Each (project, task) pair is released once, even when several runs of the
// same attempt (a host run and its child runs) carry the task id. Manually
// started runs keep their claim. Parked runs never reach here: FailStaleRuns
// leaves them alone. A release error is logged and the sweep goes on.
//
// The shutdown-cancel marker of a run is cleared through clearer only once its
// task was released, so a failed release is retried at the next startup. Runs
// that are never released (manual, no task id) have their marker cleared at
// once so they are not returned at every startup. A clear failure is only
// logged: the release already happened and repeating it is harmless.
func ReleaseOrphanedTasks(ctx context.Context, failed []*domain.Run, releaser StaleTaskReleaser, clearer ShutdownMarkerClearer, logw io.Writer) {
	type key struct{ projectDir, taskID string }
	groups := make(map[key][]string)
	var order []key
	firstRun := make(map[key]*domain.Run)
	var skipped []string
	for _, r := range failed {
		if r.UserInitiated || r.TaskID == "" {
			skipped = append(skipped, r.ID)
			continue
		}
		k := key{r.ProjectDir, r.TaskID}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
			firstRun[k] = r
		}
		groups[k] = append(groups[k], r.ID)
	}
	clearMarkers := func(ids []string) {
		if len(ids) == 0 {
			return
		}
		if err := clearer.ClearShutdownMarker(ctx, ids); err != nil {
			fmt.Fprintf(logw, "warning: startup: failed to clear shutdown marker of run(s) %v: %v\n", ids, err)
		}
	}
	clearMarkers(skipped)
	for _, k := range order {
		r := firstRun[k]
		fmt.Fprintf(logw, "startup: releasing task %s (run %s, project %s)\n", r.TaskID, r.ID, r.ProjectDir)
		if err := releaser.ReleaseTask(ctx, r.ProjectDir, r.TaskID); err != nil {
			fmt.Fprintf(logw, "warning: startup: failed to release task %s (run %s, project %s): %v\n", r.TaskID, r.ID, r.ProjectDir, err)
			continue
		}
		clearMarkers(groups[k])
	}
}
