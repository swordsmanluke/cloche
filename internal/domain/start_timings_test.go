package domain

import (
	"context"
	"testing"
	"time"
)

func TestStartTimingsLabelAndTotal(t *testing.T) {
	s := StartTimings{Phases: []PhaseTiming{{PhaseSnapshot, time.Second}, {PhaseCreate, 500 * time.Millisecond}}}
	if s.Label() != "normal" || (StartTimings{Locked: true}).Label() != "locked" {
		t.Fatal("bad label")
	}
	if s.Total() != 1500*time.Millisecond {
		t.Fatalf("total %v", s.Total())
	}
}

func TestStartTimerRecordsPhasesAndKeepsTheOpenOneOnFinish(t *testing.T) {
	now := time.Unix(0, 0)
	timer := NewStartTimer(func() time.Time { return now })
	step := func(d time.Duration) { now = now.Add(d) }

	timer.Begin(PhaseSnapshot)
	step(400 * time.Millisecond)
	timer.Begin(PhaseFreshness)
	step(80 * time.Millisecond)
	timer.End()
	step(5 * time.Second) // between phases: attributed to none
	timer.SetLocked(true)
	timer.Begin(PhaseCreate)
	timer.Begin(PhaseCreate) // same phase again does not split it
	step(200 * time.Millisecond)
	timer.Begin(PhaseCopy)
	step(time.Second) // the start fails here

	got := timer.Finish()
	want := []PhaseTiming{
		{PhaseSnapshot, 400 * time.Millisecond}, {PhaseFreshness, 80 * time.Millisecond},
		{PhaseCreate, 200 * time.Millisecond}, {PhaseCopy, time.Second},
	}
	if !got.Locked || len(got.Phases) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got.Phases[i] != want[i] {
			t.Errorf("phase %d = %+v, want %+v", i, got.Phases[i], want[i])
		}
	}
}

func TestNilStartTimerIsANoOp(t *testing.T) {
	var timer *StartTimer
	timer.Begin(PhaseCopy)
	timer.End()
	timer.SetLocked(true)
	if got := timer.Finish(); len(got.Phases) != 0 {
		t.Fatalf("got %+v", got)
	}
	if StartTimerFrom(context.Background()) != nil {
		t.Fatal("empty context carries a timer")
	}
}
