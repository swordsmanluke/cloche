package sweeper

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Interval is the time between full (daily) sweeps.
const Interval = 24 * time.Hour

// DiskCheckInterval is the time between checks of the disk's fullness.
const DiskCheckInterval = 15 * time.Minute

// Containers is the container runtime as the sweeper needs it.
type Containers interface {
	Inspect(ctx context.Context, containerID string) (*ports.ContainerStatus, error)
	Remove(ctx context.Context, containerID string) error
}

// Sweeper deletes old stopped containers that Cloche created: those its run
// store records. Containers of unfinished (running, waiting, parked) runs,
// running containers, and containers not in the store are never touched.
type Sweeper struct {
	Runs       ports.RunStore
	Settings   SettingsStore
	Containers Containers
	// DiskPercent is how full the disk is; negative when unknown (then the
	// full-disk rule does not apply).
	DiskPercent func() int

	Now   func() time.Time                     // default time.Now
	After func(time.Duration) <-chan time.Time // default time.After
}

func (s *Sweeper) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Run sweeps now and then every Interval until ctx ends. Between those daily
// sweeps it checks the disk every DiskCheckInterval and, when the disk is
// fuller than the threshold, runs the full-disk rule alone (the failed-container
// rule stays daily).
func (s *Sweeper) Run(ctx context.Context) {
	after := s.After
	if after == nil {
		after = time.After
	}
	var sinceDaily time.Duration // waited since the last daily sweep
	for {
		if _, err := s.sweep(ctx, true); err != nil {
			log.Printf("sweeper: sweep failed: %v", err)
		}
		sinceDaily = 0
		for sinceDaily < Interval {
			wait := DiskCheckInterval
			if rest := Interval - sinceDaily; rest < wait {
				wait = rest
			}
			select {
			case <-ctx.Done():
				return
			case <-after(wait):
			}
			sinceDaily += wait
			if sinceDaily < Interval {
				if err := s.checkDisk(ctx); err != nil {
					log.Printf("sweeper: disk check failed: %v", err)
				}
			}
		}
	}
}

// checkDisk runs the full-disk rule if the disk is fuller than the threshold.
// A disk that is not full costs one Statfs and a settings read.
func (s *Sweeper) checkDisk(ctx context.Context) error {
	if s.DiskPercent == nil {
		return nil
	}
	set, err := Load(ctx, s.Settings)
	if err != nil {
		return err
	}
	if s.DiskPercent() <= set.DiskThresholdPercent {
		return nil
	}
	_, err = s.sweep(ctx, false)
	return err
}

type candidate struct {
	id    string
	runs  []*domain.Run
	ended time.Time
	state domain.RunState // of the newest run
}

// Sweep deletes what the current settings say is due and returns the ids
// deleted. A container that cannot be deleted is logged and left for the next
// sweep.
func (s *Sweeper) Sweep(ctx context.Context) ([]string, error) { return s.sweep(ctx, true) }

// sweep applies the full-disk rule, and the failed-container rule when failedRule is set.
func (s *Sweeper) sweep(ctx context.Context, failedRule bool) ([]string, error) {
	set, err := Load(ctx, s.Settings)
	if err != nil {
		return nil, err
	}
	runs, err := s.Runs.ListRuns(ctx, time.Time{})
	if err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	disk := -1
	if s.DiskPercent != nil {
		disk = s.DiskPercent()
	}
	full := disk > set.DiskThresholdPercent
	now := s.now()

	inUse := map[string]bool{}
	for _, r := range runs {
		if r.ContainerID != "" && !terminal(r.State) {
			inUse[r.ContainerID] = true
		}
	}
	var order []*candidate
	byID := map[string]*candidate{}
	for _, r := range runs {
		if r.ContainerID == "" || !r.ContainerKept || inUse[r.ContainerID] {
			continue
		}
		c := byID[r.ContainerID]
		if c == nil {
			c = &candidate{id: r.ContainerID}
			byID[r.ContainerID] = c
			order = append(order, c)
		}
		c.runs = append(c.runs, r)
		end := r.CompletedAt
		if end.IsZero() {
			end = r.StartedAt
		}
		if !end.Before(c.ended) {
			c.ended, c.state = end, r.State
		}
	}

	var deleted []string
	for _, c := range order {
		if c.ended.IsZero() {
			log.Printf("sweeper: skipping container %s of run %s: its runs have no start or completion time, so its age is unknown", c.id, c.runs[0].ID)
			continue
		}
		age := now.Sub(c.ended)
		var reason string
		switch {
		case failedRule && c.state == domain.RunStateFailed && age > time.Duration(set.KeepFailedDays)*24*time.Hour:
			reason = fmt.Sprintf("failed container older than the %d-day keep setting", set.KeepFailedDays)
		case full && age > time.Duration(set.FullDiskAgeHours)*time.Hour:
			reason = fmt.Sprintf("disk %d%% full, above the %d%% threshold, and the container is older than %d hours", disk, set.DiskThresholdPercent, set.FullDiskAgeHours)
		default:
			continue
		}
		if err := s.delete(ctx, c); err != nil {
			if errors.Is(err, errRunning) {
				continue
			}
			log.Printf("sweeper: could not delete container %s (%s): %v", c.id, reason, err)
			continue
		}
		log.Printf("sweeper: deleted container %s of run %s, age %s: %s", c.id, c.runs[0].ID, age.Round(time.Minute), reason)
		deleted = append(deleted, c.id)
	}
	log.Printf("sweeper: sweep done, deleted %d container(s) (disk %d%%)", len(deleted), disk)
	return deleted, nil
}

var errRunning = errors.New("container is running")

func (s *Sweeper) delete(ctx context.Context, c *candidate) error {
	status, err := s.Containers.Inspect(ctx, c.id)
	switch {
	case errors.Is(err, ports.ErrContainerNotFound):
		// Gone already: only the kept flag is stale.
		return s.unkeep(ctx, c)
	case err != nil:
		return fmt.Errorf("inspect: %w", err)
	case status.Running:
		return errRunning
	}
	if err := s.Containers.Remove(ctx, c.id); err != nil && !errors.Is(err, ports.ErrContainerNotFound) {
		return err
	}
	return s.unkeep(ctx, c)
}

func (s *Sweeper) unkeep(ctx context.Context, c *candidate) error {
	for _, r := range c.runs {
		// Re-read the run: the copy from the start of the sweep may be stale,
		// and writing it back would overwrite changes made since.
		var fresh *domain.Run
		var err error
		if r.AttemptID != "" {
			fresh, err = s.Runs.GetRunByAttempt(ctx, r.AttemptID, r.ID)
		} else {
			fresh, err = s.Runs.GetRun(ctx, r.ID)
		}
		if err != nil {
			return fmt.Errorf("reading run %s: %w", r.ID, err)
		}
		if !fresh.ContainerKept {
			continue
		}
		fresh.ContainerKept = false
		if err := s.Runs.UpdateRun(ctx, fresh); err != nil {
			return fmt.Errorf("updating run %s: %w", r.ID, err)
		}
	}
	return nil
}

func terminal(s domain.RunState) bool {
	return s == domain.RunStateSucceeded || s == domain.RunStateFailed || s == domain.RunStateCancelled
}
