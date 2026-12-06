package docker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swordsmanluke/cloche/internal/ports"
)

func staticInspect(statuses ...*ports.ContainerStatus) func(context.Context, string) (*ports.ContainerStatus, error) {
	i := 0
	return func(context.Context, string) (*ports.ContainerStatus, error) {
		s := statuses[min(i, len(statuses)-1)]
		i++
		return s, nil
	}
}

func TestRunningPollSchedule_NormalIsFasterThanLocked(t *testing.T) {
	na, ni := runningPollSchedule(false)
	la, li := runningPollSchedule(true)
	assert.Less(t, ni, li, "normal runs poll sooner")
	assert.Equal(t, 5, la, "locked keeps the five-observation settle window")
	assert.Equal(t, 300*time.Millisecond, li)
	// The normal window must not be shorter than before (5 x 300ms).
	assert.GreaterOrEqual(t, time.Duration(na)*ni, 1200*time.Millisecond)
}

func TestPollRunning_NormalNoticesRunningAtOnce(t *testing.T) {
	a, i := runningPollSchedule(false)
	start := time.Now()
	err := pollRunning(context.Background(), staticInspect(
		&ports.ContainerStatus{}, &ports.ContainerStatus{Running: true}), "c", false, a, i)
	require.NoError(t, err)
	settleWindow := time.Duration(settleAttempts-1) * settleInterval
	assert.Less(t, time.Since(start), settleWindow/2, "normal start ends well before the settle window")
}

func TestPollRunning_LockedObservesFullSettleWindow(t *testing.T) {
	a, i := runningPollSchedule(true)
	start := time.Now()
	err := pollRunning(context.Background(), staticInspect(&ports.ContainerStatus{Running: true}), "c", true, a, i)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), time.Duration(settleAttempts-1)*settleInterval,
		"a running locked container is only accepted after the whole window")
}

func TestPollRunning_LockedLockdownFailureFailsClosed(t *testing.T) {
	a, i := runningPollSchedule(true)
	exited := &ports.ContainerStatus{FinishedAt: time.Now(), ExitCode: lockdownFailedExitCode}
	err := pollRunning(context.Background(), staticInspect(&ports.ContainerStatus{Running: true}, exited), "c", true, a, i)
	require.Error(t, err)
	assert.NotErrorIs(t, err, errNotRunningYet)
	assert.Contains(t, err.Error(), "lock-down could not be applied")
}

func TestPollRunning_NeverRunningReportsNoVerdict(t *testing.T) {
	err := pollRunning(context.Background(), staticInspect(&ports.ContainerStatus{}), "c", false, 3, time.Millisecond)
	assert.True(t, errors.Is(err, errNotRunningYet))
}
