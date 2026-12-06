package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initContainerStartTimingsScenarios) }

// stubStartTimingsSource serves fixed start records per run.
// TODO(wrapped_cloche-5ed.2): scenarios 6-9 should use the real recorded path.
type stubStartTimingsSource map[string][]domain.StartTimings

func (s stubStartTimingsSource) StartTimings(_ context.Context, runID string) ([]domain.StartTimings, error) {
	return s[runID], nil
}

type startTimingsCtx struct {
	starts  stubStartTimingsSource
	runID   string
	status  int
	body    string
	section []startView
}

type startView struct {
	Kind   string `json:"kind"`
	Phases []struct {
		Name     string `json:"name"`
		Duration string `json:"duration"`
	} `json:"phases"`
}

func (c *startTimingsCtx) givenRun(starts ...domain.StartTimings) error {
	c.runID = "main-st01-develop"
	c.starts = stubStartTimingsSource{c.runID: starts}
	return nil
}

func (c *startTimingsCtx) viewMetrics() error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	defer store.Close()
	run := domain.NewRun(c.runID, "develop")
	run.Start()
	run.Complete(domain.RunStateSucceeded)
	if err := store.CreateRun(context.Background(), run); err != nil {
		return err
	}
	h, err := web.NewHandler(store, store, web.WithStartTimingsSource(c.starts))
	if err != nil {
		return err
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/runs/"+c.runID, nil))
	c.status, c.body = w.Code, w.Body.String()
	var d struct {
		Starts []startView `json:"container_starts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		return fmt.Errorf("decode metrics: %w", err)
	}
	c.section = d.Starts
	return nil
}

func (c *startTimingsCtx) names(i int) []string {
	var out []string
	for _, p := range c.section[i].Phases {
		out = append(out, p.Name)
	}
	return out
}

func (c *startTimingsCtx) lists(n int) error {
	if len(c.section) != n {
		return fmt.Errorf("want %d starts, got %d", n, len(c.section))
	}
	return nil
}

func (c *startTimingsCtx) label(kind string) error {
	if err := c.lists(1); err != nil {
		return err
	}
	if c.section[0].Kind != kind {
		return fmt.Errorf("kind = %q, want %q", c.section[0].Kind, kind)
	}
	return nil
}

func (c *startTimingsCtx) order(want string) error {
	if err := c.lists(1); err != nil {
		return err
	}
	if got := strings.Join(c.names(0), ", "); got != want {
		return fmt.Errorf("phases = %q, want %q", got, want)
	}
	return nil
}

func (c *startTimingsCtx) durations() error {
	for _, s := range c.section {
		for _, p := range s.Phases {
			if p.Duration == "" {
				return fmt.Errorf("phase %q has no duration", p.Name)
			}
		}
	}
	return nil
}

func (c *startTimingsCtx) noEgress() error {
	for _, n := range c.names(0) {
		if n == "egress" {
			return fmt.Errorf("normal start has an egress phase")
		}
	}
	return nil
}

func (c *startTimingsCtx) egressPosition() error {
	n := c.names(0)
	for i, name := range n {
		if name == "egress" {
			if i == 0 || n[i-1] != "freshness" || i+1 >= len(n) || n[i+1] != "create" {
				return fmt.Errorf("egress misplaced in %v", n)
			}
			return nil
		}
	}
	return fmt.Errorf("no egress phase in %v", n)
}

func (c *startTimingsCtx) noSection() error {
	if len(c.section) != 0 || strings.Contains(c.body, "container_starts") {
		return fmt.Errorf("unexpected start-up section: %s", c.body)
	}
	return nil
}

func (c *startTimingsCtx) succeeds() error {
	if c.status != http.StatusOK {
		return fmt.Errorf("status %d", c.status)
	}
	return nil
}

func initContainerStartTimingsScenarios(ctx *godog.ScenarioContext) {
	c := &startTimingsCtx{}
	ctx.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		*c = startTimingsCtx{}
		return ctx, nil
	})
	ctx.Step(`^a finished run whose container started normally$`, func() error {
		return c.givenRun(web.FakeStartTimings(false))
	})
	ctx.Step(`^the user views the run's metrics$`, c.viewMetrics)
	ctx.Step(`^a \"container start\-up\" section lists one start$`, func() error { return c.lists(1) })
	ctx.Step(`^the start is labelled as a normal start$`, func() error { return c.label("normal") })
	ctx.Step(`^the phases appear in order: snapshot, freshness, create, copy, overrides/auth, start, running check, AgentReady$`, func() error {
		return c.order("snapshot, freshness, create, copy, overrides/auth, start, running check, AgentReady")
	})
	ctx.Step(`^every phase shows a duration$`, c.durations)
	ctx.Step(`^the start\-up section has no \"egress\" phase$`, c.noEgress)
	ctx.Step(`^a finished run whose container started in locked DRA mode$`, func() error {
		return c.givenRun(web.FakeStartTimings(true))
	})
	ctx.Step(`^the start is labelled as a locked start$`, func() error { return c.label("locked") })
	ctx.Step(`^the \"egress\" phase appears after \"freshness\" and before \"create\"$`, c.egressPosition)
	ctx.Step(`^a finished run that started two containers$`, func() error {
		return c.givenRun(web.FakeStartTimings(false), web.FakeStartTimings(true))
	})
	ctx.Step(`^the \"container start\-up\" section lists two separate starts$`, func() error { return c.lists(2) })
	ctx.Step(`^a finished run recorded before start\-up timings existed$`, func() error { return c.givenRun() })
	ctx.Step(`^no \"container start\-up\" section is shown$`, c.noSection)
	ctx.Step(`^the metrics view succeeds without error$`, c.succeeds)
	ctx.Step(`^the run finishes and the user later views its metrics$`, c.viewMetrics)
	ctx.Step(`^the start completes$`, func() error { return nil })
	ctx.Step(`^a run whose container is started through the Docker start path$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the phase durations shown come from the recorded start, not placeholder data$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a run whose container is started with a controlled clock$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^each phase's duration equals the time that phase took on the controlled clock$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the recorded phases are in start\-up order$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a run whose container start fails during the copy phase$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the phases up to and including \"copy\" are shown with durations$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the phases after \"copy\" are not shown$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^a run whose container is started with timing recording enabled$`, func() error {
		return godog.ErrPending // pending: L2
	})
	ctx.Step(`^the copied files, mounts and locked settle window are identical to a start without timing$`, func() error {
		return godog.ErrPending // pending: L2
	})
}
