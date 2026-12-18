package web

import (
	"os"
	"strconv"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// NewHostSamplerFromProbe reads the machine's health for the history samples
// from probe, the same one the Status strip and System page read. Each sample
// first refreshes the probe's cached CPU (if it has one), so CPU is the busy
// share over the sampler's own cadence; page views only read the cache. A disk the
// probe cannot read (DiskUnknown) is marked unknown, never recorded as a number.
func NewHostSamplerFromProbe(probe HostProbe, dataDir string) func() domain.HostSample {
	return func() domain.HostSample {
		if r, ok := probe.(HostRefresher); ok {
			r.Refresh()
		}
		s := probe.HostStats(dataDir)
		h := domain.HostSample{CPUPercent: float64(s.CPUPercent), MemoryPercent: float64(s.MemPercent), Load: loadAverage()}
		if s.DiskPercent == DiskUnknown {
			h.DiskUnknown = true
		} else {
			h.DiskPercent = float64(s.DiskPercent)
		}
		return h
	}
}

// loadAverage is the one-minute load average; 0 where /proc has none.
func loadAverage() float64 {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	// An unparsable value reads 0, like a missing file: there is no reading.
	v, _ := strconv.ParseFloat(f[0], 64)
	return v
}
