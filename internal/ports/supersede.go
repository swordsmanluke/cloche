package ports

import (
	"context"
	"log"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// RunSuperseder is the slice of the store SupersedeBudgetParkedRuns needs.
type RunSuperseder interface {
	ListRunsFiltered(ctx context.Context, filter domain.RunListFilter) ([]*domain.Run, error)
	UpdateRun(ctx context.Context, run *domain.Run) error
}

// SupersedeBudgetParkedRuns ends the budget-parked runs of taskID that belong
// to an attempt other than newAttemptID, the way resumeRun ends the run it
// resumes: a later attempt of the task replaces them, so they no longer count
// as resumable. Runs parked for any other reason are left alone.
func SupersedeBudgetParkedRuns(ctx context.Context, store RunSuperseder, taskID, newAttemptID string) {
	if taskID == "" {
		return
	}
	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{State: domain.RunStateParked, TaskID: taskID})
	if err != nil {
		log.Printf("supersede: listing parked runs of task %s: %v", taskID, err)
		return
	}
	for _, r := range runs {
		if !r.IsBudgetParked() || r.AttemptID == newAttemptID {
			continue
		}
		r.Complete(domain.RunStateCancelled)
		if err := store.UpdateRun(ctx, r); err != nil {
			log.Printf("supersede: superseding budget-parked run %s: %v", r.ID, err)
		}
	}
}
