package web

import (
	"bufio"
	"context"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/history"
	"github.com/swordsmanluke/cloche/internal/version"
)

const (
	burnBuckets       = 24 // sparkline: hourly buckets, oldest first
	defaultDiskAlert  = 90
	engineStatusSince = time.Hour
)

// HostStats is the host load shown in the strip. Percentages are 0..100.
type HostStats struct {
	DiskPercent int
	CPUPercent  int
	MemPercent  int
}

// HostProbe reads the host's load. dataDir is the daemon's data directory;
// Disk is the filesystem that holds it.
type HostProbe interface {
	HostStats(dataDir string) HostStats
}

// EngineStatusConfig is what the strip needs besides the stores.
type EngineStatusConfig struct {
	DataDir          string // Disk is measured on the filesystem holding this directory
	DiskAlertPercent int    // [daemon] disk_alert_percent; <= 0 means 90
}

// WithEngineStatusConfig sets the data directory and Disk alert threshold.
func WithEngineStatusConfig(c EngineStatusConfig) HandlerOption {
	return func(h *Handler) { h.engineCfg = c }
}

// WithHostProbe overrides how the host's Disk, CPU and Mem are read (tests).
func WithHostProbe(p HostProbe) HandlerOption {
	return func(h *Handler) { h.hostProbe = p }
}

// liveEngineStatus builds the engine strip from the daemon's real state:
// loop and slot occupancy, the attention cache, the run store and its step
// captures, and the host.
type liveEngineStatus struct {
	h   *Handler
	now func() time.Time // nil means time.Now
}

func (l liveEngineStatus) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func (l liveEngineStatus) EngineStatus(ctx context.Context, project string) EngineStatus {
	h := l.h
	now := l.clock()
	st := EngineStatus{Version: version.Version(), DiskAlertAbove: h.engineCfg.DiskAlertPercent}
	if st.DiskAlertAbove <= 0 {
		st.DiskAlertAbove = defaultDiskAlert
	}

	dirs := h.knownProjectDirs(ctx)
	slugs := projectSlugs(dirs)
	for _, d := range dirs {
		st.Projects = append(st.Projects, slugs[d])
	}
	sort.Strings(st.Projects)

	picked := map[string]bool{}
	for _, d := range dirs {
		if project == "" || slugs[d] == project {
			picked[d] = true
		}
	}

	for _, d := range dirs {
		if !picked[d] {
			continue
		}
		st.LoopsTotal++
		if h.loopStatusFn != nil && h.loopStatusFn(d) {
			st.LoopsRunning++
		}
		if h.attentionProvider != nil {
			st.Warnings += len(h.attentionProvider.AttentionSnapshot(d).Items)
		}
		if h.occupancyProvider != nil {
			if occ, ok := h.occupancyProvider.LoopOccupancySnapshot(d); ok {
				st.SlotsTotal += occ.MaxConcurrency
				st.SlotsBusy += len(occ.Slots)
				st.Queued += len(occ.Queued)
			}
		}
	}

	l.fillRuns(ctx, &st, picked, now)

	if h.hostProbe != nil {
		hs := h.hostProbe.HostStats(h.engineCfg.DataDir)
		st.DiskPercent, st.CPUPercent, st.MemPercent = hs.DiskPercent, hs.CPUPercent, hs.MemPercent
	}
	return st
}

// fillRuns sets Today and the Burn figures from the run store.
func (l liveEngineStatus) fillRuns(ctx context.Context, st *EngineStatus, picked map[string]bool, now time.Time) {
	h := l.h
	windowStart := now.Add(-burnBuckets * time.Hour)
	dayStart := startOfDay(now)
	since := windowStart
	if dayStart.Before(since) {
		since = dayStart
	}
	runs, err := h.store.ListRuns(ctx, since)
	if err != nil {
		log.Printf("web: engine status: listing runs: %v", err)
		return
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].CompletedAt.Before(runs[j].CompletedAt) })

	st.BurnPerHour = make([]int, burnBuckets)
	for _, r := range runs {
		if !picked[r.ProjectDir] {
			continue
		}
		if tr, ok := toTrendRun(r); ok && !tr.Done.Before(dayStart) {
			st.Today = append(st.Today, tr.Passed)
			if tr.Passed {
				st.TodayPassed++
			} else {
				st.TodayFailed++
			}
		}
		// Tokens count when the step finished; a step still running has none yet.
		for _, e := range h.captureList(ctx, r.ID) {
			if e.Usage == nil || e.CompletedAt.IsZero() || e.CompletedAt.Before(windowStart) || e.CompletedAt.After(now) {
				continue
			}
			b := int(e.CompletedAt.Sub(windowStart) / time.Hour)
			if b >= burnBuckets {
				b = burnBuckets - 1
			}
			st.BurnPerHour[b] += int(e.Usage.InputTokens + e.Usage.OutputTokens)
		}
	}
	// Headline: the last 60 minutes, which is the last bucket.
	st.BurnNow = st.BurnPerHour[burnBuckets-1]
}

// knownProjectDirs lists projects with runs or an active loop, sorted.
func (h *Handler) knownProjectDirs(ctx context.Context) []string {
	dirs, err := h.store.ListProjects(ctx)
	if err != nil {
		log.Printf("web: engine status: listing projects: %v", err)
	}
	have := map[string]bool{}
	for _, d := range dirs {
		have[d] = true
	}
	if h.occupancyProvider != nil {
		for _, p := range h.occupancyProvider.AllLoopOccupancy() {
			if p.ProjectDir != "" && !have[p.ProjectDir] {
				have[p.ProjectDir] = true
				dirs = append(dirs, p.ProjectDir)
			}
		}
	}
	sort.Strings(dirs)
	return dirs
}

// procHostProbe reads Disk with statfs and CPU and Mem from /proc.
// CPU is a cached figure: Refresh advances the baseline and stores the busy
// share since the previous Refresh; HostStats only reads the cache, so page
// views never move the baseline. The first HostStats before any Refresh primes
// the cache (two samples 200ms apart). A probe nobody refreshes would freeze,
// so HostStats refreshes it itself once the cache is older than hostCPUMaxAge;
// while the sampler keeps it fresh that never happens.
type procHostProbe struct {
	mu       sync.Mutex
	prevIdle uint64
	prevAll  uint64
	have     bool
	lastCPU  int

	lastRefresh time.Time
	now         func() time.Time // nil: time.Now

	readCPUFn func() (idle, all uint64, ok bool) // nil: /proc/stat
	sleep     func(time.Duration)                // nil: time.Sleep
}

// hostCPUMaxAge is how old the cached CPU may get before HostStats refreshes it
// itself: two sampler intervals, so a running sampler always gets there first.
const hostCPUMaxAge = 2 * history.Interval

// HostRefresher is implemented by probes whose CPU is a cached figure that the
// history sampler refreshes on its fixed cadence.
type HostRefresher interface{ Refresh() }

func (p *procHostProbe) HostStats(dataDir string) HostStats {
	return HostStats{DiskPercent: diskPercent(dataDir), CPUPercent: p.cachedCPU(), MemPercent: memPercent()}
}

// Refresh advances the CPU baseline and stores the busy share since the
// previous Refresh.
func (p *procHostProbe) Refresh() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refreshLocked()
}

func (p *procHostProbe) cachedCPU() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.have || p.clock().Sub(p.lastRefresh) > hostCPUMaxAge {
		p.refreshLocked()
	}
	return p.lastCPU
}

func readCPU() (idle, all uint64, ok bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return 0, 0, false
	}
	return parseCPULine(sc.Text())
}

// parseCPULine reads the aggregate "cpu" line of /proc/stat.
func parseCPULine(line string) (idle, all uint64, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	for i, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		if i >= 8 { // guest times are already inside user/nice
			break
		}
		all += v
		if i == 3 || i == 4 { // idle, iowait
			idle += v
		}
	}
	return idle, all, true
}

func (p *procHostProbe) read() (uint64, uint64, bool) {
	if p.readCPUFn != nil {
		return p.readCPUFn()
	}
	return readCPU()
}

func (p *procHostProbe) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *procHostProbe) refreshLocked() {
	idle, all, ok := p.read()
	if !ok {
		return
	}
	if !p.have {
		p.prevIdle, p.prevAll, p.have = idle, all, true
		if p.sleep != nil {
			p.sleep(200 * time.Millisecond)
		} else {
			time.Sleep(200 * time.Millisecond)
		}
		idle, all, ok = p.read()
		if !ok {
			return
		}
	}
	dAll, dIdle := all-p.prevAll, idle-p.prevIdle
	if all <= p.prevAll || dAll == 0 {
		return
	}
	p.prevIdle, p.prevAll = idle, all
	if dIdle > dAll {
		dIdle = dAll
	}
	p.lastCPU = int((100*(dAll-dIdle) + dAll/2) / dAll)
	p.lastRefresh = p.clock()
}

func memPercent() int {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return parseMemPercent(string(b))
}

// parseMemPercent returns (MemTotal-MemAvailable)/MemTotal as a percent.
func parseMemPercent(meminfo string) int {
	var total, avail uint64
	for _, line := range strings.Split(meminfo, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			total = v
		case "MemAvailable:":
			avail = v
		}
	}
	if total == 0 || avail > total {
		return 0
	}
	return int((100*(total-avail) + total/2) / total)
}
