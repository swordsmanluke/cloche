package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

const (
	// retainedSizeWorkers bounds the concurrent size lookups, each of which
	// makes Docker walk a container's writable layer.
	retainedSizeWorkers = 8
	// retainedSizeTimeout bounds them all, so a hung Docker cannot hang the page.
	retainedSizeTimeout = 20 * time.Second
)

// storeRetainedContainers is the daemon's retained containers: those its run
// store has flagged as kept, sized by the container runtime.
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

// RetainedContainers lists the kept containers that still exist. One whose
// size cannot be read is listed with SizeUnknown.
func (s storeRetainedContainers) RetainedContainers(ctx context.Context) ([]RetainedContainer, error) {
	kept, err := s.kept(ctx)
	if err != nil {
		return nil, err
	}

	sizes := make([]int64, len(kept))
	errs := make([]error, len(kept))
	sizer, _ := s.h.container.(ports.ContainerSizer)
	sizeCtx, cancel := context.WithTimeout(ctx, retainedSizeTimeout)
	defer cancel()
	var wg sync.WaitGroup
	slots := make(chan struct{}, retainedSizeWorkers)
	for i, c := range kept {
		if sizer == nil {
			errs[i] = errors.New("the container runtime cannot report sizes")
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			sizes[i], errs[i] = sizer.ContainerSize(sizeCtx, c.runs[0].ContainerID)
		}()
	}
	wg.Wait()

	var list []RetainedContainer
	for i, c := range kept {
		run := c.runs[0]
		if errors.Is(errs[i], ports.ErrContainerNotFound) {
			continue // removed outside Cloche
		}
		if errs[i] != nil && sizer != nil {
			log.Printf("web: system page: size of container %s: %v", run.ContainerID, errs[i])
		}
		taskID := run.TaskID
		if taskID == "" {
			taskID = run.ID
		}
		since := run.CompletedAt
		if since.IsZero() {
			since = run.StartedAt
		}
		item := RetainedContainer{
			ContainerID: run.ContainerID, Project: c.project, TaskID: taskID, RunID: run.ID,
			KeptBecause: keptBecause(run.State), KeptSince: since,
		}
		if errs[i] != nil {
			item.SizeUnknown = true
		} else {
			item.SizeBytes = sizes[i]
		}
		list = append(list, item)
	}
	return list, nil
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

func (s storeRetainedContainers) DeleteRetainedContainer(ctx context.Context, containerID string) error {
	return s.delete(ctx, func(c keptContainer) bool { return c.runs[0].ContainerID == containerID })
}

func (s storeRetainedContainers) DeleteProjectContainers(ctx context.Context, project string) error {
	return s.delete(ctx, func(c keptContainer) bool { return c.project == project })
}

// delete removes the matching kept containers. One already gone only has its
// kept flag cleared.
func (s storeRetainedContainers) delete(ctx context.Context, match func(keptContainer) bool) error {
	kept, err := s.kept(ctx)
	if err != nil {
		return err
	}
	var runs []*domain.Run
	for _, c := range kept {
		if match(c) {
			runs = append(runs, c.runs...)
		}
	}
	if len(runs) == 0 {
		return nil
	}
	mgr, ok := s.h.container.(ContainerManager)
	if !ok {
		return errors.New("container management is not available")
	}
	if _, errs := s.h.removeContainers(ctx, mgr, runs); len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
