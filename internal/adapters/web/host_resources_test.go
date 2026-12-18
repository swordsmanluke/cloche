package web

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
	a, b, c := parseLoadAvg("0.52 0.58 0.59 1/467 12345\n")
	assert.Equal(t, [3]float64{0.52, 0.58, 0.59}, [3]float64{a, b, c})
	for _, bad := range []string{"", "garbage", "1 2", "x y z"} {
		a, b, c = parseLoadAvg(bad)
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

func TestSharedProbe_PanelAndSamplerUseOneBaseline(t *testing.T) {
	p := &countingProbe{}
	panel := NewHostResources(p, t.TempDir(), noProjects)
	sample := NewHostSamplerFromProbe(p, t.TempDir())
	r1, _ := panel.HostResources(context.Background())
	s := sample()
	r2, _ := panel.HostResources(context.Background())
	assert.Equal(t, 1, r1.CPUPercent)
	assert.Equal(t, 2.0, s.CPUPercent)
	assert.Equal(t, 3, r2.CPUPercent)
	assert.Equal(t, 3, p.calls, "every reader advances the same probe")
}

func noProjects(context.Context) ([]string, error) { return nil, nil }
