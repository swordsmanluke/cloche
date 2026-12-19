package host

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func runningHostRun() *domain.Run {
	r := domain.NewRun("h", "main")
	r.Start()
	return r
}

func TestRecordHostRunOutcome(t *testing.T) {
	desc := func() string { return "described" }
	shutdownErr := fmt.Errorf("workflow cancelled: %w", engine.ErrDaemonShutdown)

	t.Run("shutdown is cancelled with the marker", func(t *testing.T) {
		r := runningHostRun()
		recordHostRunOutcome(r, shutdownErr, domain.RunStateCancelled, desc)
		assert.Equal(t, domain.RunStateCancelled, r.State)
		assert.Equal(t, domain.ShutdownCancelMessage, r.ErrorMessage)
	})
	t.Run("user stop stays cancelled without marker", func(t *testing.T) {
		r := runningHostRun()
		r.Complete(domain.RunStateCancelled)
		recordHostRunOutcome(r, shutdownErr, domain.RunStateCancelled, desc)
		assert.Equal(t, domain.RunStateCancelled, r.State)
		assert.Empty(t, r.ErrorMessage)
	})
	t.Run("plain error fails", func(t *testing.T) {
		r := runningHostRun()
		recordHostRunOutcome(r, errors.New("boom"), domain.RunStateFailed, desc)
		assert.Equal(t, domain.RunStateFailed, r.State)
		assert.Equal(t, "boom", r.ErrorMessage)
	})
	t.Run("failed result is described", func(t *testing.T) {
		r := runningHostRun()
		recordHostRunOutcome(r, nil, domain.RunStateFailed, desc)
		assert.Equal(t, "described", r.ErrorMessage)
	})
	t.Run("success completes", func(t *testing.T) {
		r := runningHostRun()
		recordHostRunOutcome(r, nil, domain.RunStateSucceeded, desc)
		assert.Equal(t, domain.RunStateSucceeded, r.State)
	})
	t.Run("parked run whose workflow ended failed becomes failed", func(t *testing.T) {
		r := runningHostRun()
		r.State = domain.RunStateParked
		recordHostRunOutcome(r, nil, domain.RunStateFailed, desc)
		assert.Equal(t, domain.RunStateFailed, r.State)
		assert.Equal(t, "described", r.ErrorMessage)
		assert.False(t, r.CompletedAt.IsZero())
	})
	t.Run("parked run whose engine was cancelled by the park stays parked", func(t *testing.T) {
		r := runningHostRun()
		r.State = domain.RunStateParked
		recordHostRunOutcome(r, nil, domain.RunStateCancelled, desc)
		assert.Equal(t, domain.RunStateParked, r.State)
	})
	t.Run("budget-parked run whose workflow ended failed stays parked", func(t *testing.T) {
		r := runningHostRun()
		r.State = domain.RunStateParked
		r.ParkedTitle = ports.BudgetParkTitle
		called := false
		recordHostRunOutcome(r, nil, domain.RunStateFailed, func() string { called = true; return "x" })
		assert.Equal(t, domain.RunStateParked, r.State)
		assert.Equal(t, ports.BudgetParkTitle, r.ParkedTitle)
		assert.True(t, r.CompletedAt.IsZero())
		assert.Empty(t, r.ErrorMessage)
		assert.False(t, called)
	})
}
