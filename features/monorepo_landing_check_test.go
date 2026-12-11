package features_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
)

// Step definitions for monorepo_landing_check.feature. They run the real daemon
// executor, push seed, fetch-based extraction and merge script, with a local
// directory standing in for each container. The @L1 steps drive the executor
// directly on a recorded attempt; the @L2 steps (monorepo_landing_daemon_test.go)
// start and resume runs on a real daemon.

func init() { registerScenarios(initMonorepoLandingCheckScenarios) }

// landingRun is one run: its selection, what its agent does and what came out.
type landingRun struct {
	attempt string
	agent   []func(ws string) error
	edited  []string // paths the agent is expected to land

	exec        *adaptgrpc.DaemonExecutor
	container   string
	ws          string
	result      domain.StepResult
	extractions int
	extractErr  error
}

type landingWorld struct {
	tmp, repo, base string
	nested          []adaptgrpc.ChildRepoSeed // nested repositories to seed
	runs            []*landingRun
	current         *landingRun // the run whose container is being driven
	pool            *docker.ContainerPool
	removed         map[string]bool
	outside         []string // paths changed outside the landable set
	store           *sqlite.Store

	daemon landingDaemon // the @L2 scenarios
}

func (w *landingWorld) git(dir string, args ...string) (string, error) {
	out, err := simgGit(dir, args...)
	return strings.TrimSpace(out), err
}

func writeIn(dir, rel, content string) error {
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func (w *landingWorld) monorepo(_, _, _, shared string) error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "landing-"); err != nil {
		return err
	}
	w.repo = filepath.Join(w.tmp, "project")
	if err := writeIn(w.repo, ".cloche/config.toml", landingConfig(shared, true)); err != nil {
		return err
	}
	for _, f := range []string{
		shared, "README.md", "services/billing/billing.go", "libs/money/money.go",
		"services/ledger/ledger.go", "services/ledger/old.go",
	} {
		if err := writeIn(w.repo, f, "base "+f+"\n"); err != nil {
			return err
		}
	}
	if err := writeIn(w.repo, ".gitignore", ".cloche/\n"); err != nil {
		return err
	}
	if err := w.commitAll(w.repo); err != nil {
		return err
	}
	return w.open()
}

// commitAll commits everything in dir, initialising it first.
func (w *landingWorld) commitAll(dir string) error {
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "commit.gpgsign", "false"},
		{"add", "-A"},
		{"commit", "-q", "-m", "base"},
	} {
		if _, err := w.git(dir, args...); err != nil {
			return err
		}
	}
	return nil
}

// open records the project's base commit and sets up what its runs share.
func (w *landingWorld) open() error {
	var err error
	if w.base, err = w.git(w.repo, "rev-parse", "HEAD"); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(filepath.Join(w.tmp, "cloche.db")); err != nil {
		return err
	}
	w.pool = docker.NewContainerPool(w)
	w.removed = map[string]bool{}
	return nil
}

// close ends a scenario's runs and removes its files.
func (w *landingWorld) close() {
	for _, r := range w.runs {
		r.exec.Close(true)
	}
	w.stopDaemon()
	if w.store != nil {
		w.store.Close()
	}
	if w.tmp != "" {
		os.RemoveAll(w.tmp)
	}
}

// addRun records an attempt selecting repos, as a run's start does, and the
// executor that runs it.
func (w *landingWorld) addRun(repos ...string) error {
	r := &landingRun{attempt: fmt.Sprintf("att%d", len(w.runs)+1)}
	if err := w.store.SaveAttempt(context.Background(), &domain.Attempt{
		ID: r.attempt, TaskID: "task-" + r.attempt, StartedAt: time.Now(), Result: domain.AttemptResultRunning,
		Repos: repos, PathSet: config.PathSetFor(w.repo, repos),
	}); err != nil {
		return err
	}
	r.exec = adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool:       w.pool,
		Store:      w.store,
		ProjectDir: w.repo,
		TaskID:     "task-" + r.attempt,
		AttemptID:  r.attempt,
		AllWFs: map[string]*domain.Workflow{"build": {
			Name:     "build",
			Location: domain.LocationContainer,
			Steps: map[string]*domain.Step{
				"work": {Name: "work", Type: domain.StepTypeScript, Results: []string{"success"}, Config: map[string]string{"run": "true"}},
			},
			Wiring:    []domain.Wire{{From: "work", Result: "success", To: domain.StepDone}},
			EntryStep: "work",
		}},
		ContainerSeed: adaptgrpc.RepoSeed{SHA: w.base, Branch: "main"},

		ContainerSeedChildren: w.nested,
		ExtractResults: func(ctx context.Context, opts docker.ExtractOptions) (docker.ExtractResult, error) {
			res, err := docker.ExtractFromLocalWorkspace(ctx, opts, r.ws)
			r.extractions++
			r.extractErr = err
			return res, err
		},
	})
	w.runs = append(w.runs, r)
	return nil
}

func (w *landingWorld) selectedFor(component string) error {
	w.daemon.component = component
	return w.addRun(component)
}

func (w *landingWorld) twoSelected(a, b string) error {
	if err := w.addRun(a); err != nil {
		return err
	}
	return w.addRun(b)
}

func (w *landingWorld) noPathSet() error { return w.addRun() }

// edit makes r's agent write rel.
func (r *landingRun) edit(rel string) {
	r.agent = append(r.agent, func(ws string) error { return writeIn(ws, rel, "agent "+rel+"\n") })
	r.edited = append(r.edited, rel)
}

// componentFile is the tracked source file of a component directory.
func componentFile(dir string) string { return dir + "/" + filepath.Base(dir) + ".go" }

func (w *landingWorld) editsUnderBoth(a, b string) error {
	w.runs[0].edit(componentFile(a))
	w.runs[0].edit(componentFile(b))
	return nil
}

func (w *landingWorld) editsUnder(dir string) error {
	w.runs[0].edit(componentFile(dir))
	return nil
}

func (w *landingWorld) editsFile(rel string) error {
	w.runs[0].edit(rel)
	return nil
}

func (w *landingWorld) newTopLevelDir(dir string) error {
	w.runs[0].edit(dir + "/notes.txt")
	return nil
}

// materializes runs git sparse-checkout add in the container. The seed leaves
// the blobs of other paths out, so the container is first given the host's
// objects, standing in for a container that has obtained them.
func (w *landingWorld) materializes(dir string) error {
	r := w.runs[0]
	r.agent = append(r.agent, func(ws string) error {
		if err := writeIn(ws, ".git/objects/info/alternates", filepath.Join(w.repo, ".git", "objects")+"\n"); err != nil {
			return err
		}
		if _, err := w.git(ws, "sparse-checkout", "add", dir); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(ws, componentFile(dir))); err != nil {
			return fmt.Errorf("sparse-checkout add did not materialize %s: %w", dir, err)
		}
		return nil
	})
	r.edit(componentFile(dir))
	return nil
}

// changesOutside adds, modifies and deletes outside billing's set: a new file
// in a new directory, a root file, and a committed deletion in another
// component, which leaves nothing in the working tree to find.
func (w *landingWorld) changesOutside() error {
	r := w.runs[0]
	w.outside = []string{"scratch/notes.txt", "README.md", "services/ledger/old.go"}
	r.agent = append(r.agent, func(ws string) error {
		if err := writeIn(ws, "scratch/notes.txt", "new\n"); err != nil {
			return err
		}
		if err := writeIn(ws, "README.md", "changed\n"); err != nil {
			return err
		}
		if _, err := w.git(ws, "rm", "-q", "--sparse", "services/ledger/old.go"); err != nil {
			return err
		}
		_, err := w.git(ws, "commit", "-q", "-m", "drop old ledger code")
		return err
	})
	return nil
}

func (w *landingWorld) editsAnywhere() error {
	for _, f := range []string{"README.md", "services/ledger/ledger.go", "scratch/notes.txt"} {
		w.runs[0].edit(f)
	}
	return nil
}

func (w *landingWorld) eachEditsOwn() error {
	w.runs[0].edit("services/billing/billing.go")
	w.runs[1].edit("services/ledger/ledger.go")
	return nil
}

// extract runs r's container workflow; the daemon extracts when it finishes.
func (w *landingWorld) extract(r *landingRun) error {
	w.current = r
	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	step := &domain.Step{
		Name: "build", Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
		Config: map[string]string{"workflow_name": "build"},
	}
	var err error
	if r.result, err = r.exec.Execute(engine.WithWorkflow(context.Background(), host), step); err != nil {
		return err
	}
	if r.extractions != 1 {
		return fmt.Errorf("%d extractions, want 1 (step result %q)", r.extractions, r.result.Result)
	}
	return nil
}

func (w *landingWorld) extractFirst() error { return w.extract(w.runs[0]) }

func (w *landingWorld) succeeds() error {
	r := w.runs[0]
	if r.extractErr != nil || r.result.Result != "success" {
		return fmt.Errorf("step result %q, extraction error: %v", r.result.Result, r.extractErr)
	}
	return nil
}

func branchOf(r *landingRun) string { return "cloche/" + r.attempt + "-_default" }

func (w *landingWorld) branchChangesExactly(want ...string) error {
	out, err := w.git(w.repo, "diff", "--name-only", w.base, branchOf(w.runs[0]))
	if err != nil {
		return err
	}
	got := strings.Fields(out)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		return fmt.Errorf("result branch changes %v, want %v", got, want)
	}
	return nil
}

func (w *landingWorld) changesBothOnly() error { return w.branchChangesExactly(w.runs[0].edited...) }

func (w *landingWorld) changesOnly(rel string) error { return w.branchChangesExactly(rel) }

// failsNaming checks the failed step, the typed error and the step log the user
// reads.
func (w *landingWorld) failsNaming(paths ...string) error {
	r := w.runs[0]
	var outside *docker.OutsideLandableError
	if !errors.As(r.extractErr, &outside) {
		return fmt.Errorf("extraction error = %v, want an outside-landable-paths failure", r.extractErr)
	}
	if r.result.Result != "fail" {
		return fmt.Errorf("step result = %q, want fail", r.result.Result)
	}
	log, err := os.ReadFile(filepath.Join(w.repo, ".cloche", "logs", "task-"+r.attempt, r.attempt, "build.log"))
	if err != nil {
		return err
	}
	for _, p := range paths {
		if !strings.Contains(string(log), p) {
			return fmt.Errorf("step log does not name %s: %s", p, log)
		}
	}
	return nil
}

func (w *landingWorld) failsNamingOne(path string) error { return w.failsNaming(path) }

func (w *landingWorld) failsNamingEvery() error { return w.failsNaming(w.outside...) }

func (w *landingWorld) doesNotNameInSet() error {
	for _, p := range w.runs[0].edited {
		if strings.Contains(w.runs[0].extractErr.Error(), p) {
			return fmt.Errorf("error names the in-set edit %s: %v", p, w.runs[0].extractErr)
		}
	}
	return nil
}

// containerKept ends the run as the daemon does and checks the container, with
// the agent's work, is still there.
func (w *landingWorld) containerKept() error {
	r := w.runs[0]
	r.exec.Close(true)
	if w.removed[r.container] {
		return fmt.Errorf("container %s was removed", r.container)
	}
	for _, p := range r.edited {
		if _, err := os.Stat(filepath.Join(r.ws, p)); err != nil {
			return fmt.Errorf("the container lost %s: %w", p, err)
		}
	}
	return nil
}

func (w *landingWorld) nothingPublished() error {
	tip, err := w.git(w.repo, "rev-parse", branchOf(w.runs[0]))
	if err != nil {
		return err
	}
	if tip != w.base {
		return fmt.Errorf("result branch moved to %s", tip)
	}
	return nil
}

func (w *landingWorld) everyEditLands() error {
	if err := w.succeeds(); err != nil {
		return err
	}
	return w.branchChangesExactly(w.runs[0].edited...)
}

// extractAndFinalizeBoth lands each run on main with the merge module's script.
func (w *landingWorld) extractAndFinalizeBoth() error {
	for _, r := range w.runs {
		if err := w.extract(r); err != nil {
			return err
		}
		if r.extractErr != nil {
			return r.extractErr
		}
	}
	merge := &gtmWorld{}
	if err := merge.reset(); err != nil {
		return err
	}
	defer os.RemoveAll(merge.root)
	for _, r := range w.runs {
		merge.repos = []*gtmRepo{{dir: w.repo, branch: branchOf(r)}}
		if err := merge.hostCallsMergeResult(); err != nil {
			return err
		}
		if merge.runErr != nil {
			return fmt.Errorf("finalizing %s: %v\n%s", r.attempt, merge.runErr, merge.outBuf)
		}
	}
	if merge.agentRuns != 0 {
		return fmt.Errorf("disjoint runs needed conflict resolution:\n%s", merge.outBuf)
	}
	return nil
}

func (w *landingWorld) mainContainsBoth() error {
	for _, r := range w.runs {
		for _, p := range r.edited {
			got, err := w.git(w.repo, "show", "main:"+p)
			if err != nil || got != "agent "+p {
				return fmt.Errorf("main:%s = %q (%v), want the agent's edit", p, got, err)
			}
		}
	}
	return nil
}

// ports.ContainerRuntime. Start seeds a directory the way the real runtime
// seeds /workspace, from the config the daemon built; the agent then works in it.
func (w *landingWorld) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	if w.daemon.srv != nil {
		return w.daemonStart(ctx, cfg)
	}
	r := w.current
	r.container = "landing-" + r.attempt
	r.ws = filepath.Join(w.tmp, r.container)
	if err := w.seed(ctx, r.ws, cfg); err != nil {
		return "", err
	}
	id := r.container
	w.serveAgent(id, func() string {
		for _, act := range r.agent {
			if err := act(r.ws); err != nil {
				fmt.Fprintln(os.Stderr, "landing agent:", err)
				return "fail"
			}
		}
		return "success"
	})
	return id, nil
}

func (w *landingWorld) seed(ctx context.Context, ws string, cfg ports.ContainerConfig) error {
	if cfg.SeedPush == nil {
		return errors.New("no seed")
	}
	if err := docker.SeedWorkspace(ctx, runBaseTransport{localSeedTransport{ws}}, *cfg.SeedPush, docker.SeedFilter(cfg)); err != nil {
		return err
	}
	for _, kv := range [][]string{{"user.name", "agent"}, {"user.email", "agent@example"}} {
		if _, err := w.git(ws, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

// serveAgent answers each step container id is sent with step's result.
func (w *landingWorld) serveAgent(id string, step func() string) {
	go w.pool.NotifyReadyWithStream(id, func(m *pb.DaemonMessage) error {
		es := m.GetExecuteStep()
		if es == nil {
			return nil
		}
		result := step()
		go w.pool.DeliverResult(id, &pb.StepResult{RequestId: es.RequestId, Result: result})
		return nil
	})
}

func (w *landingWorld) Remove(_ context.Context, id string) error {
	w.removed[id] = true
	return nil
}

func (w *landingWorld) Stop(context.Context, string) error                     { return nil }
func (w *landingWorld) CopyFrom(context.Context, string, string, string) error { return nil }
func (w *landingWorld) Logs(context.Context, string) (string, error)           { return "", nil }
func (w *landingWorld) AttachOutput(context.Context, string) (io.ReadCloser, error) {
	return nil, nil
}

func (w *landingWorld) Wait(ctx context.Context, _ string) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

func (w *landingWorld) Inspect(context.Context, string) (*ports.ContainerStatus, error) {
	return &ports.ContainerStatus{Running: true}, nil
}

func (w *landingWorld) Attach(context.Context, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("not supported")
}

func initMonorepoLandingCheckScenarios(ctx *godog.ScenarioContext) {
	w := &landingWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = landingWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		w.close()
		return c, nil
	})

	ctx.Step(`^a monorepo with components "([^"]*)" depending on "([^"]*)", "([^"]*)", and shared path "([^"]*)"$`, w.monorepo)
	ctx.Step(`^a subset run selected for "([^"]*)"$`, w.selectedFor)
	ctx.Step(`^the agent edits a file under "([^"]*)" and a file under "([^"]*)"$`, w.editsUnderBoth)
	ctx.Step(`^the subset run is extracted$`, w.extractFirst)
	ctx.Step(`^extraction succeeds$`, w.succeeds)
	ctx.Step(`^the result branch changes both files and nothing else$`, w.changesBothOnly)
	ctx.Step(`^the agent edits "([^"]*)"$`, w.editsFile)
	ctx.Step(`^the result branch changes "([^"]*)" and nothing else$`, w.changesOnly)
	ctx.Step(`^the agent creates a file under a new top\-level directory "([^"]*)"$`, w.newTopLevelDir)
	ctx.Step(`^extraction fails with an error naming "([^"]*)"$`, w.failsNamingOne)
	ctx.Step(`^the run's container is kept$`, w.containerKept)
	ctx.Step(`^nothing is published on the result branch$`, w.nothingPublished)
	ctx.Step(`^the agent materializes "([^"]*)" with git sparse\-checkout add and edits a file in it$`, w.materializes)
	ctx.Step(`^the agent edits a file under "([^"]*)"$`, w.editsUnder)
	ctx.Step(`^the agent also adds, modifies and deletes files outside the landable set$`, w.changesOutside)
	ctx.Step(`^extraction fails with an error naming every added, modified and deleted outside path$`, w.failsNamingEvery)
	ctx.Step(`^the error does not name the in\-set edit$`, w.doesNotNameInSet)
	ctx.Step(`^a run on a repository with no path set$`, w.noPathSet)
	ctx.Step(`^the agent edits files anywhere in the repository$`, w.editsAnywhere)
	ctx.Step(`^the run is extracted$`, w.extractFirst)
	ctx.Step(`^extraction succeeds and every edit lands$`, w.everyEditLands)
	ctx.Step(`^a subset run selected for "([^"]*)" and another selected for "([^"]*)"$`, w.twoSelected)
	ctx.Step(`^each agent edits a file in its own component$`, w.eachEditsOwn)
	ctx.Step(`^both runs are extracted and finalized one after the other$`, w.extractAndFinalizeBoth)
	ctx.Step(`^main contains both edits$`, w.mainContainsBoth)

	initLandingDaemonSteps(ctx, w)
}
