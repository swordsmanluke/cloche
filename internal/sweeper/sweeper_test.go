package sweeper_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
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
