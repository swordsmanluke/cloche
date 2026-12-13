package grpc

import (
	"context"
	"log"
	"sort"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/host"
)

// slotWaits is how long each run of one project that got a slot since the last
// history sample had waited, and the project's slot limit then.
type slotWaits struct {
	limit int
	waits []time.Duration
}

func (s *ClocheServer) recordSlotWait(projectDir string, limit int, wait time.Duration) {
	s.slotWaitsMu.Lock()
	defer s.slotWaitsMu.Unlock()
	if s.slotWaits == nil {
		s.slotWaits = make(map[string]slotWaits)
	}
	w := s.slotWaits[projectDir]
	w.limit, w.waits = limit, append(w.waits, wait)
	s.slotWaits[projectDir] = w
}

// EngineSample reports each project's use of its orchestration loop's slots for
// a history sample, and hands over the slot waits seen since the last call.
// Concurrency is limited per loop (there is no daemon-wide limit), so a project
// with no running loop and no run holding a slot has no capacity to report.
func (s *ClocheServer) EngineSample(ctx context.Context) []domain.ProjectSample {
	s.mu.Lock()
	loops := make(map[string]*host.Loop, len(s.loops))
	for dir, loop := range s.loops {
		loops[dir] = loop
	}
	s.mu.Unlock()
	s.slotWaitsMu.Lock()
	waits := s.slotWaits
	s.slotWaits = nil
	s.slotWaitsMu.Unlock()

	var out []domain.ProjectSample
	kept := map[string]slotWaits{} // waits of loops whose count failed, kept for the next sample
	for dir, loop := range loops {
		busy, queued, polls, err := loop.SlotCounts(ctx)
		if err != nil {
			log.Printf("history: counting slots of %s: %v", dir, err)
			if w, ok := waits[dir]; ok {
				kept[dir] = w
				delete(waits, dir)
			}
			continue
		}
		w := waits[dir]
		delete(waits, dir)
		if !loop.Running() && busy == 0 && polls == 0 && len(w.waits) == 0 {
			continue
		}
		out = append(out, domain.ProjectSample{ProjectDir: dir, SlotsBusy: busy,
			SlotLimit: loop.MaxConcurrent(), Queued: queued, PollWaiting: polls, Waits: w.waits})
	}
	// Loops stopped since their last launch.
	for dir, w := range waits {
		out = append(out, domain.ProjectSample{ProjectDir: dir, SlotLimit: w.limit, Waits: w.waits})
	}
	s.keepSlotWaits(kept)
	sort.Slice(out, func(i, j int) bool { return out[i].ProjectDir < out[j].ProjectDir })
	return out
}

// keepSlotWaits puts waits back to be handed over by the next EngineSample,
// ahead of any recorded since.
func (s *ClocheServer) keepSlotWaits(kept map[string]slotWaits) {
	if len(kept) == 0 {
		return
	}
	s.slotWaitsMu.Lock()
	defer s.slotWaitsMu.Unlock()
	if s.slotWaits == nil {
		s.slotWaits = make(map[string]slotWaits)
	}
	for dir, k := range kept {
		if n, ok := s.slotWaits[dir]; ok {
			k.limit = n.limit
			k.waits = append(k.waits, n.waits...)
		}
		s.slotWaits[dir] = k
	}
}
