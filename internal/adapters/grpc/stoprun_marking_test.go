package grpc_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	server "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

// markingStore records the cancelled writes StopRun makes, in order, and fails
// the one named in fail.
type markingStore struct {
	*sqlite.Store
	mu   sync.Mutex
	seq  *[]string
	fail string
}

func (s *markingStore) record(op string) {
	s.mu.Lock()
	*s.seq = append(*s.seq, op)
	s.mu.Unlock()
}

func (s *markingStore) UpdateRun(ctx context.Context, r *domain.Run) error {
	if r.State == domain.RunStateCancelled {
		s.record("UpdateRun")
		if s.fail == "UpdateRun" {
			return errors.New("injected UpdateRun failure")
		}
	}
	return s.Store.UpdateRun(ctx, r)
}

func (s *markingStore) GetAttempt(ctx context.Context, id string) (*domain.Attempt, error) {
	if s.fail == "GetAttempt" {
		return nil, errors.New("injected GetAttempt failure")
	}
	return s.Store.GetAttempt(ctx, id)
}

func (s *markingStore) SaveAttempt(ctx context.Context, a *domain.Attempt) error {
	if a.Result == domain.AttemptResultCancelled {
		s.record("SaveAttempt")
		if s.fail == "SaveAttempt" {
			return errors.New("injected SaveAttempt failure")
		}
	}
	return s.Store.SaveAttempt(ctx, a)
}

// hookStopRuntime runs onStop whenever a container is stopped, after recording it.
type hookStopRuntime struct {
	mockStopRuntime
	seq    *[]string
	onStop func(id string) error
}

func (r *hookStopRuntime) Stop(ctx context.Context, id string) error {
	_ = r.mockStopRuntime.Stop(ctx, id)
	*r.seq = append(*r.seq, "Stop "+id)
	if r.onStop != nil {
		return r.onStop(id)
	}
	return nil
}

func seedRunningRun(t *testing.T, store *sqlite.Store, task string) (runID, attemptID string) {
	t.Helper()
	ctx := context.Background()
	att := domain.NewAttempt(task)
	require.NoError(t, store.SaveAttempt(ctx, att))
	run := domain.NewRun("run-"+task, "develop")
	run.TaskID, run.AttemptID = task, att.ID
	run.Start()
	require.NoError(t, store.CreateRun(ctx, run))
	return run.ID, att.ID
}

func TestServer_StopRun_CancelledMarkingWritesAndFailures(t *testing.T) {
	cases := []struct {
		fail        string
		wantErr     string // substring of the StopRun error; empty means success
		wantLog     string
		wantStopped bool
	}{
		{fail: "", wantStopped: true},
		{fail: "SaveAttempt", wantErr: "injected SaveAttempt failure", wantLog: "injected SaveAttempt failure"},
		{fail: "UpdateRun", wantErr: "injected UpdateRun failure", wantLog: "injected UpdateRun failure"},
		{fail: "GetAttempt", wantErr: "injected GetAttempt failure"},
	}
	for _, tc := range cases {
		t.Run("fail_"+tc.fail, func(t *testing.T) {
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()
			runID, attemptID := seedRunningRun(t, store, "TASK-STOP")

			var seq []string
			rt := &hookStopRuntime{seq: &seq}
			srv := server.NewClocheServerWithCaptures(&markingStore{Store: store, seq: &seq, fail: tc.fail}, store, rt, "")
			srv.AddActiveRun(runID, "container-1")

			var logs bytes.Buffer
			log.SetOutput(&logs)
			defer log.SetOutput(os.Stderr)
			_, err = srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: "TASK-STOP"})
			log.SetOutput(os.Stderr)

			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			}
			if tc.wantLog != "" {
				assert.Contains(t, logs.String(), tc.wantLog)
			}
			if !tc.wantStopped {
				assert.Empty(t, rt.stopped, "container must stay running")
				return
			}
			r, err := store.GetRun(context.Background(), runID)
			require.NoError(t, err)
			a, err := store.GetAttempt(context.Background(), attemptID)
			require.NoError(t, err)
			assert.Equal(t, domain.RunStateCancelled, r.State)
			assert.Equal(t, domain.AttemptResultCancelled, a.Result)
			assert.ElementsMatch(t, []string{"UpdateRun", "SaveAttempt"}, seq[:2], "both writes come before the stop")
			assert.Equal(t, "Stop container-1", seq[2])
		})
	}
}

// The container's Stop plays the workflow failure path: it reads the run and
// attempt at once, and must already see them cancelled (also when the
// container is already gone and Stop errors).
func TestServer_StopRun_ContainerStopSeesCancelledRunAndAttempt(t *testing.T) {
	for _, gone := range []bool{false, true} {
		name := "container_running"
		if gone {
			name = "container_gone"
		}
		t.Run(name, func(t *testing.T) {
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()
			ctx := context.Background()
			runID, attemptID := seedRunningRun(t, store, "TASK-A")

			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			var seq []string
			var runAtStop domain.RunState
			var attemptAtStop domain.AttemptResult
			var ctxCancelledAtStop bool
			rt := &hookStopRuntime{seq: &seq, onStop: func(string) error {
				r, _ := store.GetRun(ctx, runID)
				a, _ := store.GetAttempt(ctx, attemptID)
				runAtStop, attemptAtStop, ctxCancelledAtStop = r.State, a.Result, runCtx.Err() != nil
				if gone {
					return errors.New("no such container")
				}
				return nil
			}}
			srv := server.NewClocheServerWithCaptures(store, store, rt, "")
			srv.TrackContainerRun(runID, "ctr-1", cancel)

			_, err = srv.StopRun(ctx, &pb.StopRunRequest{TaskId: "TASK-A"})
			require.NoError(t, err)

			assert.Equal(t, domain.RunStateCancelled, runAtStop)
			assert.Equal(t, domain.AttemptResultCancelled, attemptAtStop)
			assert.False(t, ctxCancelledAtStop, "run context is cancelled only after the container stops")
			assert.Error(t, runCtx.Err())
			r, err := store.GetRun(ctx, runID)
			require.NoError(t, err)
			assert.Equal(t, domain.RunStateCancelled, r.State)
		})
	}
}

func TestServer_StopRun_FailedAttemptWriteOnHostRunAllowsLaterCancel(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	runID, _ := seedRunningRun(t, store, "TASK-HOST")

	cancel := &fakeHostCancel{}
	srv := server.NewClocheServerWithCaptures(saveAttemptFailStore{store}, store, &mockStopRuntime{}, "")
	srv.AddActiveHostRun(runID, cancel.cancel)
	_, err = srv.StopRun(ctx, &pb.StopRunRequest{TaskId: "TASK-HOST"})
	require.Error(t, err)
	r, err := store.GetRun(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunStateRunning, r.State)
	assert.True(t, r.CompletedAt.IsZero())
	assert.False(t, cancel.wasCalled())

	healthy := server.NewClocheServerWithCaptures(store, store, &mockStopRuntime{}, "")
	healthy.AddActiveHostRun(runID, cancel.cancel)
	_, err = healthy.StopRun(ctx, &pb.StopRunRequest{TaskId: "TASK-HOST"})
	require.NoError(t, err)
	assert.True(t, cancel.wasCalled())
}

type fakeStatus struct {
	status host.TrackerStatus
	err    error
}

func (f fakeStatus) TaskStatus(context.Context, string, string) (host.TrackerStatus, error) {
	return f.status, f.err
}

// An abort closes the task in the tracker after the run is marked cancelled;
// a missing close contract or an already-closed task does not fail the stop;
// any other close failure is reported with the run still cancelled.
func TestServer_StopRun_ClosesTaskInTracker(t *testing.T) {
	cases := []struct {
		name       string
		status     fakeStatus
		closeErr   error
		wantClosed bool
		wantErr    string
	}{
		{name: "open task is closed", status: fakeStatus{status: host.TrackerOpen}, wantClosed: true},
		{name: "lookup failure still closes", status: fakeStatus{err: errors.New("down")}, wantClosed: true},
		{name: "already closed task not closed again", status: fakeStatus{status: host.TrackerClosed}},
		{name: "no close contract is fine", status: fakeStatus{status: host.TrackerOpen}, closeErr: host.ErrNoCloseContract, wantClosed: true},
		{name: "close failure reported", status: fakeStatus{status: host.TrackerOpen}, closeErr: errors.New("bd exploded"), wantClosed: true, wantErr: "bd exploded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, err := sqlite.NewStore(":memory:")
			require.NoError(t, err)
			defer store.Close()
			ctx := context.Background()
			att := domain.NewAttempt("T-W")
			require.NoError(t, store.SaveAttempt(ctx, att))
			run := domain.NewRun("run-w", "develop")
			run.TaskID, run.AttemptID, run.ProjectDir = "T-W", att.ID, "/proj"
			run.State = domain.RunStateWaiting
			require.NoError(t, store.CreateRun(ctx, run))

			srv := server.NewClocheServerWithCaptures(store, store, &mockStopRuntime{}, "")
			srv.SetTaskStatusLookup(tc.status)
			var closedIDs []string
			var stateAtClose domain.RunState
			srv.SetTaskCloser(func(ctx context.Context, dir, id string) error {
				closedIDs = append(closedIDs, dir+":"+id)
				r, _ := store.GetRun(ctx, run.ID)
				stateAtClose = r.State
				return tc.closeErr
			})

			_, err = srv.StopRun(ctx, &pb.StopRunRequest{TaskId: "T-W"})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			r, _ := store.GetRun(ctx, run.ID)
			assert.Equal(t, domain.RunStateCancelled, r.State)
			if tc.wantClosed {
				assert.Equal(t, []string{"/proj:T-W"}, closedIDs)
				assert.Equal(t, domain.RunStateCancelled, stateAtClose, "closed after the run is cancelled")
			} else {
				assert.Empty(t, closedIDs)
			}
		})
	}
}

// CancelTaskRuns (the startup sweep's canceller) cancels without closing.
func TestServer_CancelTaskRuns_DoesNotTouchTracker(t *testing.T) {
	store, err := sqlite.NewStore(":memory:")
	require.NoError(t, err)
	defer store.Close()
	ctx := context.Background()
	att := domain.NewAttempt("T-C")
	require.NoError(t, store.SaveAttempt(ctx, att))
	run := domain.NewRun("run-c", "develop")
	run.TaskID, run.AttemptID, run.ProjectDir = "T-C", att.ID, "/proj"
	run.State = domain.RunStateWaiting
	require.NoError(t, store.CreateRun(ctx, run))

	srv := server.NewClocheServerWithCaptures(store, store, &mockStopRuntime{}, "")
	srv.SetTaskCloser(func(context.Context, string, string) error { t.Error("closer must not run"); return nil })
	require.NoError(t, srv.CancelTaskRuns(ctx, "/proj", "T-C"))

	r, _ := store.GetRun(ctx, run.ID)
	assert.Equal(t, domain.RunStateCancelled, r.State)
	a, _ := store.GetAttempt(ctx, att.ID)
	assert.Equal(t, domain.AttemptResultCancelled, a.Result)
}
