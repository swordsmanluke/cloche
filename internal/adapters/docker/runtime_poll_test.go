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

func TestPollRunning_NoticesRunningAtOnce(t *testing.T) {
	start := time.Now()
	err := pollRunning(context.Background(), staticInspect(
		&ports.ContainerStatus{}, &ports.ContainerStatus{Running: true}), "c", runningAttempts, runningInterval)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 600*time.Millisecond, "a start ends well before the window")
}

func TestPollRunning_NeverRunningReportsNoVerdict(t *testing.T) {
	err := pollRunning(context.Background(), staticInspect(&ports.ContainerStatus{}), "c", 3, time.Millisecond)
	assert.True(t, errors.Is(err, errNotRunningYet))
}
