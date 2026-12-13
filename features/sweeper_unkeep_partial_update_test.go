package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/sweeper"
)

func init() { registerScenarios(initSweeperUnkeepPartialUpdateScenarios) }

// unkeepWorld is one scenario: a real run store and the real sweeper. read
// holds the runs as the sweeper read them, before any later daemon change.
type unkeepWorld struct {
	dir   string
	store *sqlite.Store
	read  []*domain.Run
	title string
	start time.Time
	end   time.Time
}

var unkeep unkeepWorld

func (w *unkeepWorld) open() error {
	var err error
	if w.dir, err = os.MkdirTemp("", "unkeep"); err != nil {
		return err
	}
	w.store, err = sqlite.NewStore(filepath.Join(w.dir, "cloche.db"))
	return err
}

func (w *unkeepWorld) seed(id, attempt string, mutate func(*domain.Run)) error {
	r := domain.NewRun(id, "develop")
	r.ProjectDir, r.ContainerID, r.AttemptID = "/work/p", "cl-"+id, attempt
	r.State, r.ContainerKept = domain.RunStateRunning, true
	if mutate != nil {
		mutate(r)
	}
	if err := w.store.CreateRun(context.Background(), r); err != nil {
		return err
	}
	read, err := w.store.GetRunByAttempt(context.Background(), attempt, id)
	if err != nil {
		return err
	}
	w.read = append(w.read, read)
	return nil
}

func (w *unkeepWorld) get(attempt, id string) (*domain.Run, error) {
	return w.store.GetRunByAttempt(context.Background(), attempt, id)
}

func (w *unkeepWorld) sweeper() *sweeper.Sweeper {
	return &sweeper.Sweeper{Runs: w.store, Settings: w.store}
}

func initSweeperUnkeepPartialUpdateScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		unkeep = unkeepWorld{}
		return c, unkeep.open()
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if unkeep.store != nil {
			unkeep.store.Close()
			os.RemoveAll(unkeep.dir)
		}
		unkeep = unkeepWorld{}
		return c, nil
	})
	ctx.Step(`^an unkeep sweeper has a kept container whose run is running$`, func() error { return unkeep.seed("r1", "a1", nil) })
	ctx.Step(`^the daemon marks the run failed with a new error after the sweeper has read it$`, func() error {
		r, err := unkeep.get("a1", "r1")
		if err != nil {
			return err
		}
		r.State, r.ErrorMessage, r.CompletedAt = domain.RunStateFailed, "daemon: step crashed", time.Now()
		return unkeep.store.UpdateRun(context.Background(), r)
	})
	ctx.Step(`^the unkeep sweeper releases the kept flag$`, func() error {
		return unkeep.sweeper().Unkeep(context.Background(), unkeep.read)
	})
	ctx.Step(`^the unkeep run no longer has its kept flag$`, func() error {
		r, err := unkeep.get("a1", "r1")
		if err != nil {
			return err
		}
		if r.ContainerKept {
			return fmt.Errorf("run still has its kept flag")
		}
		return nil
	})
	ctx.Step(`^the unkeep run is still failed with the daemon's error$`, func() error {
		r, err := unkeep.get("a1", "r1")
		if err != nil {
			return err
		}
		if r.State != domain.RunStateFailed || r.ErrorMessage != "daemon: step crashed" {
			return fmt.Errorf("run is %s with error %q, want failed with the daemon's error", r.State, r.ErrorMessage)
		}
		return nil
	})
	ctx.Step(`^an unkeep sweeper has a kept container whose run has a title, a start time and a completion time$`, func() error {
		unkeep.title = "Fix the thing"
		unkeep.start = time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
		unkeep.end = unkeep.start.Add(time.Hour)
		return unkeep.seed("r1", "a1", func(r *domain.Run) {
			r.State, r.Title, r.StartedAt, r.CompletedAt = domain.RunStateFailed, unkeep.title, unkeep.start, unkeep.end
		})
	})
	ctx.Step(`^the unkeep run keeps its title, start time and completion time$`, func() error {
		r, err := unkeep.get("a1", "r1")
		if err != nil {
			return err
		}
		if r.Title != unkeep.title || !r.StartedAt.Equal(unkeep.start) || !r.CompletedAt.Equal(unkeep.end) {
			return fmt.Errorf("title %q, start %v, end %v changed (want %q, %v, %v)", r.Title, r.StartedAt, r.CompletedAt, unkeep.title, unkeep.start, unkeep.end)
		}
		return nil
	})
	ctx.Step(`^an unkeep sweeper has kept containers for two attempts of one task$`, func() error {
		// Run ids are only unique within an attempt, so both share an id.
		for _, a := range []string{"a1", "a2"} {
			if err := unkeep.seed("r1", a, func(r *domain.Run) { r.TaskID = "t1" }); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^the unkeep sweeper releases the kept flag of the first attempt$`, func() error {
		return unkeep.sweeper().Unkeep(context.Background(), unkeep.read[:1])
	})
	ctx.Step(`^the first attempt no longer has its kept flag$`, func() error { return unkeepKept("a1", false) })
	ctx.Step(`^the second attempt still has its kept flag$`, func() error { return unkeepKept("a2", true) })
}

func unkeepKept(attempt string, want bool) error {
	r, err := unkeep.get(attempt, "r1")
	if err != nil {
		return err
	}
	if r.ContainerKept != want {
		return fmt.Errorf("attempt %s kept flag is %v, want %v", attempt, r.ContainerKept, want)
	}
	return nil
}
