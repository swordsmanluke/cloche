package host

import (
	"context"
	"fmt"
	"io"
	"time"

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

// MaxShutdownMarkerAge bounds how long a shutdown-cancel marker is retried:
// a run completed longer ago than this is given up on (marker cleared, task
// not released), so a release that can never succeed (project dir deleted, no
// release-task workflow) is not retried at every startup forever.
const MaxShutdownMarkerAge = 7 * 24 * time.Hour

// ActiveRunChecker reports whether a run other than excludeRunIDs, in a
// non-terminal state (pending, running, waiting, parked), exists for the
// project and task. A task with such a run has been re-claimed since the swept
// run died, so releasing it would pull it from under that run. The sqlite
// store satisfies it.
type ActiveRunChecker interface {
	HasActiveRunForTask(ctx context.Context, projectDir, taskID string, excludeRunIDs []string) (bool, error)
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
//
// Two guards keep that retry bounded and safe. A task that another
// non-terminal run has re-claimed (per active) is not released; the markers of
// its swept runs are cleared. If the lookup fails, the release goes ahead (a
// warning is logged). A run completed more than MaxShutdownMarkerAge before
// now is not released at all: its marker is cleared with a warning. now is
// passed in so the age rule needs no clock.
func ReleaseOrphanedTasks(ctx context.Context, failed []*domain.Run, releaser StaleTaskReleaser, clearer ShutdownMarkerClearer, active ActiveRunChecker, now time.Time, logw io.Writer) {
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
		if !r.CompletedAt.IsZero() && now.Sub(r.CompletedAt) > MaxShutdownMarkerAge {
			fmt.Fprintf(logw, "warning: startup: giving up releasing task %s of run %s (project %s): completed %s ago, older than %s; clearing its shutdown marker\n",
				r.TaskID, r.ID, r.ProjectDir, now.Sub(r.CompletedAt).Round(time.Hour), MaxShutdownMarkerAge)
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
		if active != nil {
			live, err := active.HasActiveRunForTask(ctx, k.projectDir, k.taskID, groups[k])
			if err != nil {
				fmt.Fprintf(logw, "warning: startup: could not check whether task %s was re-claimed (project %s): %v; releasing anyway\n", r.TaskID, r.ProjectDir, err)
			} else if live {
				fmt.Fprintf(logw, "startup: skipping release of task %s (run %s, project %s): another run has re-claimed it\n", r.TaskID, r.ID, r.ProjectDir)
				clearMarkers(groups[k])
				continue
			}
		}
		fmt.Fprintf(logw, "startup: releasing task %s (run %s, project %s)\n", r.TaskID, r.ID, r.ProjectDir)
		if err := releaser.ReleaseTask(ctx, r.ProjectDir, r.TaskID); err != nil {
			fmt.Fprintf(logw, "warning: startup: failed to release task %s (run %s, project %s): %v\n", r.TaskID, r.ID, r.ProjectDir, err)
			continue
		}
		clearMarkers(groups[k])
	}
}
