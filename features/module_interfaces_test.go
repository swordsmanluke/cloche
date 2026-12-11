package features_test

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	pb "github.com/swordsmanluke/cloche/api/clochepb"
	adaptgrpc "github.com/swordsmanluke/cloche/internal/adapters/grpc"
	"github.com/swordsmanluke/cloche/internal/adapters/sqlite"
	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/module"
)

// Step definitions for features/module_interfaces.feature (bead
// wrapped_cloche-eql, "Module workflows 3").
//
//	L1 (wrapped_cloche-eql.1): interface in module.toml, interface binds,
//	name clashes, shipped and vendored modules.
//	L2 (wrapped_cloche-eql.2): provider compatibility in `cloche validate`.

func init() { registerScenarios(initModuleInterfacesScenarios) }

// mifWorld reuses the mblk temporary project and its `cloche validate` and
// `cloche run` runners.
type mifWorld struct {
	mblkWorld
	loop *mifLoop
}

// mifLoop is what one pass of the daemon loop left behind.
type mifLoop struct {
	attempts []*domain.Attempt
	log      string
}

const mifTask = "mif-task"

func (w *mifWorld) declare(name, iface, exports string) error {
	if err := w.install(name, exports, "", ""); err != nil {
		return err
	}
	return w.manifest(name, exports, fmt.Sprintf("interface = %q\n", iface))
}

// tracker installs a tracker module with one ready task; each phase records
// that it ran, and from which module.
func (w *mifWorld) tracker(name, iface string) error {
	if err := w.declare(name, iface, strings.Join(gbTaskSlots, ", ")); err != nil {
		return err
	}
	var workflows strings.Builder
	for _, phase := range gbTaskSlots {
		command := fmt.Sprintf(`echo "$(basename "$CLOCHE_MODULE_DIR")" >> mif-%s`, phase)
		if phase == "list-tasks" {
			command += fmt.Sprintf(`; echo '{"id":"%s","status":"open","title":"Ready"}'`, mifTask)
		}
		workflows.WriteString(mrefScriptWorkflow(phase, "", command))
	}
	if err := w.write(".cloche/modules/"+name+"/"+name+".cloche", workflows.String()); err != nil {
		return err
	}
	// No intent scan may outlive the scenario and write into its directory.
	if err := w.write(".cloche/config.toml", "[intent]\nscan_after_tasks = false\n"); err != nil {
		return err
	}
	return w.write(".cloche/main.cloche", mrefScriptWorkflow("main", "", "echo ran >> mif-main"))
}

func (w *mifWorld) bindingWorkflow(bind, calls string) error {
	steps := gbSplit(calls)
	w.kind = "host"
	return w.write(".cloche/dev.cloche", mrefCallingWorkflow("host", "dev", "bind "+bind, steps, steps))
}

// runLoop runs one pass of an in-process daemon's orchestration loop, until the
// task's attempt finishes or, when no task is listed, for a short while.
func (w *mifWorld) runLoop() error {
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
	if _, err := srv.EnableLoop(ctx, &pb.EnableLoopRequest{ProjectDir: w.dir, Once: true}); err != nil {
		return err
	}
	defer srv.DisableLoop(ctx, &pb.DisableLoopRequest{ProjectDir: w.dir})

	w.loop = &mifLoop{}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		attempts, err := store.ListAttempts(ctx, mifTask)
		if err != nil {
			return err
		}
		w.loop.attempts = attempts
		if len(attempts) > 0 && attempts[0].Result != domain.AttemptResultRunning {
			break
		}
	}
	w.loop.log = w.ran.daemonLog.String()
	return nil
}

// read returns the file's content, or "" when it is unreadable: a phase that
// never ran leaves no marker file.
func (w *mifWorld) read(rel string) string {
	data, _ := os.ReadFile(filepath.Join(w.dir, rel))
	return string(data)
}

func (w *mifWorld) cloche(line string) error {
	if line != "cloche init" {
		return w.command(line)
	}
	bin, err := questionsBinary()
	if err != nil {
		return err
	}
	home, err := os.MkdirTemp("", "mif-home-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	cmd := exec.Command(bin, "init", "--new", "--no-llm", "--no-commit", "--non-interactive")
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), "HOME="+home, "CLOCHE_ADDR=127.0.0.1:1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cloche init: %v\n%s", err, out)
	}
	return nil
}

// mifAsk is the contract of the definition's "ask".
const mifAsk = "kv: questions_file out: answers_path"

// provider installs, without loading it, a qa module whose "ask" has the
// contract ask, plus the other workflows without one.
func (w *mifWorld) provider(name, ask string, others ...string) error {
	exports := strings.Join(append([]string{"ask"}, others...), ", ")
	if err := w.declare(name, "qa", exports); err != nil {
		return err
	}
	workflows := mrefScriptWorkflow("ask", "contract { "+ask+" }", "true")
	for _, o := range others {
		workflows += mrefScriptWorkflow(o, "contract { }", "true")
	}
	return w.write(".cloche/modules/"+name+"/"+name+".cloche", workflows)
}

// later writes dev.cloche, after project.cloche, whose one step calls call
// with the "ask" input supplied and the extra with line.
func (w *mifWorld) later(bind, call, with string) error {
	wf := mrefCallingWorkflow("host", "dev", bind, []string{"call"}, []string{call})
	wf = strings.Replace(wf, "results =", fmt.Sprintf("with {\n      questions_file = \"q.json\"\n      %s\n    }\n    results =", with), 1)
	return w.write(".cloche/dev.cloche", wf)
}

func initModuleInterfacesScenarios(ctx *godog.ScenarioContext) {
	w := &mifWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		*w = mifWorld{}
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
	ctx.Step(`^an mif module "([^"]*)" declaring interface "([^"]*)" and exporting "([^"]*)"$`, w.declare)
	ctx.Step(`^an mif workflow that binds "([^"]*)" and calls "([^"]*)"$`, w.bindingWorkflow)
	ctx.Step(`^the mif user runs "([^"]*)"$`, w.cloche)
	ctx.Step(`^the mif run succeeds with "([^"]*)" served by module "([^"]*)"$`, func(exports, mod string) error {
		if w.failed {
			return fmt.Errorf("run failed:\n%s\n%s", w.output(), w.ran.daemonLog)
		}
		out, err := w.callerOutput()
		if err != nil {
			return err
		}
		for _, e := range gbSplit(exports) {
			if marker := "mref-ran=" + mod + "/" + e; !strings.Contains(out, marker) {
				return fmt.Errorf("the run log lacks %q:\n%s", marker, out)
			}
		}
		return nil
	})
	ctx.Step(`^an mif module "([^"]*)" declaring interface "([^"]*)" with the task phases and one ready task$`, w.tracker)
	ctx.Step(`^an mif vendored tracker "([^"]*)" with no interface line and one ready task$`, func(name string) error {
		if err := w.tracker(name, "tasks"); err != nil {
			return err
		}
		return w.manifest(name, strings.Join(gbTaskSlots, ", "), "")
	})
	ctx.Step(`^the mif project\.cloche binds "([^"]*)"$`, func(bind string) error {
		return w.appendProject("bind " + bind)
	})
	ctx.Step(`^the mif daemon loop runs$`, w.runLoop)
	ctx.Step(`^the mif loop lists and claims the task through module "([^"]*)"$`, func(mod string) error {
		for _, phase := range []string{"list-tasks", "claim-task"} {
			if got := w.read("mif-" + phase); !strings.HasPrefix(got, mod+"\n") {
				return fmt.Errorf("%s ran from %q, want module %s\n%s", phase, got, mod, w.loop.log)
			}
		}
		if len(w.loop.attempts) != 1 || w.read("mif-main") == "" {
			return fmt.Errorf("main did not run for the task: %d attempts\n%s", len(w.loop.attempts), w.loop.log)
		}
		return nil
	})
	ctx.Step(`^the mif loop runs nothing and says to update module "([^"]*)"$`, func(mod string) error {
		if got := w.read("mif-main"); got != "" {
			return fmt.Errorf("main ran:\n%s", w.loop.log)
		}
		if want := "cloche module update " + mod; !strings.Contains(w.loop.log, want) {
			return fmt.Errorf("the daemon log lacks %q:\n%s", want, w.loop.log)
		}
		return nil
	})
	ctx.Step(`^an mif module "([^"]*)" with no interface line and exporting "([^"]*)"$`, func(name, exports string) error {
		return w.install(name, exports, "", "")
	})
	ctx.Step(`^the mif command fails with an error mentioning "([^"]*)"$`, func(mentions string) error {
		return w.failsWith(strings.Split(mentions, ", ")...)
	})
	ctx.Step(`^the mif project\.cloche contains "(.*)"$`, w.appendProject)
	ctx.Step(`^an mif project workflow named "([^"]*)"$`, func(name string) error {
		return w.write(".cloche/"+name+".cloche", mrefScriptWorkflow(name, "", "true"))
	})
	ctx.Step(`^the mif command succeeds$`, func() error { return w.succeeds() })
	ctx.Step(`^an mif project with the repository's "([^"]*)" module installed$`, func(name string) error {
		if err := w.write(".cloche/config.toml", ""); err != nil {
			return err
		}
		return os.CopyFS(filepath.Join(w.dir, ".cloche", "modules", name), os.DirFS(filepath.Join("..", ".cloche", "modules", name)))
	})
	// Validate may still fail here, but only because the host lacks bd, gh or
	// saga.
	ctx.Step(`^the mif output has no interface error for module "([^"]*)"$`, func(name string) error {
		for _, line := range strings.Split(w.stderr, "\n") {
			if line == "" || strings.HasPrefix(line, "WARNING: ") || strings.HasPrefix(line, "NOTE: ") ||
				strings.HasPrefix(line, fmt.Sprintf("module %q: required binary", name)) {
				continue
			}
			return fmt.Errorf("unexpected finding %q:\n%s", line, w.output())
		}
		return nil
	})
	ctx.Step(`^an mif new project$`, func() (err error) {
		w.dir, err = os.MkdirTemp("", "mif-")
		return err
	})
	ctx.Step(`^the mif vendored module "([^"]*)" declares interface "([^"]*)"$`, func(name, iface string) error {
		reg, err := module.Load(w.dir)
		if err != nil {
			return err
		}
		m := reg.Modules[name]
		if m == nil {
			m = reg.Ignored[name]
		}
		if m == nil || m.Local || m.Interface != iface {
			return fmt.Errorf("no vendored module %q declaring %q: %+v", name, iface, m)
		}
		return nil
	})
	ctx.Step(`^the mif project accepts "([^"]*)"$`, func(bind string) error {
		path := filepath.Join(".cloche", "project.cloche")
		if err := w.write(path, w.read(path)+bind+"\n"); err != nil {
			return err
		}
		if err := w.command("cloche validate"); err != nil {
			return err
		}
		return w.succeeds()
	})
	// ── L2 ──
	ctx.Step(`^the mif definition module "([^"]*)" bound for "([^"]*)"$`, func(name, iface string) error {
		if err := w.provider(name, mifAsk, "read-answer"); err != nil {
			return err
		}
		return w.appendProject("bind " + iface + " = " + name)
	})
	ctx.Step(`^an mif qa provider "([^"]*)" that does not export "read-answer"$`, func(name string) error {
		return w.provider(name, mifAsk)
	})
	ctx.Step(`^an mif qa provider "([^"]*)" that requires the extra kv "([^"]*)" in "ask"$`, func(name, key string) error {
		return w.provider(name, mifAsk+" kv: "+key, "read-answer")
	})
	ctx.Step(`^an mif qa provider "([^"]*)" that does not write the out "answers_path" in "ask"$`, func(name string) error {
		return w.provider(name, "kv: questions_file", "read-answer")
	})
	ctx.Step(`^an mif qa provider "([^"]*)" that requires a different env in "ask"$`, func(name string) error {
		return w.provider(name, mifAsk+" env: MIF_OTHER_CHANNEL", "read-answer")
	})
	ctx.Step(`^an mif qa provider "([^"]*)" whose "ask" writes only the out "([^"]*)"$`, func(name, key string) error {
		return w.provider(name, "out: "+key)
	})
	ctx.Step(`^the mif command succeeds with a warning mentioning "([^"]*)"$`, func(mentions string) error {
		if err := w.succeeds(); err != nil {
			return err
		}
		wants := strings.Split(mentions, ", ")
		for _, line := range strings.Split(w.stderr, "\n") {
			if strings.HasPrefix(line, "WARNING: ") && !slices.ContainsFunc(wants, func(s string) bool { return !strings.Contains(line, s) }) {
				return nil
			}
		}
		return fmt.Errorf("no warning mentions %q:\n%s", mentions, w.output())
	})
	ctx.Step(`^an mif later workflow bound to "([^"]*)" that calls "read-answer"$`, func(mod string) error {
		return w.later("bind qa = "+mod, "read-answer", "")
	})
	ctx.Step(`^an mif later workflow bound to "([^"]*)" that calls "ask" without kv "channel"$`, func(mod string) error {
		return w.later("bind qa = "+mod, "ask", "")
	})
	ctx.Step(`^an mif later workflow bound to "([^"]*)" that reads "([^"]*)" after "ask"$`, func(mod, key string) error {
		return w.later("bind qa = "+mod, "ask", "got from out."+key)
	})
	ctx.Step(`^an mif later workflow that binds "([^"]*)" and calls only what "slack" provides$`, func(bind string) error {
		return w.later("bind "+bind, "ask", "")
	})
	ctx.Step(`^an mif later workflow that references "([^"]*)" and calls only what "([^"]*)" provides$`, func(ref, mod string) error {
		if err := w.appendProject("module " + mod + " { }"); err != nil {
			return err
		}
		return w.later("", ref, "")
	})
	ctx.Step(`^the mif command succeeds with no finding about "([^"]*)"$`, func(name string) error {
		if err := w.succeeds(); err != nil {
			return err
		}
		if found := w.findings(name); len(found) > 0 {
			return fmt.Errorf("unexpected findings: %q", found)
		}
		return nil
	})
	ctx.Step(`^the mif file "([^"]*)" binds "([^"]*)"$`, func(file, bind string) error {
		if file == module.ProjectFile {
			return w.appendProject("bind " + bind)
		}
		// validate rejects a file without workflows.
		return w.write(".cloche/"+file, "bind "+bind+"\n"+mrefScriptWorkflow("in-"+strings.TrimSuffix(file, ".cloche"), "", "true"))
	})
	ctx.Step(`^the mif command succeeds with no warning that "([^"]*)" lacks anything$`, func(name string) error {
		if err := w.succeeds(); err != nil {
			return err
		}
		if found := w.findings(fmt.Sprintf("module %q: differs", name)); len(found) > 0 {
			return fmt.Errorf("unexpected findings: %q", found)
		}
		return nil
	})
}
