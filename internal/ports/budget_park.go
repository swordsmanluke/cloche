package ports

import (
	"context"
	"log"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// BudgetParkTitle marks a run parked by the daily budget cap.
const BudgetParkTitle = "budget"

// IsBudgetParked reports whether the run was parked by the budget cap.
func IsBudgetParked(run *domain.Run) bool {
	return run.State == domain.RunStateParked && run.ParkedTitle == BudgetParkTitle
}

// BudgetParkedRunStore is the slice of the run store SupersedeBudgetParkedRuns needs.
type BudgetParkedRunStore interface {
	ListRunsFiltered(ctx context.Context, filter domain.RunListFilter) ([]*domain.Run, error)
	UpdateRun(ctx context.Context, run *domain.Run) error
}

// SupersedeBudgetParkedRuns ends the budget-parked runs of taskID that belong
// to an attempt other than newAttemptID, the way resumeRun ends the run it
// resumes: a later attempt of the task replaces them, so they no longer count
// as resumable. Runs parked for any other reason are left alone. Failures are
// logged, never returned: they must not fail attempt creation.
func SupersedeBudgetParkedRuns(ctx context.Context, store BudgetParkedRunStore, taskID, newAttemptID string) {
	runs, err := store.ListRunsFiltered(ctx, domain.RunListFilter{State: domain.RunStateParked, TaskID: taskID})
	if err != nil {
		log.Printf("listing parked runs of task %s: %v", taskID, err)
		return
	}
	for _, r := range runs {
		if !IsBudgetParked(r) || r.AttemptID == newAttemptID {
			continue
		}
		r.Complete(domain.RunStateCancelled)
		if err := store.UpdateRun(ctx, r); err != nil {
			log.Printf("superseding budget-parked run %s: %v", r.ID, err)
		}
	}
}
