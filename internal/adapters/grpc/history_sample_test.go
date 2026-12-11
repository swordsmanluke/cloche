package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// Waits are handed over once, and survive their loop being disabled before the
// next sample.
func TestEngineSample_WaitsOfStoppedLoop(t *testing.T) {
	s := NewClocheServerWithCaptures(nil, nil, nil, "")
	s.recordSlotWait("/p", 3, time.Minute)
	s.recordSlotWait("/p", 3, 0)

	assert.Equal(t, []domain.ProjectSample{{ProjectDir: "/p", SlotLimit: 3, Waits: []time.Duration{time.Minute, 0}}},
		s.EngineSample(context.Background()))
	assert.Empty(t, s.EngineSample(context.Background()))
}
