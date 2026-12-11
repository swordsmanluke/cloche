package features_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	grpclib "google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dra"
	"github.com/swordsmanluke/cloche/internal/draauth"
	"github.com/swordsmanluke/cloche/internal/ports"
)

// Step definitions for dra_ask_wakeup.feature. The L1 steps drive the real
// daemon over gRPC with the real "clo" and "cloche" binaries; only the
// container and the agent in it are faked (askingRuntime), and the project's
// "ask" is a stub (fakeAskWorkflow). Steps still pending name their layer.

func init() { registerScenarios(initDRAAskWakeupScenarios) }

// fakeAskWorkflow writes the project workflow "ask" standing in for a bound
// question module. Mode "answers" writes an answers file holding answer and
// sets answers_path, "fails" aborts, and "waits" stays at a poll step.
// The saga scenarios (installSagaAsk) bind the real module over a stubbed
// backend instead; this stub serves the L1 scenarios of the wake-up's wiring.
func fakeAskWorkflow(dir, mode, answer string) error {
	step := `  step answer {
    run     = "sh $CLOCHE_PROJECT_DIR/fake-ask.sh"
    results = [success, fail]
  }`
	if mode == "waits" {
		step = `  step answer {
    poll     = "sh $CLOCHE_PROJECT_DIR/fake-ask.sh"
    interval = "1s"
    results  = [success, fail]
  }`
	}
	// Like a real backend, it refuses a question file that is a symlink or is
	// not directly inside the run's temp_file_dir: a container wrote it.
	script := fmt.Sprintf(`set -e
cd "$CLOCHE_PROJECT_DIR"
q=$(cloche get questions_file)
dir=$(cloche get temp_file_dir)
[ "$(dirname "$q")" = "$dir" ] && [ -f "$q" ] && [ ! -L "$q" ]
mkdir -p fake-asked
n=$(($(ls fake-asked | wc -l) + 1))
case %q in waits) [ -f fake-asked/1.json ] || cp "$q" fake-asked/1.json; exit 0 ;; esac
cp "$q" "fake-asked/$n.json"
case %q in fails) echo "fake backend is down"; exit 1 ;; esac
tmp=$(mktemp)
printf '[{"id":"FAKE-%%s","text":"%%s"}]' "$n" %q > "$tmp"
chmod 644 "$tmp"
mv -f "$tmp" "$dir/answers-FAKE-$n.json"
cloche set answers_path "$dir/answers-FAKE-$n.json"
`, mode, mode, answer)
	for name, content := range map[string]string{
		"fake-ask.sh": script,
		".cloche/ask.cloche": "workflow ask {\n  contract {\n    kv:  questions_file\n    out: answers_path\n  }\n  host { }\n" +
			step + "\n  answer:success -> done\n  answer:fail    -> abort\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// askingInvocation is one agent step the daemon sent to the fake container.
type askingInvocation struct {
	step, container, requestID string
	prompt, args               string
}

// askingRuntime is wakeStopRuntime whose agent hands every step to the
// scenario, which answers it when it chooses.
type askingRuntime struct {
	*wakeStopRuntime
	invocations chan askingInvocation

	cfgMu sync.Mutex
	cfg   ports.ContainerConfig // the latest container's
}

func (r *askingRuntime) Start(_ context.Context, cfg ports.ContainerConfig) (string, error) {
	r.cfgMu.Lock()
	r.cfg = cfg
	r.cfgMu.Unlock()
	r.mu.Lock()
	r.n++
	id := fmt.Sprintf("asking-agent-%d", r.n)
	r.stops[id] = make(chan struct{})
	r.mu.Unlock()
	go r.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		if es := m.GetExecuteStep(); es != nil {
			r.invocations <- askingInvocation{step: es.StepName, container: id, requestID: es.RequestId,
				prompt: es.Config["prompt"], args: es.Config["agent_args"]}
		}
		return nil
	})
	return id, nil
}

func (r *askingRuntime) config() ports.ContainerConfig {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.cfg
}

var (
	askingCloOnce   sync.Once
	askingCloBinary string
	askingCloErr    error
)

// askingClo builds the in-container "clo" once.
func askingClo() (string, error) {
	askingCloOnce.Do(func() {
		dir, err := os.MkdirTemp("", "asking-clo-")
		if err != nil {
			askingCloErr = err
			return
		}
		askingCloBinary = filepath.Join(dir, "clo")
		if out, err := exec.Command("go", "build", "-o", askingCloBinary, "github.com/swordsmanluke/cloche/cmd/clo").CombinedOutput(); err != nil {
			askingCloErr = fmt.Errorf("building clo: %v\n%s", err, out)
		}
	})
	return askingCloBinary, askingCloErr
}

type askingWorld struct {
	dir, name, addr string
	store           *sqlite.Store
	srv             *adaptgrpc.ClocheServer
	grpc            *grpclib.Server
	rt              *askingRuntime
	restore         []func()

	runID   string
	seen    []askingInvocation // in dispatch order
	pending bool               // the last one has no result yet
	session string             // the one "wake" used
	asked   []string           // question files written, in order

	sagaStub  string   // the stubbed Saga backend's state dir ("" without saga)
	undoTimes []func() // restores shrunk timeouts
}

const askingStored = "asking-stored-session"

func (w *askingWorld) setup(name, mode, answer string) error {
	return w.setupWith(name, func(dir string) error { return fakeAskWorkflow(dir, mode, answer) })
}

// setupWith builds the world; installAsk gives the project its "ask".
func (w *askingWorld) setupWith(name string, installAsk func(dir string) error) error {
	dir, err := os.MkdirTemp("", "asking-")
	if err != nil {
		return err
	}
	w.dir, w.name = dir, name
	cloche, err := questionsBinary()
	if err != nil {
		return err
	}
	bin := filepath.Join(dir, "bin")
	draDir := filepath.Join(dir, ".cloche", "dras", name)
	for _, d := range []string{bin, draDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := os.Symlink(cloche, filepath.Join(bin, "cloche")); err != nil {
		return err
	}
	for path, content := range map[string]string{
		filepath.Join(draDir, "charter.md"):          "# " + name + "\n",
		filepath.Join(dir, ".cloche", "config.toml"): "[intent]\nscan_after_tasks = false\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	if err := installAsk(dir); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(":memory:"); err != nil {
		return err
	}
	w.rt = &askingRuntime{
		wakeStopRuntime: &wakeStopRuntime{stops: map[string]chan struct{}{}, hangStop: map[string]chan struct{}{}},
		invocations:     make(chan askingInvocation, 32),
	}
	w.rt.pool = docker.NewContainerPool(w.rt)
	w.srv = adaptgrpc.NewClocheServerWithCaptures(w.store, w.store, w.rt, "")
	w.srv.SetTaskStore(w.store)
	w.srv.SetContainerPool(w.rt.pool)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	w.addr = ln.Addr().String()
	w.grpc = grpclib.NewServer()
	pb.RegisterClocheServiceServer(w.grpc, w.srv)
	go func() { _ = w.grpc.Serve(ln) }()
	for k, v := range map[string]string{
		"PATH":        bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"CLOCHE_ADDR": w.addr,
	} {
		old, had := os.LookupEnv(k)
		if err := os.Setenv(k, v); err != nil {
			return err
		}
		w.restore = append(w.restore, func() {
			if had {
				_ = os.Setenv(k, old)
			} else {
				_ = os.Unsetenv(k)
			}
		})
	}
	return nil
}

func (w *askingWorld) record() dra.Session {
	s, _ := dra.LoadSessions(w.dir)
	return s[w.name]
}

func (w *askingWorld) wake() error {
	if w.runID != "" {
		return nil
	}
	resp, err := w.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{
		WorkflowName: dra.WakeRequest,
		ProjectDir:   w.dir,
		Env:          map[string]string{dra.WakeEnvDRA: w.name, dra.WakeEnvMessage: "main is red"},
	})
	if err != nil {
		return err
	}
	w.runID = resp.RunId
	return nil
}

// ended reports how the wake-up ended, or "" while it runs.
func (w *askingWorld) ended() string {
	if s := w.record(); s.LastRunID == w.runID && s.LastResult != "running" {
		return s.LastResult
	}
	return ""
}

func (w *askingWorld) waitEnded() (string, error) {
	for deadline := time.Now().Add(wakeStopTimeout); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if r := w.ended(); r != "" {
			return r, nil
		}
	}
	return "", fmt.Errorf("the wake-up did not end: %+v", w.record())
}

// current returns the agent step waiting for a result, waiting for the next
// one if there is none.
func (w *askingWorld) current() (askingInvocation, error) {
	if w.pending {
		return w.seen[len(w.seen)-1], nil
	}
	select {
	case inv := <-w.rt.invocations:
		w.seen, w.pending = append(w.seen, inv), true
		if inv.step == "wake" {
			m := regexp.MustCompile(`--(?:resume|session-id) (\S+)`).FindStringSubmatch(inv.args)
			if m == nil {
				return inv, fmt.Errorf("wake names no session: %s", inv.args)
			}
			w.session = m[1]
		}
		return inv, nil
	case <-time.After(wakeStopTimeout):
		return askingInvocation{}, fmt.Errorf("no further agent step; wake record %+v", w.record())
	}
}

func (w *askingWorld) finish(result string) error {
	inv, err := w.current()
	if err != nil {
		return err
	}
	w.pending = false
	w.rt.pool.DeliverResult(inv.container, &pb.StepResult{RequestId: inv.requestID, Result: result})
	return nil
}

// clo runs the in-container CLI with the environment the container was given.
func (w *askingWorld) clo(args ...string) (string, error) {
	bin, err := askingClo()
	if err != nil {
		return "", err
	}
	cfg := w.rt.config()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR="+w.addr, "CLOCHE_TASK_ID="+cfg.TaskID,
		"CLOCHE_ATTEMPT_ID="+cfg.AttemptID, "CLOCHE_RUN_ID="+cfg.RunID)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("clo %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// askAndEnd does what the prompt tells an agent to do to ask. The project dir
// stands in for the run directory bind-mounted into the container.
func (w *askingWorld) askAndEnd() error {
	if err := w.wake(); err != nil {
		return err
	}
	if _, err := w.current(); err != nil {
		return err
	}
	tmp, err := w.clo("get", "temp_file_dir")
	if err != nil {
		return err
	}
	n := len(w.asked) + 1
	file := fmt.Sprintf("%s/questions-%d.json", tmp, n)
	body := fmt.Sprintf(`{"title":"T%d","context":"C","questions":[{"prompt":"Ship?"}]}`, n)
	if err := os.WriteFile(filepath.Join(w.dir, file), []byte(body), 0o644); err != nil {
		return err
	}
	if _, err := w.clo("set", "questions_file", file); err != nil {
		return err
	}
	w.asked = append(w.asked, body)
	return w.finish("asked")
}

func (w *askingWorld) received() int {
	files, _ := filepath.Glob(filepath.Join(w.dir, "fake-asked", "*.json"))
	return len(files)
}

// stubReceived waits for the stub to get the n-th question file written.
func (w *askingWorld) stubReceived(n int) error {
	var got []byte
	var err error
	for deadline := time.Now().Add(wakeStopTimeout); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		got, err = os.ReadFile(filepath.Join(w.dir, "fake-asked", fmt.Sprintf("%d.json", n)))
		if err == nil && string(got) == w.asked[n-1] {
			return nil
		}
	}
	return fmt.Errorf("stub ask %d got %q (%v), want %q", n, got, err, w.asked[n-1])
}

func (w *askingWorld) continuesSameSession() error {
	inv, err := w.current()
	if err != nil {
		return err
	}
	if inv.step != "answered" || !strings.Contains(inv.args, "--resume "+w.session) {
		return fmt.Errorf("step %q (%s) does not continue session %s", inv.step, inv.args, w.session)
	}
	if inv.container != w.seen[0].container {
		return fmt.Errorf("continued in %s, not the waiting container %s", inv.container, w.seen[0].container)
	}
	return nil
}

func (w *askingWorld) noFreshWake() error {
	if w.record().ID != askingStored || w.session != askingStored {
		return fmt.Errorf("session changed: wake used %s, record %+v", w.session, w.record())
	}
	for _, inv := range w.seen {
		if strings.Contains(inv.args, "--session-id") {
			return fmt.Errorf("a fresh wake-up ran: %s %s", inv.step, inv.args)
		}
	}
	return nil
}

func (w *askingWorld) close() {
	for _, undo := range w.undoTimes {
		undo()
	}
	if w.srv != nil {
		if w.runID != "" && w.ended() == "" {
			if run, err := w.store.GetRun(context.Background(), w.runID); err == nil {
				_, _ = w.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID})
			}
			_, _ = w.waitEnded()
		}
		w.srv.BeginShutdown()
		w.srv.WaitHostRuns(5 * time.Second)
		w.grpc.Stop()
		w.store.Close()
	}
	for _, f := range w.restore {
		f()
	}
	if w.dir != "" {
		os.RemoveAll(w.dir)
	}
}

func initDRAAskWakeupScenarios(ctx *godog.ScenarioContext) {
	w := &askingWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = askingWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^an asking DRA "([^"]*)" in a project with a stub "ask" workflow that answers "([^"]*)"$`, func(name, answer string) error {
		return w.setup(name, "answers", answer)
	})
	ctx.Step(`^an asking DRA "([^"]*)" in a project with a stub "ask" workflow that fails$`, func(name string) error {
		return w.setup(name, "fails", "")
	})
	ctx.Step(`^an asking DRA "([^"]*)" in a project with a stub "ask" workflow that never returns$`, func(name string) error {
		return w.setup(name, "waits", "")
	})
	ctx.Step(`^the asking DRA's wake-up resumes an earlier session$`, func() error {
		return dra.UpdateSession(w.dir, w.name, func(s *dra.Session) { s.ID = askingStored })
	})
	ctx.Step(`^the asking DRA's wake-up starts a fresh session$`, func() error {
		if id := w.record().ID; id != "" {
			return fmt.Errorf("a session is already stored: %s", id)
		}
		return nil
	})
	ctx.Step(`^the asking DRA writes a question file and ends "asked"$`, w.askAndEnd)
	ctx.Step(`^the stub "ask" workflow receives that question file$`, func() error { return w.stubReceived(1) })
	ctx.Step(`^the asking DRA continues in the same agent session$`, w.continuesSameSession)
	ctx.Step(`^the continued session can read the answer "([^"]*)" from the answers file$`, func(answer string) error {
		if _, err := w.current(); err != nil {
			return err
		}
		path, err := w.clo("get", "answers_path")
		if err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(w.dir, path))
		if err != nil {
			return err
		}
		if !strings.Contains(string(data), answer) {
			return fmt.Errorf("%s holds %q", path, data)
		}
		return nil
	})
	succeeds := func() error {
		result, err := w.waitEnded()
		if err != nil {
			return err
		}
		if result != "succeeded" {
			return fmt.Errorf("the wake-up ended %q", result)
		}
		return nil
	}
	ctx.Step(`^the asking wake-up succeeds when the continued session ends "success"$`, func() error {
		if err := w.finish("success"); err != nil {
			return err
		}
		return succeeds()
	})
	ctx.Step(`^the continued session is told that no answer came$`, func() error {
		inv, err := w.current()
		if err != nil {
			return err
		}
		if !strings.Contains(inv.prompt, "No answer came") {
			return fmt.Errorf("prompt: %s", inv.prompt)
		}
		return nil
	})
	ctx.Step(`^no fresh wake-up is started$`, w.noFreshWake)
	ctx.Step(`^the question is asked exactly once$`, func() error {
		if n := w.received(); n != 1 {
			return fmt.Errorf("asked %d times", n)
		}
		return nil
	})
	ctx.Step(`^the continued session writes a second question file and ends "asked"$`, w.askAndEnd)
	ctx.Step(`^the stub "ask" workflow receives the second question file$`, func() error { return w.stubReceived(2) })
	ctx.Step(`^the asking DRA ends "asked" every time it runs$`, func() error {
		// Far more rounds than any sensible bound.
		for i := 0; i < 20; i++ {
			if err := w.askAndEnd(); err != nil {
				return err
			}
			for deadline := time.Now().Add(wakeStopTimeout); len(w.rt.invocations) == 0; time.Sleep(10 * time.Millisecond) {
				if w.ended() != "" {
					return nil
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("neither another step nor the end after %d questions", i+1)
				}
			}
		}
		return fmt.Errorf("still asking after 20 rounds")
	})
	ctx.Step(`^the asking wake-up ends after a bounded number of questions$`, func() error {
		if _, err := w.waitEnded(); err != nil {
			return err
		}
		if n := w.received(); n < 2 || n != len(w.asked) {
			return fmt.Errorf("stub was asked %d times for %d questions", n, len(w.asked))
		}
		return nil
	})
	ctx.Step(`^the asking DRA ends "success" without asking$`, func() error {
		if err := w.wake(); err != nil {
			return err
		}
		return w.finish("success")
	})
	ctx.Step(`^the asking wake-up succeeds$`, succeeds)
	ctx.Step(`^the stub "ask" workflow is never run$`, func() error {
		if n := w.received(); n != 0 || len(w.seen) != 1 {
			return fmt.Errorf("asked %d times, %d agent steps", n, len(w.seen))
		}
		return nil
	})
	ctx.Step(`^the asking wake-up is stopped while its question is open$`, func() error {
		if err := w.stubReceived(1); err != nil {
			return err
		}
		run, err := w.store.GetRun(context.Background(), w.runID)
		if err != nil {
			return err
		}
		_, err = w.srv.StopRun(context.Background(), &pb.StopRunRequest{TaskId: run.TaskID})
		return err
	})
	ctx.Step(`^no further agent step runs for the asking DRA$`, func() error {
		if _, err := w.waitEnded(); err != nil {
			return err
		}
		select {
		case inv := <-w.rt.invocations:
			return fmt.Errorf("step %q ran after the stop", inv.step)
		case <-time.After(500 * time.Millisecond):
			return nil
		}
	})
	ctx.Step(`^the asking DRA is woken$`, func() error {
		if err := w.wake(); err != nil {
			return err
		}
		_, err := w.current()
		return err
	})
	ctx.Step(`^its instructions say to write a question file, set "questions_file" and end "asked"$`, func() error {
		p := w.seen[0].prompt
		for _, want := range []string{"clo get temp_file_dir", "questions.json", "clo set questions_file", `result "asked"`} {
			if !strings.Contains(p, want) {
				return fmt.Errorf("prompt lacks %q:\n%s", want, p)
			}
		}
		return nil
	})
	ctx.Step(`^its instructions do not mention "cloche questions"$`, func() error {
		if p := w.seen[0].prompt; strings.Contains(p, "cloche questions") {
			return fmt.Errorf("prompt:\n%s", p)
		}
		return nil
	})

	v := &askingValidation{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		v.cleanup()
		*v = askingValidation{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		v.cleanup()
		return c, nil
	})
	ctx.Step(`^an asking project with a DRA "([^"]*)" and (.+)$`, func(name, setup string) error { return v.project(name, setup) })
	ctx.Step(`^an asking project with no DRAs and (.+)$`, func(setup string) error { return v.project("", setup) })
	ctx.Step(`^the asking project owner runs "cloche validate"$`, v.validate)
	ctx.Step(`^the asking validation fails with an error mentioning "(.+)"$`, v.fails)
	ctx.Step(`^the asking validation succeeds$`, v.succeeds)
	ctx.Step(`^an asking DRA "([^"]*)" in a project that binds qa to saga with a stubbed Saga backend$`, w.sagaSetup)
	ctx.Step(`^the asking wake-up's run is shown as "waiting"$`, w.runShownWaiting)
	ctx.Step(`^a cloche command made with the wake-up's credential still succeeds$`, w.credentialWorks)
	ctx.Step(`^a new event arrives for the asking DRA$`, w.newEvent)
	ctx.Step(`^the event is queued in its inbox and no second wake-up starts$`, w.eventQueued)
	ctx.Step(`^the stubbed Saga backend answers the question with "([^"]*)"$`, w.sagaAnswers)
	ctx.Step(`^the stubbed Saga backend answers the question with "([^"]*)" after (\d+) hours$`, w.sagaAnswersLater)
	ctx.Step(`^the continued session ends "success"$`, func() error { return w.finish("success") })
	ctx.Step(`^the asking DRA's next wake-up delivers the queued event$`, w.queuedDelivered)
}

// askingValidation is a project on disk that "cloche validate" is run on.
type askingValidation struct {
	dir string
	out string
	err error
}

func (v *askingValidation) cleanup() {
	if v.dir != "" {
		os.RemoveAll(v.dir)
	}
}

// askWorkflowFile is a project "ask" workflow with the given contract lines.
func askWorkflowFile(contract string) string {
	return "workflow ask {\n  contract {\n" + contract + "  }\n  host { }\n" +
		"  step answer {\n    run     = \"true\"\n    results = [success, fail]\n  }\n" +
		"  answer:success -> done\n  answer:fail    -> abort\n}\n"
}

// project writes a project with the named DRA (none if "") and the ask setup
// a scenario names.
func (v *askingValidation) project(dra, setup string) error {
	dir, err := os.MkdirTemp("", "asking-validate-")
	if err != nil {
		return err
	}
	v.dir = dir
	files := map[string]string{".cloche/config.toml": "[intent]\nscan_after_tasks = false\n"}
	if dra != "" {
		files[".cloche/dras/"+dra+"/charter.md"] = "# " + dra + "\n"
	}
	saga := func() error {
		return os.CopyFS(filepath.Join(dir, ".cloche", "modules", "saga"), os.DirFS(filepath.Join("..", ".cloche", "modules", "saga")))
	}
	switch setup {
	case `no "ask" workflow`:
	case `a qa module that is loaded but not bound`:
		if err := saga(); err != nil {
			return err
		}
		files[".cloche/project.cloche"] = "module saga { }\n"
	case `the saga module bound with "bind qa = saga"`:
		if err := saga(); err != nil {
			return err
		}
		files[".cloche/project.cloche"] = "bind qa = saga { env.SAGA_PROJECT = \"cloche\" }\n"
	case `a project "ask" workflow that also needs the kv "channel"`:
		files[".cloche/ask.cloche"] = askWorkflowFile("    kv:  questions_file\n    kv:  channel\n    out: answers_path\n")
	case `a project "ask" workflow that does not write answers_path`:
		files[".cloche/ask.cloche"] = askWorkflowFile("    kv:  questions_file\n")
	case `a project "ask" workflow taking questions_file, writing answers`:
		files[".cloche/ask.cloche"] = askWorkflowFile("    kv:  questions_file\n    out: answers_path\n")
	default:
		return fmt.Errorf("unknown ask setup %q", setup)
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (v *askingValidation) validate() error {
	cloche, err := questionsBinary()
	if err != nil {
		return err
	}
	// The saga module requires a saga binary; a stub satisfies the check.
	bin := filepath.Join(v.dir, "..", filepath.Base(v.dir)+"-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(bin)
	if err := os.WriteFile(filepath.Join(bin, "saga"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		return err
	}
	cmd := exec.Command(cloche, "validate", "--project", v.dir)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	v.out, v.err = string(out), err
	return nil
}

func (v *askingValidation) fails(mention string) error {
	if v.err == nil {
		return fmt.Errorf("validate succeeded:\n%s", v.out)
	}
	if !strings.Contains(v.out, mention) {
		return fmt.Errorf("output lacks %q:\n%s", mention, v.out)
	}
	return nil
}

func (v *askingValidation) succeeds() error {
	if v.err != nil {
		return fmt.Errorf("validate failed: %v\n%s", v.err, v.out)
	}
	return nil
}

// ── L2: the wait with the saga module bound ──────────────────────────────────

const askingSagaSecret = "asking-dra-secret"

// installSagaAsk binds qa to the repository's saga module over a stubbed Saga
// backend (the sagaflow stub also used by saga_ask_workflows.feature). Only
// that backend and the judge's agent are fake. The module polls every second.
func (w *askingWorld) installSagaAsk(dir string) error {
	w.sagaStub = filepath.Join(dir, "saga-state")
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(w.sagaStub, 0o755); err != nil {
		return err
	}
	sf := &sagaflow{dir: dir, stub: w.sagaStub, timeout: "72h"}
	if err := sf.installModule(); err != nil {
		return err
	}
	for name, content := range map[string]string{
		filepath.Join(bin, "saga"):                      sagaflowStub,
		filepath.Join(bin, "claude"):                    sagaflowJudge,
		filepath.Join(dir, ".cloche", "project.cloche"): "bind qa = saga {\n  env.SAGA_PROJECT = \"cloche\"\n  env.SAGA_FEATURE = \"cloche/dra\"\n}\n",
	} {
		mode := os.FileMode(0o644)
		if filepath.Dir(name) == bin {
			mode = 0o755
		}
		if err := os.WriteFile(name, []byte(content), mode); err != nil {
			return err
		}
	}
	// A few more settings the module's scripts and the stubs read.
	for k, v := range map[string]string{"SAGAFLOW_STUB_DIR": w.sagaStub, "SAGA_BIN": filepath.Join(bin, "saga")} {
		old, had := os.LookupEnv(k)
		if err := os.Setenv(k, v); err != nil {
			return err
		}
		w.restore = append(w.restore, func() {
			if had {
				_ = os.Setenv(k, old)
			} else {
				_ = os.Unsetenv(k)
			}
		})
	}
	// Every heartbeat is due at once, so one is the "new event" of a scenario.
	cfg := filepath.Join(dir, ".cloche", "config.toml")
	old, err := os.ReadFile(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(cfg, append(old, []byte("[dras]\nheartbeat = \"1ms\"\n")...), 0o644)
}

func (w *askingWorld) sagaSetup(name string) error {
	// The limit of the host step around the wake-up's container workflow is a
	// few seconds, not hours; see sagaAnswersLater.
	w.undoTimes = append(w.undoTimes, dra.SetHostStepTimeout(askingEnclosingLimit))
	return w.setupWith(name, w.installSagaAsk)
}

const askingEnclosingLimit = 20 * time.Second

func (w *askingWorld) waitFor(what string, ok func() (bool, error)) error {
	var err error
	for deadline := time.Now().Add(wakeStopTimeout); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var done bool
		if done, err = ok(); done {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for %s (last error: %v)", what, err)
}

func (w *askingWorld) runState() (domain.RunState, error) {
	run, err := w.store.GetRun(context.Background(), w.runID)
	if err != nil {
		return "", err
	}
	return run.State, nil
}

// sagaPosted waits until the module has posted the DRA's question to Saga.
func (w *askingWorld) sagaPosted() error {
	sf := &sagaflow{stub: w.sagaStub}
	return w.waitFor("the question in Saga", func() (bool, error) {
		_, err := sf.question("Q1")
		return err == nil, err
	})
}

func (w *askingWorld) runShownWaiting() error {
	if err := w.sagaPosted(); err != nil {
		return err
	}
	return w.waitFor(`run state "waiting"`, func() (bool, error) {
		st, err := w.runState()
		return st == domain.RunStateWaiting, fmt.Errorf("state %q: %v", st, err)
	})
}

func (w *askingWorld) credentialWorks() error {
	run, err := w.store.GetRun(context.Background(), w.runID)
	if err != nil {
		return err
	}
	h, err := web.NewHandler(w.store, w.store, web.WithDRAAccess([]byte(askingSagaSecret)))
	if err != nil {
		return err
	}
	tok := draauth.Token([]byte(askingSagaSecret), draauth.Claims{RunID: w.runID, Project: run.ProjectDir, DRA: w.name})
	req := httptest.NewRequest("GET", "/api/dra/runs", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("a waiting run's credential got %d: %s", rec.Code, rec.Body)
	}
	return nil
}

func (w *askingWorld) newEvent() error {
	// The same entry point `cloche dra heartbeat` uses.
	_, err := w.srv.RunWorkflow(context.Background(), &pb.RunWorkflowRequest{
		WorkflowName: dra.NotifyRequest,
		ProjectDir:   w.dir,
		Env:          map[string]string{dra.WakeEnvDRA: w.name, dra.NotifyEnvKind: dra.KindHeartbeat},
	})
	return err
}

func (w *askingWorld) eventQueued() error {
	events, err := os.ReadFile(dra.EventsPath(w.dir))
	if err != nil || !strings.Contains(string(events), "periodic check-in") {
		return fmt.Errorf("the event is not in the inbox (%v): %s", err, events)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(w.seen); n != 1 {
		return fmt.Errorf("%d agent steps ran, want only the first wake-up's", n)
	}
	select {
	case inv := <-w.rt.invocations:
		return fmt.Errorf("a second wake-up started: %s", inv.step)
	default:
	}
	runs, err := w.store.ListRunsByProject(context.Background(), w.dir, time.Time{})
	if err != nil {
		return err
	}
	if len(runs) != 1 {
		return fmt.Errorf("%d runs exist, want only the open wake-up", len(runs))
	}
	return nil
}

func (w *askingWorld) sagaAnswers(answer string) error {
	if err := w.sagaPosted(); err != nil {
		return err
	}
	sf := &sagaflow{stub: w.sagaStub}
	return sf.answer("Q1", "human", map[string]any{"text": answer})
}

// sagaAnswersLater answers after the wait outlasted the limit of the host step
// around the wake-up's container workflow (askingEnclosingLimit). Real hours
// are not waited: the limit stands in for the real ones, so what is checked is
// that waiting at a poll step does not count against it, whatever "hours" says.
func (w *askingWorld) sagaAnswersLater(answer string, _ int) error {
	time.Sleep(askingEnclosingLimit + 2*time.Second)
	if st, err := w.runState(); err != nil || st != domain.RunStateWaiting {
		return fmt.Errorf("after the enclosing limit the run is %q (%v), not waiting", st, err)
	}
	return w.sagaAnswers(answer)
}

func (w *askingWorld) queuedDelivered() error {
	inv, err := w.current()
	if err != nil {
		return fmt.Errorf("no second wake-up after the first ended: %v", err)
	}
	runs, err := w.store.ListRunsByProject(context.Background(), w.dir, time.Time{})
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.ID == w.runID {
			continue
		}
		msg, err := os.ReadFile(filepath.Join(w.dir, ".cloche", "runs", r.ID, dra.MessageFile))
		if err == nil && inv.step == "wake" && strings.Contains(string(msg), "periodic check-in") {
			return nil
		}
		return fmt.Errorf("second wake-up %s: step %q, message %q (%v)", r.ID, inv.step, msg, err)
	}
	return fmt.Errorf("no second run exists")
}
