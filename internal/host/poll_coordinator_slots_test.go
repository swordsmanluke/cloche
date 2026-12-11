package host

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPollCoordinator_SlotsAreScopedPerProject verifies that one project's
// loop cannot drain or grant another project's slot releases/resumes. A shared
// pool made loops steal each other's handoffs, leaving phantom in-flight
// slots that never completed.
func TestPollCoordinator_SlotsAreScopedPerProject(t *testing.T) {
	coord := NewPollCoordinator()

	stop := coord.serveSlots("/a")
	defer stop()
	loop := coord.ReleaseSlot("/a")
	assert.Equal(t, 0, coord.drainReleasedSlots("/b"))
	assert.Equal(t, 1, coord.drainReleasedSlots("/a"))

	done := make(chan struct{})
	go func() { coord.ReacquireSlot("/a", "run-a", "poll", loop); close(done) }()
	require.Eventually(t, func() bool { return coord.PendingResumeCount("/a") == 1 }, time.Second, 5*time.Millisecond)

	assert.False(t, coord.grantNextResume("/b"), "another project's loop must not grant this resume")
	assert.True(t, coord.grantNextResume("/a"))
	<-done
}

// TestPollCoordinator_ResumeWithoutServingLoop: a run waiting at a poll step
// must be able to finish when the loop that launched it is stopped, and a
// later loop, which never counted it, must not count it on resume.
func TestPollCoordinator_ResumeWithoutServingLoop(t *testing.T) {
	coord := NewPollCoordinator()
	assert.Nil(t, coord.ReleaseSlot("/a"), "no loop serves the scope")
	coord.ReacquireSlot("/a", "run", "poll", nil) // returns at once

	stop := coord.serveSlots("/a")
	assert.Equal(t, 0, coord.drainReleasedSlots("/a"), "a release made without a loop is not kept")
	loop := coord.ReleaseSlot("/a")
	done := make(chan struct{})
	go func() { coord.ReacquireSlot("/a", "run", "poll", loop); close(done) }()
	require.Eventually(t, func() bool { return coord.PendingResumeCount("/a") == 1 }, time.Second, 5*time.Millisecond)
	stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stopping the loop did not free the waiting run")
	}

	defer coord.serveSlots("/a")()
	coord.ReacquireSlot("/a", "run", "poll", loop) // the old loop's token: returns at once
	assert.Equal(t, 0, coord.PendingResumeCount("/a"))
}

// TestPollCoordinator_PollsWithoutDrivePolls: the first poll and the overage
// check fire from the session's own timers.
func TestPollCoordinator_PollsWithoutDrivePolls(t *testing.T) {
	coord := NewPollCoordinator()
	ch := coord.Register("run", "wait", func(context.Context) (string, error) { return "success", nil }, time.Hour)
	select {
	case res := <-ch:
		assert.Equal(t, "success", res)
	case <-time.After(5 * time.Second):
		t.Fatal("first poll did not fire")
	}

	hung := coord.Register("run", "hung", func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}, 20*time.Millisecond)
	select {
	case res := <-hung:
		assert.Equal(t, "fail", res)
	case <-time.After(5 * time.Second):
		t.Fatal("hung invocation was not failed")
	}
}
