package features_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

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

var (
	irScanned []string
	irScanErr error
)

func (w *intentRemovalWorld) runWorkflow() error { return w.taskCompletes() }

func initIntentRemovalScenarios(ctx *godog.ScenarioContext) {
	w := &intentRemovalWorld{}
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.cleanup()
		return c, nil
	})

	ctx.Step(`^the intent-removal user runs "([^"]*)"$`, w.userRuns)
	ctx.Step(`^an intent-removal project whose config contains an "([^"]*)" table$`, func(table string) error {
		if err := w.projectWithWorkflow(); err != nil {
			return err
		}
		return w.configWith(table)
	})
	ctx.Step(`^intent-removal validation succeeds without any intent warning$`, w.validationClean)
	ctx.Step(`^an intent-removal workflow that sets "([^"]*)"$`, w.workflowWithKey)
	ctx.Step(`^intent-removal validation does not fail because of the key$`, w.validationNotFailedByKey)
}
