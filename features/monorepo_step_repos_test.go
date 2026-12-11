package features_test

// Step definitions for monorepo_step_repos.feature (wrapped_cloche-hjr). The
// L1 steps parse real .cloche files and run them through the real daemon
// executor, engine, container pool and push seed, with a local directory
// standing in for each container (landingWorld). The L2 steps are in
// monorepo_step_repos_seeding_test.go.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/docker"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/config"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/engine"
	"github.com/swordsmanluke/cloche/internal/ports"
)

func init() { registerScenarios(initMonorepoStepReposScenarios) }

const stepReposConfig = `[intent]
scan_after_tasks = false

[[repositories]]
name = "mono"
path = "."
shared = ["go.mod"]

[[components]]
name = "billing"
repo = "mono"
paths = ["services/billing"]
depends_on = ["money-lib"]

[[components]]
name = "money-lib"
repo = "mono"
paths = ["libs/money"]

[[components]]
name = "ledger"
repo = "mono"
paths = ["services/ledger"]
`

// stepReposFiles is everything the monorepo tracks. go.mod is its only root
// file, as cone-mode checkout holds those in every container.
var stepReposFiles = []string{
	"docs/outside.md", "go.mod", "libs/money/money.go",
	"services/billing/billing.go", "services/ledger/ledger.go", "services/ledger/old.go",
}

// stepReposPaths is each unit's tracked paths.
var stepReposPaths = map[string]string{
	"billing": "services/billing", "money-lib": "libs/money", "ledger": "services/ledger", "go.mod": "go.mod",
}

// stepReposContainer is one started container.
type stepReposContainer struct {
	files []string
	env   map[string]string
}

type stepReposWorld struct {
	*landingWorld

	attemptSelection []string
	checkRepos       []string // the check step's list; nil for none
	twoSteps         []string // the lists of the two same-container-id steps
	containerStep    []string // a list on a step of a container workflow

	started    []stepReposContainer
	byRepos    map[string]stepReposContainer
	validation string
	invalid    bool
	run        *domain.Run
	failStep   string

	seeding stepSeeding // the @L2 scenarios
}

// Start seeds a directory as the real runtime seeds /workspace and records
// what it holds.
func (w *stepReposWorld) Start(ctx context.Context, cfg ports.ContainerConfig) (string, error) {
	if w.daemon.srv != nil {
		return w.startSeeded(ctx, cfg)
	}
	id := fmt.Sprintf("steprepos%d", len(w.started)+1)
	ws := filepath.Join(w.tmp, id)
	if err := w.seed(ctx, ws, cfg); err != nil {
		return "", err
	}
	files, err := workingFiles(ws)
	if err != nil {
		return "", err
	}
	slices.Sort(files)
	env := map[string]string{}
	for _, kv := range cfg.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	w.started = append(w.started, stepReposContainer{files: files, env: env})
	w.serveAgent(id, func() string { return "success" })
	return id, nil
}

func (w *stepReposWorld) monorepo(_, _, _, _, _ string) error {
	var err error
	if w.tmp, err = os.MkdirTemp("", "steprepos-"); err != nil {
		return err
	}
	w.repo = filepath.Join(w.tmp, "project")
	if _, err = w.git(w.tmp, "init", "-q", "-b", "main", w.repo); err != nil {
		return err
	}
	if _, err = w.git(w.repo, "config", "commit.gpgsign", "false"); err != nil {
		return err
	}
	for _, f := range stepReposFiles {
		if err := writeIn(w.repo, f, "base "+f+"\n"); err != nil {
			return err
		}
	}
	if err := writeIn(w.repo, ".git/info/exclude", ".cloche/\n"); err != nil {
		return err
	}
	if err := writeIn(w.repo, ".cloche/config.toml", stepReposConfig); err != nil {
		return err
	}
	if err := w.commit("base"); err != nil {
		return err
	}
	if w.store, err = sqlite.NewStore(filepath.Join(w.tmp, "cloche.db")); err != nil {
		return err
	}
	w.pool = docker.NewContainerPool(w)
	w.removed = map[string]bool{}
	return nil
}

func (w *stepReposWorld) commit(msg string) error {
	if _, err := w.git(w.repo, "add", "-A"); err != nil {
		return err
	}
	if _, err := w.git(w.repo, "commit", "-q", "-m", msg); err != nil {
		return err
	}
	var err error
	w.base, err = w.git(w.repo, "rev-parse", "HEAD")
	return err
}

func reposLine(repos []string) string {
	if repos == nil {
		return ""
	}
	return fmt.Sprintf("    repos         = [\"%s\"]\n", strings.Join(repos, `", "`))
}

func dispatchStep(name, workflow string, repos []string) string {
	return fmt.Sprintf("  step %s {\n    workflow_name = %q\n%s    results       = [success, fail]\n  }\n", name, workflow, reposLine(repos))
}

// containerWorkflow is a one-step workflow in the container id "shared".
func containerWorkflow(name string) string {
	return fmt.Sprintf("workflow %s {\n  container {\n    id = \"shared\"\n  }\n"+
		"  step work {\n    run     = \"true\"\n    results = [success, fail]\n  }\n"+
		"  work:success -> done\n  work:fail -> abort\n}\n", name)
}

// writeWorkflows writes the project's workflow files from the scenario so far.
func (w *stepReposWorld) writeWorkflows() error {
	host := "workflow main {\n  host {}\n" +
		dispatchStep("develop", "develop", nil) + dispatchStep("check", "check", w.checkRepos) +
		"  step merge {\n    run     = \"true\"\n    results = [success, fail]\n  }\n" +
		"  develop:success -> check\n  develop:fail -> abort\n  check:success -> merge\n  check:fail -> abort\n" +
		"  merge:success -> done\n  merge:fail -> abort\n}\n"
	files := map[string]string{"main": host, "develop": containerWorkflow("develop"), "check": containerWorkflow("check")}
	if w.containerStep != nil {
		files["nested"] = "workflow nested {\n" + dispatchStep("inner", "check", w.containerStep) +
			"  inner:success -> abort\n  inner:fail -> done\n}\n"
	}
	for name, src := range files {
		if err := writeIn(w.repo, ".cloche/"+name+".cloche", src); err != nil {
			return err
		}
	}
	return nil
}

// executor records the attempt and returns the executor that runs it.
func (w *stepReposWorld) executor() (*adaptgrpc.DaemonExecutor, error) {
	if err := w.writeWorkflows(); err != nil {
		return nil, err
	}
	all := map[string]*domain.Workflow{}
	paths, err := filepath.Glob(filepath.Join(w.repo, ".cloche", "*.cloche"))
	if err != nil {
		return nil, err
	}
	for _, p := range paths {
		wfs, err := parseWorkflowFile(p)
		if err != nil {
			return nil, err
		}
		for name, wf := range wfs {
			all[name] = wf
		}
	}
	if err := w.store.SaveAttempt(context.Background(), &domain.Attempt{
		ID: "att1", TaskID: "task1", StartedAt: time.Now(), Result: domain.AttemptResultRunning,
		Repos: w.attemptSelection, PathSet: config.PathSetFor(w.repo, w.attemptSelection),
	}); err != nil {
		return nil, err
	}
	return adaptgrpc.NewDaemonExecutor(adaptgrpc.DaemonExecutorConfig{
		Pool: w.pool, Store: w.store, ProjectDir: w.repo, TaskID: "task1", AttemptID: "att1", AllWFs: all,
		ContainerSeed: adaptgrpc.RepoSeed{SHA: w.base, Branch: "main"},
		ExtractResults: func(context.Context, docker.ExtractOptions) (docker.ExtractResult, error) {
			return docker.ExtractResult{}, nil
		},
	}), nil
}

func parseWorkflowFile(path string) (map[string]*domain.Workflow, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	wfs, err := dsl.ParseAll(string(src))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return wfs, nil
}

// dispatch runs a host-workflow step on exec.
func dispatch(exec *adaptgrpc.DaemonExecutor, name, workflow string, repos []string) error {
	step := &domain.Step{
		Name: name, Type: domain.StepTypeWorkflow, Results: []string{"success", "fail"},
		Config: map[string]string{"workflow_name": workflow}, Repos: repos,
	}
	host := &domain.Workflow{Name: "main", Location: domain.LocationHost}
	res, err := exec.Execute(engine.WithWorkflow(context.Background(), host), step)
	if err == nil && res.Result != "success" {
		err = fmt.Errorf("step %s ended in %q", name, res.Result)
	}
	return err
}

func (w *stepReposWorld) hostWorkflow(_, _, _ string) error { return w.writeWorkflows() }

func (w *stepReposWorld) startedWithSelection(name string) error {
	w.attemptSelection = []string{name}
	return nil
}

func (w *stepReposWorld) declaresRepos(_, list string) error {
	w.checkRepos = strings.Split(list, ", ")
	return w.writeWorkflows()
}

func (w *stepReposWorld) declaresNoRepos(_ string) error {
	w.checkRepos = nil
	return w.writeWorkflows()
}

// stepDispatched dispatches the step as the parsed host workflow has it.
func (w *stepReposWorld) stepDispatched(name string) error {
	exec, err := w.executor()
	if err != nil {
		return err
	}
	wfs, err := parseWorkflowFile(filepath.Join(w.repo, ".cloche", "main.cloche"))
	if err != nil {
		return err
	}
	return dispatch(exec, name, name, wfs["main"].Steps[name].Repos)
}

func (w *stepReposWorld) onlyContainer() (stepReposContainer, error) {
	if len(w.started) != 1 {
		return stepReposContainer{}, fmt.Errorf("%d containers started, want 1", len(w.started))
	}
	return w.started[0], nil
}

// holds checks c's tree is exactly the tracked files of units.
func holds(c stepReposContainer, units ...string) error {
	var want []string
	for _, f := range stepReposFiles {
		for _, u := range units {
			if p := stepReposPaths[u]; f == p || strings.HasPrefix(f, p+"/") {
				want = append(want, f)
			}
		}
	}
	if !slices.Equal(c.files, want) {
		return fmt.Errorf("container holds %v, want %v", c.files, want)
	}
	return nil
}

func (w *stepReposWorld) treeHoldsTwo(a, b string) error {
	c, err := w.onlyContainer()
	if err != nil {
		return err
	}
	return holds(c, a, b)
}

func (w *stepReposWorld) treeHoldsThree(a, b, d string) error {
	c, err := w.onlyContainer()
	if err != nil {
		return err
	}
	return holds(c, a, b, d)
}

func (w *stepReposWorld) envRepos(want string) error {
	c, err := w.onlyContainer()
	if err != nil {
		return err
	}
	if got := c.env[domain.ReposEnvVar]; got != want {
		return fmt.Errorf("CLOCHE_REPOS = %q, want %q", got, want)
	}
	return nil
}

func (w *stepReposWorld) envSubsetPaths(a, b string) error {
	c, err := w.onlyContainer()
	if err != nil {
		return err
	}
	got := strings.Split(c.env[domain.SubsetPathsEnvVar], ",")
	want := []string{stepReposPaths[a], stepReposPaths[b]}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		return fmt.Errorf("CLOCHE_SUBSET_PATHS = %v, want %v", got, want)
	}
	return nil
}

func (w *stepReposWorld) sameContainerID(a, b string) error {
	w.twoSteps = []string{a, b}
	return nil
}

func (w *stepReposWorld) bothDispatched() error {
	exec, err := w.executor()
	if err != nil {
		return err
	}
	w.byRepos = map[string]stepReposContainer{}
	for i, repos := range w.twoSteps {
		before := len(w.started)
		if err := dispatch(exec, fmt.Sprintf("step%d", i+1), "check", []string{repos}); err != nil {
			return err
		}
		if len(w.started) == before+1 {
			w.byRepos[repos] = w.started[before]
		}
	}
	return nil
}

func (w *stepReposWorld) ownContainers() error {
	if len(w.byRepos) != len(w.twoSteps) {
		return fmt.Errorf("%d containers for %d steps", len(w.byRepos), len(w.twoSteps))
	}
	return nil
}

func (w *stepReposWorld) treeLacks(repos, dir string) error {
	for _, f := range w.byRepos[repos].files {
		if strings.HasPrefix(f, dir+"/") {
			return fmt.Errorf("the %s step holds %s", repos, f)
		}
	}
	return nil
}

func (w *stepReposWorld) treeWhole(repos string) error {
	if got := w.byRepos[repos].files; !slices.Equal(got, stepReposFiles) {
		return fmt.Errorf("the %s step holds %v, want %v", repos, got, stepReposFiles)
	}
	return nil
}

func (w *stepReposWorld) noSubsetPaths(repos string) error {
	if v, ok := w.byRepos[repos].env[domain.SubsetPathsEnvVar]; ok {
		return fmt.Errorf("the %s step has CLOCHE_SUBSET_PATHS=%q", repos, v)
	}
	return nil
}

func (w *stepReposWorld) validate() error {
	if err := w.writeWorkflows(); err != nil {
		return err
	}
	cli := baseBranchWorld{dir: w.tmp, project: w.repo}
	out, err := cli.cloche("validate")
	w.validation, w.invalid = out, err != nil
	if err != nil {
		w.validation = err.Error()
	}
	return nil
}

func (w *stepReposWorld) validationSucceeds() error {
	if w.invalid {
		return fmt.Errorf("validation failed: %s", w.validation)
	}
	return nil
}

func (w *stepReposWorld) validationFails(message string) error {
	if !w.invalid || !strings.Contains(w.validation, message) {
		return fmt.Errorf("want a validation failure mentioning %q, got: %s", message, w.validation)
	}
	return nil
}

func (w *stepReposWorld) hostStepWithRepos(list string) error {
	w.checkRepos = []string{list}
	return nil
}

func (w *stepReposWorld) containerStepWithRepos(list string) error {
	w.containerStep = []string{list}
	return nil
}

func (w *stepReposWorld) namesUnknown(name string) error {
	w.checkRepos, w.failStep = []string{name}, "check"
	return nil
}

func (w *stepReposWorld) baseLacksComponent(name string) error {
	w.checkRepos, w.failStep = []string{name}, "check"
	if _, err := w.git(w.repo, "rm", "-q", "-r", stepReposPaths[name]); err != nil {
		return err
	}
	return w.commit("drop " + name)
}

func (w *stepReposWorld) insideContainerWorkflow() error {
	w.containerStep, w.failStep = []string{"billing"}, "inner"
	return nil
}

// dispatchedUnvalidated runs the step in a workflow whose success wire aborts
// and whose fail wire finishes, so the run's state shows which was taken.
func (w *stepReposWorld) dispatchedUnvalidated() error {
	exec, err := w.executor()
	if err != nil {
		return err
	}
	file, name := "nested", "nested"
	if w.failStep == "check" {
		src := "workflow probe {\n  host {}\n" + dispatchStep("check", "check", w.checkRepos) +
			"  check:success -> abort\n  check:fail -> done\n}\n"
		file, name = "probe", "probe"
		if err := writeIn(w.repo, ".cloche/probe.cloche", src); err != nil {
			return err
		}
	}
	wfs, err := parseWorkflowFile(filepath.Join(w.repo, ".cloche", file+".cloche"))
	if err != nil {
		return err
	}
	w.run, err = engine.New(exec).Run(context.Background(), wfs[name])
	return err
}

func (w *stepReposWorld) endsInWiring(_, message string) error {
	if w.run.State != domain.RunStateSucceeded {
		return fmt.Errorf("run is %s: the step did not take its fail wiring", w.run.State)
	}
	log, err := os.ReadFile(filepath.Join(w.repo, ".cloche", "logs", "task1", "att1", w.failStep+".log"))
	if err != nil {
		return err
	}
	reason, _, err := w.store.GetContextKey(context.Background(), "task1", "att1", "", domain.RepoErrorKey)
	if err != nil {
		return err
	}
	if !strings.Contains(string(log), message) || !strings.Contains(reason, message) {
		return fmt.Errorf("want %q in the step log (%s) and repo_error (%s)", message, log, reason)
	}
	return nil
}

func (w *stepReposWorld) noContainer() error {
	if len(w.started) != 0 {
		return fmt.Errorf("%d containers started", len(w.started))
	}
	return nil
}

func initMonorepoStepReposScenarios(ctx *godog.ScenarioContext) {
	w := &stepReposWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = stepReposWorld{landingWorld: &landingWorld{}}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.landingWorld != nil && w.tmp != "" {
			w.stopDaemon()
			if w.store != nil {
				w.store.Close()
			}
			os.RemoveAll(w.tmp)
		}
		return c, nil
	})

	ctx.Step(`^a step-repos monorepo "([^"]*)" where "([^"]*)" depends on "([^"]*)", beside "([^"]*)", sharing "([^"]*)"$`, w.monorepo)
	ctx.Step(`^a host workflow that runs "([^"]*)", then a "([^"]*)" workflow step, then "([^"]*)"$`, w.hostWorkflow)
	ctx.Step(`^the attempt was started with the repos selection "([^"]*)" for step-repos$`, w.startedWithSelection)
	ctx.Step(`^the "([^"]*)" step declares repos "([^"]*)"$`, w.declaresRepos)
	ctx.Step(`^the "([^"]*)" step is dispatched$`, w.stepDispatched)
	ctx.Step(`^the check container's tree holds exactly the paths of "([^"]*)" and "([^"]*)"$`, w.treeHoldsTwo)
	ctx.Step(`^the check container's CLOCHE_REPOS is "([^"]*)"$`, w.envRepos)
	ctx.Step(`^the check container's CLOCHE_SUBSET_PATHS lists the paths of "([^"]*)" and "([^"]*)"$`, w.envSubsetPaths)
	ctx.Step(`^two workflow steps naming the same container id, one with repos "([^"]*)" and one with repos "([^"]*)"$`, w.sameContainerID)
	ctx.Step(`^both steps are dispatched$`, w.bothDispatched)
	ctx.Step(`^each step runs in its own container$`, w.ownContainers)
	ctx.Step(`^the "([^"]*)" step's tree does not hold "([^"]*)"$`, w.treeLacks)
	ctx.Step(`^the "([^"]*)" step's tree holds the whole repository$`, w.treeWhole)
	ctx.Step(`^the "([^"]*)" step has no CLOCHE_SUBSET_PATHS$`, w.noSubsetPaths)
	ctx.Step(`^the "([^"]*)" step declares no repos$`, w.declaresNoRepos)
	ctx.Step(`^the check container's tree holds exactly the paths of "([^"]*)", "([^"]*)" and "([^"]*)"$`, w.treeHoldsThree)
	ctx.Step(`^the user validates the step-repos project$`, w.validate)
	ctx.Step(`^step-repos validation succeeds$`, w.validationSucceeds)
	ctx.Step(`^a step-repos project with a host workflow step with repos "([^"]*)"$`, w.hostStepWithRepos)
	ctx.Step(`^a step-repos project with a container workflow step with repos "([^"]*)"$`, w.containerStepWithRepos)
	ctx.Step(`^step-repos validation fails mentioning "([^"]*)"$`, w.validationFails)
	ctx.Step(`^a dispatch where the step names the unknown repository "([^"]*)"$`, w.namesUnknown)
	ctx.Step(`^a dispatch where the base commit has no path for component "([^"]*)"$`, w.baseLacksComponent)
	ctx.Step(`^a dispatch where the step with repos sits inside a container workflow$`, w.insideContainerWorkflow)
	ctx.Step(`^the step with repos is dispatched without validating first$`, w.dispatchedUnvalidated)
	ctx.Step(`^the step ends in its "([^"]*)" wiring with an error mentioning "([^"]*)"$`, w.endsInWiring)
	ctx.Step(`^no container is started for that step$`, w.noContainer)

	initStepReposSeedingSteps(ctx, w)
}
