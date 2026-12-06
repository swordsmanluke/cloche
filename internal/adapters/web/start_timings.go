package web

import (
	"context"
	"fmt"
	"time"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// StartTimingsSource supplies the container start records of a run.
// TODO(wrapped_cloche-5ed.2): replace fakeStartTimingsSource with a source
// backed by the persisted records written by the Docker start path.
type StartTimingsSource interface {
	StartTimings(ctx context.Context, runID string) ([]domain.StartTimings, error)
}

// WithStartTimingsSource sets the source of the run "container start-up"
// section. Optional; when unset, runs render without the section.
func WithStartTimingsSource(s StartTimingsSource) HandlerOption {
	return func(h *Handler) { h.startTimings = s }
}

type apiStartPhase struct {
	Name     string `json:"name"`
	Duration string `json:"duration"`
}

type apiContainerStart struct {
	Kind   string          `json:"kind"` // "normal" or "locked"
	Total  string          `json:"total"`
	Phases []apiStartPhase `json:"phases"`
}

func formatPhaseDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func toAPIContainerStarts(starts []domain.StartTimings) []apiContainerStart {
	var out []apiContainerStart
	for _, s := range starts {
		if len(s.Phases) == 0 {
			continue
		}
		a := apiContainerStart{Kind: s.Label(), Total: formatPhaseDuration(s.Total())}
		for _, p := range s.Phases {
			a.Phases = append(a.Phases, apiStartPhase{Name: string(p.Phase), Duration: formatPhaseDuration(p.Duration)})
		}
		out = append(out, a)
	}
	return out
}
