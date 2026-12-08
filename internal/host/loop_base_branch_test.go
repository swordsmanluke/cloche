package host_test

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

// A dispatch refused for its base: label must not claim the task in the
// tracker, and must leave the previously stored base alone.
func TestLoop_BadBaseLabelDoesNotClaim(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	require.NoError(t, store.SaveTask(ctx, &domain.Task{ID: "t1", BaseBranch: "release"}))

	dir := t.TempDir() // not a git repository, so no branch resolves
	claimed, ran := false, false
	loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: dir, Once: true}, store,
		func(context.Context, string) ([]host.Task, error) {
			return []host.Task{{ID: "t1", Labels: []string{"base:gone"}}}, nil
		},
		func(context.Context, string, string, string, string) (*host.RunResult, error) {
			ran = true
			return &host.RunResult{State: domain.RunStateSucceeded}, nil
		})
	loop.SetTaskStore(store)
	loop.SetClaimFunc(func(context.Context, string, string, string) (*host.ClaimResult, error) {
		claimed = true
		return nil, nil
	})
	done := make(chan struct{})
	loop.SetOnAttemptComplete(func(string) { close(done) })
	loop.Start()
	defer loop.Stop()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("attempt did not complete")
	}
	assert.False(t, claimed, "claim-task ran")
	assert.False(t, ran, "main ran")
	task, err := store.GetTask(ctx, "t1")
	require.NoError(t, err)
	assert.Equal(t, "release", task.BaseBranch)
	assert.Equal(t, domain.TaskStatusFailed, task.Status)
}

// repoWithReleaseBranch makes a repository that has a "release" branch.
func repoWithReleaseBranch(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init"},
		{"branch", "release"},
	} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	return dir
}

// The attempt record carries the base into seeding and landing. It stays empty
// for a task without one: "main" would move work off the checked-out branch.
func TestLoop_AttemptRecordsBaseBranch(t *testing.T) {
	dir := repoWithReleaseBranch(t)

	for name, tc := range map[string]struct {
		task host.Task
		want string
	}{
		"field": {host.Task{ID: "t1", BaseBranch: "release"}, "release"},
		"label": {host.Task{ID: "t1", Labels: []string{"base:release"}}, "release"},
		"none":  {host.Task{ID: "t1"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()

			// What main can read back when it starts is what seeds its containers.
			seen := make(chan string, 1)
			loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: dir, Once: true}, store,
				func(context.Context, string) ([]host.Task, error) { return []host.Task{tc.task}, nil },
				func(ctx context.Context, _, _, _, attemptID string) (*host.RunResult, error) {
					attempt, err := store.GetAttempt(ctx, attemptID)
					if err != nil {
						seen <- err.Error()
					} else {
						seen <- attempt.BaseBranch
					}
					return &host.RunResult{State: domain.RunStateSucceeded}, nil
				})
			loop.SetTaskStore(store)
			done := make(chan struct{})
			loop.SetOnAttemptComplete(func(string) { close(done) })
			loop.Start()
			defer loop.Stop()

			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("attempt did not complete")
			}
			assert.Equal(t, tc.want, <-seen)
		})
	}
}

// failingAttemptStore cannot store attempts.
type failingAttemptStore struct{ *sqlite.Store }

func (failingAttemptStore) SaveAttempt(context.Context, *domain.Attempt) error {
	return errors.New("disk full")
}

// Running without the record would land the work on the checked-out branch.
func TestLoop_UnstoredBaseBranchDoesNotRunMain(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	dir := repoWithReleaseBranch(t)

	var ran atomic.Bool
	loop := host.NewPhaseLoop(host.LoopConfig{ProjectDir: dir, Once: true}, failingAttemptStore{store},
		func(context.Context, string) ([]host.Task, error) {
			return []host.Task{{ID: "t1", BaseBranch: "release"}}, nil
		},
		func(context.Context, string, string, string, string) (*host.RunResult, error) {
			ran.Store(true)
			return &host.RunResult{State: domain.RunStateSucceeded}, nil
		})
	loop.Start()
	defer loop.Stop()

	require.Eventually(t, func() bool {
		runs, err := store.ListRuns(context.Background(), time.Time{})
		return err == nil && len(runs) == 1 && runs[0].State == domain.RunStateFailed &&
			strings.Contains(runs[0].ErrorMessage, "disk full")
	}, 10*time.Second, 20*time.Millisecond)
	assert.False(t, ran.Load(), "main ran")
}
