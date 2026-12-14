package host_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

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

	host.ReleaseOrphanedTasks(context.Background(), failed, rel, &fakeClearer{}, nil, time.Now(), &log)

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

	host.ReleaseOrphanedTasks(context.Background(), failed, rel, &fakeClearer{}, nil, time.Now(), &bytes.Buffer{})

	assert.Equal(t, []string{"/work/alpha|alpha-1", "/work/beta|alpha-1"}, rel.calls)
}

func TestReleaseOrphanedTasks_ErrorIsLoggedAndSweepContinues(t *testing.T) {
	failed := []*domain.Run{
		staleRun("r-100", "/work/alpha", "alpha-1", false),
		staleRun("r-200", "/work/beta", "beta-7", false),
	}
	rel := &fakeReleaser{failOn: map[string]error{"alpha-1": errors.New("boom")}}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), failed, rel, &fakeClearer{}, nil, time.Now(), &log)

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

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, &fakeClearer{}, nil, time.Now(), &log)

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

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, clr, nil, time.Now(), &bytes.Buffer{})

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

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, clr, nil, time.Now(), &bytes.Buffer{})

	assert.Empty(t, rel.calls)
	assert.ElementsMatch(t, []string{"manual", "notask"}, clr.cleared)
}

func TestReleaseOrphanedTasks_ClearFailureIsOnlyLogged(t *testing.T) {
	runs := []*domain.Run{shutdownRun("a", "/work/alpha", "alpha-1", false)}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), runs, &fakeReleaser{}, &fakeClearer{err: errors.New("db gone")}, nil, time.Now(), &log)

	assert.Contains(t, log.String(), "failed to clear shutdown marker")
}

type fakeActive struct {
	live  map[string]bool // "projectDir|taskID"
	err   error
	calls [][]string // excludeRunIDs per call
}

func (f *fakeActive) HasActiveRunForTask(_ context.Context, projectDir, taskID string, exclude []string) (bool, error) {
	f.calls = append(f.calls, exclude)
	return f.live[projectDir+"|"+taskID], f.err
}

func TestReleaseOrphanedTasks_SkipsReclaimedTaskAndClearsMarkers(t *testing.T) {
	runs := []*domain.Run{
		shutdownRun("r-1", "/work/alpha", "alpha-1", false),
		shutdownRun("r-2", "/work/alpha", "alpha-1", false),
		shutdownRun("r-3", "/work/alpha", "alpha-2", false),
	}
	rel, clr := &fakeReleaser{}, &fakeClearer{}
	act := &fakeActive{live: map[string]bool{"/work/alpha|alpha-1": true}}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, clr, act, time.Now(), &log)

	assert.Equal(t, []string{"/work/alpha|alpha-2"}, rel.calls)
	assert.ElementsMatch(t, []string{"r-1", "r-2", "r-3"}, clr.cleared)
	assert.Contains(t, log.String(), "skipping release of task alpha-1")
	assert.Equal(t, []string{"r-1", "r-2"}, act.calls[0], "swept runs are excluded from the lookup")
}

func TestReleaseOrphanedTasks_LookupErrorFallsBackToRelease(t *testing.T) {
	runs := []*domain.Run{shutdownRun("r-1", "/work/alpha", "alpha-1", false)}
	rel, clr := &fakeReleaser{}, &fakeClearer{}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), runs, rel, clr, &fakeActive{err: errors.New("db gone")}, time.Now(), &log)

	assert.Equal(t, []string{"/work/alpha|alpha-1"}, rel.calls)
	assert.Equal(t, []string{"r-1"}, clr.cleared)
	assert.Contains(t, log.String(), "warning")
}

func TestReleaseOrphanedTasks_OldMarkersAreGivenUp(t *testing.T) {
	now := time.Now()
	old := shutdownRun("r-old", "/work/alpha", "alpha-1", false)
	old.CompletedAt = now.Add(-8 * 24 * time.Hour)
	recent := shutdownRun("r-new", "/work/alpha", "alpha-2", false)
	recent.CompletedAt = now.Add(-24 * time.Hour)
	rel, clr := &fakeReleaser{}, &fakeClearer{}
	var log bytes.Buffer

	host.ReleaseOrphanedTasks(context.Background(), []*domain.Run{old, recent}, rel, clr, nil, now, &log)

	assert.Equal(t, []string{"/work/alpha|alpha-2"}, rel.calls)
	assert.Contains(t, clr.cleared, "r-old")
	assert.Contains(t, log.String(), "warning: startup: giving up releasing task alpha-1")
}

func TestReleaseOrphanedTasks_OldFailingRunIsNotRetried(t *testing.T) {
	now := time.Now()
	old := shutdownRun("r-old", "/work/alpha", "alpha-1", false)
	old.CompletedAt = now.Add(-8 * 24 * time.Hour)
	rel := &fakeReleaser{failOn: map[string]error{"alpha-1": errors.New("no project dir")}}
	clr := &fakeClearer{}

	host.ReleaseOrphanedTasks(context.Background(), []*domain.Run{old}, rel, clr, nil, now, &bytes.Buffer{})

	assert.Empty(t, rel.calls)
	assert.Equal(t, []string{"r-old"}, clr.cleared)
}
