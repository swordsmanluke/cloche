package features_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for features/land_failure_cause.feature.
//
// Failed attempts go into a real sqlite store, with each step's output written
// where the daemon keeps it. The real ClocheServer computes the repeat-failure
// signal; the real cloche binary prints the failure summary against a real
// gRPC server over that store.

func init() { registerScenarios(initLandFailureCauseScenarios) }

const lcTask = "T-land"

type lcAttempt struct {
	hasChild  bool
	step      string
	output    string // "" = no captured output
	childStep string
	childOut  string
	childOnly bool // captures and output live on the child run only
}

type lcWorld struct {
	attempts []lcAttempt
	lines    []string // the output, one entry per line, of the first attempt
	sigKey   string
	sigTitle string
	evidence string
	summary  string
	cmdErr   error
}

func lcOutput(n int, last string) (string, []string) {
	var lines []string
	for i := 1; i < n; i++ {
		lines = append(lines, fmt.Sprintf("log line %03d of %d", i, n))
	}
	lines = append(lines, last)
	return strings.Join(lines, "\n") + "\n", lines
}

// repeatNamesStep is the repeat_failure_step scenarios' check of the same
// step text; godog binds one handler per step text, so both worlds share it.
var repeatNamesStep func(step string) error

func signalNamesStep(w *lcWorld, step string) error {
	if len(w.attempts) == 0 {
		if repeatNamesStep == nil {
			return fmt.Errorf("no signal computed")
		}
		return repeatNamesStep(step)
	}
	if w.sigKey != lcTask+":"+step {
		return fmt.Errorf("signal key = %q, want step %q", w.sigKey, step)
	}
	if !strings.HasSuffix(w.sigTitle, "at step "+step) {
		return fmt.Errorf("title %q does not name step %q", w.sigTitle, step)
	}
	return nil
}

func initLandFailureCauseScenarios(ctx *godog.ScenarioContext) {
	w := &lcWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = lcWorld{}
		return c, nil
	})

	setup := func(count int, step string, n int, last string) {
		out, lines := lcOutput(n, last)
		w.lines = lines
		w.attempts = nil
		for i := 0; i < count; i++ {
			w.attempts = append(w.attempts, lcAttempt{step: step, output: out})
		}
	}
	ctx.Step(`^a task whose latest attempts failed at step "([^"]*)" with output ending in "([^"]*)"$`, func(step, last string) error {
		setup(2, step, 3, last)
		return nil
	})
	ctx.Step(`^a task whose latest attempt failed at step "([^"]*)" with output ending in "([^"]*)"$`, func(step, last string) error {
		setup(1, step, 3, last)
		return nil
	})
	ctx.Step(`^a task whose latest attempts failed at step "([^"]*)" with (\d+) lines of output ending in "([^"]*)"$`, func(step, n, last string) error {
		count, err := strconv.Atoi(n)
		if err != nil {
			return err
		}
		setup(2, step, count, last)
		return nil
	})
	ctx.Step(`^a task whose latest attempt failed at step "([^"]*)" with (\d+) lines of output ending in "([^"]*)"$`, func(step, n, last string) error {
		count, err := strconv.Atoi(n)
		if err != nil {
			return err
		}
		setup(1, step, count, last)
		return nil
	})
	ctx.Step(`^a task whose latest attempts failed at step "([^"]*)" with no captured output$`, func(step string) error {
		w.attempts = []lcAttempt{{step: step}, {step: step}}
		return nil
	})
	ctx.Step(`^a task whose failed attempt has a host run and a child run$`, func() error {
		w.attempts = []lcAttempt{{hasChild: true, childOnly: true}, {hasChild: true, childOnly: true}}
		return nil
	})
	ctx.Step(`^only the child run's captured "([^"]*)" step output ends in "([^"]*)"$`, func(step, last string) error {
		out, lines := lcOutput(3, last)
		w.lines = lines
		for i := range w.attempts {
			w.attempts[i].childStep, w.attempts[i].childOut = step, out
		}
		return nil
	})

	ctx.Step(`^the land-cause repeat-failure signal is computed$`, func() error {
		dir, cleanup, store, err := lcBuild(w.attempts)
		if err != nil {
			return err
		}
		defer cleanup()
		srv := adaptgrpc.NewClocheServerWithCaptures(store, store, nil, "")
		sub := &rfSubmitter{}
		srv.SetSignalSubmitter(sub)
		srv.SignalRepeatFailure(dir, lcTask)
		if len(sub.got) != 1 {
			return fmt.Errorf("want exactly one signal, got %d", len(sub.got))
		}
		s := sub.got[0]
		w.sigKey, w.sigTitle, w.evidence = s.Key, s.Title, s.Evidence
		return nil
	})
	ctx.Step(`^the signal names the failing step "([^"]*)"$`, func(step string) error {
		return signalNamesStep(w, step)
	})
	ctx.Step(`^the signal evidence contains "([^"]*)"$`, func(want string) error {
		if !strings.Contains(w.evidence, want) {
			return fmt.Errorf("evidence lacks %q:\n%s", want, w.evidence)
		}
		return nil
	})
	ctx.Step(`^the signal evidence does not contain the step "([^"]*)"$`, func(step string) error {
		for _, f := range []string{w.sigKey, w.sigTitle, w.evidence} {
			if strings.Contains(f, step) {
				return fmt.Errorf("%q appears in %q", step, f)
			}
		}
		return nil
	})
	ctx.Step(`^the signal evidence contains the 20th line from the end of the output$`, func() error {
		return lcHas(w.evidence, w.fromEnd(20), true)
	})
	ctx.Step(`^the signal evidence does not contain the 21st line from the end of the output$`, func() error {
		return lcHas(w.evidence, w.fromEnd(21), false)
	})

	ctx.Step(`^the user runs "([^"]*)" for the task$`, func(line string) error {
		if line != "cloche failure-summary" {
			return fmt.Errorf("unsupported command %q", line)
		}
		w.summary, w.cmdErr = lcRunSummary(w.attempts)
		return nil
	})
	ctx.Step(`^the failure-summary command succeeds$`, func() error {
		if w.cmdErr != nil {
			return fmt.Errorf("command failed: %v\n%s", w.cmdErr, w.summary)
		}
		return nil
	})
	ctx.Step(`^the summary output names the failing step "([^"]*)"$`, func(step string) error {
		return lcHas(w.summary, fmt.Sprintf("failed at step %q", step), true)
	})
	ctx.Step(`^the summary output contains "([^"]*)"$`, func(want string) error {
		return lcHas(w.summary, want, true)
	})
	ctx.Step(`^the summary output does not contain the step "([^"]*)"$`, func(step string) error {
		return lcHas(w.summary, step, false)
	})
	ctx.Step(`^the summary output contains the 20th line from the end of the output$`, func() error {
		return lcHas(w.summary, w.fromEnd(20), true)
	})
	ctx.Step(`^the summary output does not contain the 21st line from the end of the output$`, func() error {
		return lcHas(w.summary, w.fromEnd(21), false)
	})
	ctx.Step(`^the summary output says that no step output was captured$`, func() error {
		return lcHas(w.summary, "No step output was captured", true)
	})
}

func (w *lcWorld) fromEnd(n int) string {
	if n > len(w.lines) {
		return "<missing line>"
	}
	return w.lines[len(w.lines)-n]
}

func lcHas(text, sub string, want bool) error {
	if strings.Contains(text, sub) != want {
		return fmt.Errorf("contains %q = %v, want %v in:\n%s", sub, !want, want, text)
	}
	return nil
}

// lcBuild stores the attempts (oldest first) as failed runs of lcTask.
func lcBuild(attempts []lcAttempt) (dir string, cleanup func(), store *sqlite.Store, err error) {
	dir, err = os.MkdirTemp("", "lc-project-")
	if err != nil {
		return
	}
	cleanup = func() { os.RemoveAll(dir) }
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	if err = os.MkdirAll(filepath.Join(dir, ".cloche"), 0o755); err != nil {
		return
	}
	cfg := "[attention]\nrepeat_failure_threshold = 2\n"
	if err = os.WriteFile(filepath.Join(dir, ".cloche", "config.toml"), []byte(cfg), 0o644); err != nil {
		return
	}
	if store, err = sqlite.NewStore(":memory:"); err != nil {
		return
	}
	prev := cleanup
	cleanup = func() { store.Close(); prev() }

	ctx := context.Background()
	base := time.Now().Add(-time.Hour)
	record := func(runID, step, output string) error {
		if step == "" {
			return nil
		}
		if err := rfCaptureFail(ctx, store, runID, step); err != nil {
			return err
		}
		if output == "" {
			return nil
		}
		out := filepath.Join(dir, ".cloche", runID, "output")
		if err := os.MkdirAll(out, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(out, step+".log"), []byte(output), 0o644)
	}
	for i, a := range attempts {
		hostID := fmt.Sprintf("host-%d", i)
		host := domain.NewRun(hostID, "main")
		host.ProjectDir, host.IsHost, host.TaskID, host.AttemptID = dir, true, lcTask, fmt.Sprintf("att-%d", i)
		if err = store.CreateRun(ctx, host); err != nil {
			return
		}
		host.StartedAt = base.Add(time.Duration(i) * time.Minute)
		host.Fail("boom")
		if err = store.UpdateRun(ctx, host); err != nil {
			return
		}
		if !a.childOnly {
			if err = record(hostID, a.step, a.output); err != nil {
				return
			}
		}
		if a.hasChild {
			childID := fmt.Sprintf("child-%d", i)
			child := domain.NewRun(childID, "develop")
			child.ProjectDir, child.TaskID, child.AttemptID, child.ParentRunID = dir, lcTask, host.AttemptID, hostID
			if err = store.CreateRun(ctx, child); err != nil {
				return
			}
			child.Fail("boom")
			if err = store.UpdateRun(ctx, child); err != nil {
				return
			}
			if err = record(childID, a.childStep, a.childOut); err != nil {
				return
			}
		}
	}
	return
}

// lcRunSummary serves the real daemon API over the stored attempts and runs
// the real cloche binary's failure-summary against it.
func lcRunSummary(attempts []lcAttempt) (string, error) {
	_, cleanup, store, err := lcBuild(attempts)
	if err != nil {
		return "", err
	}
	defer cleanup()
	bin, err := questionsBinary()
	if err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	gsrv := grpc.NewServer()
	pb.RegisterClocheServiceServer(gsrv, adaptgrpc.NewClocheServerWithCaptures(store, store, nil, ""))
	go gsrv.Serve(ln)
	defer gsrv.Stop()

	cmd := exec.Command(bin, "failure-summary", lcTask)
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR="+ln.Addr().String())
	out, err := cmd.CombinedOutput()
	return string(out), err
}
