package main

import "context"

// logOnlyReleaser is the L1 stand-in for the startup task releaser
// (host.StaleTaskReleaser). host.ReleaseOrphanedTasks already logs
// "startup: releasing task <id> (run <run-id>, project <dir>)" before each
// call; this releaser then does nothing, so the task stays in_progress.
//
// TODO(wrapped_cloche-r3q.2): delete this and release through the project's
// real release-task phase (ClocheServer.ReleaseTask).
type logOnlyReleaser struct{}

func (logOnlyReleaser) ReleaseTask(ctx context.Context, projectDir, taskID string) error {
	return nil
}
