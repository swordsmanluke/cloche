package features_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cucumber/godog"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initStopRunAttemptFailureRollbackScenarios) }

// attemptFailStore wraps a real store and fails the cancelled-attempt write
// for the attempts in failFor, until heal is called.
type attemptFailStore struct {
	ports.RunStore
	mu      sync.Mutex
	failFor map[string]bool
}

func (s *attemptFailStore) SaveAttempt(ctx context.Context, a *domain.Attempt) error {
	s.mu.Lock()
	fail := s.failFor[a.ID] && a.Result == domain.AttemptResultCancelled
	s.mu.Unlock()
	if fail {
		return errors.New("injected attempt write failure for " + a.ID)
	}
	return s.RunStore.SaveAttempt(ctx, a)
}

func (s *attemptFailStore) heal() { s.mu.Lock(); s.failFor = nil; s.mu.Unlock() }

type rollbackRuntime struct {
	ports.ContainerRuntime
	mu      sync.Mutex
	stopped []string
}

func (r *rollbackRuntime) Stop(_ context.Context, id string) error {
	r.mu.Lock()
	r.stopped = append(r.stopped, id)
	r.mu.Unlock()
	return nil
}

func (r *rollbackRuntime) wasStopped(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.stopped {
		if s == id {
			return true
		}
	}
	return false
}

type rollbackWorld struct {
	store     *sqlite.Store
	fs        *attemptFailStore
	rt        *rollbackRuntime
	srv       *adaptgrpc.ClocheServer
	err       error
	runs      []string // run IDs in creation order
	attempts  map[string]string
	hostCalls int
	doc       string
}

const rbTask = "TASK-RB"

// setup creates n running runs for the task; the attempt write fails for the
// runs at the indexes in failIdx. host makes the run a host run with a cancel
// function instead of a container run.
func (w *rollbackWorld) setup(n int, failIdx []int, host bool) error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store = store
	w.rt = &rollbackRuntime{}
	w.attempts = map[string]string{}
	w.fs = &attemptFailStore{RunStore: store, failFor: map[string]bool{}}
	w.srv = adaptgrpc.NewClocheServerWithCaptures(w.fs, store, w.rt, "")
	ctx := context.Background()
	for i := 0; i < n; i++ {
		att := domain.NewAttempt(rbTask)
		if err := store.SaveAttempt(ctx, att); err != nil {
			return err
		}
		id := fmt.Sprintf("run-rb-%d", i+1)
		run := domain.NewRun(id, "develop")
		run.TaskID, run.AttemptID = rbTask, att.ID
		run.Start()
		if err := store.CreateRun(ctx, run); err != nil {
			return err
		}
		w.runs = append(w.runs, id)
		w.attempts[id] = att.ID
		if host {
			w.srv.TrackContainerRun(id, "", func() { w.hostCalls++ })
		} else {
			w.srv.TrackContainerRun(id, "container-"+id, nil)
		}
	}
	for _, i := range failIdx {
		w.fs.failFor[w.attempts[w.runs[i]]] = true
	}
	return nil
}

func (w *rollbackWorld) stop() error {
	_, w.err = w.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: rbTask})
	return nil
}

func (w *rollbackWorld) heal() error { w.fs.heal(); return w.stop() }

func (w *rollbackWorld) state(id string) (domain.RunState, error) {
	r, err := w.store.GetRun(context.Background(), id)
	if err != nil {
		return "", err
	}
	return r.State, nil
}

func (w *rollbackWorld) active(ids ...string) error {
	for _, id := range ids {
		r, err := w.store.GetRun(context.Background(), id)
		if err != nil {
			return err
		}
		switch r.State {
		case domain.RunStateSucceeded, domain.RunStateFailed, domain.RunStateCancelled:
			return fmt.Errorf("run %s is %s, want an active state", id, r.State)
		}
		if !r.CompletedAt.IsZero() {
			return fmt.Errorf("run %s still active but has a completion time %v", id, r.CompletedAt)
		}
	}
	return nil
}

func (w *rollbackWorld) cancelled(id string) error {
	st, err := w.state(id)
	if err != nil {
		return err
	}
	a, err := w.store.GetAttempt(context.Background(), w.attempts[id])
	if err != nil {
		return err
	}
	if st != domain.RunStateCancelled || a.Result != domain.AttemptResultCancelled {
		return fmt.Errorf("run %s state %q, attempt result %q; want both cancelled", id, st, a.Result)
	}
	return nil
}

func (w *rollbackWorld) errNames(ids ...string) error {
	if w.err == nil {
		return fmt.Errorf("stop reported no error")
	}
	for _, id := range ids {
		if !strings.Contains(w.err.Error(), id) {
			return fmt.Errorf("stop error does not name %s: %v", id, w.err)
		}
	}
	return nil
}

func (w *rollbackWorld) readDoc() error {
	data, err := os.ReadFile(filepath.Join(gtmRepoRoot(), "docs", "USAGE.md"))
	if err != nil {
		return err
	}
	_, body, ok := strings.Cut(string(data), "\n### `cloche stop`\n")
	if !ok {
		return fmt.Errorf("USAGE.md has no cloche stop section")
	}
	body, _, _ = strings.Cut(body, "\n### ")
	w.doc = strings.Join(strings.Fields(body), " ")
	return nil
}

func (w *rollbackWorld) docSays(phrases ...string) error {
	for _, p := range phrases {
		if !strings.Contains(w.doc, p) {
			return fmt.Errorf("stop section does not say %q:\n%s", p, w.doc)
		}
	}
	return nil
}

func initStopRunAttemptFailureRollbackScenarios(ctx *godog.ScenarioContext) {
	w := &rollbackWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.store != nil {
			w.store.Close()
		}
		*w = rollbackWorld{}
		return c, nil
	})

	ctx.Step(`^a\ task\ run\ with\ a\ live\ container\ whose\ store\ fails\ the\ attempt\ write$`, func() error { return w.setup(1, []int{0}, false) })
	ctx.Step(`^the\ user\ stops\ the\ task$`, w.stop)
	ctx.Step(`^the\ stop\ reports\ an\ error$`, func() error {
		if w.err == nil {
			return fmt.Errorf("stop reported no error")
		}
		return nil
	})
	ctx.Step(`^the\ run\ is\ still\ in\ an\ active\ state$`, func() error { return w.active(w.runs[0]) })
	ctx.Step(`^the\ container\ of\ the\ run\ has\ not\ been\ stopped$`, func() error {
		if w.rt.wasStopped("container-" + w.runs[0]) {
			return fmt.Errorf("container was stopped: %v", w.rt.stopped)
		}
		return nil
	})
	ctx.Step(`^the\ user\ stopped\ the\ task\ once\ and\ it\ failed$`, func() error {
		if err := w.stop(); err != nil {
			return err
		}
		if w.err == nil {
			return fmt.Errorf("first stop unexpectedly succeeded")
		}
		return nil
	})
	ctx.Step(`^the\ store\ is\ healthy\ again\ and\ the\ user\ stops\ the\ task\ a\ second\ time$`, w.heal)
	ctx.Step(`^the\ stop\ succeeds\ rather\ than\ reporting\ no\ active\ runs$`, func() error {
		if w.err != nil {
			return fmt.Errorf("second stop failed: %w", w.err)
		}
		return nil
	})
	ctx.Step(`^the\ container\ of\ the\ run\ is\ stopped$`, func() error {
		if !w.rt.wasStopped("container-" + w.runs[0]) {
			return fmt.Errorf("container was not stopped")
		}
		return nil
	})
	ctx.Step(`^the\ run\ and\ its\ attempt\ are\ marked\ cancelled$`, func() error { return w.cancelled(w.runs[0]) })
	ctx.Step(`^a\ task\ host\ run\ with\ a\ cancel\ function\ whose\ store\ fails\ the\ attempt\ write$`, func() error { return w.setup(1, []int{0}, true) })
	ctx.Step(`^the\ host\ run\ cancel\ function\ has\ been\ called$`, func() error {
		if w.err != nil {
			return fmt.Errorf("second stop failed: %w", w.err)
		}
		if w.hostCalls != 1 {
			return fmt.Errorf("host cancel called %d times, want 1", w.hostCalls)
		}
		return nil
	})
	ctx.Step(`^a\ task\ with\ three\ active\ runs\ where\ the\ store\ fails\ the\ attempt\ write\ for\ the\ second\ run\ only$`, func() error { return w.setup(3, []int{1}, false) })
	ctx.Step(`^the\ first\ and\ third\ runs\ are\ cancelled\ and\ their\ containers\ stopped$`, func() error {
		for _, i := range []int{0, 2} {
			if err := w.cancelled(w.runs[i]); err != nil {
				return err
			}
			if !w.rt.wasStopped("container-" + w.runs[i]) {
				return fmt.Errorf("container of %s not stopped", w.runs[i])
			}
		}
		return nil
	})
	ctx.Step(`^the\ second\ run\ is\ still\ in\ an\ active\ state$`, func() error { return w.active(w.runs[1]) })
	ctx.Step(`^the\ stop\ reports\ an\ error\ naming\ the\ second\ run$`, func() error {
		if err := w.errNames(w.runs[1]); err != nil {
			return err
		}
		for _, i := range []int{0, 2} {
			if strings.Contains(w.err.Error(), w.runs[i]) {
				return fmt.Errorf("error names healthy run %s: %v", w.runs[i], w.err)
			}
		}
		return nil
	})
	ctx.Step(`^a\ task\ with\ three\ active\ runs\ where\ the\ store\ fails\ the\ attempt\ write\ for\ every\ run$`, func() error { return w.setup(3, []int{0, 1, 2}, false) })
	ctx.Step(`^the\ stop\ error\ names\ all\ three\ runs$`, func() error { return w.errNames(w.runs...) })
	ctx.Step(`^all\ three\ runs\ are\ still\ in\ an\ active\ state$`, func() error { return w.active(w.runs...) })
	ctx.Step(`^the\ user\ reads\ the\ stop\ section\ of\ the\ usage\ guide$`, w.readDoc)
	ctx.Step(`^it\ says\ a\ failed\ stop\ leaves\ the\ run\ active\ so\ the\ stop\ can\ be\ retried$`, func() error {
		return w.docSays("restored to its previous active state so the stop can be retried")
	})
	ctx.Step(`^it\ says\ the\ remaining\ runs\ of\ the\ task\ are\ still\ stopped\ and\ errors\ are\ reported\ at\ the\ end$`, func() error {
		return w.docSays("remaining runs of the task are still stopped", "reported together at the end")
	})
}
