package domain

import "time"

// HistorySample is one reading of the engine and of the machine it runs on.
type HistorySample struct {
	At       time.Time
	Projects []ProjectSample // the engine's state, per project
	Host     HostSample
}

// ProjectSample is one project's use of the engine at the time of a sample.
type ProjectSample struct {
	ProjectDir string
	SlotsBusy  int
	SlotLimit  int
	Queued     int // runs waiting for a slot
	// PollWaiting is the runs parked at a poll step. They hold no slot, so
	// they are not part of SlotsBusy.
	PollWaiting int
	// Waits holds how long each run that got a slot since the previous sample
	// had waited for it.
	Waits []time.Duration
}

// HostSample is the machine's health. Disk, CPU and memory are percentages.
type HostSample struct {
	DiskPercent   float64
	DiskUnknown   bool // the host could not read disk usage; DiskPercent is then 0 and meaningless
	CPUPercent    float64
	MemoryPercent float64
	Load          float64 // load average
}
