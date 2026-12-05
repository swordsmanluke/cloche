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

// ReleaseOrphanedTasks releases the task of every run in failed that the
// orchestration loop started (not user-initiated) and that has a task id.
// failed is the list FailStaleRuns returned. Without a release the task stays
// in_progress with no run behind it, and the loop, which only dispatches open
// tasks, never picks it up again.
//
// Each (project, task) pair is released once, even when several runs of the
// same attempt (a host run and its child runs) carry the task id. Manually
// started runs keep their claim. Parked runs never reach here: FailStaleRuns
// leaves them alone. A release error is logged and the sweep goes on.
func ReleaseOrphanedTasks(ctx context.Context, failed []*domain.Run, releaser StaleTaskReleaser, logw io.Writer) {
	type key struct{ projectDir, taskID string }
	seen := make(map[key]bool)
	for _, r := range failed {
		if r.UserInitiated || r.TaskID == "" {
			continue
		}
		k := key{r.ProjectDir, r.TaskID}
		if seen[k] {
			continue
		}
		seen[k] = true
		fmt.Fprintf(logw, "startup: releasing task %s (run %s, project %s)\n", r.TaskID, r.ID, r.ProjectDir)
		if err := releaser.ReleaseTask(ctx, r.ProjectDir, r.TaskID); err != nil {
			fmt.Fprintf(logw, "warning: startup: failed to release task %s (run %s, project %s): %v\n", r.TaskID, r.ID, r.ProjectDir, err)
		}
	}
}
