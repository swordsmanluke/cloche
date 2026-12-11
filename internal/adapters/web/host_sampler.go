package web

import (
	"os"
	"strconv"
	"strings"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// NewHostSampler reads the machine's health for the history samples, with the
// same readings as the Status page. It has its own CPU baseline, so CPU is the
// busy share since its previous call however often the Status page is opened.
func NewHostSampler(dataDir string) func() domain.HostSample {
	probe := &procHostProbe{}
	return func() domain.HostSample {
		s := probe.HostStats(dataDir)
		return domain.HostSample{DiskPercent: float64(s.DiskPercent), CPUPercent: float64(s.CPUPercent),
			MemoryPercent: float64(s.MemPercent), Load: loadAverage()}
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
