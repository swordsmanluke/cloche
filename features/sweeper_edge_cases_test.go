package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/sweeper"
)

func init() { registerScenarios(initSweeperEdgeCasesScenarios) }

// edgeWorld is one scenario's daemon store, stand-in Docker and real sweeper.
type edgeWorld struct {
	dir       string
	store     *sqlite.Store
	docker    *systemtest.Docker
	now       time.Time
	disk      int
	logs      bytes.Buffer
	logSave   func()
	afterList func() error // runs once after the sweeper lists runs
	deleted   []string
	sweepErr  error
	settings  sweeper.Settings
	// before holds the runs as seeded, by id, for "untouched" checks.
	before map[string]*domain.Run
}

// hookStore runs a hook right after the sweeper lists the runs, standing in
// for the daemon changing a run while the sweep works.
type hookStore struct {
	ports.RunStore
	w *edgeWorld
}

func (h hookStore) ListRuns(ctx context.Context, since time.Time) ([]*domain.Run, error) {
	runs, err := h.RunStore.ListRuns(ctx, since)
	if err == nil && h.w.afterList != nil {
		hook := h.w.afterList
		h.w.afterList = nil
		err = hook()
	}
	return runs, err
}

func (w *edgeWorld) ensure() error {
	if w.store != nil {
		return nil
	}
	var err error
	if w.dir, err = os.MkdirTemp("", "sweeper-edge"); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(filepath.Join(w.dir, "cloche.db")); err != nil {
		return err
	}
	w.docker = systemtest.NewDocker()
	w.now = time.Now()
	w.disk = 40
	w.before = map[string]*domain.Run{}
	prev := log.Writer()
	log.SetOutput(&w.logs)
	w.logSave = func() { log.SetOutput(prev) }
	return nil
}

func (w *edgeWorld) close() {
	if w.logSave != nil {
		w.logSave()
	}
	if w.store != nil {
		w.store.Close()
		os.RemoveAll(w.dir)
	}
	*w = edgeWorld{}
}

// seed adds a kept container (in Docker) with one run that ended age ago.
func (w *edgeWorld) seed(container, runID string, state domain.RunState, age time.Duration) error {
	if err := w.ensure(); err != nil {
		return err
	}
	if _, err := w.docker.Inspect(context.Background(), container); err != nil {
		w.docker.Add(container, 1<<20)
	}
	return w.seedRun(container, runID, state, age)
}

func (w *edgeWorld) seedRun(container, runID string, state domain.RunState, age time.Duration) error {
	ctx := context.Background()
	if err := systemtest.SeedRun(ctx, w.store, systemtest.Run{ID: runID, ProjectDir: "/work/p", TaskID: "t-" + runID,
		Container: container, State: state, Kept: true, Ended: w.now.Add(-age)}); err != nil {
		return err
	}
	r, err := w.store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	w.before[runID] = r
	return nil
}

func (w *edgeWorld) sweep() error {
	if err := w.ensure(); err != nil {
		return err
	}
	s := &sweeper.Sweeper{Runs: hookStore{w.store, w}, Settings: w.store, Containers: w.docker,
		DiskPercent: func() int { return w.disk }, Now: func() time.Time { return w.now }}
	w.deleted, w.sweepErr = s.Sweep(context.Background())
	return nil
}

func (w *edgeWorld) run(id string) (*domain.Run, error) {
	return w.store.GetRun(context.Background(), id)
}

func (w *edgeWorld) logHas(sub string) error {
	if !strings.Contains(w.logs.String(), sub) {
		return fmt.Errorf("log does not mention %q:\n%s", sub, w.logs.String())
	}
	return nil
}

func (w *edgeWorld) wasDeleted(container string) bool {
	for _, d := range w.deleted {
		if d == container {
			return true
		}
	}
	return false
}

func (w *edgeWorld) untouched(runID string) error {
	got, err := w.run(runID)
	if err != nil {
		return err
	}
	want := w.before[runID]
	if got.ContainerKept != want.ContainerKept || got.State != want.State || !got.CompletedAt.Equal(want.CompletedAt) {
		return fmt.Errorf("run %s was modified: kept %v state %s, was kept %v state %s", runID, got.ContainerKept, got.State, want.ContainerKept, want.State)
	}
	return nil
}

func (w *edgeWorld) twoOld() error {
	if err := w.seed("cl-first", "run-first", domain.RunStateFailed, 30*day); err != nil {
		return err
	}
	return w.seed("cl-second", "run-second", domain.RunStateFailed, 20*day)
}

func initSweeperEdgeCasesScenarios(ctx *godog.ScenarioContext) {
	w := &edgeWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	// Scenario: no stale write-back
	ctx.Step(`^the edge sweeper has a kept container whose run is being sweeped$`, func() error {
		if err := w.seed("cl-stale", "run-stale", domain.RunStateSucceeded, 30*day); err != nil {
			return err
		}
		w.disk = 95
		return nil
	})
	ctx.Step(`^the run is marked failed by the daemon after the sweep started$`, func() error {
		w.afterList = func() error {
			r, err := w.run("run-stale")
			if err != nil {
				return err
			}
			r.State = domain.RunStateFailed
			return w.store.UpdateRun(context.Background(), r)
		}
		return nil
	})
	ctx.Step(`^the edge sweep releases the kept flag$`, w.sweep)
	ctx.Step(`^the run no longer has its kept flag$`, func() error {
		if w.sweepErr != nil {
			return w.sweepErr
		}
		if !w.wasDeleted("cl-stale") {
			return errors.New("the container was not swept")
		}
		r, err := w.run("run-stale")
		if err != nil {
			return err
		}
		if r.ContainerKept {
			return errors.New("the run still has its kept flag")
		}
		return nil
	})
	ctx.Step(`^the run is still marked failed$`, func() error {
		r, err := w.run("run-stale")
		if err != nil {
			return err
		}
		if r.State != domain.RunStateFailed {
			return fmt.Errorf("run state is %s, the sweep overwrote the daemon's change", r.State)
		}
		return nil
	})

	// Scenario: zero timestamps
	ctx.Step(`^the edge disk is full and a stopped container's runs have no start or completion time$`, func() error {
		if err := w.seed("cl-nodate", "run-nodate", domain.RunStateSucceeded, time.Hour); err != nil {
			return err
		}
		w.disk = 95
		r, err := w.run("run-nodate")
		if err != nil {
			return err
		}
		r.StartedAt, r.CompletedAt = time.Time{}, time.Time{}
		if err := w.store.UpdateRun(context.Background(), r); err != nil {
			return err
		}
		if r, err = w.run("run-nodate"); err != nil {
			return err
		}
		if !r.StartedAt.IsZero() || !r.CompletedAt.IsZero() {
			return errors.New("the seeded run still has timestamps")
		}
		w.before["run-nodate"] = r
		return nil
	})
	ctx.Step(`^the edge sweep runs$`, w.sweep)
	ctx.Step(`^that container is not deleted$`, func() error {
		if w.sweepErr != nil {
			return w.sweepErr
		}
		if w.wasDeleted("cl-nodate") || !w.docker.Exists("cl-nodate") {
			return errors.New("the container with unknown age was deleted")
		}
		return w.untouched("run-nodate")
	})
	ctx.Step(`^the sweep log says the container was skipped for having no known age$`, func() error {
		return w.logHas("skipping container cl-nodate")
	})

	// Scenario: settings fallback
	ctx.Step(`^the stored cleanup settings contain an unparseable value and a non\-positive value$`, func() error {
		if err := w.ensure(); err != nil {
			return err
		}
		c := context.Background()
		if err := w.store.SetSetting(c, "cleanup.keep_failed_days", "seven"); err != nil {
			return err
		}
		return w.store.SetSetting(c, "cleanup.disk_threshold_percent", "0")
	})
	ctx.Step(`^the edge settings are loaded$`, func() error {
		s, err := sweeper.Load(context.Background(), w.store)
		w.settings = s
		return err
	})
	ctx.Step(`^the default values are used$`, func() error {
		if w.settings != sweeper.Defaults {
			return fmt.Errorf("settings are %+v, want defaults %+v", w.settings, sweeper.Defaults)
		}
		return nil
	})
	ctx.Step(`^the log names each setting that fell back to its default$`, func() error {
		for _, k := range []string{"cleanup.keep_failed_days", "cleanup.disk_threshold_percent"} {
			if err := w.logHas(k); err != nil {
				return err
			}
		}
		if strings.Contains(w.logs.String(), "cleanup.full_disk_age_hours") {
			return errors.New("the log names a setting that was never stored")
		}
		return nil
	})

	// Scenario: inspect failure
	ctx.Step(`^the edge sweeper has two stopped old containers and inspecting the first fails$`, func() error {
		if err := w.twoOld(); err != nil {
			return err
		}
		w.docker.InspectErr["cl-first"] = errors.New("docker daemon unreachable")
		return nil
	})
	ctx.Step(`^the inspect error is logged$`, func() error {
		if w.sweepErr != nil {
			return w.sweepErr
		}
		if err := w.logHas("cl-first"); err != nil {
			return err
		}
		return w.logHas("docker daemon unreachable")
	})
	ctx.Step(`^the second container is still deleted$`, func() error {
		if !w.wasDeleted("cl-second") || w.docker.Exists("cl-second") {
			return errors.New("the second container was not deleted")
		}
		return nil
	})

	// Scenario: remove failure
	ctx.Step(`^the edge sweeper has two stopped old containers and removing the first fails$`, func() error {
		if err := w.twoOld(); err != nil {
			return err
		}
		w.docker.RemoveErr["cl-first"] = errors.New("device busy")
		return nil
	})
	ctx.Step(`^the remove failure is logged$`, func() error {
		if w.sweepErr != nil {
			return w.sweepErr
		}
		if err := w.logHas("could not delete container cl-first"); err != nil {
			return err
		}
		return w.logHas("device busy")
	})
	ctx.Step(`^the first container's runs are left untouched$`, func() error {
		if w.wasDeleted("cl-first") {
			return errors.New("the first container is reported deleted")
		}
		return w.untouched("run-first")
	})
	ctx.Step(`^the second container is deleted$`, func() error {
		if !w.wasDeleted("cl-second") || w.docker.Exists("cl-second") {
			return errors.New("the second container was not deleted")
		}
		return nil
	})

	// Scenario: not found
	ctx.Step(`^the edge sweeper has a stopped old container that Docker reports as not found$`, func() error {
		if err := w.ensure(); err != nil {
			return err
		}
		return w.seedRun("cl-gone", "run-gone", domain.RunStateFailed, 30*day) // never added to Docker
	})
	ctx.Step(`^no error is reported for it$`, func() error {
		if w.sweepErr != nil {
			return w.sweepErr
		}
		if strings.Contains(w.logs.String(), "could not delete") {
			return fmt.Errorf("an error was logged:\n%s", w.logs.String())
		}
		return nil
	})
	ctx.Step(`^its kept flag is cleared$`, func() error {
		r, err := w.run("run-gone")
		if err != nil {
			return err
		}
		if r.ContainerKept {
			return errors.New("the kept flag is still set")
		}
		return nil
	})

	// Scenario: shared container
	ctx.Step(`^three runs share one old stopped container and one of them is recent$`, func() error {
		if err := w.seed("cl-shared", "run-old1", domain.RunStateFailed, 30*day); err != nil {
			return err
		}
		if err := w.seedRun("cl-shared", "run-old2", domain.RunStateFailed, 20*day); err != nil {
			return err
		}
		return w.seedRun("cl-shared", "run-new", domain.RunStateFailed, time.Hour)
	})
	ctx.Step(`^the container is judged by its newest run and kept$`, func() error {
		if w.sweepErr != nil {
			return w.sweepErr
		}
		if w.wasDeleted("cl-shared") || !w.docker.Exists("cl-shared") {
			return errors.New("the shared container was deleted despite its recent run")
		}
		return nil
	})
	ctx.Step(`^no run of that container is modified$`, func() error {
		for _, id := range []string{"run-old1", "run-old2", "run-new"} {
			if err := w.untouched(id); err != nil {
				return err
			}
		}
		return nil
	})
}
