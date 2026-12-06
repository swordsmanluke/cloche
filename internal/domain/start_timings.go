package domain

import "time"

// StartPhase names one phase of a container start-up.
type StartPhase string

const (
	PhaseSnapshot   StartPhase = "snapshot"
	PhaseFreshness  StartPhase = "freshness"
	PhaseEgress     StartPhase = "egress" // locked DRA starts only
	PhaseCreate     StartPhase = "create"
	PhaseCopy       StartPhase = "copy"
	PhaseOverrides  StartPhase = "overrides/auth"
	PhaseStart      StartPhase = "start"
	PhaseRunning    StartPhase = "running check"
	PhaseAgentReady StartPhase = "AgentReady"
)

// PhaseTiming is how long one start-up phase took.
type PhaseTiming struct {
	Phase    StartPhase
	Duration time.Duration
}

// StartTimings is the record of one container start: its phases in the order
// they ran. Observational only.
type StartTimings struct {
	Locked bool // true for a locked DRA start
	Phases []PhaseTiming
}

// Label is the user-visible kind of start.
func (s StartTimings) Label() string {
	if s.Locked {
		return "locked"
	}
	return "normal"
}

// Total is the sum of all recorded phase durations.
func (s StartTimings) Total() time.Duration {
	var t time.Duration
	for _, p := range s.Phases {
		t += p.Duration
	}
	return t
}
