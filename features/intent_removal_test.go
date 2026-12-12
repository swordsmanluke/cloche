package features_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/adapters/agents/prompt"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
	"github.com/swordsmanluke/cloche/internal/domain"
)

func init() { registerScenarios(initIntentRemovalScenarios) }

const (
	irProject = "irproj"
	irTask    = "ir-task-1"
	// irRequirement is the body of a leftover requirement file, and of a stale
	// injected block, that must never reach an agent prompt.
	irRequirement = "Never bump the major version unless explicitly told to."
)

// intentRemovalWorld is the state of one scenario of intent_removal.feature.
type intentRemovalWorld struct {
	dir    string // a project directory for the CLI scenarios
	home   string
	output string
	failed bool

	d      *systemtest.Daemon
	server *httptest.Server
	status []int

	prompt string
}

// irStaleKV answers the key an old daemon seeded the requirements block under.
type irStaleKV struct{ block string }

func (k irStaleKV) Get(_ context.Context, key string) (string, bool, error) {
	if key == "intent" {
		return k.block, true, nil
	}
	return "", false, nil
}

func (w *intentRemovalWorld) cleanup() {
	if w.server != nil {
		w.server.Close()
	}
	if w.d != nil {
		w.d.Close()
	}
	for _, d := range []string{w.dir, w.home} {
		if d != "" {
			os.RemoveAll(d)
		}
	}
	*w = intentRemovalWorld{}
}

func (w *intentRemovalWorld) project() error {
	if w.dir != "" {
		return nil
	}
	var err error
	if w.dir, err = os.MkdirTemp("", "intent-removal-"); err != nil {
		return err
	}
	w.home, err = os.MkdirTemp("", "intent-removal-home-")
	return err
}

func (w *intentRemovalWorld) write(rel, content string) error {
	if err := w.project(); err != nil {
		return err
	}
	full := filepath.Join(w.dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), 0o644)
}

// cloche runs the real binary in the scenario's project; no daemon is reachable.
func (w *intentRemovalWorld) cloche(args ...string) error {
	if err := w.project(); err != nil {
		return err
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR=127.0.0.1:1", "NO_COLOR=1", "HOME="+w.home)
	out, err := cmd.CombinedOutput()
	w.output, w.failed = string(out), err != nil
	return nil
}

func (w *intentRemovalWorld) userRuns(command string) error {
	return w.cloche(strings.Fields(command)[1:]...)
}

func (w *intentRemovalWorld) unknownCommand() error {
	if !w.failed || !strings.Contains(w.output, "unknown command") {
		return fmt.Errorf("expected an unknown-command failure, failed=%v:\n%s", w.failed, w.output)
	}
	return nil
}

func (w *intentRemovalWorld) helpLacks(word string) error {
	if err := w.cloche("help"); err != nil {
		return err
	}
	if strings.Contains(strings.ToLower(w.output), word) {
		return fmt.Errorf("cloche help mentions %q:\n%s", word, w.output)
	}
	return nil
}

func (w *intentRemovalWorld) freshProject() error {
	if err := w.project(); err != nil {
		return err
	}
	if err := w.cloche("init"); err != nil {
		return err
	}
	if w.failed {
		return fmt.Errorf("cloche init failed:\n%s", w.output)
	}
	return nil
}

func (w *intentRemovalWorld) listBuiltins() error { return w.cloche("workflow") }

func (w *intentRemovalWorld) notListed(name string) error {
	if strings.Contains(w.output, name) {
		return fmt.Errorf("%q is listed:\n%s", name, w.output)
	}
	return nil
}

func (w *intentRemovalWorld) listed(name string) error {
	if !strings.Contains(w.output, name) {
		return fmt.Errorf("%q is not listed:\n%s", name, w.output)
	}
	return nil
}

// leftoverStore writes a requirement file as an old project would have it.
func (w *intentRemovalWorld) leftoverStore(dir string) error {
	return w.write(filepath.Join(strings.Trim(dir, "/"), "requirements", "req-0001.md"),
		"---\nid: req-0001\nstatus: active\n---\n"+irRequirement+"\n")
}

func (w *intentRemovalWorld) agentStepRuns() error {
	step := &domain.Step{Name: "implement", Config: map[string]string{"prompt": "Implement the feature.\n"}, Results: []string{"success", "fail"}}
	a := &prompt.Adapter{KV: irStaleKV{block: "## Standing project requirements\n\n- " + irRequirement}}
	var err error
	w.prompt, err = a.AssemblePrompt(context.Background(), step, w.dir, "nonce")
	return err
}

func (w *intentRemovalWorld) promptClean() error {
	if strings.Contains(w.prompt, "Standing project requirements") || strings.Contains(w.prompt, irRequirement) {
		return fmt.Errorf("the prompt carries a requirements block:\n%s", w.prompt)
	}
	return nil
}

func (w *intentRemovalWorld) configWith(table string) error {
	return w.write(".cloche/config.toml", "active = true\n\n"+table+"\nembedder = \"onnx\"\nscan_after_tasks = true\ntoken_budget = 500\ninject = \"off\"\n")
}

func (w *intentRemovalWorld) simpleWorkflow(extra string) string {
	return "workflow main {\n  host {}\n" + extra + "  step work {\n    run = \"true\"\n    results = [success, fail]\n  }\n  work:success -> done\n  work:fail -> abort\n}\n"
}

func (w *intentRemovalWorld) projectWithWorkflow() error {
	return w.write(".cloche/host.cloche", w.simpleWorkflow(""))
}

func (w *intentRemovalWorld) workflowWithKey(key string) error {
	return w.write(".cloche/host.cloche", w.simpleWorkflow("  "+key+" = false\n"))
}

func (w *intentRemovalWorld) validationClean() error {
	if w.failed || strings.Contains(strings.ToLower(w.output), "intent") {
		return fmt.Errorf("validation failed or mentions intent (failed=%v):\n%s", w.failed, w.output)
	}
	return nil
}

func (w *intentRemovalWorld) validationNotFailedByKey() error {
	if w.failed || strings.Contains(w.output, "intent_tracking") {
		return fmt.Errorf("validation rejected the key (failed=%v):\n%s", w.failed, w.output)
	}
	return nil
}

func (w *intentRemovalWorld) doctorNoIntent() error {
	if strings.Contains(strings.ToLower(w.output), "intent") {
		return fmt.Errorf("cloche doctor mentions the intent store:\n%s", w.output)
	}
	return nil
}

func (w *intentRemovalWorld) startDaemon(withProject bool) error {
	var err error
	if w.d, err = systemtest.New(web.DaemonInfo{Version: "v0.0.0", Addr: "localhost:8080"}); err != nil {
		return err
	}
	if withProject {
		if err = w.d.AddProject(systemtest.Project{Name: irProject, Tasks: []string{irTask}}); err != nil {
			return err
		}
	}
	w.server = httptest.NewServer(w.d.Handler)
	return nil
}

func (w *intentRemovalWorld) daemonRunning() error { return w.startDaemon(true) }

func (w *intentRemovalWorld) daemonWithScanSetting(key string) error {
	if err := w.startDaemon(true); err != nil {
		return err
	}
	cfg := filepath.Join(w.d.Dir(irProject), ".cloche", "config.toml")
	return os.WriteFile(cfg, []byte("[intent]\n"+key+" = true\n"), 0o644)
}

// taskCompletes runs the project's loop until the task's attempt succeeds.
func (w *intentRemovalWorld) taskCompletes() error {
	if err := w.d.StartLoop(irProject); err != nil {
		return err
	}
	if err := w.d.Release(irProject); err != nil {
		return err
	}
	return w.d.WaitAttempt(irTask, domain.AttemptResultSucceeded)
}

func (w *intentRemovalWorld) noScanRun() error {
	runs, err := w.d.Store.ListRunsByProject(context.Background(), w.d.Dir(irProject), time.Time{})
	if err != nil {
		return err
	}
	for _, r := range runs {
		if strings.HasPrefix(r.WorkflowName, "intent") {
			return fmt.Errorf("run %s of workflow %q was started", r.ID, r.WorkflowName)
		}
	}
	return nil
}

func (w *intentRemovalWorld) requestRoutes() error {
	for _, path := range []string{
		"/api/projects/" + irProject + "/intent/requirements",
		"/api/projects/" + irProject + "/intent/domains",
		"/api/projects/" + irProject + "/requirements",
		"/api/intent",
		"/api/requirements",
	} {
		resp, err := http.Get(w.server.URL + path)
		if err != nil {
			return err
		}
		resp.Body.Close()
		w.status = append(w.status, resp.StatusCode)
	}
	return nil
}

func (w *intentRemovalWorld) notFound() error {
	for _, s := range w.status {
		if s != http.StatusNotFound {
			return fmt.Errorf("a route answered %d, want 404 (all: %v)", s, w.status)
		}
	}
	return nil
}

var (
	irScanned []string
	irScanErr error
)

func (w *intentRemovalWorld) searchTracked() error {
	irScanned, irScanErr = trackedFiles()
	return irScanErr
}

func (w *intentRemovalWorld) nothingRemains() error {
	root := removalRepoRoot()
	for _, f := range irScanned {
		switch {
		case strings.HasPrefix(f, "internal/intent/"), strings.HasPrefix(f, "cmd/cloche/intent"):
			return fmt.Errorf("%s still exists", f)
		}
		if strings.HasSuffix(f, ".go") && !strings.HasPrefix(f, "features/") {
			data, err := os.ReadFile(filepath.Join(root, f))
			if err != nil {
				return err
			}
			if strings.Contains(string(data), "cloche/internal/intent") || strings.Contains(string(data), "onnxruntime") {
				return fmt.Errorf("%s still imports the intent packages or onnxruntime", f)
			}
		}
	}
	for _, f := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "onnxruntime") {
			return fmt.Errorf("%s still names onnxruntime", f)
		}
	}
	main, err := os.ReadFile(filepath.Join(root, "cmd/cloche/main.go"))
	if err != nil {
		return err
	}
	if strings.Contains(string(main), `case "intent"`) {
		return fmt.Errorf("cmd/cloche/main.go still dispatches the intent command")
	}
	return nil
}

func (w *intentRemovalWorld) noIntentDoc() error {
	for _, f := range irScanned {
		if f == "docs/intent.md" {
			return fmt.Errorf("docs/intent.md still exists")
		}
	}
	return nil
}

func (w *intentRemovalWorld) simpleProject() error { return w.startDaemon(true) }

func (w *intentRemovalWorld) runWorkflow() error { return w.taskCompletes() }

func (w *intentRemovalWorld) runSucceeded() error {
	attempts, err := w.d.Store.ListAttempts(context.Background(), irTask)
	if err != nil {
		return err
	}
	if len(attempts) == 0 || attempts[0].Result != domain.AttemptResultSucceeded {
		return fmt.Errorf("the run did not succeed: %+v", attempts)
	}
	return nil
}

func initIntentRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &intentRemovalWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.cleanup()
		return c, nil
	})

	ctx.Step(`^the intent-removal user runs "([^"]*)"$`, w.userRuns)
	ctx.Step(`^the intent-removal command fails as an unknown command$`, w.unknownCommand)
	ctx.Step(`^the intent-removal help does not mention "([^"]*)"$`, w.helpLacks)
	ctx.Step(`^an intent-removal freshly initialised project$`, w.freshProject)
	ctx.Step(`^the intent-removal user lists the built-in workflows$`, w.listBuiltins)
	ctx.Step(`^intent-removal "([^"]*)" is not listed$`, w.notListed)
	ctx.Step(`^intent-removal "([^"]*)" is still listed$`, w.listed)
	ctx.Step(`^an intent-removal project that still has an "([^"]*)" directory with requirements$`, w.leftoverStore)
	ctx.Step(`^an intent-removal agent step runs$`, w.agentStepRuns)
	ctx.Step(`^the intent-removal prompt sent to the agent contains no requirements block$`, w.promptClean)
	ctx.Step(`^an intent-removal project whose config contains an "([^"]*)" table$`, func(table string) error {
		if err := w.projectWithWorkflow(); err != nil {
			return err
		}
		return w.configWith(table)
	})
	ctx.Step(`^intent-removal validation succeeds without any intent warning$`, w.validationClean)
	ctx.Step(`^an intent-removal workflow that sets "([^"]*)"$`, w.workflowWithKey)
	ctx.Step(`^intent-removal validation does not fail because of the key$`, w.validationNotFailedByKey)
	ctx.Step(`^the intent-removal daemon is running with a project that previously set "([^"]*)"$`, w.daemonWithScanSetting)
	ctx.Step(`^an intent-removal task completes$`, w.taskCompletes)
	ctx.Step(`^intent-removal shows no intent scan workflow run is started$`, w.noScanRun)
	ctx.Step(`^an intent-removal project with a leftover "([^"]*)" directory$`, func(dir string) error {
		if err := w.projectWithWorkflow(); err != nil {
			return err
		}
		return w.leftoverStore(dir)
	})
	ctx.Step(`^the intent-removal output has no intent-store check$`, w.doctorNoIntent)
	ctx.Step(`^the intent-removal daemon is running$`, w.daemonRunning)
	ctx.Step(`^an intent-removal client requests the intent or requirements API routes$`, w.requestRoutes)
	ctx.Step(`^the intent-removal daemon reports them as not found$`, w.notFound)
	ctx.Step(`^the intent-removal tracked source files are searched$`, w.searchTracked)
	ctx.Step(`^intent-removal finds no intent package, intent command or onnxruntime dependency remains$`, w.nothingRemains)
	ctx.Step(`^intent-removal finds no docs/intent.md$`, w.noIntentDoc)
	ctx.Step(`^an intent-removal project with a simple workflow$`, w.simpleProject)
	ctx.Step(`^the intent-removal user runs the workflow$`, w.runWorkflow)
	ctx.Step(`^the intent-removal run completes successfully$`, w.runSucceeded)
}
