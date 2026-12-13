package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/cucumber/godog"
	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initStopRunCancelMarkingScenarios) }

// stopRunEvents records, in order, the writes and container stops StopRun makes.
type stopRunEvents struct {
	mu  sync.Mutex
	seq []string
}

func (e *stopRunEvents) add(s string) { e.mu.Lock(); e.seq = append(e.seq, s); e.mu.Unlock() }
func (e *stopRunEvents) index(s string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, v := range e.seq {
		if v == s {
			return i
		}
	}
	return -1
}

// failingStore wraps a real store and fails the one write the scenario picks.
type failingStore struct {
	ports.RunStore
	ev   *stopRunEvents
	fail string
}

func (s *failingStore) UpdateRun(ctx context.Context, r *domain.Run) error {
	if r.State == domain.RunStateCancelled {
		s.ev.add("UpdateRun")
		if s.fail == "UpdateRun" {
			return errors.New("injected UpdateRun failure")
		}
	}
	return s.RunStore.UpdateRun(ctx, r)
}
func (s *failingStore) GetAttempt(ctx context.Context, id string) (*domain.Attempt, error) {
	if s.fail == "GetAttempt" {
		return nil, errors.New("injected GetAttempt failure")
	}
	return s.RunStore.GetAttempt(ctx, id)
}
func (s *failingStore) SaveAttempt(ctx context.Context, a *domain.Attempt) error {
	if a.Result == domain.AttemptResultCancelled {
		s.ev.add("SaveAttempt")
		if s.fail == "SaveAttempt" {
			return errors.New("injected SaveAttempt failure")
		}
	}
	return s.RunStore.SaveAttempt(ctx, a)
}

type cancelOrderRuntime struct {
	ports.ContainerRuntime
	ev *stopRunEvents
}

func (r *cancelOrderRuntime) Stop(_ context.Context, id string) error {
	r.ev.add("Stop " + id)
	return nil
}

type stopRunWorld struct {
	store     *sqlite.Store
	ev        *stopRunEvents
	srv       *adaptgrpc.ClocheServer
	logs      bytes.Buffer
	err       error
	attemptID string
}

const stopRunContainer = "container-1"

func (w *stopRunWorld) setup(fail string) error {
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.store, w.ev = store, &stopRunEvents{}
	ctx := context.Background()
	att := domain.NewAttempt("TASK-STOP")
	if err := store.SaveAttempt(ctx, att); err != nil {
		return err
	}
	w.attemptID = att.ID
	run := domain.NewRun("run-stop-1", "develop")
	run.TaskID, run.AttemptID = "TASK-STOP", att.ID
	run.Start()
	if err := store.CreateRun(ctx, run); err != nil {
		return err
	}
	fs := &failingStore{RunStore: store, ev: w.ev, fail: fail}
	w.srv = adaptgrpc.NewClocheServerWithCaptures(fs, store, &cancelOrderRuntime{ev: w.ev}, "")
	w.srv.TrackContainerRun("run-stop-1", stopRunContainer, func() {})
	return nil
}

func (w *stopRunWorld) stop() error {
	log.SetOutput(&w.logs)
	defer log.SetOutput(os.Stderr)
	_, w.err = w.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: "TASK-STOP"})
	return nil
}

func (w *stopRunWorld) returnsError() error {
	if w.err == nil {
		return fmt.Errorf("StopRun returned no error")
	}
	return nil
}

func (w *stopRunWorld) logged(what string) error {
	if !strings.Contains(w.logs.String(), what) {
		return fmt.Errorf("daemon log has no %s failure; log:\n%s", what, w.logs.String())
	}
	return nil
}

func initStopRunCancelMarkingScenarios(ctx *godog.ScenarioContext) {
	w := &stopRunWorld{}
	tw := &taskPageWorld{}

	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if w.store != nil {
			w.store.Close()
		}
		tw.rd.close()
		*w, *tw = stopRunWorld{}, taskPageWorld{}
		return c, nil
	})

	given := func(fail string) func() error { return func() error { return w.setup(fail) } }
	ctx.Step(`^a\ running\ run\ with\ an\ active\ attempt\ and\ a\ healthy\ store$`, given(""))
	ctx.Step(`^a\ running\ run\ with\ an\ active\ attempt\ whose\ store\ fails\ SaveAttempt$`, given("SaveAttempt"))
	ctx.Step(`^a\ running\ run\ with\ an\ active\ attempt\ whose\ store\ fails\ UpdateRun$`, given("UpdateRun"))
	ctx.Step(`^a\ running\ run\ with\ an\ active\ attempt\ whose\ store\ fails\ GetAttempt$`, given("GetAttempt"))

	// Task page actions. No tracker entry, so Release and Close both have notes.
	taskGiven := func(states ...domain.RunState) func() error {
		return func() error {
			return tw.given("demo-1", taskSpec{states: states, noEntry: true})
		}
	}
	ctx.Step(`^a\ task\ with\ an\ active\ top-level\ run\ and\ a\ connected\ task\ provider$`, taskGiven(domain.RunStateRunning))
	ctx.Step(`^a\ task\ with\ no\ active\ run\ and\ a\ connected\ task\ provider$`, taskGiven(domain.RunStateFailed))

	type act struct {
		key  string
		note bool
		text string
	}
}
