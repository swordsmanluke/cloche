package features_test

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for features/poll_wait_timeouts.feature (bead
// wrapped_cloche-lb0, "Module workflows 5").
//
//	L1 (wrapped_cloche-lb0.1): a host workflow calling a workflow that polls.
//	L2 (wrapped_cloche-lb0.2): container calls, two levels, cloche run.

func init() { registerScenarios(initPollWaitTimeoutScenarios) }

func initPollWaitTimeoutScenarios(ctx *godog.ScenarioContext) {
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if pwait != nil {
			// Ends a wait a failed scenario left behind. Best effort: close
			// gives up on a run that does not end.
			_ = pwait.write(map[string]string{"pwait-answer": ""})
			pwait.close()
			pwait = nil
		}
		return c, nil
	})
	ctx.Step(`^the pwait answer arrives after the short limit has passed$`, pwaitTheAnswerArrivesLate)
	ctx.Step(`^the pwait run succeeds$`, pwaitTheRunSucceeds)
	ctx.Step(`^a pwait chain of (one|two) calls, each with a short limit, started (by a host workflow|directly by cloche run)$`, pwaitAChainWithShortLimits)
	ctx.Step(`^the pwait innermost workflow waits at a poll step$`, pwaitTheInnermostWorkflowWaits)
	ctx.Step(`^no pwait calling step reports "timeout"$`, pwaitNoCallingStepReportsTimeout)
	ctx.Step(`^a pwait chain of two calls, where only the (outer|inner) call has a short limit, started by a host workflow$`, pwaitAChainWithOneShortLimit)
	ctx.Step(`^the pwait innermost workflow waits at a poll step and then runs (a script|an agent) that overruns the limit$`, pwaitTheInnermostWorkflowWaitsAndOverruns)
	ctx.Step(`^the pwait (outer|inner) calling step reports "timeout"$`, pwaitTheNamedCallingStepReportsTimeout)
}

// pwaitLimit is the "short limit" of the calling step. The scenarios' waits
// outlast it; pwaitWork is under it, but two of them are over.
const (
	pwaitLimit = 3 * time.Second
	pwaitWork  = 2 * time.Second
)

// pwaitState is one scenario, on a real daemon (see mpollWorld). In L1 the
// host workflow "main" calls the host workflow "waiter". The L2 chains are
// described at pwaitWriteChain.
type pwaitState struct {
	*mpollWorld
	pollTimeout time.Duration // the poll step's own timeout, when it sets one

	entry         string // the workflow the run is started with; "" is "main"
	containerPoll bool   // the poll step runs in a container, not on the host

	calls  int    // L2: how many workflow_name steps lead to the poll step
	direct bool   // L2: the chain starts at the container workflow
	short  string // L2: "outer" or "inner" has the short limit; "" is both
}

var pwait *pwaitState

func pwaitNewWorld() error {
	w, err := newMpollWorld()
	if err != nil {
		return err
	}
	pwait = &pwaitState{mpollWorld: w}
	return nil
}

// pwaitWaiter writes "waiter": its poll step "wait" answers "approved" once the
// file pwait-answer exists. before and after are script time around it; beside
// is a script running in parallel with it.
func pwaitWaiter(before, after, beside, pollTimeout time.Duration) error {
	var steps, wires strings.Builder
	script := func(name, run string) {
		fmt.Fprintf(&steps, "  step %s {\n    run     = %q\n    results = [success, fail]\n  }\n", name, run)
		fmt.Fprintf(&wires, "  %s:fail    -> abort\n  %s:timeout -> abort\n", name, name)
	}
	// exec, so that killing the step kills the sleep too.
	sleep := func(d time.Duration) string { return fmt.Sprintf("exec sleep %g", d.Seconds()) }

	script("start", sleep(before))
	wires.WriteString("  start:success -> wait\n")
	if beside > 0 {
		script("beside", sleep(beside))
		wires.WriteString("  start:success  -> beside\n  beside:success -> done\n")
	}
	limit := ""
	if pollTimeout > 0 {
		limit = fmt.Sprintf("    timeout  = %q\n", pollTimeout)
	}
	fmt.Fprintf(&steps, "  step wait {\n    poll     = %q\n    interval = \"200ms\"\n%s    results  = [approved, fail]\n  }\n",
		`cd $CLOCHE_PROJECT_DIR; echo x >> pwait-checks; if [ -f pwait-answer ]; then echo CLOCHE_RESULT:approved; fi`, limit)
	script("finish", sleep(after))
	wires.WriteString("  wait:approved  -> finish\n  wait:fail      -> abort\n  wait:timeout   -> abort\n  finish:success -> done\n")

	return pwait.write(map[string]string{
		".cloche/waiter.cloche": "workflow waiter {\n  host { }\n" + steps.String() + wires.String() + "}\n",
	})
}

func pwaitStart() error {
	resp, err := pwait.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{ProjectDir: pwait.dir, WorkflowName: cmp.Or(pwait.entry, "main")})
	if err != nil {
		return err
	}
	pwait.runID = resp.RunId
	return nil
}

// pwaitEventuallyRan waits for the fake agent to receive the container step.
func pwaitEventuallyRan(step string) error {
	return mpollEventually("step "+step+" to run", func() error {
		if ran, _ := pwait.ran(step); !ran {
			return fmt.Errorf("not run")
		}
		return nil
	})
}

// pwaitWaitPastTheLimit starts the run and, once it waits, lets the short limit
// pass. The run must still be waiting then.
func pwaitWaitPastTheLimit() error {
	if err := pwaitStart(); err != nil {
		return err
	}
	// The daemon does not mark a run "waiting" for a poll step in a
	// container, so there the step having reached the agent is the sign.
	state := domain.RunStateWaiting
	if pwait.containerPoll {
		state = domain.RunStateRunning
		if err := pwaitEventuallyRan("wait"); err != nil {
			return err
		}
	}
	if err := pwait.runIs(pwait.runID, state); err != nil {
		return err
	}
	time.Sleep(pwaitLimit + time.Second)
	return pwait.runIs(pwait.runID, state)
}

func pwaitTheAnswerArrivesLate() error {
	if err := pwaitWaitPastTheLimit(); err != nil {
		return err
	}
	return pwait.write(map[string]string{"pwait-answer": ""})
}

func pwaitTheRunSucceeds() error {
	return pwait.runIs(pwait.runID, domain.RunStateSucceeded)
}

// pwaitStep waits for the step identified by id to report a result, and
// returns it with the time the step took.
func pwaitStep(id string) (result string, took time.Duration, err error) {
	err = mpollEventually("the result of step "+id, func() error {
		captures, err := pwait.store.GetCaptures(context.Background(), pwait.runID)
		if err != nil {
			return err
		}
		var started, completed time.Time
		for _, c := range captures {
			if c.StepName != id {
				continue
			}
			if !c.StartedAt.IsZero() {
				started = c.StartedAt
			}
			if c.Result != "" {
				result, completed = c.Result, c.CompletedAt
			}
		}
		if result == "" {
			return fmt.Errorf("no result yet")
		}
		took = completed.Sub(started)
		return nil
	})
	return result, took, err
}

func pwaitStepReports(id, want string) error {
	got, _, err := pwaitStep(id)
	if err == nil && got != want {
		err = fmt.Errorf("step %s reported %q, want %q", id, got, want)
	}
	return err
}

func pwaitAChainWithShortLimits(levels, how string) error {
	if err := pwaitNewWorld(); err != nil {
		return err
	}
	pwait.calls = map[string]int{"one": 1, "two": 2}[levels]
	pwait.direct = how == "directly by cloche run"
	// Any step killed by a timeout is logged; keep the log to look for it.
	pwait.logs = &mpollLogTail{prev: log.Writer()}
	log.SetOutput(pwait.logs)
	return nil
}

// pwaitCaller is a workflow whose step "outer" or "inner" calls callee. The
// call's timeout wire runs the step "<step>-timed-out" before aborting. A
// container caller runs a step of its own first, so its container is up for the
// whole call.
func pwaitCaller(name, step, callee string, host bool) string {
	limit := pwaitLimit
	if pwait.short != "" && pwait.short != step {
		limit = 5 * time.Minute
	}
	head := "  host { }\n"
	if !host {
		head = "  step prepare {\n    run     = \"true\"\n    results = [success, fail]\n  }\n  prepare:success -> " + step + "\n  prepare:fail    -> abort\n"
	}
	return fmt.Sprintf(`workflow %[1]s {
%[2]s  step %[3]s {
    workflow_name = %[4]q
    timeout       = %[5]q
    results       = [success, fail]
  }
  step %[3]s-timed-out {
    run     = "true"
    results = [success, fail]
  }
  %[3]s:success -> done
  %[3]s:fail    -> abort
  %[3]s:timeout -> %[3]s-timed-out
  %[3]s-timed-out:success -> abort
  %[3]s-timed-out:fail    -> abort
}
`, name, head, step, callee, limit)
}

// pwaitWriteChain writes the callers above the polling workflow "waiter":
//
//	one call,  host-started: main -outer-> waiter (container; polls in it)
//	one call,  cloche run:   develop (container) -outer-> waiter (host)
//	two calls, host-started: main -outer-> develop (container) -inner-> waiter (host)
//	two calls, cloche run:   develop (container) -outer-> relay (host) -inner-> waiter (host)
func pwaitWriteChain() error {
	files := map[string]string{}
	switch {
	case pwait.calls == 1 && !pwait.direct:
		pwait.containerPoll = true
		files[".cloche/main.cloche"] = pwaitCaller("main", "outer", "waiter", true)
		files[".cloche/waiter.cloche"] = `workflow waiter {
  step wait {
    poll     = "true"
    interval = "1s"
    results  = [success, fail]
  }
  wait:success -> done
  wait:fail    -> abort
}
`
		// The fake agent answers the poll step once the answer exists.
		answer := filepath.Join(pwait.dir, "pwait-answer")
		pwait.rt.holds = map[string]func(){"wait": func() {
			// Safe to ignore: if no answer ever comes, the agent replies early
			// and the scenario's run state checks fail.
			_ = mpollEventually("the pwait answer", func() error {
				_, err := os.Stat(answer)
				return err
			})
		}}
	case pwait.calls == 1:
		pwait.entry = "develop"
		files[".cloche/develop.cloche"] = pwaitCaller("develop", "outer", "waiter", false)
	case !pwait.direct:
		files[".cloche/main.cloche"] = pwaitCaller("main", "outer", "develop", true)
		files[".cloche/develop.cloche"] = pwaitCaller("develop", "inner", "waiter", false)
	default:
		pwait.entry = "develop"
		files[".cloche/develop.cloche"] = pwaitCaller("develop", "outer", "relay", false)
		files[".cloche/relay.cloche"] = pwaitCaller("relay", "inner", "waiter", true)
	}
	return pwait.write(files)
}

func pwaitTheInnermostWorkflowWaits() error {
	if err := pwaitWriteChain(); err != nil || pwait.containerPoll {
		return err
	}
	return pwaitWaiter(0, 0, 0, 0)
}

func pwaitNoCallingStepReportsTimeout() error {
	captures, err := pwait.store.GetCaptures(context.Background(), pwait.runID)
	if err != nil {
		return err
	}
	if err := pwaitStepReports("outer", "success"); err != nil {
		return err
	}
	for _, c := range captures {
		if c.Result == "timeout" {
			return fmt.Errorf("step %s reported \"timeout\"", c.StepName)
		}
	}
	// A call made from inside a container workflow has no step record.
	for _, step := range []string{"outer-timed-out", "inner-timed-out"} {
		if ran, _ := pwait.ran(step); ran {
			return fmt.Errorf("step %s ran", step)
		}
	}
	if strings.Contains(pwait.logs.String(), "killed by timeout") {
		return fmt.Errorf("a step was killed by its timeout")
	}
	return nil
}

func pwaitAChainWithOneShortLimit(caller string) error {
	if err := pwaitNewWorld(); err != nil {
		return err
	}
	pwait.calls, pwait.short = 2, caller
	return nil
}

func pwaitTheInnermostWorkflowWaitsAndOverruns(work string) error {
	if err := pwaitWriteChain(); err != nil {
		return err
	}
	if work == "a script" {
		return pwaitWaiter(0, 2*pwaitLimit, 0, 0)
	}
	// A host agent step whose agent only sleeps.
	agent := filepath.Join(pwait.dir, "pwait-agent.sh")
	if err := os.WriteFile(agent, fmt.Appendf(nil, "#!/bin/sh\nexec sleep %g\n", (2*pwaitLimit).Seconds()), 0o755); err != nil {
		return err
	}
	return pwait.write(map[string]string{".cloche/waiter.cloche": fmt.Sprintf(`workflow waiter {
  host { agent_command = %q }
  step wait {
    poll     = "[ -f $CLOCHE_PROJECT_DIR/pwait-answer ] && echo CLOCHE_RESULT:approved; true"
    interval = "200ms"
    results  = [approved, fail]
  }
  step finish {
    prompt  = "work"
    results = [success, fail]
  }
  wait:approved  -> finish
  wait:fail      -> abort
  wait:timeout   -> abort
  finish:success -> done
  finish:fail    -> abort
}
`, agent)})
}

// The outer call is a step of the run itself and has a record; the inner one is
// made from inside a container workflow, so its timeout wire shows it.
func pwaitTheNamedCallingStepReportsTimeout(caller string) error {
	if caller == "outer" {
		return pwaitStepReports("outer", "timeout")
	}
	if err := pwaitEventuallyRan("inner-timed-out"); err != nil {
		return err
	}
	return pwait.runIs(pwait.runID, domain.RunStateFailed)
}
