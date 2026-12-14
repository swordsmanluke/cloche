package host_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

// fakeReleaser records release calls and can fail chosen tasks.
type fakeReleaser struct {
	calls  []string // "projectDir|taskID"
	failOn map[string]error
}

func (f *fakeReleaser) ReleaseTask(_ context.Context, projectDir, taskID string) error {
	f.calls = append(f.calls, projectDir+"|"+taskID)
	return f.failOn[taskID]
}

// fakeClearer records the run IDs whose marker was cleared.
type fakeClearer struct {
	cleared []string
	err     error
}

func (f *fakeClearer) ClearShutdownMarker(_ context.Context, ids []string) error {
	f.cleared = append(f.cleared, ids...)
	return f.err
}

func staleRun(id, project, taskID string, userInitiated bool) *domain.Run {
	r := domain.NewRun(id, "develop")
	r.ProjectDir = project
	r.TaskID = taskID
	r.UserInitiated = userInitiated
	r.Fail("daemon restarted while run was active")
	return r
}

func TestReleaseOrphanedTasks_ReleasesOnlyAutoRunsWithTask(t *testing.T) {
	failed := []*domain.Run{
		staleRun("r-100", "/work/alpha", "alpha-1", false),
		staleRun("r-400", "/work/alpha", "alpha-3", true), // manual
		staleRun("r-500", "/work/alpha", "", false),       // no task id
	}
	rel := &fakeReleaser{}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), failed, rel, &fakeClearer{}, &log)

	assert.Equal(t, []string{"/work/alpha|alpha-1"}, rel.calls)
	assert.Contains(t, log.String(), "startup: releasing task alpha-1 (run r-100, project /work/alpha)")
	assert.NotContains(t, log.String(), "alpha-3")
}

// A host run and its child runs share the task id; the task is released once.
func TestReleaseOrphanedTasks_OneReleasePerProjectTask(t *testing.T) {
	failed := []*domain.Run{
		staleRun("main", "/work/alpha", "alpha-1", false),
		staleRun("develop", "/work/alpha", "alpha-1", false),
		staleRun("main", "/work/beta", "alpha-1", false), // same id, other project
	}
	rel := &fakeReleaser{}

	host.ReleaseOrphanedTasks(context.Background(), failed, rel, &fakeClearer{}, &bytes.Buffer{})

	assert.Equal(t, []string{"/work/alpha|alpha-1", "/work/beta|alpha-1"}, rel.calls)
}

func TestReleaseOrphanedTasks_ErrorIsLoggedAndSweepContinues(t *testing.T) {
	failed := []*domain.Run{
		staleRun("r-100", "/work/alpha", "alpha-1", false),
		staleRun("r-200", "/work/beta", "beta-7", false),
	}
	rel := &fakeReleaser{failOn: map[string]error{"alpha-1": errors.New("boom")}}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), failed, rel, &fakeClearer{}, &log)

	assert.Len(t, rel.calls, 2)
	assert.Contains(t, log.String(), "warning: startup: failed to release task alpha-1 (run r-100, project /work/alpha): boom")
}

func shutdownRun(id, project, taskID string, userInitiated bool) *domain.Run {
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.TaskID, r.UserInitiated = project, taskID, userInitiated
	r.CancelForShutdown()
	return r
}

func TestReleaseOrphanedTasks_ShutdownCancelledRuns(t *testing.T) {
	runs := []*domain.Run{
		shutdownRun("a", "/work/alpha", "alpha-1", false),
		shutdownRun("b", "/work/alpha", "alpha-1", false), // duplicate
		shutdownRun("c", "/work/alpha", "alpha-2", true),  // manual
		shutdownRun("d", "/work/alpha", "", false),        // no task
		shutdownRun("e", "/work/alpha", "alpha-3", false),
	}
	rel := &fakeReleaser{failOn: map[string]error{"alpha-1": errors.New("boom")}}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, &fakeClearer{}, &log)

	assert.Equal(t, []string{"/work/alpha|alpha-1", "/work/alpha|alpha-3"}, rel.calls)
	assert.Contains(t, log.String(), "failed to release task alpha-1")
}

func TestReleaseOrphanedTasks_ClearsMarkerOnlyAfterSuccessfulRelease(t *testing.T) {
	runs := []*domain.Run{
		shutdownRun("a", "/work/alpha", "alpha-1", false), // release fails
		shutdownRun("b", "/work/alpha", "alpha-1", false), // same pair
		shutdownRun("c", "/work/alpha", "alpha-3", false), // release succeeds
		shutdownRun("d", "/work/alpha", "alpha-3", false), // same pair
	}
	rel := &fakeReleaser{failOn: map[string]error{"alpha-1": errors.New("boom")}}
	clr := &fakeClearer{}

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, clr, &bytes.Buffer{})

	assert.Len(t, rel.calls, 2, "one release per pair")
	assert.ElementsMatch(t, []string{"c", "d"}, clr.cleared)
}

// Runs that are never released must not be returned at every startup.
func TestReleaseOrphanedTasks_ClearsMarkerOfRunsThatAreNeverReleased(t *testing.T) {
	runs := []*domain.Run{
		shutdownRun("manual", "/work/alpha", "alpha-2", true),
		shutdownRun("notask", "/work/alpha", "", false),
	}
	rel := &fakeReleaser{}
	clr := &fakeClearer{}

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, clr, &bytes.Buffer{})

	assert.Empty(t, rel.calls)
	assert.ElementsMatch(t, []string{"manual", "notask"}, clr.cleared)
}

func TestReleaseOrphanedTasks_ClearFailureIsOnlyLogged(t *testing.T) {
	runs := []*domain.Run{shutdownRun("a", "/work/alpha", "alpha-1", false)}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), runs, &fakeReleaser{}, &fakeClearer{err: errors.New("db gone")}, &log)

	assert.Contains(t, log.String(), "failed to clear shutdown marker")
}
