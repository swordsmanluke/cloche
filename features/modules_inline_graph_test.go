package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
)

func init() { registerScenarios(initModulesInlineGraphScenarios) }

// migDriver loads the served Modules page in jsdom with its real scripts,
// clicks the workflow chips it is told to and reports what the page shows.
const migDriver = `
const { JSDOM, VirtualConsole } = require('jsdom');
const [base, path, actionsJSON] = process.argv.slice(1);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const get = async (p) => (await fetch(base + p)).text();
(async () => {
  const dom = new JSDOM(await get(path), { url: base + path, runScripts: 'outside-only', virtualConsole: new VirtualConsole() });
  const w = dom.window, doc = w.document;
  w.fetch = (u, o) => fetch(new URL(u, base), o);
  for (const s of doc.querySelectorAll('script[src]')) w.eval(await get(s.getAttribute('src')));
  await sleep(100);
  let navigated = false;
  for (const a of JSON.parse(actionsJSON)) {
    const group = doc.querySelector('.pm-group[data-module="' + a.module + '"]');
    const chip = group && group.querySelector('.pm-chip[data-workflow="' + a.workflow + '"]');
    if (!chip) throw new Error('no chip ' + a.workflow + ' of ' + a.module);
    if (chip.dispatchEvent(new w.MouseEvent('click', { bubbles: true, cancelable: true }))) navigated = true;
    await sleep(20);
  }
  const modules = [...doc.querySelectorAll('.pm-group')].map((g) => {
    const row = g.querySelector('.pm-row');
    const next = row.nextElementSibling;
    const graphs = [...g.querySelectorAll('.pm-graph')].filter((e) => !e.hidden && e.querySelector('svg'));
    return {
      name: g.dataset.module,
      graphs: graphs.map((e) => e.dataset.workflow),
      directlyBelow: !!next && next.classList.contains('pm-graph-row') && !next.hidden && next.contains(graphs[0] || null),
      steps: graphs.map((e) => [...e.querySelectorAll('.dag-node')].map((n) => n.dataset.step)),
      pressed: [...g.querySelectorAll('.pm-chip')].filter((c) => c.getAttribute('aria-pressed') === 'true').map((c) => c.dataset.workflow),
      chips: g.querySelectorAll('.pm-chip').length,
    };
  });
  console.log(JSON.stringify({ path: w.location.pathname, navigated, modules }));
  process.exit(0);
})().catch((e) => { console.error(e.stack || e); process.exit(1); });
`

type migModule struct {
	Name          string
	Graphs        []string
	DirectlyBelow bool
	Steps         [][]string
	Pressed       []string
	Chips         int
}

type migView struct {
	Path      string
	Navigated bool
	Modules   []migModule
}

type migAction struct {
	Module   string `json:"module"`
	Workflow string `json:"workflow"`
}

type migWorld struct {
	pp      ppWorld
	actions []migAction
	view    migView
}

func (w *migWorld) reset() {
	w.pp.close()
	*w = migWorld{}
}

// migExports is what the named modules export; any other module exports "run".
var migExports = map[string][]string{
	"beads-tasks": {"claim-task", "close-task"},
	"saga":        {"ask"},
}

// project registers a project that has the modules, and opens its Modules tab.
func (w *migWorld) project(names ...string) error {
	d, err := systemtest.New(web.DaemonInfo{Version: "v0.0.0", Addr: "localhost:8080"})
	if err != nil {
		return err
	}
	w.pp.d = d
	w.pp.server = httptest.NewServer(d.Handler)
	w.pp.project = "cloche"
	if err := d.AddProject(systemtest.Project{Name: "cloche"}); err != nil {
		return err
	}
	if _, err := w.pp.git(time.Now(), "init", "-q"); err != nil {
		return err
	}
	for _, name := range names {
		exports := migExports[name]
		if exports == nil {
			exports = []string{"run"}
		}
		if err := w.module(name, exports); err != nil {
			return err
		}
	}
	return w.open()
}

func (w *migWorld) module(name string, exports []string) error {
	dir := filepath.Join(w.pp.d.Dir(w.pp.project), ".cloche", "modules", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	quoted := make([]string, len(exports))
	for i, e := range exports {
		quoted[i] = fmt.Sprintf("%q", e)
		// A distinct step name per workflow tells the graphs apart.
		src := fmt.Sprintf("workflow %s {\n  host {}\n  step %s-step {\n    run     = \"true\"\n    results = [success]\n  }\n  %s-step:success -> done\n}\n", e, e, e)
		if err := os.WriteFile(filepath.Join(dir, e+".cloche"), []byte(src), 0o644); err != nil {
			return err
		}
	}
	toml := fmt.Sprintf("name = %q\nexports = [%s]\n", name, strings.Join(quoted, ", "))
	return os.WriteFile(filepath.Join(dir, "module.toml"), []byte(toml), 0o644)
}

// open requests the Modules tab, which starts building the workflow graphs
// in the background, and waits until they are built.
func (w *migWorld) open() error {
	if _, _, err := w.pp.get("/cloche/modules"); err != nil {
		return err
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		code, body, err := w.pp.get("/api/projects/cloche/workflows/status")
		if err != nil {
			return err
		}
		if code == 200 && !strings.Contains(body, "building") {
			return w.run()
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("the workflows were still building after 20s")
}

func (w *migWorld) run() error {
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	acts := w.actions
	if acts == nil {
		acts = []migAction{}
	}
	b, err := json.Marshal(acts)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", migDriver, w.pp.server.URL, "/cloche/modules", string(b))
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, stderr.String())
	}
	w.view = migView{}
	return json.Unmarshal(out, &w.view)
}

func (w *migWorld) pick(workflow, module string) error {
	w.actions = append(w.actions, migAction{Module: module, Workflow: workflow})
	return w.run()
}

func (w *migWorld) module_(name string) (*migModule, error) {
	for i := range w.view.Modules {
		if w.view.Modules[i].Name == name {
			return &w.view.Modules[i], nil
		}
	}
	return nil, fmt.Errorf("the page lists no module %q: %+v", name, w.view.Modules)
}

// graphBelow checks that module has exactly one graph, of workflow, drawn
// directly below its row and with that workflow's own step.
func (w *migWorld) graphBelow(workflow, module string) error {
	m, err := w.module_(module)
	if err != nil {
		return err
	}
	if len(m.Graphs) != 1 || m.Graphs[0] != workflow {
		return fmt.Errorf("%s draws graphs %v, want [%s]", module, m.Graphs, workflow)
	}
	if !m.DirectlyBelow {
		return fmt.Errorf("the graph of %s is not directly below the %s row", workflow, module)
	}
	if len(m.Steps[0]) == 0 || !migHas(m.Steps[0], workflow+"-step") {
		return fmt.Errorf("the graph under %s has steps %v, not those of %s", module, m.Steps[0], workflow)
	}
	return nil
}

func migHas(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

func (w *migWorld) noGraph(module string) error {
	m, err := w.module_(module)
	if err != nil {
		return err
	}
	if len(m.Graphs) != 0 {
		return fmt.Errorf("%s draws graphs %v, want none", module, m.Graphs)
	}
	return nil
}

func initModulesInlineGraphScenarios(ctx *godog.ScenarioContext) {
	w := &migWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) { w.reset(); return c, nil })
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) { w.reset(); return c, nil })

	ctx.Step(`^a project whose Modules tab lists the modules "([^"]*)" and "([^"]*)"$`, func(a, b string) error { return w.project(a, b) })
	ctx.Step(`^a project whose Modules tab lists the module "([^"]*)"$`, func(a string) error { return w.project(a) })
	ctx.Step(`^the user opens the Modules tab and selects the workflow "([^"]*)" of "([^"]*)"$`, w.pick)
	ctx.Step(`^the user has selected the workflow "([^"]*)" of "([^"]*)"$`, w.pick)
	ctx.Step(`^the user selects the workflow "([^"]*)" of "([^"]*)"$`, w.pick)
	ctx.Step(`^the user selects the workflow "([^"]*)" of "([^"]*)" again$`, w.pick)

	ctx.Step(`^the page stays on the Modules tab$`, func() error {
		if w.view.Path != "/cloche/modules" || w.view.Navigated {
			return fmt.Errorf("the page is at %s (navigated: %v)", w.view.Path, w.view.Navigated)
		}
		return nil
	})
	ctx.Step(`^the workflow graph of "([^"]*)" is drawn directly below the "([^"]*)" module$`, w.graphBelow)
	ctx.Step(`^the "([^"]*)" module has no graph below it$`, w.noGraph)
	ctx.Step(`^no graph is drawn below "([^"]*)"$`, w.noGraph)
	ctx.Step(`^exactly one graph is drawn below "([^"]*)"$`, func(module string) error {
		m, err := w.module_(module)
		if err != nil {
			return err
		}
		if len(m.Graphs) != 1 {
			return fmt.Errorf("%s draws graphs %v, want exactly one", module, m.Graphs)
		}
		return nil
	})
	ctx.Step(`^that graph is the graph of "([^"]*)"$`, func(workflow string) error {
		for _, m := range w.view.Modules {
			if len(m.Graphs) == 1 {
				return w.graphBelow(workflow, m.Name)
			}
		}
		return fmt.Errorf("no module draws a graph")
	})
	ctx.Step(`^the workflow "([^"]*)" is no longer shown as selected$`, func(workflow string) error {
		for _, m := range w.view.Modules {
			if migHas(m.Pressed, workflow) {
				return fmt.Errorf("%s still shows %s as selected", m.Name, workflow)
			}
		}
		return nil
	})

}
