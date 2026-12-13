package features_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/swordsmanluke/cloche/internal/domain"
	"github.com/swordsmanluke/cloche/internal/dsl"
	"github.com/swordsmanluke/cloche/internal/module"
)

func init() { registerScenarios(initGroupBindsScenarios) }

var gbTaskSlots = []string{"list-tasks", "claim-task", "close-task", "release-task", "create-task", "update-task"}

// gbState is the per-scenario project built up by the L1 steps: modules and
// workflows are recorded first and written to a temp dir when validate or
// resolve runs.
type gbState struct {
	mods     []gbModule
	wfs      []gbWorkflow
	report   *module.Report
	valErr   error
	resolved map[string]string // "<wf>/<slot>" -> module of the resolved workflow
	repoRoot bool

	// L2: bind env reaching slot runs.
	rootBinds []string          // project.cloche (outer scope) binds
	daemon    map[string]string // the daemon environment
	runEnv    map[string]string // env seen by the most recent slot run
	runs      []map[string]string
	contract  string // env var a module's contract requires
	runErr    error
}

type gbModule struct {
	name    string
	iface   string
	exports []string
	creds   []string
}

type gbWorkflow struct{ name, binds string }

var gbs *gbState

// addWorkflow records a workflow whose file-level binds are the given lines.
func (g *gbState) addWorkflow(name string, bindLines ...string) {
	g.wfs = append(g.wfs, gbWorkflow{name: name, binds: strings.Join(bindLines, "\n")})
}

const gbStep = "  step a {\n    run = \"true\"\n    results = [success, fail]\n  }\n  a:success -> done\n  a:fail -> abort\n"

// materialize writes the recorded project to a temp dir and returns it.
func (g *gbState) materialize() (string, error) {
	if g.repoRoot {
		return "..", nil
	}
	dir, err := os.MkdirTemp("", "gbind")
	if err != nil {
		return "", err
	}
	write := func(rel, content string) error {
		p := filepath.Join(dir, ".cloche", rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(content), 0o644)
	}
	for _, m := range g.mods {
		toml := fmt.Sprintf("name = %q\nexports = [%s]\n", m.name, quoteList(m.exports))
		if m.iface != "" {
			toml += fmt.Sprintf("interface = %q\n", m.iface)
		}
		if len(m.creds) > 0 {
			toml += fmt.Sprintf("credentials = [%s]\n", quoteList(m.creds))
		}
		if err := write("modules/"+m.name+"/module.toml", toml); err != nil {
			return "", err
		}
		if err := write("modules/"+m.name+"/README.md", "# "+m.name); err != nil {
			return "", err
		}
		var src strings.Builder
		for _, e := range m.exports {
			contract := ""
			if g.contract != "" {
				contract = "  contract {\n    env: " + g.contract + "\n  }\n"
			}
			fmt.Fprintf(&src, "workflow %s {\n%s%s}\n", e, contract, gbStep)
		}
		if err := write("modules/"+m.name+"/m.cloche", src.String()); err != nil {
			return "", err
		}
	}
	if len(g.rootBinds) > 0 {
		if err := write(module.ProjectFile, strings.Join(g.rootBinds, "\n")+"\n"); err != nil {
			return "", err
		}
	}
	for _, w := range g.wfs {
		if err := write(w.name+".cloche", w.binds+"\nworkflow "+w.name+" {\n"+gbStep+"}\n"); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func quoteList(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}

// parseProject parses every non-project .cloche file under dir/.cloche.
func gbParse(dir string) (map[string]*domain.Workflow, error) {
	files, _ := filepath.Glob(filepath.Join(dir, ".cloche", "*.cloche"))
	out := map[string]*domain.Workflow{}
	for _, p := range files {
		if filepath.Base(p) == module.ProjectFile {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		wfs, err := dsl.ParseAll(string(data), dsl.WithSourceFile(p))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		for n, wf := range wfs {
			out[n] = wf
		}
	}
	return out, nil
}

func (g *gbState) validate() error {
	dir, err := g.materialize()
	if err != nil {
		return err
	}
	proj, err := gbParse(dir)
	if err != nil {
		g.valErr = err
		return nil
	}
	g.report = module.Check(dir, proj, nil)
	return nil
}

// resolve resolves slot at the top of workflow wf's bind chain and returns the
// module owning the chosen workflow.
func (g *gbState) resolve(wf, slot string) (string, error) {
	res, err := g.resolveFull(wf, slot)
	if err != nil {
		return "", err
	}
	return res.Workflow.Module, nil
}

func (g *gbState) resolveFull(wf, slot string) (*module.Resolved, error) {
	dir, err := g.materialize()
	if err != nil {
		return nil, err
	}
	proj, err := gbParse(dir)
	if err != nil {
		return nil, err
	}
	reg, err := module.Load(dir)
	if err != nil {
		return nil, err
	}
	w := proj[wf]
	if w == nil {
		return nil, fmt.Errorf("no gbind workflow %q", wf)
	}
	rs := &module.Resolver{Registry: reg, Project: proj}
	res, err := rs.ResolveSlot(module.CallStack{reg.FrameFor(w, nil)}, slot)
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (g *gbState) wfName(i int) string { return g.wfs[i].name }

func initGroupBindsScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		gbs = &gbState{}
		return c, nil
	})

	// L1 steps (parse / resolve / validate)
	ctx.Step(`^the gbind user resolves the qa slots$`, func() error { return nil }) // resolved lazily by the assertions below

	// L2 steps (bind env reaches runs). Both run paths share
	// module.ResolveSlot + module.MergeEnv + module.CheckInputs; the real
	// executor/phase runs are covered by unit tests in internal/adapters/grpc
	// and internal/host.
}

// run resolves slot through the first recorded workflow (or "user"), checks
// the callee's contract env, and records the env the run would see: daemon
// env, then bind settings, then the step's with env.
func (g *gbState) run(slot string, with map[string]string, _ bool) error {
	if len(g.wfs) == 0 {
		g.addWorkflow("user")
	}
	wf := g.wfs[len(g.wfs)-1].name
	res, err := g.resolveFull(wf, slot)
	if err != nil {
		return err
	}
	env := module.MergeEnv(g.daemon, res.Env, with)
	g.runEnv = env
	has := func(n string) bool { _, ok := env[n]; return ok }
	g.runErr = module.CheckInputs(slot, res.Workflow.Contract, func(string) bool { return true }, has)
	return nil
}
