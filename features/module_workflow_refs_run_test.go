package features_test

// L2 of features/module_workflow_refs.feature: running "m::w" steps.
//
// The run goes through the daemon's RunWorkflow RPC, host runner,
// DaemonExecutor and engine; host steps run real shell commands. Only Docker is
// faked (simgRuntime, see step_level_images_test.go).
//
// The daemon drives a container workflow's steps only when a host workflow
// calls it, so a container "dev" is started through a host wrapper.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
)

// mrefRun is what one scenario's run left behind.
type mrefRun struct {
	store     *sqlite.Store
	rt        *simgRuntime
	run       *domain.Run // the calling run
	daemonLog *mrefLog
}

// mrefLog collects the daemon's log, the one place every child run id appears
// (the KV copy is dropped when a run succeeds).
type mrefLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *mrefLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *mrefLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (r *mrefRun) close() {
	if r.store != nil {
		r.store.Close()
	}
}

// mrefMarker is the command a module workflow's step runs, so the logs say
// which module's workflow ran.
func mrefMarker(module, workflow string) string {
	return fmt.Sprintf("echo mref-ran=%s/%s", module, workflow)
}

func (w *mrefWorld) containerModule(name, export string) error {
	if err := w.module(name, export, "", ""); err != nil {
		return err
	}
	return w.write(".cloche/modules/"+name+"/"+name+".cloche", fmt.Sprintf(`workflow %s {
  step run {
    run     = "true"
    results = [success, fail]
  }
  run:success -> done
  run:fail    -> abort
}
`, export))
}

func (w *mrefWorld) run(name string) error {
	if w.kind == "container" {
		wrapper := mrefCallingWorkflow("host", "wrapper", "", []string{"enter"}, []string{name})
		if err := w.write(".cloche/wrapper.cloche", wrapper); err != nil {
			return err
		}
		name = "wrapper"
	}
	store, err := sqlite.NewStore(":memory:")
	if err != nil {
		return err
	}
	w.ran = mrefRun{store: store, rt: newSimgRuntime(), daemonLog: &mrefLog{}}
	srv := adaptgrpc.NewClocheServerWithCaptures(store, store, w.ran.rt, simgProjectImage)
	srv.SetTaskStore(store)
	srv.SetContainerPool(w.ran.rt.pool)

	previous := log.Writer()
	log.SetOutput(io.MultiWriter(previous, w.ran.daemonLog))
	defer log.SetOutput(previous)

	ctx := context.Background()
	resp, err := srv.RunWorkflow(ctx, &pb.RunWorkflowRequest{ProjectDir: w.dir, WorkflowName: name})
	if err != nil {
		return fmt.Errorf("running %s: %w", name, err)
	}
	var getErr error // the last failed poll, reported if the run never finishes
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		run, err := store.GetRun(ctx, resp.RunId)
		getErr = err
		if err == nil && run.State != domain.RunStateRunning && run.State != domain.RunStatePending {
			w.ran.run = run
			return nil
		}
	}
	return fmt.Errorf("run %s did not finish (last poll error: %v)", resp.RunId, getErr)
}

func (w *mrefWorld) runSucceeds() error {
	if w.ran.run.State != domain.RunStateSucceeded {
		return fmt.Errorf("run ended %s: %s\n%s", w.ran.run.State, w.ran.run.ErrorMessage, w.ran.daemonLog)
	}
	return nil
}

func (w *mrefWorld) logFile(name string) (string, error) {
	b, err := os.ReadFile(filepath.Join(w.dir, ".cloche", "logs", w.ran.run.TaskID, w.ran.run.AttemptID, name))
	return string(b), err
}

// callerOutput reads the calling run's log that holds the inner steps' output.
// A host caller repeats it in full.log, which `cloche logs` shows; below a
// container workflow only the step's own log has it.
func (w *mrefWorld) callerOutput() (string, error) {
	file := "full.log"
	if w.kind == "container" {
		file = filepath.Join("enter", "ask", "run.log") // under the calling steps
	}
	return w.logFile(file)
}

func (w *mrefWorld) logsInnerSteps(ref string) error {
	module, workflow, _ := strings.Cut(ref, "::")
	// The fixture workflow's one step is "run", called by step "ask" — which a
	// container "dev" reaches through its wrapper's "enter" step.
	inner := "ask:run"
	if w.kind == "container" {
		inner = "enter:" + inner
	}
	steps, err := w.ran.store.GetCaptures(context.Background(), w.ran.run.ID)
	if err != nil {
		return err
	}
	recorded := false
	for _, s := range steps {
		recorded = recorded || (s.StepName == inner && s.Result == "success")
	}
	if !recorded {
		return fmt.Errorf("step %q is not recorded on run %s", inner, w.ran.run.ID)
	}
	out, err := w.callerOutput()
	if err != nil {
		return err
	}
	if marker := "mref-ran=" + module + "/" + workflow; !strings.Contains(out, marker) {
		return fmt.Errorf("the calling run's log lacks %q:\n%s", marker, out)
	}
	return nil
}

var mrefChildRunID = regexp.MustCompile(`running sub-workflow "[^"]*::[^"]*" for step "[^"]*" \(childRunID=([^)]*)\)`)

func (w *mrefWorld) childRunID(workflow, banned string) error {
	m := mrefChildRunID.FindStringSubmatch(w.ran.daemonLog.String())
	if m == nil {
		return fmt.Errorf("no \"::\" sub-workflow was dispatched:\n%s", w.ran.daemonLog)
	}
	if want := domain.GenerateRunID(workflow, w.ran.run.AttemptID); m[1] != want || strings.Contains(m[1], banned) {
		return fmt.Errorf("child run id %q, want %q", m[1], want)
	}
	return nil
}

func (w *mrefWorld) ranModule(workflow, module string) error {
	out, err := w.callerOutput()
	if err != nil {
		return err
	}
	ran := regexp.MustCompile(`mref-ran=(\S+)`).FindAllStringSubmatch(out, -1)
	if len(ran) == 0 {
		return fmt.Errorf("no module workflow ran:\n%s", out)
	}
	for _, m := range ran {
		if m[1] != module+"/"+workflow {
			return fmt.Errorf("ran %s, want %s/%s", m[1], module, workflow)
		}
	}
	return nil
}

func (w *mrefWorld) ranInContainer() error {
	w.ran.rt.mu.Lock()
	defer w.ran.rt.mu.Unlock()
	for _, e := range w.ran.rt.events {
		if e.step == "run" {
			return nil
		}
	}
	return fmt.Errorf("step \"run\" reached no container: %v", w.ran.rt.events)
}
