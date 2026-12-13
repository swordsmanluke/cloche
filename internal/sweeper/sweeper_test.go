package sweeper_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/sweeper"
)

func TestSweepEdges(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.NewStore(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d := systemtest.NewDocker()
	now := time.Now()
	seed := func(id string, state domain.RunState, age time.Duration) {
		d.Add(id, 1)
		if err := systemtest.SeedRun(ctx, st, systemtest.Run{ID: "r-" + id, ProjectDir: "/p", Container: id, State: state, Kept: true, Ended: now.Add(-age)}); err != nil {
			t.Fatal(err)
		}
	}
	seed("running-docker", domain.RunStateFailed, 30*24*time.Hour) // finished run, but Docker says running
	d.SetRunning("running-docker")
	seed("parked", domain.RunStateParked, 30*24*time.Hour)
	seed("fresh-failed", domain.RunStateFailed, time.Hour)
	seed("old-ok-nodisk", domain.RunStateSucceeded, 30*24*time.Hour) // only failed ones age out without a full disk

	disk := -1 // unknown: the full-disk rule must not fire
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return disk }, Now: func() time.Time { return now }}
	if got, err := s.Sweep(ctx); err != nil || len(got) != 0 {
		t.Fatalf("sweep deleted %v (err %v), want nothing", got, err)
	}
	disk = 90 // exactly at the threshold is not "fuller than"
	if got, err := s.Sweep(ctx); err != nil || len(got) != 0 {
		t.Fatalf("at the threshold deleted %v (err %v)", got, err)
	}
	disk = 91
	got, err := s.Sweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "old-ok-nodisk" {
		t.Fatalf("full disk deleted %v, want only old-ok-nodisk (running, parked and fresh stay)", got)
	}
}

func TestSettingsValidate(t *testing.T) {
	for _, bad := range []sweeper.Settings{{0, 90, 4}, {7, 0, 4}, {7, 101, 4}, {7, 90, 0}} {
		if bad.Validate() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if err := sweeper.Defaults.Validate(); err != nil {
		t.Fatal(err)
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	var b bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &b
}

func edgeEnv(t *testing.T) (*sqlite.Store, *systemtest.Docker, time.Time) {
	st, err := sqlite.NewStore(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, systemtest.NewDocker(), time.Now()
}

func seedOld(t *testing.T, st *sqlite.Store, d *systemtest.Docker, id, run string, ended time.Time) {
	t.Helper()
	d.Add(id, 1)
	if err := systemtest.SeedRun(context.Background(), st, systemtest.Run{ID: run, ProjectDir: "/p", Container: id, State: domain.RunStateFailed, Kept: true, Ended: ended}); err != nil {
		t.Fatal(err)
	}
}

func TestSweepZeroTimestampsSkipped(t *testing.T) {
	ctx := context.Background()
	st, d, now := edgeEnv(t)
	logs := captureLog(t)
	seedOld(t, st, d, "c1", "r1", now)
	r, _ := st.GetRun(ctx, "r1")
	r.StartedAt, r.CompletedAt = time.Time{}, time.Time{}
	if err := st.UpdateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return 99 }, Now: func() time.Time { return now }}
	got, err := s.Sweep(ctx)
	if err != nil || len(got) != 0 || !d.Exists("c1") {
		t.Fatalf("deleted %v (err %v), exists %v", got, err, d.Exists("c1"))
	}
	if !strings.Contains(logs.String(), "no start or completion time") {
		t.Fatalf("skip not logged: %s", logs)
	}
}

func TestSweepContainerErrors(t *testing.T) {
	ctx := context.Background()
	st, d, now := edgeEnv(t)
	logs := captureLog(t)
	old := now.Add(-30 * 24 * time.Hour)
	seedOld(t, st, d, "bad-inspect", "r1", old)
	seedOld(t, st, d, "bad-remove", "r2", old)
	seedOld(t, st, d, "good", "r3", old)
	d.InspectErr["bad-inspect"] = errors.New("inspect boom")
	d.RemoveErr["bad-remove"] = errors.New("remove boom")
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return -1 }, Now: func() time.Time { return now }}
	got, err := s.Sweep(ctx)
	if err != nil || len(got) != 1 || got[0] != "good" {
		t.Fatalf("deleted %v (err %v), want only good", got, err)
	}
	for _, want := range []string{"inspect boom", "remove boom"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q", want)
		}
	}
	for _, id := range []string{"r1", "r2"} {
		if r, _ := st.GetRun(ctx, id); !r.ContainerKept {
			t.Errorf("run %s lost its kept flag", id)
		}
	}
	if r, _ := st.GetRun(ctx, "r3"); r.ContainerKept {
		t.Error("deleted container's run is still kept")
	}
}

func TestSweepNotFoundAndSharedContainer(t *testing.T) {
	ctx := context.Background()
	st, d, now := edgeEnv(t)
	old := now.Add(-30 * 24 * time.Hour)
	seedOld(t, st, d, "gone", "g1", old)
	d.Remove(ctx, "gone") // Docker no longer has it
	seedOld(t, st, d, "shared", "s1", old)
	if err := systemtest.SeedRun(ctx, st, systemtest.Run{ID: "s2", ProjectDir: "/p", Container: "shared", State: domain.RunStateFailed, Kept: true, Ended: now.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return -1 }, Now: func() time.Time { return now }}
	got, err := s.Sweep(ctx)
	if err != nil || len(got) != 1 || got[0] != "gone" {
		t.Fatalf("deleted %v (err %v), want only gone", got, err)
	}
	if r, _ := st.GetRun(ctx, "g1"); r.ContainerKept {
		t.Error("not-found container's kept flag not cleared")
	}
	for _, id := range []string{"s1", "s2"} {
		if r, _ := st.GetRun(ctx, id); !r.ContainerKept {
			t.Errorf("run %s of the shared container was modified", id)
		}
	}
}

func TestLoadLogsFallbacks(t *testing.T) {
	ctx := context.Background()
	st, _, _ := edgeEnv(t)
	logs := captureLog(t)
	st.SetSetting(ctx, "cleanup.keep_failed_days", "x")
	st.SetSetting(ctx, "cleanup.full_disk_age_hours", "-3")
	st.SetSetting(ctx, "cleanup.disk_threshold_percent", "80")
	got, err := sweeper.Load(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	want := sweeper.Defaults
	want.DiskThresholdPercent = 80
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	out := logs.String()
	if !strings.Contains(out, "keep_failed_days") || !strings.Contains(out, "full_disk_age_hours") || strings.Contains(out, "disk_threshold_percent") {
		t.Fatalf("log wrong: %s", out)
	}
}

func TestLoadRejectsOutOfRangeValues(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		key, val string
		get      func(sweeper.Settings) int
		want     int
		bad      bool
	}{
		{"cleanup.keep_failed_days", "3650", func(s sweeper.Settings) int { return s.KeepFailedDays }, 3650, false},
		{"cleanup.keep_failed_days", "3651", func(s sweeper.Settings) int { return s.KeepFailedDays }, 7, true},
		{"cleanup.keep_failed_days", "9999999999", func(s sweeper.Settings) int { return s.KeepFailedDays }, 7, true},
		{"cleanup.disk_threshold_percent", "100", func(s sweeper.Settings) int { return s.DiskThresholdPercent }, 100, false},
		{"cleanup.disk_threshold_percent", "101", func(s sweeper.Settings) int { return s.DiskThresholdPercent }, 90, true},
		{"cleanup.disk_threshold_percent", "-5", func(s sweeper.Settings) int { return s.DiskThresholdPercent }, 90, true},
		{"cleanup.full_disk_age_hours", "87600", func(s sweeper.Settings) int { return s.FullDiskAgeHours }, 87600, false},
		{"cleanup.full_disk_age_hours", "87601", func(s sweeper.Settings) int { return s.FullDiskAgeHours }, 4, true},
	}
	for _, c := range cases {
		st, err := sqlite.NewStore(filepath.Join(t.TempDir(), "c.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetSetting(ctx, c.key, c.val); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		prev := log.Writer()
		log.SetOutput(&buf)
		s, err := sweeper.Load(ctx, st)
		log.SetOutput(prev)
		st.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := c.get(s); got != c.want {
			t.Errorf("%s=%s: got %d, want %d", c.key, c.val, got, c.want)
		}
		if logged := strings.Contains(buf.String(), c.key); logged != c.bad {
			t.Errorf("%s=%s: logged=%v, want %v (%q)", c.key, c.val, logged, c.bad, buf.String())
		}
	}
}

// TestUnkeepKeepsConcurrentRunChange: the daemon changes the run after the
// sweeper read it; releasing the flag must not write the stale row back.
func TestUnkeepKeepsConcurrentRunChange(t *testing.T) {
	ctx := context.Background()
	st, d, now := edgeEnv(t)
	seedOld(t, st, d, "c1", "r1", now.Add(-30*24*time.Hour))
	d.Remove(ctx, "c1") // gone from Docker: the sweep only clears the flag
	stale, _ := st.GetRun(ctx, "r1")
	live, _ := st.GetRun(ctx, "r1")
	live.State, live.ErrorMessage = domain.RunStateCancelled, "stopped by user"
	if err := st.UpdateRun(ctx, live); err != nil {
		t.Fatal(err)
	}
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d}
	if err := s.Unkeep(ctx, []*domain.Run{stale}); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetRun(ctx, "r1")
	if got.ContainerKept || got.State != domain.RunStateCancelled || got.ErrorMessage != "stopped by user" {
		t.Fatalf("kept=%v state=%s err=%q", got.ContainerKept, got.State, got.ErrorMessage)
	}
}

func TestSweepFailedContainersAgeOutAfterTheKeepDays(t *testing.T) {
	ctx := context.Background()
	st, d, now := edgeEnv(t)
	seedOld(t, st, d, "old", "r-old", now.Add(-8*24*time.Hour))
	seedOld(t, st, d, "recent", "r-recent", now.Add(-6*24*time.Hour))
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return 40 }, Now: func() time.Time { return now }}
	got, err := s.Sweep(ctx) // default keep setting: 7 days
	if err != nil || len(got) != 1 || got[0] != "old" {
		t.Fatalf("deleted %v (err %v), want only old", got, err)
	}
	if d.Exists("old") || !d.Exists("recent") {
		t.Errorf("old exists = %v, recent exists = %v", d.Exists("old"), d.Exists("recent"))
	}
	if r, _ := st.GetRun(ctx, "r-old"); r.ContainerKept {
		t.Error("deleted container's run is still kept")
	}
}

// Settings are read on every sweep, so a change applies without a restart.
func TestSweepAppliesNewSettingsWithoutRestart(t *testing.T) {
	ctx := context.Background()
	st, d, now := edgeEnv(t)
	seedOld(t, st, d, "c3", "r3", now.Add(-3*24*time.Hour))
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return 40 }, Now: func() time.Time { return now }}
	if got, err := s.Sweep(ctx); err != nil || len(got) != 0 {
		t.Fatalf("default settings deleted %v (err %v), want nothing", got, err)
	}
	if err := sweeper.Save(ctx, st, sweeper.Settings{KeepFailedDays: 2, DiskThresholdPercent: 90, FullDiskAgeHours: 4}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sweep(ctx); err != nil || len(got) != 1 || got[0] != "c3" {
		t.Fatalf("after saving 2 days deleted %v (err %v), want c3", got, err)
	}
}

// countingRuns counts sweeps: each one lists the runs once.
type countingRuns struct {
	ports.RunStore
	n *int
}

func (c countingRuns) ListRuns(ctx context.Context, since time.Time) ([]*domain.Run, error) {
	*c.n++
	return c.RunStore.ListRuns(ctx, since)
}

func TestRunSweepsOnceADay(t *testing.T) {
	st, d, now := edgeEnv(t)
	var sweeps int
	var mu sync.Mutex
	virtual := time.Duration(0)
	idle := make(chan struct{})
	s := &sweeper.Sweeper{Runs: countingRuns{st, &sweeps}, Settings: st, Containers: d, DiskPercent: func() int { return 40 }}
	s.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now.Add(virtual) }
	s.After = func(wait time.Duration) <-chan time.Time {
		mu.Lock()
		defer mu.Unlock()
		virtual += wait
		if virtual > 49*time.Hour {
			select {
			case <-idle:
			default:
				close(idle)
			}
			return nil // the daemon would still be waiting
		}
		ch := make(chan time.Time, 1)
		ch <- now.Add(virtual)
		return ch
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	select {
	case <-idle:
	case <-time.After(10 * time.Second):
		t.Fatal("the sweeper did not reach the end of the 49 hours")
	}
	cancel()
	<-done
	if sweeps < 2 || sweeps > 3 {
		t.Fatalf("the sweeper ran %d times in 49 hours, want 2 or 3", sweeps)
	}
}

func TestSweepLogsWhatItDeletedAndWhy(t *testing.T) {
	ctx := context.Background()
	st, d, now := edgeEnv(t)
	logs := captureLog(t)
	seedOld(t, st, d, "failed-9d", "r1", now.Add(-9*24*time.Hour))
	d.Add("stopped-5h", 1)
	if err := systemtest.SeedRun(ctx, st, systemtest.Run{ID: "r2", ProjectDir: "/p", Container: "stopped-5h", State: domain.RunStateCancelled, Kept: true, Ended: now.Add(-5 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return 95 }, Now: func() time.Time { return now }}
	if got, err := s.Sweep(ctx); err != nil || len(got) != 2 {
		t.Fatalf("deleted %v (err %v), want both", got, err)
	}
	line := func(id string) string {
		for _, l := range strings.Split(logs.String(), "\n") {
			if strings.Contains(l, "deleted container "+id) {
				return l
			}
		}
		t.Fatalf("the log does not name %s as deleted:\n%s", id, logs)
		return ""
	}
	if l := line("failed-9d"); !strings.Contains(l, "keep setting") || strings.Contains(l, "disk") {
		t.Errorf("the old failed container's line gives no age reason: %q", l)
	}
	if l := line("stopped-5h"); !strings.Contains(l, "disk 95% full") || strings.Contains(l, "keep setting") {
		t.Errorf("the other container's line gives no full-disk reason: %q", l)
	}
}

// loopHarness runs the sweeper loop on a virtual clock: each wait it asks for is
// handed to the test, which ends it with next. The first sweep is done
// when the first wait is asked.
type loopHarness struct {
	asked chan time.Duration
	tick  chan time.Time
}

func startLoop(t *testing.T, s *sweeper.Sweeper) *loopHarness {
	t.Helper()
	h := &loopHarness{asked: make(chan time.Duration), tick: make(chan time.Time)}
	s.After = func(d time.Duration) <-chan time.Time {
		h.asked <- d
		return h.tick
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	h.wait(t)
	return h
}

func (h *loopHarness) wait(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-h.asked:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("the sweeper did not get back to waiting")
		return 0
	}
}

// next ends the wait the sweeper is parked in and returns the next wait it asks.
func (h *loopHarness) next(t *testing.T) time.Duration {
	t.Helper()
	select {
	case h.tick <- time.Time{}:
	case <-time.After(10 * time.Second):
		t.Fatal("the sweeper is not waiting")
	}
	return h.wait(t)
}

func TestRunChecksTheDiskBetweenDailySweeps(t *testing.T) {
	setup := func(t *testing.T) (*sweeper.Sweeper, *sqlite.Store, *systemtest.Docker, *loopHarness, *int) {
		st, d, now := edgeEnv(t)
		disk := 40
		s := &sweeper.Sweeper{Runs: st, Settings: st, Containers: d, DiskPercent: func() int { return disk }, Now: func() time.Time { return now }}
		return s, st, d, startLoop(t, s), &disk
	}

	t.Run("a disk that fills mid-day is cleaned up within a quarter hour", func(t *testing.T) {
		s, st, d, h, disk := setup(t)
		seedOld(t, st, d, "stopped", "r1", s.Now().Add(-5*time.Hour))
		*disk = 95
		if got := h.next(t); got != sweeper.DiskCheckInterval {
			t.Fatalf("next wait = %v, want %v", got, sweeper.DiskCheckInterval)
		}
		if d.Exists("stopped") {
			t.Fatal("the 5 hour old container survived the disk check on a full disk")
		}
	})

	t.Run("the disk check leaves the failed-container rule to the daily sweep", func(t *testing.T) {
		s, st, d, h, _ := setup(t)
		seedOld(t, st, d, "failed", "r1", s.Now().Add(-8*24*time.Hour))
		waits := int(sweeper.Interval / sweeper.DiskCheckInterval)
		for i := 1; i < waits; i++ {
			h.next(t)
			if !d.Exists("failed") {
				t.Fatalf("the failed container was deleted by disk check %d", i)
			}
		}
		h.next(t) // the last wait of the day ends: the daily sweep runs
		if d.Exists("failed") {
			t.Fatal("the old failed container survived the daily sweep")
		}
	})
}
