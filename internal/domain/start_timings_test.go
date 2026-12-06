package domain

import (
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
