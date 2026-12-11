package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
	"github.com/swordsmanluke/cloche/internal/module"
	"github.com/swordsmanluke/cloche/internal/version"
)

// DaemonInfo is the daemon facts shown in the System page header.
type DaemonInfo struct {
	Version   string    // "" means this binary's version
	StartedAt time.Time // zero means when the handler was created
	Addr      string    // dashboard listen address; "" means the request's Host
}

// WithDaemonInfo sets the daemon facts shown on the System page.
func WithDaemonInfo(info DaemonInfo) HandlerOption {
	return func(h *Handler) { h.daemonInfo = info }
}

// systemProjectRow is one line of the System page Projects table.
type systemProjectRow struct {
	Slug        string
	Dir         string
	LoopRunning bool
	Running     int // top-level runs in progress
	Queued      int // tasks (or resuming runs) waiting for a slot
	Parked      int // top-level runs waiting on a poll step, an answer or an operator
	SlotsUsed   int
	SlotsMax    int
	Tracker     string
	Workflows   int
}

// RightNow is the "Right now" cell.
func (r systemProjectRow) RightNow() string {
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{r.Running, "running"}, {r.Queued, "queued"}, {r.Parked, "parked"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
		}
	}
	switch {
	case len(parts) > 0:
		return strings.Join(parts, " · ")
	case r.LoopRunning:
		return "idle"
	}
	return "not picking up tasks"
}

// systemProjectDirs lists the daemon's projects (those with runs) and their
// URL slugs.
func (h *Handler) systemProjectDirs(ctx context.Context) ([]string, map[string]string, error) {
	dirs, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing projects: %w", err)
	}
	return dirs, projectSlugs(dirs), nil
}

// systemRows reads every project's row, projects with work running first.
func (h *Handler) systemRows(ctx context.Context) ([]systemProjectRow, error) {
	dirs, slugs, err := h.systemProjectDirs(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]systemProjectRow, 0, len(dirs))
	for _, dir := range dirs {
		row, err := h.systemRow(ctx, dir, slugs[dir])
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if a, b := rows[i].Running > 0, rows[j].Running > 0; a != b {
			return a
		}
		return rows[i].Slug < rows[j].Slug
	})
	return rows, nil
}

func (h *Handler) systemRow(ctx context.Context, dir, slug string) (systemProjectRow, error) {
	row := systemProjectRow{
		Slug:        slug,
		Dir:         homeRelative(dir),
		LoopRunning: h.loopStatusFn != nil && h.loopStatusFn(dir),
		Tracker:     trackerKind(dir),
		Workflows:   projectWorkflowCount(dir),
	}

	resuming := map[string]bool{}
	if row.LoopRunning && h.occupancyProvider != nil {
		if occ, ok := h.occupancyProvider.LoopOccupancySnapshot(dir); ok {
			row.SlotsMax = occ.MaxConcurrency // honours `cloche loop --max`
			row.Queued = len(occ.Queued)
			for _, q := range occ.Queued {
				if q.RunID != "" {
					resuming[q.RunID] = true
				}
			}
		}
	}
	if row.SlotsMax <= 0 {
		// What starting the loop would use.
		// A broken config or workflow file must not take down the whole page:
		// it is logged here and the cell falls back.
		if cfg, err := config.Load(dir); err != nil {
			log.Printf("web: system page: loading config of %s: %v", dir, err)
		} else {
			row.SlotsMax = cfg.Orchestration.Concurrency
		}
		row.SlotsMax = max(row.SlotsMax, 1)
	}

	// Counted from the run store, not the loop, so that work still in flight
	// after the loop is stopped stays visible.
	var live []*domain.Run
	for _, state := range []domain.RunState{domain.RunStatePending, domain.RunStateRunning, domain.RunStateWaiting, domain.RunStateParked} {
		runs, err := h.store.ListRunsFiltered(ctx, domain.RunListFilter{ProjectDir: dir, State: state})
		if err != nil {
			return row, fmt.Errorf("listing runs of %s: %w", slug, err)
		}
		live = append(live, runs...)
	}
	byID := make(map[string]*domain.Run, len(live))
	for _, r := range live {
		byID[r.ID] = r
	}
	// A child run that is parked or waiting parks its whole top-level run.
	parked := map[string]bool{}
	for _, r := range live {
		if (r.State != domain.RunStateWaiting && r.State != domain.RunStateParked) || resuming[r.ID] {
			continue
		}
		top := r
		for byID[top.ParentRunID] != nil {
			top = byID[top.ParentRunID]
		}
		parked[top.ID] = true
	}
	row.Parked = len(parked)
	for _, r := range live {
		// list-tasks runs are the loop looking for work, not work.
		if r.ParentRunID != "" || r.WorkflowName == host.SlotListTasks ||
			(r.State != domain.RunStatePending && r.State != domain.RunStateRunning) {
			continue
		}
		if r.IsHost {
			row.SlotsUsed++
		}
		if !parked[r.ID] {
			row.Running++
		}
	}
	return row, nil
}

// trackerKind names the task tracker that fills the project's list-tasks slot.
func trackerKind(dir string) string {
	wf, err := host.ResolvePhase(dir, host.SlotListTasks)
	if err != nil {
		if !errors.Is(err, module.ErrSlotNotFound) {
			log.Printf("web: system page: resolving list-tasks of %s: %v", dir, err)
		}
		return "none"
	}
	switch wf.Module {
	case "beads-tasks":
		return "beads"
	case "github-tasks":
		return "GitHub Issues"
	case "":
		return "custom"
	}
	return wf.Module
}

// projectWorkflowCount counts the workflows the project's own .cloche files
// define (not built-ins or module workflows).
func projectWorkflowCount(dir string) int {
	all, err := host.FindAllWorkflows(dir)
	if err != nil {
		log.Printf("web: system page: reading workflows of %s: %v", dir, err)
		return 0
	}
	n := 0
	for _, wf := range all {
		if wf.SourceFile != "" {
			n++
		}
	}
	return n
}

// homeRelative shortens a path under the daemon user's home to "~/...".
func homeRelative(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		return dir
	}
	if rel, ok := strings.CutPrefix(dir, home+string(filepath.Separator)); ok {
		return "~/" + rel
	}
	return dir
}

// systemHeader is "vX · up N · dashboard on host:port".
func (h *Handler) systemHeader(requestHost string) string {
	info := h.daemonInfo
	if info.Version == "" {
		info.Version = version.Version()
	}
	if info.Addr == "" {
		info.Addr = requestHost
	}
	return fmt.Sprintf("v%s · up %s · dashboard on %s",
		strings.TrimPrefix(info.Version, "v"), formatUptime(time.Since(info.StartedAt)), info.Addr)
}

// formatUptime renders "6d 4h", or "4h 12m" / "12m" under a day.
func formatUptime(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
}
