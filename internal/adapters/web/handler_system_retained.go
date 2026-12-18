package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// retainedInspectTimeout bounds each Inspect on its own, so one hung Docker
// call cannot hang the page. The scan's own timeout bounds the
// whole scan. A var so a test can shorten it.
var retainedInspectTimeout = 20 * time.Second

// retainedDeleteTimeout bounds a whole delete (every container of it), so a
// hung docker stop or rm cannot leave the System page deleting forever. It is
// generous: a project with 60+ containers must finish. A var so a test can
// shorten it.
var retainedDeleteTimeout = 30 * time.Minute

// storeRetainedContainers is the daemon's retained containers: those its run
// store has flagged as kept.
type storeRetainedContainers struct{ h *Handler }

// keptContainer is one container and the finished runs that kept it.
type keptContainer struct {
	project string
	runs    []*domain.Run // newest first
}

// kept reads the kept containers from the run store. A container that a
// parked or still active run refers to is left out, so it is never deleted.
func (s storeRetainedContainers) kept(ctx context.Context) ([]keptContainer, error) {
	runs, err := s.h.store.ListRuns(ctx, time.Time{})
	if err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	_, slugs, err := s.h.systemProjectDirs(ctx)
	if err != nil {
		return nil, err
	}

	inUse := map[string]bool{}
	for _, run := range runs {
		if !runFinished(run) {
			inUse[run.ContainerID] = true
		}
	}

	var list []keptContainer
	index := map[string]int{}
	for _, run := range runs {
		if !run.ContainerKept || run.ContainerID == "" || inUse[run.ContainerID] {
			continue
		}
		i, seen := index[run.ContainerID]
		if !seen {
			i = len(list)
			index[run.ContainerID] = i
			list = append(list, keptContainer{project: projectSlugFor(run.ProjectDir, slugs)})
		}
		list[i].runs = append(list[i].runs, run)
	}
	return list, nil
}

// projectSlugFor is dir's slug as the Projects table names it. A directory
// the table does not list (see Store.ListProjects) gets a name of its own, so
// "Delete all" for a listed project never reaches it.
func projectSlugFor(dir string, slugs map[string]string) string {
	if slug, ok := slugs[dir]; ok {
		return slug
	}
	name := filepath.Base(dir)
	for _, slug := range slugs {
		if slug == name {
			return name + " (unlisted)"
		}
	}
	return name
}

// RetainedContainers lists the kept containers that still exist: one removed
// outside Cloche is left out.
func (s storeRetainedContainers) RetainedContainers(ctx context.Context) ([]RetainedContainer, error) {
	kept, err := s.kept(ctx)
	if err != nil {
		return nil, err
	}

	mgr, _ := s.h.container.(ContainerManager)
	var list []RetainedContainer
	for _, c := range kept {
		run := c.runs[0]
		if mgr != nil {
			callCtx, cancel := context.WithTimeout(ctx, retainedInspectTimeout)
			_, err := mgr.Inspect(callCtx, run.ContainerID)
			cancel()
			if errors.Is(err, ports.ErrContainerNotFound) {
				// Removed outside Cloche: stop tracking it, so later scans
				// make no Docker call for it. Any other error leaves the flag.
				s.forget(ctx, c)
				continue
			}
		}
		taskID := run.TaskID
		if taskID == "" {
			taskID = run.ID
		}
		since := run.CompletedAt
		if since.IsZero() {
			since = run.StartedAt
		}
		list = append(list, RetainedContainer{
			ContainerID: run.ContainerID, Project: c.project, TaskID: taskID, RunID: run.ID,
			KeptBecause: keptBecause(run.State), KeptSince: since,
		})
	}
	return list, nil
}

// forget clears the kept flag of every run that refers to c. A failure is
// logged: the container is inspected again at the next scan.
func (s storeRetainedContainers) forget(ctx context.Context, c keptContainer) {
	for _, r := range c.runs {
		if err := s.h.store.ClearContainerKept(ctx, r.AttemptID, r.ID); err != nil {
			log.Printf("web: system page: clearing kept flag of run %s (container %s is gone): %v", r.ID, r.ContainerID, err)
		}
	}
}

// keptBecause is why the daemon kept a finished run's container: it keeps
// those of failed and cancelled runs, and of any run given --keep-container.
func keptBecause(state domain.RunState) string {
	switch state {
	case domain.RunStateFailed:
		return "failed"
	case domain.RunStateCancelled:
		return "cancelled"
	}
	return "--keep-container"
}

func (s storeRetainedContainers) DeleteRetainedContainer(ctx context.Context, containerID string) (DeleteOutcome, error) {
	return s.delete(ctx, func(c keptContainer) bool { return c.runs[0].ContainerID == containerID })
}

func (s storeRetainedContainers) DeleteProjectContainers(ctx context.Context, project string) (DeleteOutcome, error) {
	return s.delete(ctx, func(c keptContainer) bool { return c.project == project })
}

// delete removes the matching kept containers. One already gone only has its
// kept flag cleared. A delete that has started does not see the cancellation
// of the request that asked for it, since a browser that gives up would
// otherwise leave the rest of the containers behind. It is bounded all the
// same: it ends when the handler is closed or retainedDeleteTimeout passes.
func (s storeRetainedContainers) delete(ctx context.Context, match func(keptContainer) bool) (DeleteOutcome, error) {
	ctx, cancel := s.deleteContext(ctx)
	defer cancel()
	kept, err := s.kept(ctx)
	if err != nil {
		return DeleteOutcome{}, err
	}
	var runs []*domain.Run
	for _, c := range kept {
		if match(c) {
			runs = append(runs, c.runs...)
		}
	}
	if len(runs) == 0 {
		return DeleteOutcome{}, nil
	}
	mgr, ok := s.h.container.(ContainerManager)
	if !ok {
		return DeleteOutcome{}, errors.New("container management is not available")
	}
	removed, failures := s.h.removeContainers(ctx, mgr, runs)
	out := DeleteOutcome{Removed: removed, Failed: len(failures)}
	if len(failures) > 0 {
		return out, errors.New(summarizeFailures(removed, failures))
	}
	return out, nil
}

// deleteContext is a context that carries reqCtx's values but not its
// cancellation, and that ends when the handler is closed or the delete
// timeout passes.
func (s storeRetainedContainers) deleteContext(reqCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), retainedDeleteTimeout)
	if s.h.scanner == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(s.h.scanner.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}
