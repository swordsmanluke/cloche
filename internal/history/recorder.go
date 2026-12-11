// Package history records the engine and host samples behind the Trends page's
// Engine capacity and Host charts.
package history

import (
	"context"
	"log"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

const (
	// Interval is how often the daemon samples.
	Interval = time.Minute
	// Retention is how long a sample is kept.
	Retention = 180 * 24 * time.Hour
)

// Recorder takes samples and stores them.
type Recorder struct {
	Store ports.HistoryRecorder
	// Engine reports each project's use of the engine, handing over the slot
	// waits seen since its previous call.
	Engine func(context.Context) []domain.ProjectSample
	// Host reads the machine's health.
	Host func() domain.HostSample
}

// Start records that collection has begun.
func (r Recorder) Start(ctx context.Context, now time.Time) error {
	return r.Store.StartCollecting(ctx, now)
}

// Sample stores one reading taken at now and drops expired ones.
func (r Recorder) Sample(ctx context.Context, now time.Time) error {
	s := domain.HistorySample{At: now, Projects: r.Engine(ctx), Host: r.Host()}
	if err := r.Store.SaveSample(ctx, s); err != nil {
		return err
	}
	return r.Store.DeleteSamplesBefore(ctx, now.Add(-Retention))
}

// Run samples now and then every Interval until ctx is cancelled. Failures are
// logged; the next tick tries again.
func (r Recorder) Run(ctx context.Context) {
	if err := r.Start(ctx, time.Now()); err != nil {
		log.Printf("history: recording the start of collection: %v", err)
	}
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := r.Sample(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("history: sampling: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
