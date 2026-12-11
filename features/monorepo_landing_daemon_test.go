package features_test

// The @L2 steps of monorepo_landing_check.feature: `cloche run --repos` and
// `cloche resume` against a real daemon, which records the attempt's path set,
// seeds the containers from it and checks their results against it.

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"google.golang.org/grpc"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/ports"
	"github.com/swordsmanluke/cloche/internal/project"
)

// landingConfig declares the scenario's monorepo, which is the project root.
// Without billingDeps, billing no longer depends on money-lib.
func landingConfig(shared string, billingDeps bool) string {
	deps := ""
	if billingDeps {
		deps = "depends_on = [\"money-lib\"]\n"
	}
	return fmt.Sprintf(`[intent]
scan_after_tasks = false

[[repositories]]
name = "mono"
path = "."
shared = [%q]

[[components]]
name = "billing"
repo = "mono"
paths = ["services/billing"]
%s
[[components]]
name = "money-lib"
repo = "mono"
paths = ["libs/money"]

[[components]]
name = "ledger"
repo = "mono"
paths = ["services/ledger"]
`, shared, deps)
}

// agentTurn is what the agent does in one step, and the result it reports.
type agentTurn struct {
	act    func(ws string) error
	result string
}

type landingDaemon struct {
	component string
	srv       *grpc.Server
	cli       baseBranchWorld
	docker    runBaseRuntime // only for its stand-in docker CLI

	turns      []agentTurn
	workspaces []string
	held       [][]string // each container's files right after seeding
	runID      string
	landed     []string // what the first extraction should publish
}

func (w *landingWorld) startDaemon() error {
	d := &w.daemon
	// The workflows have two build steps, which share one container.
	for name, src := range map[string]string{
		"build": "workflow build {\n  step work {\n    run     = \"true\"\n    results = [success, fail]\n  }\n" +
			"  work:success -> done\n  work:fail    -> abort\n}\n",
		"orchestrate": "workflow orchestrate {\n  host {}\n" +
			"  step first {\n    workflow_name = \"build\"\n    results       = [success, fail]\n  }\n" +
			"  step second {\n    workflow_name = \"build\"\n    results       = [success, fail]\n  }\n" +
			"  first:success -> second\n  first:fail -> abort\n  second:success -> done\n  second:fail -> abort\n}\n",
	} {
		if err := writeIn(w.repo, ".cloche/"+name+".cloche", src); err != nil {
			return err
		}
	}
	if err := d.docker.install(w.tmp); err != nil {
		return err
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	cs := adaptgrpc.NewClocheServerWithCaptures(w.store, w.store, w, "")
	cs.SetTaskStore(w.store)
	cs.SetContainerPool(w.pool)
	d.srv = grpc.NewServer()
	pb.RegisterClocheServiceServer(d.srv, cs)
	go d.srv.Serve(lis)
	d.cli = baseBranchWorld{dir: w.tmp, project: w.repo, addr: lis.Addr().String()}
	return nil
}

func (w *landingWorld) stopDaemon() {
	if w.daemon.srv != nil {
		w.daemon.srv.Stop()
		w.daemon.docker.restoreEnv()
	}
}

func (w *landingWorld) daemonStart(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	d := &w.daemon
	id := fmt.Sprintf("landingd%d", len(d.workspaces)+1)
	ws := filepath.Join(w.tmp, id)
	if err := w.seed(ctx, ws, cfg); err != nil {
		return "", err
	}
	files, err := workingFiles(ws)
	if err != nil {
		return "", err
	}
	d.workspaces, d.held = append(d.workspaces, ws), append(d.held, files)
	d.docker.setenv("FAKE_WS_"+id, ws)
	w.serveAgent(id, func() string {
		if len(d.turns) == 0 {
			return "success"
		}
		turn := d.turns[0]
		d.turns = d.turns[1:]
		if turn.act != nil {
			if err := turn.act(ws); err != nil {
				fmt.Fprintln(os.Stderr, "landing agent:", err)
				return "fail"
			}
		}
		return turn.result
	})
	return id, nil
}

// workingFiles lists the files checked out in ws.
func workingFiles(ws string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(ws, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if e.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(ws, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	return out, err
}

// clocheRun runs a command that starts a run and waits for that run to end.
func (w *landingWorld) clocheRun(args ...string) error {
	out, err := w.daemon.cli.cloche(args...)
	if err != nil {
		return err
	}
	_, rest, ok := strings.Cut(out, "ed run: ") // "Started" or "Resumed"
	if !ok {
		return fmt.Errorf("no run reported:\n%s", out)
	}
	w.daemon.runID, _, _ = strings.Cut(rest, "\n")
	deadline := time.Now().Add(60 * time.Second)
	for {
		run, err := w.store.GetRun(context.Background(), w.daemon.runID)
		if err == nil && (run.State == domain.RunStateSucceeded || run.State == domain.RunStateFailed) {
			// The attempt is completed last, after the containers are released.
			attempt, err := w.store.GetAttempt(context.Background(), run.AttemptID)
			if err == nil && attempt.Result != domain.AttemptResultRunning {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("run %s did not end: %v", w.daemon.runID, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (w *landingWorld) run() (*domain.Run, error) {
	return w.store.GetRun(context.Background(), w.daemon.runID)
}

func (w *landingWorld) stepLog(step string) (string, error) {
	run, err := w.run()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(w.repo, ".cloche", "logs", run.TaskID, run.AttemptID, step+".log"))
	return string(data), err
}

// resultFiles lists what the attempt's result branch changes.
func (w *landingWorld) resultFiles() ([]string, error) {
	run, err := w.run()
	if err != nil {
		return nil, err
	}
	out, err := w.git(w.repo, "diff", "--name-only", w.base, "cloche/"+run.AttemptID+"-_default")
	return strings.Fields(out), err
}

func (w *landingWorld) startedWith(component string) error {
	w.daemon.component = component
	return w.startDaemon()
}

func writes(rel string) func(string) error {
	return func(ws string) error { return writeIn(ws, rel, "agent "+rel+"\n") }
}

func (w *landingWorld) editsThenAdds(dir, newDir string) error {
	edit := writes(componentFile(dir))
	w.daemon.turns = []agentTurn{
		{result: "success", act: func(ws string) error {
			// The config changes under the running attempt: only the set
			// recorded on it still holds the dependency.
			if err := writeIn(w.repo, ".cloche/config.toml", landingConfig("go.mod", false)); err != nil {
				return err
			}
			return edit(ws)
		}},
		{result: "success", act: writes(newDir + "/notes.txt")},
	}
	w.daemon.landed = []string{componentFile(dir)}
	return w.clocheRun("run", "orchestrate", "--repos", w.daemon.component)
}

func (w *landingWorld) firstLands() error {
	got, err := w.resultFiles()
	if err != nil {
		return err
	}
	if !slices.Equal(got, w.daemon.landed) {
		return fmt.Errorf("result branch changes %v, want %v", got, w.daemon.landed)
	}
	return nil
}

// refused checks that the run failed because step's result changed path.
func (w *landingWorld) refused(step, path string) error {
	run, err := w.run()
	if err != nil {
		return err
	}
	if run.State != domain.RunStateFailed {
		return fmt.Errorf("run is %s, want failed", run.State)
	}
	log, err := w.stepLog(step)
	if err != nil {
		return err
	}
	if !strings.Contains(log, "outside the run's landable paths") || !strings.Contains(log, path) {
		return fmt.Errorf("step log does not refuse %s: %s", path, log)
	}
	return nil
}

func (w *landingWorld) secondFails(path string) error { return w.refused("second", path) }

// stoppedBeforeExtraction runs the component until its agent dies, reporting a
// result the workflow does not wire, so nothing is extracted.
func (w *landingWorld) stoppedBeforeExtraction(component string) error {
	if err := w.startedWith(component); err != nil {
		return err
	}
	w.daemon.turns = []agentTurn{{result: "crashed"}}
	if err := w.clocheRun("run", "orchestrate", "--repos", component); err != nil {
		return err
	}
	got, err := w.resultFiles()
	if err != nil || len(got) != 0 {
		return fmt.Errorf("the stopped run published %v (%v)", got, err)
	}
	return nil
}

func (w *landingWorld) resumed() error {
	if err := writeIn(w.repo, ".cloche/config.toml", landingConfig("go.mod", false)); err != nil {
		return err
	}
	w.daemon.turns = []agentTurn{{result: "success", act: writes("scratch/notes.txt")}}
	return w.clocheRun("resume", w.daemon.runID)
}

func (w *landingWorld) samePaths() error {
	held := w.daemon.held
	if len(held) != 2 {
		return fmt.Errorf("%d containers started, want the original and the rebuilt one", len(held))
	}
	if !slices.Equal(held[0], held[1]) {
		return fmt.Errorf("rebuilt container holds %v, the original held %v", held[1], held[0])
	}
	if !slices.Contains(held[1], "libs/money/money.go") || slices.Contains(held[1], "services/ledger/ledger.go") {
		return fmt.Errorf("rebuilt container is not billing's subset: %v", held[1])
	}
	return nil
}

func (w *landingWorld) failsAfterResume() error {
	if err := w.refused("first", "scratch/notes.txt"); err != nil {
		return err
	}
	if got, err := w.resultFiles(); err != nil || len(got) != 0 {
		return fmt.Errorf("the refused run published %v (%v)", got, err)
	}
	return nil
}

func (w *landingWorld) attributionResolved() error {
	if err := w.startDaemon(); err != nil {
		return err
	}
	return w.clocheRun("run", "orchestrate", "--repos", w.daemon.component)
}

func (w *landingWorld) belongsToDeclaringRepo(component string) error {
	run, err := w.run()
	if err != nil {
		return err
	}
	if run.Repository != "mono" || !slices.Equal(run.Repositories, []string{"mono"}) {
		return fmt.Errorf("run of %s is attributed to %q %v, want mono", component, run.Repository, run.Repositories)
	}
	return nil
}

// noTab checks the two sources of the console's repository tabs: the project's
// repositories and the repositories runs are attributed to.
func (w *landingWorld) noTab(name string) error {
	proj, err := project.Load(w.repo)
	if err != nil {
		return err
	}
	var tabs []string
	for _, r := range proj.Repositories {
		tabs = append(tabs, r.Name)
	}
	runs, err := w.store.ListRuns(context.Background(), time.Time{})
	if err != nil {
		return err
	}
	for _, r := range runs {
		tabs = append(tabs, r.Repositories...)
	}
	if slices.Contains(tabs, name) {
		return fmt.Errorf("tabs %v include %q", tabs, name)
	}
	return nil
}

func initLandingDaemonSteps(ctx *godog.ScenarioContext, w *landingWorld) {
	ctx.Step(`^a run started with the repos selection "([^"]*)"$`, w.startedWith)
	ctx.Step(`^the agent edits a file under "([^"]*)" and then a second run of the attempt adds a file under a new top\-level directory "([^"]*)"$`, w.editsThenAdds)
	ctx.Step(`^the first run's extraction lands the edit$`, w.firstLands)
	ctx.Step(`^the second run's extraction fails naming "([^"]*)"$`, w.secondFails)
	ctx.Step(`^a subset run selected for "([^"]*)" that stopped before extraction$`, w.stoppedBeforeExtraction)
	ctx.Step(`^the run is resumed$`, w.resumed)
	ctx.Step(`^the rebuilt container holds exactly the same paths as the original$`, w.samePaths)
	ctx.Step(`^extraction after the resume fails on an outside path exactly as it would have before$`, w.failsAfterResume)
	ctx.Step(`^the run's attribution is resolved$`, w.attributionResolved)
	ctx.Step(`^the run belongs to the repository that declares "([^"]*)"$`, w.belongsToDeclaringRepo)
	ctx.Step(`^no console tab named "([^"]*)" exists$`, w.noTab)
}
