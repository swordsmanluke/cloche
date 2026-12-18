package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module"
)

func TestRunTaskStatus(t *testing.T) {
	run := func(out map[string]string, err error) TrackerPhaseFunc {
		return func(ctx context.Context, dir, slot string, in map[string]string) (map[string]string, error) {
			assert.Equal(t, SlotUpdateTask, slot)
			assert.Equal(t, "get", in["action"])
			assert.Equal(t, "T-1", in["target_task_id"])
			return out, err
		}
	}
	cases := []struct {
		name    string
		out     map[string]string
		err     error
		want    TrackerStatus
		wantErr error
	}{
		{"closed", map[string]string{"task_found": "true", "task_status": "closed"}, nil, TrackerClosed, nil},
		{"closed any case", map[string]string{"task_found": "true", "task_status": "Closed"}, nil, TrackerClosed, nil},
		{"open", map[string]string{"task_found": "true", "task_status": "open"}, nil, TrackerOpen, nil},
		{"in progress is open", map[string]string{"task_found": "true", "task_status": "in_progress"}, nil, TrackerOpen, nil},
		{"not found is unknown", map[string]string{"task_found": "false"}, nil, TrackerUnknown, nil},
		{"no slot", nil, fmt.Errorf("resolving update-task: %w", module.ErrSlotNotFound), TrackerUnknown, ErrNoStatusContract},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RunTaskStatus(context.Background(), run(tc.out, tc.err), "/p", "T-1")
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
		})
	}
	t.Run("phase failure", func(t *testing.T) {
		boom := errors.New("bd down")
		_, err := RunTaskStatus(context.Background(), run(nil, boom), "/p", "T-1")
		assert.ErrorIs(t, err, boom)
		assert.NotErrorIs(t, err, ErrNoStatusContract)
	})
}

type fakeRunLister map[domain.RunState][]*domain.Run

func (f fakeRunLister) ListRunsFiltered(_ context.Context, fl domain.RunListFilter) ([]*domain.Run, error) {
	return f[fl.State], nil
}

type fakeLookup struct {
	status map[string]TrackerStatus
	errs   map[string]error
	calls  []string
}

func (f *fakeLookup) TaskStatus(_ context.Context, _, id string) (TrackerStatus, error) {
	f.calls = append(f.calls, id)
	return f.status[id], f.errs[id]
}

type fakeCanceller struct{ cancelled []string }

func (f *fakeCanceller) CancelTaskRuns(_ context.Context, _, id string) error {
	f.cancelled = append(f.cancelled, id)
	return nil
}

func mkRun(id, task string, st domain.RunState) *domain.Run {
	return &domain.Run{ID: id, TaskID: task, ProjectDir: "/p", State: st}
}

func TestCancelRunsOfClosedTasks(t *testing.T) {
	runs := fakeRunLister{
		domain.RunStateWaiting: {mkRun("r1", "closed-1", domain.RunStateWaiting), mkRun("r1b", "closed-1", domain.RunStateWaiting), mkRun("r2", "open-1", domain.RunStateWaiting)},
		domain.RunStatePending: {mkRun("r3", "closed-2", domain.RunStatePending), mkRun("r4", "err-1", domain.RunStatePending), mkRun("r5", "unk-1", domain.RunStatePending), mkRun("r6", "", domain.RunStatePending)},
		domain.RunStateParked:  {mkRun("r7", "closed-3", domain.RunStateParked), mkRun("r8", "nocontract", domain.RunStateParked)},
	}
	lookup := &fakeLookup{
		status: map[string]TrackerStatus{"closed-1": TrackerClosed, "closed-2": TrackerClosed, "closed-3": TrackerClosed, "open-1": TrackerOpen, "unk-1": TrackerUnknown},
		errs:   map[string]error{"err-1": errors.New("tracker down"), "nocontract": ErrNoStatusContract},
	}
	c := &fakeCanceller{}
	var logs bytes.Buffer
	CancelRunsOfClosedTasks(context.Background(), runs, lookup, c, &logs)

	assert.ElementsMatch(t, []string{"closed-1", "closed-2", "closed-3"}, c.cancelled)
	assert.Len(t, lookup.calls, 7, "one lookup per task, runs without task skipped")
	assert.Contains(t, logs.String(), "err-1")
	assert.Contains(t, logs.String(), "tracker down")
}

type blockingLookup struct {
	status map[string]TrackerStatus
	hang   map[string]bool
}

func (b *blockingLookup) TaskStatus(ctx context.Context, _, id string) (TrackerStatus, error) {
	if b.hang[id] {
		<-ctx.Done()
		return TrackerUnknown, ctx.Err()
	}
	return b.status[id], nil
}

func TestCancelRunsOfClosedTasks_LookupTimeout(t *testing.T) {
	old := taskLookupTimeout
	taskLookupTimeout = 20 * time.Millisecond
	defer func() { taskLookupTimeout = old }()

	runs := fakeRunLister{domain.RunStatePending: {
		{ID: "r1", TaskID: "HUNG", ProjectDir: "/p"},
		{ID: "r2", TaskID: "DONE", ProjectDir: "/p"},
	}}
	lookup := &blockingLookup{
		status: map[string]TrackerStatus{"DONE": TrackerClosed},
		hang:   map[string]bool{"HUNG": true},
	}
	c := &fakeCanceller{}
	var logs bytes.Buffer

	finished := make(chan struct{})
	go func() {
		CancelRunsOfClosedTasks(context.Background(), runs, lookup, c, &logs)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("sweep did not return: lookup timeout not applied")
	}

	assert.Equal(t, []string{"DONE"}, c.cancelled, "hung task left alone, later task still swept")
	assert.Contains(t, logs.String(), "HUNG")
	assert.Contains(t, logs.String(), "leaving its runs alone")
}
