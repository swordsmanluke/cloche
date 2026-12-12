package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/signal"
)

// Step definitions for features/repeat_failure_step_name.feature.
//
// Runs and captures go into a real sqlite store (whose run listing never
// carries step executions); the real ClocheServer computes the signal and
// hands it to a recording submitter.

func init() { registerScenarios(initRepeatFailureStepNameScenarios) }

type rfSubmitter struct{ got []signal.Signal }

func (f *rfSubmitter) Submit(_ context.Context, _ string, s signal.Signal) (signal.Result, error) {
	f.got = append(f.got, s)
	return signal.Result{}, nil
}

// rfAttempt describes one failed attempt: a host run plus an optional child
// run, with the failing step recorded where the fields say.
type rfAttempt struct {
	hostStep   string // failing step captured on the host run ("" = no captures)
	childStep  string // failing step captured on the child run
	hasChild   bool
	noCaptures bool
}

type rfWorld struct {
	task     string
	attempts []rfAttempt
	// signals holds one result per computed world (one world unless the
	// scenario computes per attempt).
	signals [][]signal.Signal
}

func initRepeatFailureStepNameScenarios(ctx *godog.ScenarioContext) {
	w := &rfWorld{task: "T-1"}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = rfWorld{task: "T-1"}
		return c, nil
	})

	twice := func(step string) { w.attempts = []rfAttempt{{hostStep: step}, {hostStep: step}} }

	ctx.Step(`^a project whose task failed its latest attempt twice at step "([^"]*)"$`, func(step string) error {
		twice(step)
		return nil
	})
	ctx.Step(`^the stored runs have no step executions but their captures record "([^"]*)" as failed$`, func(step string) error {
		if len(w.attempts) == 0 || w.attempts[0].hostStep != step {
			return fmt.Errorf("attempts not set up for step %q", step)
		}
		return nil // captures are what the store holds; the run listing never has steps
	})
	ctx.Step(`^the repeat-failure signal is computed for the task$`, func() error {
		sigs, err := rfCompute(w.task, w.attempts, 2)
		w.signals = [][]signal.Signal{sigs}
		return err
	})
	ctx.Step(`^the signal's key is "([^"]*)"$`, func(want string) error {
		sig, err := w.only()
		if err != nil {
			return err
		}
		want = strings.ReplaceAll(want, "<task>", w.task)
		if sig.Key != want {
			return fmt.Errorf("signal key = %q, want %q", sig.Key, want)
		}
		return nil
	})
	ctx.Step(`^the signal's title names the step "([^"]*)"$`, func(step string) error {
		sig, err := w.only()
		if err != nil {
			return err
		}
		if !strings.HasSuffix(sig.Title, "at step "+step) {
			return fmt.Errorf("title %q does not end with %q", sig.Title, "at step "+step)
		}
		return nil
	})
	ctx.Step(`^the step "([^"]*)" appears nowhere in the signal$`, func(step string) error {
		sig, err := w.only()
		if err != nil {
			return err
		}
		for _, f := range []string{sig.Key, sig.Title, sig.Evidence} {
			if strings.Contains(f, step) {
				return fmt.Errorf("%q appears in %q", step, f)
			}
		}
		return nil
	})

	ctx.Step(`^a task whose latest failed attempt has a host run and a child run$`, func() error {
		w.attempts = []rfAttempt{{hasChild: true}, {hasChild: true}}
		return nil
	})
	ctx.Step(`^only the child run's captures record the failing step "([^"]*)"$`, func(step string) error {
		for i := range w.attempts {
			w.attempts[i].childStep = step
		}
		return nil
	})

	ctx.Step(`^a task that failed at step "([^"]*)" in one attempt and at step "([^"]*)" in the next$`, func(a, b string) error {
		w.attempts = []rfAttempt{{hostStep: a}, {hostStep: b}}
		return nil
	})
	ctx.Step(`^the repeat-failure signal is computed for each attempt$`, func() error {
		w.signals = nil
		for _, a := range w.attempts {
			// Each attempt is evaluated at the moment it fails: it is the
			// first failure of the task, so the threshold is 1.
			sigs, err := rfCompute(w.task, []rfAttempt{a}, 1)
			if err != nil {
				return err
			}
			w.signals = append(w.signals, sigs)
		}
		return nil
	})
	ctx.Step(`^the two signals have different keys$`, func() error {
		if len(w.signals) != 2 {
			return fmt.Errorf("want 2 computations, got %d", len(w.signals))
		}
		var keys []string
		for _, s := range w.signals {
			if len(s) != 1 {
				return fmt.Errorf("want one signal per attempt, got %d", len(s))
			}
			keys = append(keys, s[0].Key)
		}
		if keys[0] == keys[1] {
			return fmt.Errorf("both signals have key %q", keys[0])
		}
		return nil
	})

	ctx.Step(`^a task whose latest failed attempt has runs without any captures$`, func() error {
		w.attempts = []rfAttempt{{hasChild: true, noCaptures: true}, {hasChild: true, noCaptures: true}}
		return nil
	})
	ctx.Step(`^a signal is still raised for the task$`, func() error {
		_, err := w.only()
		return err
	})
	ctx.Step(`^its step is reported as "([^"]*)"$`, func(step string) error {
		sig, err := w.only()
		if err != nil {
			return err
		}
		if sig.Key != w.task+":"+step {
			return fmt.Errorf("signal key = %q, want step %q", sig.Key, step)
		}
		return nil
	})

	ctx.Step(`^a task whose runs already carry step executions with a failing step "([^"]*)"$`, func(step string) error {
		// Persisted step executions are what the store returns as captures too;
		// the point is that the signal reads a real step with nothing to infer.
		twice(step)
		return nil
	})
}

func (w *rfWorld) only() (signal.Signal, error) {
	if len(w.signals) != 1 || len(w.signals[0]) != 1 {
		return signal.Signal{}, fmt.Errorf("want exactly one signal, got %v", w.signals)
	}
	return w.signals[0][0], nil
}

// rfCompute stores the attempts (oldest first) as failed runs of task and has
// the real server compute the repeat-failure signal at threshold.
func rfCompute(task string, attempts []rfAttempt, threshold int) ([]signal.Signal, error) {
	dir, err := os.MkdirTemp("", "rf-project-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
		return nil, err
	}
	cfg := fmt.Sprintf("[attention]\nrepeat_failure_threshold = %d\n", threshold)
	if err := os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte(cfg), 0o644); err != nil {
		return nil, err
	}

	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return nil, err
	}
	defer store.Close()
	ctx := context.Background()

	base := time.Now().Add(-time.Hour)
	for i, a := range attempts {
		hostID := fmt.Sprintf("host-%d", i)
		host := domain.NewRun(hostID, "main")
		host.ProjectDir, host.IsHost, host.TaskID, host.AttemptID = dir, true, task, fmt.Sprintf("att-%d", i)
		if err := store.CreateRun(ctx, host); err != nil {
			return nil, err
		}
		host.StartedAt = base.Add(time.Duration(i) * time.Minute)
		host.Fail("boom")
		if err := store.UpdateRun(ctx, host); err != nil {
			return nil, err
		}
		if a.hostStep != "" && !a.noCaptures {
			if err := rfCaptureFail(ctx, store, hostID, a.hostStep); err != nil {
				return nil, err
			}
		}
		if a.hasChild {
			childID := fmt.Sprintf("child-%d", i)
			child := domain.NewRun(childID, "develop")
			child.ProjectDir, child.TaskID, child.AttemptID, child.ParentRunID = dir, task, host.AttemptID, hostID
			if err := store.CreateRun(ctx, child); err != nil {
				return nil, err
			}
			child.Fail("boom")
			if err := store.UpdateRun(ctx, child); err != nil {
				return nil, err
			}
			if a.childStep != "" && !a.noCaptures {
				if err := rfCaptureFail(ctx, store, childID, a.childStep); err != nil {
					return nil, err
				}
			}
		}
	}

	srv := adaptgrpc.NewClocheServerWithCaptures(store, store, nil, "")
	sub := &rfSubmitter{}
	srv.SetSignalSubmitter(sub)
	srv.SignalRepeatFailure(dir, task)
	return sub.got, nil
}

func rfCaptureFail(ctx context.Context, store *sqlite.Store, runID, step string) error {
	now := time.Now()
	if err := store.SaveCapture(ctx, runID, &domain.StepExecution{StepName: step, StartedAt: now}); err != nil {
		return err
	}
	return store.SaveCapture(ctx, runID, &domain.StepExecution{StepName: step, Result: "fail", StartedAt: now, CompletedAt: now})
}
