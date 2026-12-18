package web

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeProbe struct{ s HostStats }

func (f fakeProbe) HostStats(string) HostStats { return f.s }

func fakeLive(s HostStats, dataDir string, logDirs ...string) liveHostResources {
	return liveHostResources{
		probe: fakeProbe{s}, dataDir: dataDir,
		disk:    func(string) (int64, int64, bool) { return 450 << 30, 512 << 30, true },
		memory:  func() (int64, int64, bool) { return 19 << 30, 32 << 30, true },
		load:    func() string { return "2.40 2.10 1.90 3/900 1234\n" },
		logDirs: func(context.Context) []string { return logDirs },
	}
}

func TestLiveHostResources_FiguresComeFromProbeAndReaders(t *testing.T) {
	l := fakeLive(HostStats{DiskPercent: 88, CPUPercent: 34, MemPercent: 59}, t.TempDir())
	r, err := l.HostResources(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 88, r.DiskPercent, "the same reading as the Status strip")
	assert.Equal(t, int64(450<<30), r.DiskUsedBytes)
	assert.Equal(t, int64(512<<30), r.DiskTotalBytes)
	assert.Equal(t, 34, r.CPUPercent)
	assert.Equal(t, int64(19<<30), r.MemoryUsedBytes)
	assert.Equal(t, int64(32<<30), r.MemoryTotalBytes)
	assert.Equal(t, [3]float64{2.4, 2.1, 1.9}, [3]float64{r.Load1, r.Load5, r.Load15})
}

func TestLiveHostResources_DiskUnknownStaysUnknown(t *testing.T) {
	l := fakeLive(HostStats{DiskPercent: DiskUnknown}, t.TempDir())
	r, err := l.HostResources(context.Background())
	require.NoError(t, err)
	assert.Equal(t, DiskUnknown, r.DiskPercent)
	assert.Zero(t, r.DiskTotalBytes)
	assert.Equal(t, "unknown", newHostView(r, 90).Disk)
}

func TestParseLoadAvg(t *testing.T) {
	a, b, c, ok := parseLoadAvg("0.52 0.58 0.59 1/467 12345\n")
	assert.True(t, ok)
	assert.Equal(t, [3]float64{0.52, 0.58, 0.59}, [3]float64{a, b, c})
	for _, bad := range []string{"", "garbage", "1 2", "x y z"} {
		a, b, c, ok = parseLoadAvg(bad)
		assert.False(t, ok, bad)
		assert.Equal(t, [3]float64{}, [3]float64{a, b, c}, bad)
	}
}

func TestParseMemBytes(t *testing.T) {
	used, total, ok := parseMemBytes("MemTotal:       32768 kB\nMemFree: 1 kB\nMemAvailable:   8192 kB\n")
	assert.True(t, ok)
	assert.Equal(t, int64(24576*1024), used)
	assert.Equal(t, int64(32768*1024), total)
	_, _, ok = parseMemBytes("")
	assert.False(t, ok)
}

func TestLiveHostResources_DatabaseAndRunLogSizes(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cloche.db"), make([]byte, 1000), 0o644))
	logs := filepath.Join(dir, "p1", "logs")
	require.NoError(t, os.MkdirAll(filepath.Join(logs, "t1"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(logs, "a.log"), make([]byte, 300), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(logs, "t1", "b.log"), make([]byte, 200), 0o644))

	r, err := fakeLive(HostStats{}, dir, logs, filepath.Join(dir, "missing")).HostResources(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(1000), r.DatabaseBytes)
	assert.Equal(t, int64(500), r.RunLogsBytes)

	r, err = fakeLive(HostStats{}, t.TempDir(), filepath.Join(dir, "nope")).HostResources(context.Background())
	require.NoError(t, err)
	assert.Zero(t, r.DatabaseBytes, "a missing file reads 0, not an error")
	assert.Zero(t, r.RunLogsBytes)
}

func TestProjectLogDirs(t *testing.T) {
	dirs := projectLogDirs(func(context.Context) ([]string, error) { return []string{"/a", "/b"}, nil })(context.Background())
	assert.Equal(t, []string{"/a/.cloche/logs", "/b/.cloche/logs"}, dirs)
}

func tree(t *testing.T, files int) string {
	dir := t.TempDir()
	for i := 0; i < files; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "f"+string(rune('a'+i))), make([]byte, 10), 0o644))
	}
	return dir
}

func TestDirSize_StopsWhenCtxIsCancelled(t *testing.T) {
	dir := tree(t, 5)
	n, err := dirSize(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, int64(50), n)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n, err = dirSize(ctx, dir)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, n)
}

func TestHostResources_CancelledCtxDoesNotVisitEveryDir(t *testing.T) {
	var visited int
	l := fakeLive(HostStats{}, t.TempDir(), "a", "b", "c")
	l.walk = func(ctx context.Context, _ string) (int64, error) { visited++; return 1, ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := l.HostResources(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, visited)
}

func cachedLive(walks *atomic.Int32, clock *time.Time) liveHostResources {
	l := fakeLive(HostStats{}, "", "a")
	l.walk = func(context.Context, string) (int64, error) { walks.Add(1); return 700, nil }
	l.now = func() time.Time { return *clock }
	l.ttl = time.Minute
	l.cache = &logSizeCache{}
	return l
}

func TestHostResources_RunLogTotalIsCachedForTTL(t *testing.T) {
	var walks atomic.Int32
	clock := time.Unix(1000, 0)
	l := cachedLive(&walks, &clock)
	for i := 0; i < 2; i++ {
		r, err := l.HostResources(context.Background())
		require.NoError(t, err)
		assert.Equal(t, int64(700), r.RunLogsBytes)
	}
	assert.Equal(t, int32(1), walks.Load(), "second call within the TTL does not rewalk")
	clock = clock.Add(2 * time.Minute)
	_, _ = l.HostResources(context.Background())
	assert.Equal(t, int32(2), walks.Load(), "past the TTL it walks again")
}

func TestHostResources_CancelledWalkIsNotCached(t *testing.T) {
	var walks atomic.Int32
	clock := time.Unix(1000, 0)
	l := cachedLive(&walks, &clock)
	l.walk = func(ctx context.Context, _ string) (int64, error) {
		walks.Add(1)
		if ctx.Err() != nil {
			return 5, ctx.Err()
		}
		return 700, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, _ := l.HostResources(ctx)
	assert.Equal(t, int64(5), r.RunLogsBytes)
	r, _ = l.HostResources(context.Background())
	assert.Equal(t, int64(700), r.RunLogsBytes, "the partial figure was not served from cache")
	assert.Equal(t, int32(2), walks.Load())
}

func TestHostResources_UnreadableReadingsAreUnknown(t *testing.T) {
	l := fakeLive(HostStats{DiskPercent: 88}, t.TempDir())
	l.memory = func() (int64, int64, bool) { return 0, 0, false }
	l.load = func() string { return "garbage" }
	l.disk = func(string) (int64, int64, bool) { return 0, 0, false }
	r, err := l.HostResources(context.Background())
	require.NoError(t, err)
	assert.True(t, r.MemoryUnknown)
	assert.True(t, r.LoadUnknown)
	assert.True(t, r.DiskBytesUnknown)

	r, _ = fakeLive(HostStats{DiskPercent: 88}, t.TempDir()).HostResources(context.Background())
	assert.False(t, r.MemoryUnknown || r.LoadUnknown || r.DiskBytesUnknown)
}

func TestNewHostView_UnknownReadingsRenderUnknown(t *testing.T) {
	v := newHostView(HostResources{DiskPercent: 88, MemoryUnknown: true, LoadUnknown: true, DiskBytesUnknown: true}, 90)
	assert.Equal(t, "unknown", v.Memory)
	assert.Equal(t, "unknown", v.Load)
	assert.Equal(t, "unknown · 88%", v.Disk)
	v = newHostView(HostResources{DiskPercent: 88, MemoryUsedBytes: 1 << 30, MemoryTotalBytes: 2 << 30, Load1: 1}, 90)
	assert.Equal(t, "1.0 of 2 GB · 50%", v.Memory)
	assert.Equal(t, "1.0 · 0.0 · 0.0", v.Load)
}

// countingProbe returns a CPU that changes on every read, like a real probe's
// "since the previous call" figure.
type countingProbe struct{ calls int }

func (p *countingProbe) HostStats(string) HostStats {
	p.calls++
	return HostStats{DiskPercent: DiskUnknown, CPUPercent: p.calls}
}

func TestNewHostResources_ReadsTheGivenProbeOncePerRead(t *testing.T) {
	p := &countingProbe{}
	src := NewHostResources(p, t.TempDir(), noProjects)
	r, err := src.HostResources(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, r.CPUPercent)
	assert.Equal(t, 1, p.calls)
}

// scriptedProbe is a real procHostProbe fed from scripted /proc/stat counters.
func scriptedProbe(counters *[][2]uint64, reads *int) *procHostProbe {
	return &procHostProbe{
		sleep: func(time.Duration) {},
		readCPUFn: func() (uint64, uint64, bool) {
			*reads++
			c := *counters
			if len(c) == 0 {
				return 0, 0, false
			}
			v := c[0]
			if len(c) > 1 {
				*counters = c[1:]
			}
			return v[0], v[1], true
		},
	}
}

func TestSampler_PageViewsDoNotMoveTheBaseline(t *testing.T) {
	// idle, all. Priming takes two reads.
	var cs [][2]uint64
	var reads int
	p := scriptedProbe(&cs, &reads)
	panel := NewHostResources(p, t.TempDir(), noProjects)
	sample := NewHostSamplerFromProbe(p, t.TempDir())

	cs = [][2]uint64{{0, 0}, {50, 100}} // prime: 50% busy
	sample()
	// page views with counters advancing between them
	cs = [][2]uint64{{60, 200}, {70, 300}, {80, 400}}
	for i := 0; i < 3; i++ {
		_, _ = panel.HostResources(context.Background())
		cs = cs[1:]
		if len(cs) == 0 {
			cs = [][2]uint64{{80, 400}}
		}
	}
	cs = [][2]uint64{{150, 300}} // since A (50,100): 100 idle of 200 = 50% busy
	b := sample()
	assert.Equal(t, 50.0, b.CPUPercent)
}

func TestStatusAndSystemShowTheSameCPU(t *testing.T) {
	var cs [][2]uint64
	var reads int
	p := scriptedProbe(&cs, &reads)
	cs = [][2]uint64{{0, 0}, {25, 100}}
	panel := NewHostResources(p, t.TempDir(), noProjects)
	h := &Handler{hostProbe: p}
	first := h.hostProbe.HostStats("").CPUPercent
	cs = [][2]uint64{{100, 1000}}
	r, err := panel.HostResources(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 75, first)
	assert.Equal(t, first, r.CPUPercent)
	assert.Equal(t, first, h.hostProbe.HostStats("").CPUPercent)
}

func TestProbe_PageReadsUseTheCacheUntilRefresh(t *testing.T) {
	var cs [][2]uint64
	var reads int
	p := scriptedProbe(&cs, &reads)
	cs = [][2]uint64{{0, 0}, {50, 100}}
	assert.Equal(t, 50, p.HostStats("").CPUPercent)
	n := reads
	for i := 0; i < 5; i++ {
		assert.Equal(t, 50, p.HostStats("").CPUPercent)
	}
	assert.Equal(t, n, reads, "page reads do not read /proc/stat")
	cs = [][2]uint64{{150, 200}} // delta idle 100 of all 100: 0% busy
	p.Refresh()
	assert.Equal(t, 0, p.HostStats("").CPUPercent)
}

func TestProbe_RefreshEdgeCases(t *testing.T) {
	for name, next := range map[string][2]uint64{
		"no progress":   {50, 100},
		"counters back": {10, 50},
		"nothing read":  {0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			var cs [][2]uint64
			var reads int
			p := scriptedProbe(&cs, &reads)
			cs = [][2]uint64{{0, 0}, {50, 100}}
			require.Equal(t, 50, p.HostStats("").CPUPercent)
			cs = [][2]uint64{next}
			p.Refresh()
			assert.Equal(t, 50, p.HostStats("").CPUPercent, "keeps the last value")
		})
	}
	t.Run("idle above all is clamped", func(t *testing.T) {
		var cs [][2]uint64
		var reads int
		p := scriptedProbe(&cs, &reads)
		cs = [][2]uint64{{0, 0}, {50, 100}}
		p.HostStats("")
		cs = [][2]uint64{{500, 110}}
		p.Refresh()
		assert.Equal(t, 0, p.HostStats("").CPUPercent)
	})
}

func noProjects(context.Context) ([]string, error) { return nil, nil }

func TestHostResources_SlowWalkDoesNotBlockCancelledCaller(t *testing.T) {
	var walks atomic.Int32
	clock := time.Unix(1000, 0)
	l := cachedLive(&walks, &clock)
	started := make(chan struct{})
	release := make(chan struct{})
	l.walk = func(context.Context, string) (int64, error) {
		walks.Add(1)
		close(started)
		<-release
		return 700, nil
	}
	first := make(chan int64, 1)
	go func() {
		r, _ := l.HostResources(context.Background())
		first <- r.RunLogsBytes
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	second := make(chan struct{})
	go func() {
		l2 := l
		l2.walk = func(ctx context.Context, _ string) (int64, error) { return 0, ctx.Err() }
		_, _ = l2.HostResources(ctx)
		close(second)
	}()
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("cancelled caller blocked behind a slow walk")
	}

	close(release)
	assert.Equal(t, int64(700), <-first)
	r, _ := l.HostResources(context.Background())
	assert.Equal(t, int64(700), r.RunLogsBytes)
	assert.Equal(t, int32(1), walks.Load(), "finished walk was cached")
}

// fakeClock is an injectable clock for the probe's staleness bound.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func TestProbe_StaleCacheRefreshesItself(t *testing.T) {
	var cs [][2]uint64
	var reads int
	p := scriptedProbe(&cs, &reads)
	clk := &fakeClock{t: time.Unix(1000, 0)}
	p.now = clk.now

	cs = [][2]uint64{{0, 0}, {50, 100}} // prime: 50% busy
	assert.Equal(t, 50, p.HostStats(t.TempDir()).CPUPercent)

	clk.t = clk.t.Add(hostCPUMaxAge + time.Second)
	cs = [][2]uint64{{50, 200}} // since prime: 0 idle of 100 = 100% busy
	assert.Equal(t, 100, p.HostStats(t.TempDir()).CPUPercent)
}

func TestProbe_FreshCacheIsNotRefreshedByPageViews(t *testing.T) {
	var cs [][2]uint64
	var reads int
	p := scriptedProbe(&cs, &reads)
	clk := &fakeClock{t: time.Unix(1000, 0)}
	p.now = clk.now

	cs = [][2]uint64{{0, 0}, {50, 100}}
	p.HostStats(t.TempDir())
	before := reads
	cs = [][2]uint64{{50, 200}}
	clk.t = clk.t.Add(hostCPUMaxAge - time.Second)
	for i := 0; i < 3; i++ {
		assert.Equal(t, 50, p.HostStats(t.TempDir()).CPUPercent)
	}
	assert.Equal(t, before, reads)
}

func TestProbe_RefreshResetsStaleness(t *testing.T) {
	var cs [][2]uint64
	var reads int
	p := scriptedProbe(&cs, &reads)
	clk := &fakeClock{t: time.Unix(1000, 0)}
	p.now = clk.now

	cs = [][2]uint64{{0, 0}, {50, 100}}
	p.HostStats(t.TempDir())
	clk.t = clk.t.Add(hostCPUMaxAge - time.Second)
	cs = [][2]uint64{{100, 200}}
	p.Refresh()
	clk.t = clk.t.Add(hostCPUMaxAge - time.Second) // past the original bound
	before := reads
	assert.Equal(t, 50, p.HostStats(t.TempDir()).CPUPercent)
	assert.Equal(t, before, reads)
}
