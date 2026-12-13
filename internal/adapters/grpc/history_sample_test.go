package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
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

// A project whose only activity is runs parked at a poll step is still
// reported, with the count in PollWaiting and no slot busy.
func TestEngineSample_PollWaiting(t *testing.T) {
	dir := t.TempDir()
	store := countingRunStore{waiting: 2}
	s := NewClocheServerWithCaptures(nil, nil, nil, "")
	s.mu.Lock()
	s.loops = map[string]*host.Loop{dir: host.NewLoop(host.LoopConfig{ProjectDir: dir, MaxConcurrent: 2}, store, nil)}
	s.mu.Unlock()

	assert.Equal(t, []domain.ProjectSample{{ProjectDir: dir, SlotLimit: 2, PollWaiting: 2}},
		s.EngineSample(context.Background()))
}

// countingRunStore reports fixed counts of waiting and active runs.
type countingRunStore struct {
	*fakeRunStore
	active, waiting int
}

func (c countingRunStore) CountActiveRunsByProject(context.Context, string, bool) (int, error) {
	return c.active, nil
}
func (c countingRunStore) CountWaitingRunsByProject(context.Context, string, bool) (int, error) {
	return c.waiting, nil
}
