package grpc

import (
	"context"
	"fmt"
	"sync"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// DeepenGate decides when a workspace is deepened (git_history = "full"
// deepens a shallow workspace in place). It calls its Deepener at most once
// per workspace, before the first step of a full-history workflow; shallow
// workflows never reach the Deepener, so their start path is unchanged.
//
// A workspace is named by the caller (the executor uses "<attempt>:<container
// id>"), so a new attempt starts with a fresh, shallow workspace.
type DeepenGate struct {
	deepener ports.Deepener
	mu       sync.Mutex
	deepened map[string]bool
}

// NewDeepenGate returns a gate that deepens through d.
func NewDeepenGate(d ports.Deepener) *DeepenGate {
	return &DeepenGate{deepener: d, deepened: make(map[string]bool)}
}

// BeforeFirstStep deepens workspace when gitHistory is "full" and the
// workspace has not been deepened yet. It reports whether it deepened. A
// failed deepen is not remembered, and its error says deepening failed.
func (g *DeepenGate) BeforeFirstStep(ctx context.Context, workspace, containerID, gitHistory string, seed *ports.PushSeed) (bool, error) {
	if g == nil || gitHistory != domain.GitHistoryFull {
		return false, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.deepened[workspace] {
		return false, nil
	}
	if err := g.deepener.Deepen(ctx, containerID, seed); err != nil {
		return false, fmt.Errorf("deepening workspace history failed: %w", err)
	}
	g.deepened[workspace] = true
	return true, nil
}
