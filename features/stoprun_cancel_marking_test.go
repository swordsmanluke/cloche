package features_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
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

var actionBtnRe = regexp.MustCompile(`(?s)<button[^>]*data-action="([^"]+)"([^>]*)>(.*?)</button>`)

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
	ctx.Step(`^the\ user\ stops\ the\ run$`, w.stop)
	ctx.Step(`^StopRun\ returns\ an\ error$`, w.returnsError)
	ctx.Step(`^the\ daemon\ log\ records\ the\ SaveAttempt\ failure$`, func() error { return w.logged("injected SaveAttempt failure") })
	ctx.Step(`^the\ daemon\ log\ records\ the\ UpdateRun\ failure$`, func() error { return w.logged("injected UpdateRun failure") })

	ctx.Step(`^the\ run\ and\ the\ attempt\ are\ marked\ cancelled$`, func() error {
		if w.err != nil {
			return fmt.Errorf("StopRun failed: %w", w.err)
		}
		c := context.Background()
		r, err := w.store.GetRun(c, "run-stop-1")
		if err != nil {
			return err
		}
		a, err := w.store.GetAttempt(c, w.attemptID)
		if err != nil {
			return err
		}
		if r.State != domain.RunStateCancelled || a.Result != domain.AttemptResultCancelled {
			return fmt.Errorf("run state %q, attempt result %q; want both cancelled", r.State, a.Result)
		}
		return nil
	})
	ctx.Step(`^the\ container\ is\ stopped\ after\ those\ writes$`, func() error {
		stop := w.ev.index("Stop " + stopRunContainer)
		if stop < 0 {
			return fmt.Errorf("container was not stopped; events %v", w.ev.seq)
		}
		if u, s := w.ev.index("UpdateRun"), w.ev.index("SaveAttempt"); u < 0 || s < 0 || u > stop || s > stop {
			return fmt.Errorf("container stopped before the cancelled writes; events %v", w.ev.seq)
		}
		return nil
	})
	ctx.Step(`^the\ container\ for\ the\ run\ is\ not\ stopped$`, func() error {
		if i := w.ev.index("Stop " + stopRunContainer); i >= 0 {
			return fmt.Errorf("container was stopped; events %v", w.ev.seq)
		}
		return nil
	})

	// Task page actions. No tracker entry, so Release and Close both have notes.
	taskGiven := func(states ...domain.RunState) func() error {
		return func() error {
			return tw.given("demo-1", taskSpec{states: states, noEntry: true})
		}
	}
	ctx.Step(`^a\ task\ with\ an\ active\ top-level\ run\ and\ a\ connected\ task\ provider$`, taskGiven(domain.RunStateRunning))
	ctx.Step(`^a\ task\ with\ no\ active\ run\ and\ a\ connected\ task\ provider$`, taskGiven(domain.RunStateFailed))
	ctx.Step(`^the\ task\ page\ actions\ are\ built\ for\ the\ task$`, func() error {
		if err := tw.seed(); err != nil {
			return err
		}
		return tw.expectOK(tw.load(tw.task))
	})

	type act struct {
		key  string
		note bool
		text string
	}
	actions := func() ([]act, error) {
		blocks := tw.all(`(?s)<div class="task-actions">(.*?)</div>`)
		if len(blocks) != 1 {
			return nil, fmt.Errorf("task page has %d actions blocks", len(blocks))
		}
		var out []act
		for _, m := range actionBtnRe.FindAllStringSubmatch(blocks[0], -1) {
			out = append(out, act{m[1], strings.Contains(m[2], "data-note="), strings.TrimSpace(m[3])})
		}
		return out, nil
	}
	ctx.Step(`^the\ actions\ are\ Stop\,\ Run\ once\,\ Release\ and\ Close\ in\ that\ order$`, func() error {
		as, err := actions()
		if err != nil {
			return err
		}
		var keys []string
		for _, a := range as {
			keys = append(keys, a.key)
		}
		if strings.Join(keys, ",") != "stop,run-once,release,close" {
			return fmt.Errorf("actions are %v", keys)
		}
		return nil
	})
	ctx.Step(`^the\ Release\ action\ and\ the\ Close\ action\ carry\ the\ explanatory\ notes$`, func() error {
		as, err := actions()
		if err != nil {
			return err
		}
		for _, a := range as {
			want := a.key == "release" || a.key == "close"
			if a.note != want {
				return fmt.Errorf("action %q has note=%v, want %v", a.key, a.note, want)
			}
		}
		return nil
	})
	ctx.Step(`^the\ Stop\ action\ carries\ neither\ note$`, func() error {
		as, err := actions()
		if err != nil {
			return err
		}
		for _, a := range as {
			if a.key == "stop" {
				if a.note {
					return fmt.Errorf("Stop action carries a note")
				}
				return nil
			}
		}
		return fmt.Errorf("no Stop action on the page")
	})
	ctx.Step(`^the\ actions\ contain\ no\ Stop\ action$`, func() error {
		as, err := actions()
		if err != nil {
			return err
		}
		if len(as) == 0 {
			return fmt.Errorf("no actions rendered")
		}
		for _, a := range as {
			if a.key == "stop" {
				return fmt.Errorf("unexpected Stop action")
			}
		}
		return nil
	})
}
