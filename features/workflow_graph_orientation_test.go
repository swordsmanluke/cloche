package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

func init() { registerScenarios(initWorkflowGraphOrientationScenarios) }

// goDriver loads the real Workflows tab template and scripts in jsdom, with the
// graph panel's width stubbed to each width in turn (a window resize between
// them), and prints the drawing's geometry after each as JSON.
const goDriver = `
const fs = require('fs'), path = require('path');
const { JSDOM } = require('jsdom');
const web = process.argv[1], data = JSON.parse(process.argv[2]), widths = JSON.parse(process.argv[3]);
const read = (p) => fs.readFileSync(path.join(web, p), 'utf8');
const body = (file, name) => { const raw = read(file); return raw.slice(raw.indexOf('{{define "' + name + '"}}') + name.length + 13); };
const page = body('templates/project_workflows.html', 'content');
const html = page.slice(0, page.indexOf('{{define "scripts"}}'))
  .replace('{{.Workflows}}', JSON.stringify(data))
  .replace('{{template "project-head" .Head}}', '')
  .replace(/\{\{[^}]*\}\}/g, '');
const dom = new JSDOM('<!DOCTYPE html><body>' + html + '</body>', { url: 'http://localhost/cloche/workflows', runScripts: 'outside-only' });
const w = dom.window;
let width = widths[0];
Object.defineProperty(w.HTMLElement.prototype, 'clientWidth', { get() { return this.id === 'pw-graph' ? width : 0; } });
const snap = () => {
  const g = w.document.getElementById('pw-graph');
  const svg = g.querySelector('svg');
  const num = (e, a) => parseFloat(e.getAttribute(a));
  return {
    panel: width, orientation: g.getAttribute('data-orientation'), svgW: num(svg, 'width'), svgH: num(svg, 'height'),
    nodes: [...svg.querySelectorAll('[data-node]')].map((n) => { const r = n.querySelector('rect');
      return { id: n.getAttribute('data-node'), step: n.getAttribute('data-step'), x: num(r, 'x'), y: num(r, 'y'), w: num(r, 'width'), h: num(r, 'height') }; }),
    edges: [...svg.querySelectorAll('path.dag-edge')].map((p) => ({ from: p.dataset.from, to: p.dataset.to,
      pts: p.getAttribute('d').split(/[ML]/).filter(Boolean).map((s) => s.trim().split(' ').map(Number)) })),
    labels: [...svg.querySelectorAll('text.dag-edge-label')].map((t) => ({ from: t.dataset.from, to: t.dataset.to, text: t.textContent,
      x: num(t, 'x'), y: num(t, 'y'), anchor: t.getAttribute('text-anchor') })),
  };
};
for (const js of ['static/workflow-dag.js', 'static/project.js', 'static/project-workflows.js']) w.eval(read(js));
const out = [snap()];
for (const next of widths.slice(1)) { width = next; w.dispatchEvent(new w.Event('resize')); out.push(snap()); }
console.log(JSON.stringify(out));
`

type goNode struct {
	ID, Step   string
	X, Y, W, H float64
}
type goEdge struct {
	From, To string
	Pts      [][]float64
}
type goLabel struct {
	From, To, Text string
	X, Y           float64
	Anchor         string
}
type goSnap struct {
	Panel       float64
	Orientation string
	SvgW, SvgH  float64
	Nodes       []goNode
	Edges       []goEdge
	Labels      []goLabel
}

type goWorld struct {
	wf     map[string]any
	widths []float64
	snaps  []goSnap
}

var gow *goWorld

func goStep(name, typ string) map[string]any {
	return map[string]any{"name": name, "type": typ, "timeout": "90m", "source": "x"}
}

// goChain builds n steps wired on success in a row, ending at done. Every
// transition's result gets a distinct label when labelled.
func goChain(n int, labelled bool) *goWorld {
	wf := map[string]any{"name": "big", "kind": "container", "file": ".cloche/big.cloche", "revision": "abc", "source": "x", "trendsURL": "/t", "entry_step": "step-01"}
	var steps, wires []map[string]any
	for i := 1; i <= n; i++ {
		steps = append(steps, goStep(fmt.Sprintf("step-%02d", i), "script"))
		to := "done"
		if i < n {
			to = fmt.Sprintf("step-%02d", i+1)
		}
		res := "success"
		if labelled {
			res = fmt.Sprintf("passed-%02d", i)
		}
		wires = append(wires, map[string]any{"from": fmt.Sprintf("step-%02d", i), "result": res, "to": to})
	}
	wf["steps"], wf["wires"] = steps, wires
	return &goWorld{wf: wf}
}

func (g *goWorld) render() error {
	data, err := json.Marshal(map[string]any{"workflows": []any{g.wf}})
	if err != nil {
		return err
	}
	widths, err := json.Marshal(g.widths)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(webDir)
	if err != nil {
		return err
	}
	cmd := exec.Command("node", "-e", goDriver, abs, string(data), string(widths))
	cmd.Env = append(os.Environ(), "NODE_PATH="+filepath.Join(abs, "node_modules"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("page driver (needs node and jsdom: npm install in %s): %v\n%s", webDir, err, stderr.String())
	}
	return json.Unmarshal(out, &g.snaps)
}

func (g *goWorld) last() (*goSnap, error) {
	if len(g.snaps) == 0 {
		return nil, fmt.Errorf("nothing was rendered")
	}
	return &g.snaps[len(g.snaps)-1], nil
}

func (g *goWorld) lastNode(s *goSnap, id string) (goNode, error) {
	for _, n := range s.Nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return goNode{}, fmt.Errorf("no node %q in the drawing", id)
}

func (g *goWorld) renderAt(widths ...float64) error {
	g.widths = widths
	return g.render()
}

func overlap(a, b [4]float64) bool { return a[0] < b[2] && b[0] < a[2] && a[1] < b[3] && b[1] < a[3] }

func nodeBox(n goNode) [4]float64 { return [4]float64{n.X, n.Y, n.X + n.W, n.Y + n.H} }

func (g *goWorld) spine(s *goSnap, wantOrientation string, ids ...string) error {
	if s.Orientation != wantOrientation {
		return fmt.Errorf("graph is drawn %q, want %q", s.Orientation, wantOrientation)
	}
	var prev *goNode
	for _, id := range ids {
		n, err := g.lastNode(s, id)
		if err != nil {
			return err
		}
		if prev != nil {
			cx, cy := n.X+n.W/2, n.Y+n.H/2
			px, py := prev.X+prev.W/2, prev.Y+prev.H/2
			if wantOrientation == "ltr" && !(math.Abs(cy-py) < 1 && cx > px) {
				return fmt.Errorf("%s is not to the right of the previous step on one row", id)
			}
			if wantOrientation == "ttb" && !(math.Abs(cx-px) < 1 && cy > py) {
				return fmt.Errorf("%s is not below the previous step in one column", id)
			}
		}
		nn := n
		prev = &nn
	}
	return nil
}

func (g *goWorld) noNodeOverlap(s *goSnap) error {
	for i, a := range s.Nodes {
		for _, b := range s.Nodes[i+1:] {
			if overlap(nodeBox(a), nodeBox(b)) {
				return fmt.Errorf("step boxes %s and %s overlap", a.ID, b.ID)
			}
		}
	}
	return nil
}

func initWorkflowGraphOrientationScenarios(ctx *godog.ScenarioContext) {
	ctx.Before(func(c context.Context, _ *godog.Scenario) (context.Context, error) {
		gow = &goWorld{}
		return c, nil
	})

	chain := func(n int, labelled bool) func() error {
		return func() error { gow.wf = goChain(n, labelled).wf; return nil }
	}
	ctx.Step(`^a\ workflow\ with\ three\ steps\ on\ its\ happy\ path$`, chain(3, false))
	ctx.Step(`^a\ workflow\ with\ twelve\ steps\ on\ its\ happy\ path$`, chain(12, false))
	ctx.Step(`^a\ workflow\ with\ twelve\ steps\ whose\ transitions\ have\ result\ labels$`, chain(12, true))

}
