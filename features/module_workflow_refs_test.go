package features_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/cucumber/godog"
)

// Step definitions for features/module_workflow_refs.feature (bead
// wrapped_cloche-3gy, "Module workflows 1").
//
//	L1 (wrapped_cloche-3gy.1): "::" in the DSL and `cloche validate`, run
//	against a real cloche binary and a temporary project.
//	L2 (wrapped_cloche-3gy.2): running "m::w" steps through a real daemon
//	server in-process (module_workflow_refs_run_test.go).

func init() { registerScenarios(initModuleWorkflowRefsScenarios) }

// mrefWorld is the temporary project of one scenario.
type mrefWorld struct {
	dir string

	// The caller workflow, kept so later steps can rewrite it.
	kind, workflow, binds, step, call string

	stdout, stderr string
	failed         bool
	finding        []string

	loaded []string // modules with a block in project.cloche

	ran mrefRun
}

func (w *mrefWorld) write(rel, content string) error {
	if w.dir == "" {
		dir, err := os.MkdirTemp("", "mref-")
		if err != nil {
			return err
		}
		w.dir = dir
		// config.toml turns the cross-file reference check on.
		if err := w.write(".cloche/config.toml", ""); err != nil {
			return err
		}
	}
	path := filepath.Join(w.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func mrefScriptWorkflow(name, contract, command string) string {
	return fmt.Sprintf(`workflow %s {
  host { }
  %s
  step run {
    run     = %q
    results = [success, fail]
  }
  run:success -> done
  run:fail    -> abort
}
`, name, contract, command)
}

// mrefCallingWorkflow renders a workflow whose steps run calls in sequence.
func mrefCallingWorkflow(kind, name, binds string, steps, calls []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "workflow %s {\n", name)
	if kind == "host" {
		b.WriteString("  host { }\n")
	}
	for _, bind := range strings.Split(binds, ";") {
		fmt.Fprintf(&b, "  %s\n", strings.TrimSpace(bind))
	}
	for i, step := range steps {
		fmt.Fprintf(&b, "  step %s {\n    workflow_name = %q\n    results = [success, fail]\n  }\n", step, calls[i])
	}
	for i, step := range steps {
		next := "done"
		if i+1 < len(steps) {
			next = steps[i+1]
		}
		fmt.Fprintf(&b, "  %s:success -> %s\n  %s:fail -> abort\n", step, next, step)
	}
	b.WriteString("}\n")
	return b.String()
}

// module installs a module and gives it a block, so it is loaded.
func (w *mrefWorld) module(name, exports, private, contract string) error {
	if err := w.loadModule(name); err != nil {
		return err
	}
	return w.install(name, exports, private, contract)
}

// mrefManifest is the module.toml of a module with comma-separated exports.
func mrefManifest(name, exports string) string {
	var quoted []string
	for _, e := range strings.Split(exports, ",") {
		quoted = append(quoted, fmt.Sprintf("%q", strings.TrimSpace(e)))
	}
	return fmt.Sprintf("name = %q\nexports = [%s]\n", name, strings.Join(quoted, ", "))
}

// mrefInterface is the interface line of a fixture module: one exporting the
// three question workflows declares "qa".
func mrefInterface(exports string) string {
	if exports == "ask, await-answer, read-answer" {
		return "interface = \"qa\"\n"
	}
	return ""
}

// install writes a module's files; nothing loads it.
func (w *mrefWorld) install(name, exports, private, contract string) error {
	root := ".cloche/modules/" + name + "/"
	var workflows strings.Builder
	for _, e := range strings.Split(exports, ",") {
		e = strings.TrimSpace(e)
		workflows.WriteString(mrefScriptWorkflow(e, contract, mrefMarker(name, e)))
	}
	if private != "" {
		workflows.WriteString(mrefScriptWorkflow(private, "", "true"))
	}
	files := map[string]string{
		"module.toml":    mrefManifest(name, exports) + mrefInterface(exports),
		"README.md":      name + "\n",
		name + ".cloche": workflows.String(),
	}
	for file, content := range files {
		if err := w.write(root+file, content); err != nil {
			return err
		}
	}
	return nil
}

// loadModule adds `module <name> { }` to project.cloche.
func (w *mrefWorld) loadModule(name string) error {
	w.loaded = append(w.loaded, name)
	return w.writeProject()
}

func (w *mrefWorld) writeProject() error {
	var b strings.Builder
	for _, name := range w.loaded {
		fmt.Fprintf(&b, "module %s { }\n", name)
	}
	return w.write(".cloche/project.cloche", b.String())
}

func (w *mrefWorld) writeCaller() error {
	return w.write(".cloche/"+w.workflow+".cloche",
		mrefCallingWorkflow(w.kind, w.workflow, w.binds, []string{w.step}, []string{w.call}))
}

func (w *mrefWorld) validate() error {
	bin, err := questionsBinary() // the shared cloche CLI build
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "validate", "--project", w.dir)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if _, exited := err.(*exec.ExitError); err != nil && !exited {
		return err
	}
	w.stdout, w.stderr, w.failed = stdout.String(), stderr.String(), err != nil
	return nil
}

func (w *mrefWorld) output() string { return w.stdout + w.stderr }

func (w *mrefWorld) succeeds() error {
	if w.failed {
		return fmt.Errorf("validate failed:\n%s", w.output())
	}
	return nil
}

func (w *mrefWorld) failsWith(wants ...string) error {
	if !w.failed {
		return fmt.Errorf("validate succeeded:\n%s", w.output())
	}
	// Warnings do not fail validate, so only error lines count.
	errs := regexp.MustCompile(`(?m)^(WARNING|NOTE): .*$`).ReplaceAllString(w.stderr, "")
	for _, want := range wants {
		if !strings.Contains(errs, want) {
			return fmt.Errorf("no error contains %q:\n%s", want, w.output())
		}
	}
	return nil
}

// findings returns the sorted output lines naming subject, with the "m::w"
// spelling reduced to the bare name so both call styles compare equal.
func (w *mrefWorld) findings(subject string) []string {
	var out []string
	for _, line := range strings.Split(w.stderr, "\n") {
		if strings.Contains(line, subject) {
			out = append(out, strings.ReplaceAll(line, "slack::ask", "ask"))
		}
	}
	slices.Sort(out)
	return out
}

func initModuleWorkflowRefsScenarios(ctx *godog.ScenarioContext) {
	w := &mrefWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = mrefWorld{}
		return c, nil
	})
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		w.ran.close()
		if w.dir != "" {
			return c, os.RemoveAll(w.dir)
		}
		return c, nil
	})

	// ── L1 ──
	ctx.Step(`^an mref module "([^"]*)" exporting "([^"]*)"$`, func(name, exports string) error {
		return w.module(name, exports, "", "")
	})
	ctx.Step(`^an mref module "([^"]*)" exporting "([^"]*)" with a private workflow "([^"]*)"$`, func(name, exports, private string) error {
		return w.module(name, exports, private, "")
	})
	ctx.Step(`^an mref module "([^"]*)" exporting "([^"]*)" whose contract requires kv "([^"]*)"$`, func(name, exports, key string) error {
		return w.module(name, exports, "", "contract { kv: "+key+" }")
	})
	ctx.Step(`^the mref module "([^"]*)" export "([^"]*)" calls "([^"]*)" and "([^"]*)"$`, func(mod, export, first, second string) error {
		// Rewrites the export; the private workflow lives in a second file.
		root := ".cloche/modules/" + mod + "/"
		if err := w.write(root+mod+".cloche", mrefCallingWorkflow("host", export, "", []string{"one", "two"}, []string{first, second})); err != nil {
			return err
		}
		return w.write(root+"private.cloche", mrefScriptWorkflow("helper", "", "true"))
	})
	ctx.Step(`^an mref (host|container) workflow "([^"]*)" with binds "([^"]*)" and a step "([^"]*)" calling "([^"]*)"$`, func(kind, name, binds, step, call string) error {
		w.kind, w.workflow, w.binds, w.step, w.call = kind, name, binds, step, call
		return w.writeCaller()
	})
	ctx.Step(`^the mref user runs "cloche validate"$`, w.validate)
	ctx.Step(`^the mref validation succeeds$`, w.succeeds)
	ctx.Step(`^the mref validation fails with: (.+)$`, func(msg string) error { return w.failsWith(strings.TrimSpace(msg)) })
	ctx.Step(`^the mref validation fails with an error mentioning "([^"]*)"$`, func(a string) error { return w.failsWith(a) })
	ctx.Step(`^the mref validation fails with an error mentioning "([^"]*)" and "([^"]*)"$`, func(a, b string) error { return w.failsWith(a, b) })
	ctx.Step(`^the mref step "([^"]*)" is changed to call "([^"]*)"$`, func(step, call string) error {
		w.step, w.call = step, call
		return w.writeCaller()
	})
	ctx.Step(`^the mref binds of workflow "([^"]*)" are changed to "([^"]*)"$`, func(name, binds string) error {
		w.workflow, w.binds = name, binds
		return w.writeCaller()
	})
	ctx.Step(`^the mref validation warns about "([^"]*)"$`, func(subject string) error {
		for _, line := range w.findings(subject) {
			if strings.HasPrefix(line, "WARNING: ") {
				return nil
			}
		}
		return fmt.Errorf("no warning about %q:\n%s", subject, w.output())
	})
	ctx.Step(`^the mref validation reports a finding about "([^"]*)"$`, func(subject string) error {
		if w.finding = w.findings(subject); len(w.finding) == 0 {
			return fmt.Errorf("nothing about %q:\n%s", subject, w.output())
		}
		return nil
	})
	ctx.Step(`^the mref validation reports the same finding about "([^"]*)"$`, func(subject string) error {
		if got := w.findings(subject); !slices.Equal(got, w.finding) {
			return fmt.Errorf("findings differ: got %q, want %q", got, w.finding)
		}
		return nil
	})
	ctx.Step(`^the mref module "([^"]*)" is removed$`, func(name string) error {
		w.loaded = slices.DeleteFunc(w.loaded, func(n string) bool { return n == name })
		if err := w.writeProject(); err != nil {
			return err
		}
		return os.RemoveAll(filepath.Join(w.dir, ".cloche", "modules", name))
	})
	ctx.Step(`^an mref project workflow overrides the built-in "([^"]*)"$`, func(name string) error {
		return w.write(".cloche/override.cloche", mrefScriptWorkflow(name, "", "true"))
	})
	// ── L2 ──
	ctx.Step(`^an mref module "([^"]*)" exporting container workflow "([^"]*)"$`, w.containerModule)
	ctx.Step(`^the mref user runs workflow "([^"]*)"$`, w.run)
	ctx.Step(`^the mref run succeeds$`, w.runSucceeds)
	ctx.Step(`^the mref calling run's logs include the inner steps of "([^"]*)"$`, w.logsInnerSteps)
	ctx.Step(`^the mref child run id names "([^"]*)" and contains no "([^"]*)"$`, w.childRunID)
	ctx.Step(`^the mref "([^"]*)" that ran belongs to module "([^"]*)"$`, w.ranModule)
	ctx.Step(`^the mref inner step ran in a container$`, w.ranInContainer)
}
