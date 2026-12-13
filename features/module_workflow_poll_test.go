package features_test

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for features/module_workflow_poll.feature (bead
// wrapped_cloche-hc6, "Module workflows 4").
//
//	L1 (wrapped_cloche-hc6.1): one call that waits at a poll step and returns.
//	L2 (wrapped_cloche-hc6.2): call-path keys and derived timeouts.

func init() { registerScenarios(initModuleWorkflowPollScenarios) }

func initModuleWorkflowPollScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, sc *godog.Scenario) (context.Context, error) {
		if !strings.HasSuffix(sc.Uri, "module_workflow_poll.feature") {
			return c, nil
		}
		w, err := newMpollWorld()
		mpoll = w
		return c, err
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if mpoll != nil {
			mpoll.close()
			mpoll = nil
		}
		return c, nil
	})

	ctx.Step(`^an mpoll container workflow that writes a file, calls "([^"]*)", then reads the file$`, mpollAContainerWorkflowThatWritesAFileCallsThenReadsTheFile)
	ctx.Step(`^the mpoll workflow is started (by a host workflow|directly by cloche run)$`, mpollTheWorkflowIsStarted)
	ctx.Step(`^the mpoll run is reported as "([^"]*)"$`, mpollTheRunIsReportedAs)
	ctx.Step(`^the mpoll calling container is still running with the file in its workspace$`, mpollTheCallingContainerIsStillRunningWithTheFileInItsWorkspace)
	ctx.Step(`^the mpoll answer arrives$`, mpollTheAnswerArrives)
	ctx.Step(`^the mpoll run succeeds$`, mpollTheRunSucceeds)
	ctx.Step(`^the mpoll step after the call read the file written before it$`, mpollTheStepAfterTheCallReadTheFileWrittenBeforeIt)
}

// fakeAskModule writes the fixture module "fakeask", standing in for a real
// question backend. Its export "ask" waits at a poll step until the marker
// file "mpoll-answer" (or the one $FAKEASK_ANSWER names) appears in the
// project; the file's content is the answer's result. Each check records the
// module env it saw and says which marker it looks for.
func fakeAskModule(w *mpollWorld) error {
	return w.write(map[string]string{
		".cloche/modules/fakeask/module.toml": "name = \"fakeask\"\nexports = [\"ask\"]\n",
		".cloche/modules/fakeask/README.md":   "fakeask\n",
		".cloche/modules/fakeask/fakeask.cloche": `workflow ask {
  host { }
  step wait-for-answer {
    poll     = "sh $CLOCHE_MODULE_DIR/scripts/check.sh"
    interval = "1s"
    results  = [success, fail]
  }
  wait-for-answer:success -> done
  wait-for-answer:fail    -> abort
}
`,
		".cloche/modules/fakeask/scripts/check.sh": `cd "$CLOCHE_PROJECT_DIR"
echo "$CLOCHE_MODULE_DIR|$FAKEASK_SETTING" >> mpoll-checks
answer=${FAKEASK_ANSWER:-mpoll-answer}
echo "checking $answer"
[ -f "$answer" ] && echo "CLOCHE_RESULT:$(cat "$answer")"
exit 0
`,
	})
}

const mpollNote = "written before the call"

// mpollWorld is one scenario's project and daemon. Only Docker is faked
// (simgRuntime).
type mpollWorld struct {
	dir   string
	store *sqlite.Store
	rt    *simgRuntime
	srv   *adaptgrpc.ClocheServer
	runID string // the run that reports "waiting"

	callerPoll string        // name of the caller's own poll step
	logs       *mpollLogTail // the daemon log, when a scenario reads it
}

// mpollLogTail collects the daemon's log while still printing it.
type mpollLogTail struct {
	mu   sync.Mutex
	b    strings.Builder
	prev io.Writer
}

func (l *mpollLogTail) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Write(p)
	return l.prev.Write(p)
}

func (l *mpollLogTail) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

var mpoll *mpollWorld

func newMpollWorld() (*mpollWorld, error) {
	dir, err := os.MkdirTemp("", "mpoll-*")
	if err != nil {
		return nil, err
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return nil, err
	}
	w := &mpollWorld{dir: dir, store: store, rt: newSimgRuntime()}
	w.rt.actions["write-note"] = func(ws map[string]string) []string {
		ws["note.txt"] = mpollNote
		return nil
	}
	w.rt.actions["read-note"] = func(ws map[string]string) []string {
		return []string{ws["note.txt"]}
	}
	w.srv = adaptgrpc.NewClocheServerWithCaptures(store, store, w.rt, simgProjectImage)
	w.srv.SetTaskStore(store)
	w.srv.SetContainerPool(w.rt.pool)
	w.rt.serveOutput = true
	if err := w.write(map[string]string{
		".cloche/config.toml":    "[intent]\nscan_after_tasks = false\n",
		".cloche/project.cloche": "module fakeask { }\n",
	}); err != nil {
		return nil, err
	}
	return w, fakeAskModule(w)
}

func (w *mpollWorld) write(files map[string]string) error {
	for name, content := range files {
		path := filepath.Join(w.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// close lets every run finish before the project is removed.
func (w *mpollWorld) close() {
	ctx := context.Background()
	_, _ = w.srv.DisableLoop(ctx, &pb.DisableLoopRequest{ProjectDir: w.dir})
	_ = w.write(map[string]string{
		"mpoll-answer": "success", "mpoll-answer-first": "success", "mpoll-answer-second": "success",
		"mpoll-caller-answer": "success", "mpoll-go": "",
	})
	_ = mpollEventually("runs to end", func() error {
		runs, err := w.store.ListRunsByProject(ctx, w.dir, time.Time{})
		if err != nil {
			return err
		}
		for _, r := range runs {
			if domain.IsActiveRunState(r.State) {
				return fmt.Errorf("run %s is %s", r.ID, r.State)
			}
		}
		return nil
	})
	w.srv.BeginShutdown()
	w.srv.WaitHostRuns(5 * time.Second)
	w.store.Close()
	os.RemoveAll(w.dir)
	if w.logs != nil {
		log.SetOutput(w.logs.prev)
	}
}

func mpollEventually(what string, check func() error) error {
	var err error
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err = check(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for %s: %w", what, err)
}

// containerWorkflow writes the container workflow "develop". Its calling steps
// declare a timeout (derived timeouts are L2).
func (w *mpollWorld) containerWorkflow(call string, around, recovery bool) error {
	script := func(name, next string) string {
		return fmt.Sprintf("  step %s {\n    run     = \"true\"\n    results = [success, fail]\n  }\n  %s:success -> %s\n  %s:fail    -> abort\n", name, name, next, name)
	}
	var b strings.Builder
	b.WriteString("workflow develop {\n")
	if around {
		b.WriteString(script("write-note", "consult"))
	}
	fmt.Fprintf(&b, "  step consult {\n    workflow_name = %q\n    timeout       = \"5m\"\n    results       = [success, fail]\n  }\n", call)
	switch {
	case around:
		b.WriteString("  consult:success -> read-note\n  consult:fail    -> abort\n")
		b.WriteString(script("read-note", "done"))
	case recovery:
		b.WriteString("  consult:success -> done\n  consult:fail    -> recover\n")
		b.WriteString(script("recover", "done"))
	default:
		b.WriteString("  consult:success -> done\n  consult:fail    -> abort\n")
	}
	b.WriteString("}\n")
	return w.write(map[string]string{".cloche/develop.cloche": b.String()})
}

// hostMain writes the host workflow "main", which dispatches "develop". With
// hold it first waits for the file "mpoll-go".
func (w *mpollWorld) hostMain(hold bool) error {
	var b strings.Builder
	b.WriteString("workflow main {\n  host { }\n")
	if hold {
		b.WriteString("  step hold {\n    run     = \"while [ ! -f $CLOCHE_PROJECT_DIR/mpoll-go ]; do sleep 0.05; done\"\n    results = [success, fail]\n  }\n  hold:success -> develop\n  hold:fail    -> abort\n")
	}
	b.WriteString("  step develop {\n    workflow_name = \"develop\"\n    timeout       = \"10m\"\n    results       = [success, fail]\n  }\n  develop:success -> done\n  develop:fail    -> abort\n}\n")
	return w.write(map[string]string{".cloche/main.cloche": b.String()})
}

// tracker writes list-tasks and claim-task over marker files: a claimed task
// is no longer listed as open.
func (w *mpollWorld) tracker(ids ...string) error {
	list := fmt.Sprintf(`cd "$CLOCHE_PROJECT_DIR"
for t in %s; do
  s=open; [ -f claimed-$t ] && s=in_progress
  echo "{\"id\":\"$t\",\"status\":\"$s\",\"title\":\"$t\"}"
done
`, strings.Join(ids, " "))
	return w.write(map[string]string{
		"mpoll-list.sh": list,
		".cloche/tracker.cloche": `workflow list-tasks {
  host { }
  step list {
    run     = "sh $CLOCHE_PROJECT_DIR/mpoll-list.sh"
    results = [success, fail]
  }
  list:success -> done
  list:fail    -> abort
}

workflow claim-task {
  host { }
  step claim {
    run     = "touch $CLOCHE_PROJECT_DIR/claimed-$CLOCHE_TASK_ID"
    results = [success, fail]
  }
  claim:success -> done
  claim:fail    -> abort
}
`,
	})
}

func mpollAContainerWorkflowThatWritesAFileCallsThenReadsTheFile(call string) error {
	return mpoll.containerWorkflow(call, true, false)
}

func mpollTheWorkflowIsStarted(how string) error {
	name := "develop"
	if how == "by a host workflow" {
		name = "main"
		if err := mpoll.hostMain(false); err != nil {
			return err
		}
	}
	resp, err := mpoll.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{ProjectDir: mpoll.dir, WorkflowName: name})
	if err != nil {
		return err
	}
	mpoll.runID = resp.RunId
	return nil
}

func (w *mpollWorld) runIs(id string, want domain.RunState) error {
	return mpollEventually(fmt.Sprintf("run %s to be %s", id, want), func() error {
		run, err := w.store.GetRun(context.Background(), id)
		if err != nil {
			return err
		}
		if run.State != want {
			return fmt.Errorf("run is %s %s", run.State, run.ErrorMessage)
		}
		return nil
	})
}

func mpollTheRunIsReportedAs(state string) error {
	if err := mpoll.runIs(mpoll.runID, domain.RunState(state)); err != nil {
		return err
	}
	st, err := mpoll.srv.GetStatus(context.Background(), &pb.GetStatusRequest{RunId: mpoll.runID})
	if err != nil {
		return err
	}
	if st.State != state {
		return fmt.Errorf("status says %q, want %q", st.State, state)
	}
	return nil
}

// runningContainers returns the workspaces of containers neither stopped nor
// removed.
func (w *mpollWorld) runningContainers() []map[string]string {
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	var out []map[string]string
	for _, id := range w.rt.order {
		if _, up := w.rt.stops[id]; up && !w.rt.removed[id] {
			out = append(out, copyFiles(w.rt.files[id]))
		}
	}
	return out
}

func mpollTheCallingContainerIsStillRunningWithTheFileInItsWorkspace() error {
	up := mpoll.runningContainers()
	if len(up) != 1 || up[0]["note.txt"] != mpollNote {
		return fmt.Errorf("want one running container holding note.txt, got %d", len(up))
	}
	return nil
}

func mpollTheAnswerArrives() error {
	return mpoll.write(map[string]string{"mpoll-answer": "success"})
}

func mpollTheRunSucceeds() error {
	return mpoll.runIs(mpoll.runID, domain.RunStateSucceeded)
}

func (w *mpollWorld) ran(step string) (bool, []string) {
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	for _, e := range w.rt.events {
		if e.step == step {
			return true, w.rt.seen[step]
		}
	}
	return false, nil
}

func mpollTheStepAfterTheCallReadTheFileWrittenBeforeIt() error {
	ran, read := mpoll.ran("read-note")
	if !ran || len(read) != 1 || read[0] != mpollNote {
		return fmt.Errorf("read-note ran=%v and read %q", ran, read)
	}
	return nil
}

// mainRuns returns the loop's task runs.
func (w *mpollWorld) mainRuns() ([]*domain.Run, error) {
	runs, err := w.store.ListRunsByProject(context.Background(), w.dir, time.Time{})
	var out []*domain.Run
	for _, r := range runs {
		if r.WorkflowName == "main" {
			out = append(out, r)
		}
	}
	return out, err
}

// waitingAt waits until the run reports it is polling the step with this call
// path, and nothing else.
func (w *mpollWorld) waitingAt(stepID string) error {
	return mpollEventually("the run to wait at "+stepID, func() error {
		polls, err := w.store.ListPolls(context.Background(), w.runID)
		if err != nil {
			return err
		}
		if len(polls) != 1 || polls[0].StepName != stepID {
			var got []string
			for _, p := range polls {
				got = append(got, p.StepName)
			}
			return fmt.Errorf("polling %v", got)
		}
		st, err := w.srv.GetStatus(context.Background(), &pb.GetStatusRequest{RunId: w.runID})
		if err != nil {
			return err
		}
		if st.State != "waiting" || st.WaitingStep != stepID {
			return fmt.Errorf("status says %q at %q", st.State, st.WaitingStep)
		}
		return nil
	})
}

// stepLog is what `cloche logs` serves for one step of the run.
func (w *mpollWorld) stepLog(stepID string) (string, error) {
	ls := &logStream{}
	if err := w.srv.StreamLogs(&pb.StreamLogsRequest{RunId: w.runID, StepName: stepID}, ls); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range ls.entries {
		b.WriteString(e.Message)
	}
	return b.String(), nil
}

// separateLogs checks that each step's log holds its own line and none of the
// other's.
func (w *mpollWorld) separateLogs(a, aLine, b, bLine string) error {
	aLog, err := w.stepLog(a)
	if err != nil {
		return err
	}
	bLog, err := w.stepLog(b)
	if err != nil {
		return err
	}
	if !strings.Contains(aLog, aLine) || strings.Contains(aLog, bLine) {
		return fmt.Errorf("log of %s: %q", a, aLog)
	}
	if !strings.Contains(bLog, bLine) || strings.Contains(bLog, aLine) {
		return fmt.Errorf("log of %s: %q", b, bLog)
	}
	return nil
}

// slowAsk is a module like fakeask whose poll step declares a 2h timeout, and
// "relay", a module whose export only calls it.
func (w *mpollWorld) slowAsk() error {
	return w.write(map[string]string{
		".cloche/modules/slowask/module.toml": "name = \"slowask\"\nexports = [\"ask\"]\n",
		".cloche/modules/slowask/README.md":   "slowask\n",
		".cloche/modules/slowask/slowask.cloche": `workflow ask {
  host { }
  step wait-for-answer {
    poll     = "cd $CLOCHE_PROJECT_DIR && [ -f mpoll-answer ] && echo CLOCHE_RESULT:success; true"
    interval = "1s"
    timeout  = "2h"
    results  = [success, fail]
  }
  wait-for-answer:success -> done
  wait-for-answer:fail    -> abort
}
`,
		".cloche/modules/relay/module.toml": "name = \"relay\"\nexports = [\"pass\"]\n",
		".cloche/modules/relay/README.md":   "relay\n",
		".cloche/modules/relay/relay.cloche": `workflow pass {
  host { }
  step forward {
    workflow_name = "slowask::ask"
    results       = [success, fail]
  }
  forward:success -> done
  forward:fail    -> abort
}
`,
	})
}
