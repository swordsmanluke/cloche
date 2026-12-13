package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/swordsmanluke/cloche/internal/adapters/web"
	"github.com/swordsmanluke/cloche/internal/adapters/web/systemtest"
)

func init() { registerScenarios(initWorkflowGraphSelectionScenarios) }

const wgsWorkflow = `workflow pipeline {
  step lint {
    run     = "true"
    results = [success]
  }
  step build {
    run     = "make build"
    results = [success, fail]
  }
  step test {
    run     = "make test"
    results = [success]
  }
  step deploy {
    run     = "make deploy"
    results = [success]
  }

  lint:success -> build
  build:success -> test
  build:fail -> abort
  test:success -> deploy
  deploy:success -> done
}
`

// wgsDriver loads the served Workflows page in jsdom with its real scripts,
// replays the user's actions and reports the graph and inspector state.
const wgsDriver = `
const { JSDOM, VirtualConsole } = require('jsdom');
const [base, path, actionsJSON] = process.argv.slice(1);
const get = async (p) => (await fetch(base + p)).text();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
(async () => {
  const dom = new JSDOM(await get(path), { url: base + path, runScripts: 'outside-only', virtualConsole: new VirtualConsole() });
  const w = dom.window, doc = w.document;
  w.HTMLElement.prototype.scrollIntoView = function () {};
  w.EventSource = function () { this.addEventListener = () => {}; this.close = () => {}; };
  w.fetch = (u, o) => fetch(new URL(u, base), o);
  for (const s of doc.querySelectorAll('script[src]')) w.eval(await get(s.getAttribute('src')));
  await sleep(150);
  const graph = doc.getElementById('pw-graph');
  for (const a of JSON.parse(actionsJSON)) {
    const el = a.step ? doc.querySelector('#pw-graph .dag-node[data-step="' + a.step + '"]') : graph;
    if (!el) throw new Error('no step ' + a.step);
    if (a.type === 'keydown') el.dispatchEvent(new w.KeyboardEvent('keydown', { key: a.key, bubbles: true, cancelable: true }));
    else el.dispatchEvent(new w.MouseEvent(a.type, { bubbles: true, cancelable: true }));
    await sleep(30);
  }
  const text = (s) => { const e = doc.querySelector(s); return e ? e.textContent.replace(/\s+/g, ' ').trim() : ''; };
  console.log(JSON.stringify({
    selected: [...doc.querySelectorAll('#pw-graph .dag-node')].filter((n) => n.getAttribute('aria-pressed') === 'true').map((n) => n.dataset.step),
    marked: doc.querySelectorAll('#pw-graph .pw-selected').length,
    hot: [...doc.querySelectorAll('#pw-graph path.dag-hot')].map((e) => e.dataset.from + '>' + e.dataset.to).sort(),
    edges: [...doc.querySelectorAll('#pw-graph path.dag-edge')].map((e) => e.dataset.from + '>' + e.dataset.to).sort(),
    inspector: text('#pw-details h2'),
    empty: text('#pw-details .pw-empty'),
  }));
  process.exit(0);
})().catch((e) => { console.error(e.stack || e); process.exit(1); });
`

type wgsView struct {
	Selected  []string
	Marked    int
	Hot       []string
	Edges     []string
	Inspector string
	Empty     string
}

type wgsAction struct {
	Type string `json:"type"`
	Step string `json:"step,omitempty"`
	Key  string `json:"key,omitempty"`
}

type wgsWorld struct {
	pp      ppWorld
	actions []wgsAction
	view    wgsView
}

func (w *wgsWorld) reset() {
	w.pp.close()
	*w = wgsWorld{}
}

func (w *wgsWorld) page() error {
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
	if err := w.pp.commit(time.Now(), ".cloche/pipeline.cloche", wgsWorkflow); err != nil {
		return err
	}
	return w.run()
}

func (w *wgsWorld) run() error {
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	acts := w.actions
	if acts == nil {
		acts = []wgsAction{}
	}
	b, err := json.Marshal(acts)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", wgsDriver, w.pp.server.URL, "/cloche/workflows", string(b))
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("page driver: %v\n%s", err, stderr.String())
	}
	w.view = wgsView{}
	return json.Unmarshal(out, &w.view)
}

func (w *wgsWorld) act(a wgsAction) error {
	w.actions = append(w.actions, a)
	return w.run()
}

func (w *wgsWorld) click(step string) error { return w.act(wgsAction{Type: "click", Step: step}) }

// wires is the edges of step in the workflow: incoming and outgoing.
func (w *wgsWorld) wires(step string, incoming bool) []string {
	var out []string
	for _, e := range w.view.Edges {
		from, to, _ := strings.Cut(e, ">")
		if from == step || (incoming && to == step) {
			out = append(out, e)
		}
	}
	return out
}

func (w *wgsWorld) hotIs(want []string, what string) error {
	if len(want) == 0 {
		return fmt.Errorf("the workflow has no wires for %s: bad fixture", what)
	}
	if !slices.Equal(w.view.Hot, want) {
		return fmt.Errorf("highlighted edges %v, want %s: %v", w.view.Hot, what, want)
	}
	return nil
}

func (w *wgsWorld) isSelected(step string) error {
	if !slices.Equal(w.view.Selected, []string{step}) {
		return fmt.Errorf("selected steps %v, want [%s]", w.view.Selected, step)
	}
	return nil
}

func initWorkflowGraphSelectionScenarios(ctx *godog.ScenarioContext) {
	w := &wgsWorld{}
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) { w.reset(); return c, nil })
	ctx.After(func(c context.Context, _ *godog.Scenario, _ error) (context.Context, error) { w.reset(); return c, nil })

	ctx.Step(`^the project workflows page shows a workflow graph with several steps$`, w.page)
	ctx.Step(`^the user clicks the step "([^"]*)"$`, w.click)
	ctx.Step(`^the user has clicked the step "([^"]*)"$`, w.click)
	ctx.Step(`^the pointer leaves the step "([^"]*)"$`, func(string) error { return w.act(wgsAction{Type: "mouseleave"}) })
	ctx.Step(`^the pointer hovers the step "([^"]*)"$`, func(s string) error { return w.act(wgsAction{Type: "mouseover", Step: s}) })
	ctx.Step(`^the step "([^"]*)" is selected$`, w.isSelected)
	ctx.Step(`^the step "([^"]*)" is not selected$`, func(s string) error {
		if slices.Contains(w.view.Selected, s) {
			return fmt.Errorf("%s is still selected", s)
		}
		return nil
	})
	ctx.Step(`^the incoming and outgoing edges of "([^"]*)" are highlighted$`, func(s string) error {
		return w.hotIs(w.wires(s, true), "the incoming and outgoing edges of "+s)
	})
	ctx.Step(`^the edges of "([^"]*)" are no longer highlighted$`, func(s string) error {
		for _, e := range w.wires(s, true) {
			if slices.Contains(w.view.Hot, e) && !slices.Contains(w.wires(w.view.Selected[0], true), e) {
				return fmt.Errorf("edge %s of %s is still highlighted", e, s)
			}
		}
		return nil
	})
	ctx.Step(`^the wires of "([^"]*)" are highlighted$`, func(s string) error {
		return w.hotIs(w.wires(s, false), "the wires of "+s)
	})
	ctx.Step(`^the step inspector shows "([^"]*)"$`, func(s string) error {
		if w.view.Inspector != s {
			return fmt.Errorf("inspector shows %q", w.view.Inspector)
		}
		return nil
	})
	ctx.Step(`^the step inspector shows its empty state$`, func() error {
		if w.view.Inspector != "" || !regexp.MustCompile(`^No step selected`).MatchString(w.view.Empty) {
			return fmt.Errorf("inspector shows %q / %q", w.view.Inspector, w.view.Empty)
		}
		return nil
	})
	ctx.Step(`^no step is selected$`, func() error {
		if len(w.view.Selected) != 0 || w.view.Marked != 0 {
			return fmt.Errorf("selected %v (%d marked)", w.view.Selected, w.view.Marked)
		}
		return nil
	})
	ctx.Step(`^no edges are highlighted$`, func() error {
		if len(w.view.Hot) != 0 {
			return fmt.Errorf("highlighted %v", w.view.Hot)
		}
		return nil
	})
	ctx.Step(`^the user clicks the steps "([^"]*)", "([^"]*)" and "([^"]*)" in turn$`, func(a, b, c string) error {
		for _, s := range []string{a, b, c} {
			if err := w.click(s); err != nil {
				return err
			}
		}
		return nil
	})
	ctx.Step(`^exactly one step is selected$`, func() error {
		if len(w.view.Selected) != 1 || w.view.Marked != 1 {
			return fmt.Errorf("selected %v (%d marked)", w.view.Selected, w.view.Marked)
		}
		return nil
	})
	ctx.Step(`^that step is "([^"]*)"$`, w.isSelected)
	ctx.Step(`^the user presses Enter on the step "([^"]*)"$`, func(s string) error {
		return w.act(wgsAction{Type: "keydown", Step: s, Key: "Enter"})
	})
	ctx.Step(`^the user presses Space on the step "([^"]*)"$`, func(s string) error {
		return w.act(wgsAction{Type: "keydown", Step: s, Key: " "})
	})
	ctx.Step(`^the step "([^"]*)" is selected and its edges are highlighted$`, func(s string) error {
		if err := w.isSelected(s); err != nil {
			return err
		}
		return w.hotIs(w.wires(s, true), "the edges of "+s)
	})
	ctx.Step(`^only the step "([^"]*)" is selected$`, func(s string) error {
		if err := w.isSelected(s); err != nil {
			return err
		}
		if w.view.Marked != 1 {
			return fmt.Errorf("%d steps marked", w.view.Marked)
		}
		return nil
	})
	ctx.Step(`^docs/web-dashboard.md says clicking a step selects it and clicking it again clears the selection$`, func() error {
		b, err := os.ReadFile(filepath.Join("..", "docs", "web-dashboard.md"))
		if err != nil {
			return err
		}
		doc := strings.ToLower(strings.Join(strings.Fields(string(b)), " "))
		for _, want := range []string{"clicking a step selects it", "clicking it again clears the selection"} {
			if !strings.Contains(doc, want) {
				return fmt.Errorf("docs/web-dashboard.md lacks %q", want)
			}
		}
		return nil
	})
}
