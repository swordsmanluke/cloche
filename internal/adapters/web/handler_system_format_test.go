package web

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFormatUptime(t *testing.T) {
	assert.Equal(t, "6d 4h", formatUptime(6*24*time.Hour+4*time.Hour+30*time.Minute))
	assert.Equal(t, "4h 12m", formatUptime(4*time.Hour+12*time.Minute))
	assert.Equal(t, "5m", formatUptime(5*time.Minute))
}

func TestSystemRowRightNow(t *testing.T) {
	assert.Equal(t, "idle", systemProjectRow{LoopRunning: true}.RightNow())
	assert.Equal(t, "not picking up tasks", systemProjectRow{}.RightNow())
	assert.Equal(t, "2 running · 1 queued · 3 parked", systemProjectRow{LoopRunning: true, Running: 2, Queued: 1, Parked: 3}.RightNow())
}
