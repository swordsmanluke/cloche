package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
)

// Step definitions for features/module_blocks.feature (bead
// wrapped_cloche-06o, "Module workflows 2").
//
//	L1 (wrapped_cloche-06o.1): the module block, loaded vs ignored modules,
//	validate and doctor, run against a real cloche binary; `cloche run` goes
//	through an in-process daemon (module_workflow_refs_run_test.go).
//	L2 (wrapped_cloche-06o.2): module-block env at run time, through the same
//	daemon. A container step's environment is what the (faked) agent received.

func init() { registerScenarios(initModuleBlocksScenarios) }

// mblkWorld reuses the mref temporary project, with modules installed but not
// loaded.
type mblkWorld struct {
	mrefWorld
	project string // project.cloche so far
	warning string // the credential warning of the bind

	levels  map[string]string // precedence layer -> LEVEL value
	restore []func()          // undoes daemon environment changes
}

const mblkMissingBinary, mblkCredential = "mblk-no-such-binary", "MBLK_UNSET_TOKEN"

// mblkEnvFile is where a host module step dumps its environment.
const mblkEnvFile = "mblk-env"

var mblkBlockHead = regexp.MustCompile(`^module \S+ `)

// appendProject adds a line to project.cloche. A module block replaces an
// earlier line's block for the same module.
func (w *mblkWorld) appendProject(text string) error {
	if head := mblkBlockHead.FindString(text); head != "" {
		w.project = regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(head)+`.*\n`).ReplaceAllString(w.project, "")
	}
	w.project += text + "\n"
	return w.write(".cloche/project.cloche", w.project)
}

func (w *mblkWorld) manifest(name, exports, extra string) error {
	return w.write(".cloche/modules/"+name+"/module.toml", mrefManifest(name, exports)+extra)
}

func (w *mblkWorld) caller(kind, name, call string) error {
	w.kind, w.workflow, w.step, w.call = kind, name, "ask", call
	return w.writeCaller()
}

// installDumping installs a module, unloaded, whose exports are host workflows
// that record the environment they see.
func (w *mblkWorld) installDumping(name, exports, contract string) error {
	if err := w.install(name, exports, "", contract); err != nil {
		return err
	}
	var workflows strings.Builder
	for _, e := range strings.Split(exports, ",") {
		workflows.WriteString(mrefScriptWorkflow(strings.TrimSpace(e), contract, `env > "$CLOCHE_PROJECT_DIR/`+mblkEnvFile+`"`))
	}
	return w.write(".cloche/modules/"+name+"/"+name+".cloche", workflows.String())
}

// unsetenv hides a variable of the test process from the scenario's daemon.
func (w *mblkWorld) unsetenv(name string) error {
	old, had := os.LookupEnv(name)
	w.restore = append(w.restore, func() {
		if had {
			os.Setenv(name, old)
		} else {
			os.Unsetenv(name)
		}
	})
	return os.Unsetenv(name)
}

// setLevel sets LEVEL at one precedence layer and rewrites the project: "dev"
// calls "inner" (the enclosing call), which calls "slack::ask".
func (w *mblkWorld) setLevel(variable, value, layer string) error {
	if len(w.levels) == 0 {
		if err := w.unsetenv(variable); err != nil {
			return err
		}
	}
	if w.levels == nil {
		w.levels = map[string]string{}
	}
	w.levels[layer] = value
	setting := func(layer string) string {
		if v, ok := w.levels[layer]; ok {
			return fmt.Sprintf("env.%s = %q", variable, v)
		}
		return ""
	}
	if layer == "daemon" {
		return os.Setenv(variable, value)
	}
	project := fmt.Sprintf("module slack { %s }\n", setting("module block"))
	if s := setting("root bind"); s != "" {
		project += fmt.Sprintf("bind ask = slack { %s }\n", s)
	}
	w.project = project
	if err := w.write(".cloche/project.cloche", project); err != nil {
		return err
	}
	caller := func(name, call, layer string) error {
		with := ""
		if s := setting(layer); s != "" {
			with = fmt.Sprintf("    with { %s }\n", s)
		}
		return w.write(".cloche/"+name+".cloche", fmt.Sprintf(`workflow %s {
  host { }
  step ask {
    workflow_name = %q
%s    results = [success, fail]
  }
  ask:success -> done
  ask:fail    -> abort
}
`, name, call, with))
	}
	if err := caller("dev", "inner", "enclosing call"); err != nil {
		return err
	}
	return caller("inner", "slack::ask", "step with")
}

// moduleStepEnv returns the value of variable that the module's step saw.
func (w *mblkWorld) moduleStepEnv(variable string) (string, bool, error) {
	if w.failed {
		return "", false, fmt.Errorf("run failed:\n%s\n%s", w.output(), w.ran.daemonLog)
	}
	w.ran.rt.mu.Lock()
	defer w.ran.rt.mu.Unlock()
	for _, e := range w.ran.rt.events {
		if e.step == "run" {
			v, ok := e.config["env."+variable]
			return v, ok, nil
		}
	}
	dump, err := os.ReadFile(filepath.Join(w.dir, mblkEnvFile))
	if err != nil {
		return "", false, fmt.Errorf("the module step did not run: %w\n%s", err, w.ran.daemonLog)
	}
	for _, line := range strings.Split(string(dump), "\n") {
		if v, ok := strings.CutPrefix(line, variable+"="); ok {
			return v, true, nil
		}
	}
	return "", false, nil
}

// command runs "cloche validate", "cloche doctor" or "cloche run <workflow>".
func (w *mblkWorld) command(line string) error {
	args := strings.Fields(line)[1:]
	if args[0] == "run" {
		if err := w.run(args[1]); err != nil {
			return err
		}
		// What `cloche status` and `cloche logs` would show.
		full, err := w.logFile("full.log")
		if err != nil {
			return err
		}
		w.stdout, w.stderr = "", w.ran.run.ErrorMessage+"\n"+full
		w.failed = w.ran.run.State != domain.RunStateSucceeded
		return nil
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, append(args, "--project", w.dir)...)
	// Never reach a real daemon from doctor.
	cmd.Env = append(os.Environ(), "CLOCHE_ADDR=127.0.0.1:1", mblkCredential+"=", "CLOCHE_EXTRA_ENV=")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if _, exited := err.(*exec.ExitError); err != nil && !exited {
		return err
	}
	w.stdout, w.stderr, w.failed = stdout.String(), stderr.String(), err != nil
	return nil
}

func (w *mblkWorld) notLoaded(mod string) error {
	return w.failsWith(fmt.Sprintf("module %q is not loaded: add `module %s { }` to .cloche/project.cloche", mod, mod))
}

// credentialWarning returns the "sets <name>, which module ..." part of the
// warning about name.
func (w *mblkWorld) credentialWarning(name string) (string, error) {
	for _, line := range strings.Split(w.stderr, "\n") {
		if i := strings.Index(line, "sets "+name+", which module"); i >= 0 && strings.HasPrefix(line, "WARNING: ") {
			return line[i:], nil
		}
	}
	return "", fmt.Errorf("no warning that %s is set:\n%s", name, w.output())
}

func initModuleBlocksScenarios(ctx *godog.ScenarioContext) {
	w := &mblkWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = mblkWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.ran.close()
		for _, undo := range w.restore {
			undo()
		}
		if w.dir != "" {
			return c, os.RemoveAll(w.dir)
		}
		return c, nil
	})

	// ── L1 ──
	// ── L2 ──
	ctx.Step(`^an mblk installed module "([^"]*)" exporting (host|container) workflow "([^"]*)"$`, func(name, kind, export string) error {
		if err := w.installDumping(name, export, ""); err != nil || kind == "host" {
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
	})
}
