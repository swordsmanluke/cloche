package web

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// liveHostResources reads the System page's Host figures from the machine.
// Percentages come from the same HostProbe as the Status strip and Trends, so
// the panel agrees with them; byte figures and load come from the injected
// readers. It never measures container sizes.
type liveHostResources struct {
	probe   HostProbe
	dataDir string
	disk    func(dir string) (used, total int64, ok bool)
	memory  func() (used, total int64, ok bool)
	load    func() string // /proc/loadavg text
	logDirs func(ctx context.Context) []string
}

// NewLiveHostResources is the production HostResourcesSource: probe supplies
// Disk, CPU and Memory percentages; statfs and /proc supply the byte figures.
// logDirs names the directories holding run logs (nil: none are counted).
func NewLiveHostResources(probe HostProbe, dataDir string, logDirs func(ctx context.Context) []string) HostResourcesSource {
	return liveHostResources{probe: probe, dataDir: dataDir, disk: diskBytes, memory: memoryBytes,
		load: readLoadAvg, logDirs: logDirs}
}

func (l liveHostResources) HostResources(ctx context.Context) (HostResources, error) {
	s := l.probe.HostStats(l.dataDir)
	r := HostResources{DiskPercent: s.DiskPercent, CPUPercent: s.CPUPercent}
	if s.DiskPercent != DiskUnknown && l.disk != nil {
		if used, total, ok := l.disk(l.dataDir); ok {
			r.DiskUsedBytes, r.DiskTotalBytes = used, total
		}
	}
	if l.memory != nil {
		r.MemoryUsedBytes, r.MemoryTotalBytes, _ = l.memory()
	}
	if l.load != nil {
		r.Load1, r.Load5, r.Load15 = parseLoadAvg(l.load())
	}
	r.DatabaseBytes = fileSize(filepath.Join(l.dataDir, "cloche.db"))
	if l.logDirs != nil {
		for _, d := range l.logDirs(ctx) {
			r.RunLogsBytes += dirSize(d)
		}
	}
	return r, nil
}

func readLoadAvg() string {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return ""
	}
	return string(b)
}

// parseLoadAvg reads the 1, 5 and 15 minute load from /proc/loadavg text.
// Anything it cannot parse reads 0.
func parseLoadAvg(s string) (l1, l5, l15 float64) {
	f := strings.Fields(s)
	if len(f) < 3 {
		return 0, 0, 0
	}
	a, e1 := strconv.ParseFloat(f[0], 64)
	b, e2 := strconv.ParseFloat(f[1], 64)
	c, e3 := strconv.ParseFloat(f[2], 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return 0, 0, 0
	}
	return a, b, c
}

func memoryBytes() (used, total int64, ok bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	return parseMemBytes(string(b))
}

// parseMemBytes returns MemTotal-MemAvailable and MemTotal, in bytes, from
// /proc/meminfo text (the same "used" as memPercent).
func parseMemBytes(meminfo string) (used, total int64, ok bool) {
	var t, a uint64
	for _, line := range strings.Split(meminfo, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			t = v
		case "MemAvailable:":
			a = v
		}
	}
	if t == 0 || a > t {
		return 0, 0, false
	}
	return int64(t-a) * 1024, int64(t) * 1024, true
}

// fileSize is the size of one file; 0 when it is missing.
func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return 0
	}
	return fi.Size()
}

// dirSize is the total size of the files under dir; 0 when it is missing.
func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			n += fi.Size()
		}
		return nil
	})
	return n
}

// projectLogDirs lists each project's run log directory.
func projectLogDirs(list func(ctx context.Context) ([]string, error)) func(context.Context) []string {
	return func(ctx context.Context) []string {
		projects, err := list(ctx)
		if err != nil {
			return nil
		}
		dirs := make([]string, 0, len(projects))
		for _, p := range projects {
			dirs = append(dirs, filepath.Join(p, ".cloche", "logs"))
		}
		return dirs
	}
}

// NewHostProbe is the real host probe (statfs and /proc). CPU is the busy
// share since the probe's previous call, so the daemon makes one and gives it
// to every reader (Status strip, System page, history sampler): they then
// share one CPU baseline and agree.
func NewHostProbe() HostProbe { return &procHostProbe{} }

// NewHostResources is the daemon's source: readings from probe (shared with the
// Status strip, so it has no CPU baseline of its own), the database in dataDir,
// and the run logs under each project listed.
func NewHostResources(probe HostProbe, dataDir string, listProjects func(ctx context.Context) ([]string, error)) HostResourcesSource {
	return NewLiveHostResources(probe, dataDir, projectLogDirs(listProjects))
}
