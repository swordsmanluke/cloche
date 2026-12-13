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

func labelBox(l goLabel) [4]float64 {
	tw := float64(len(l.Text)) * 6.6
	x0 := l.X
	switch l.Anchor {
	case "middle":
		x0 = l.X - tw/2
	case "end":
		x0 = l.X - tw
	}
	return [4]float64{x0, l.Y - 11, x0 + tw, l.Y + 3}
}

func distToSeg(px, py float64, a, b []float64) float64 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	t := 0.0
	if l := dx*dx + dy*dy; l > 0 {
		t = math.Max(0, math.Min(1, ((px-a[0])*dx+(py-a[1])*dy)/l))
	}
	return math.Hypot(px-(a[0]+t*dx), py-(a[1]+t*dy))
}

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

func spineIDs(n int) []string {
	ids := []string{"@start"}
	for i := 1; i <= n; i++ {
		ids = append(ids, fmt.Sprintf("step-%02d", i))
	}
	return append(ids, "done")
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
	ctx.Step(`^a\ workflow\ with\ twelve\ steps,\ a\ fix\ loop\ and\ an\ abort\ step$`, func() error {
		gow.wf = goChain(12, true).wf
		steps := append(gow.wf["steps"].([]map[string]any), goStep("fix", "agent"))
		wires := append(gow.wf["wires"].([]map[string]any),
			map[string]any{"from": "step-05", "result": "fail", "to": "fix"},
			map[string]any{"from": "fix", "result": "success", "to": "step-05"},
			map[string]any{"from": "step-03", "result": "fail", "to": "abort"})
		gow.wf["steps"], gow.wf["wires"] = steps, wires
		return nil
	})

	ctx.Step(`^the\ Workflows\ tab\ renders\ it\ in\ a\ panel\ wide\ enough\ for\ the\ whole\ drawing$`, func() error { return gow.renderAt(4000) })
	ctx.Step(`^the\ Workflows\ tab\ renders\ it\ in\ a\ panel\ narrower\ than\ its\ left\-to\-right\ drawing$`, func() error { return gow.renderAt(900) })
	ctx.Step(`^the\ Workflows\ tab\ renders\ it\ top\ to\ bottom$`, func() error { return gow.renderAt(900) })

	ctx.Step(`^the\ steps\ are\ laid\ out\ left\ to\ right\ along\ the\ happy\-path\ spine$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		return gow.spine(s, "ltr", spineIDs(3)...)
	})
	ctx.Step(`^the\ graph\ does\ not\ scroll\ horizontally$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		if s.SvgW > s.Panel {
			return fmt.Errorf("drawing is %vpx wide in a %vpx panel: it would scroll", s.SvgW, s.Panel)
		}
		return nil
	})
	ctx.Step(`^the\ steps\ are\ laid\ out\ top\ to\ bottom\ along\ the\ happy\-path\ spine$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		return gow.spine(s, "ttb", spineIDs(12)...)
	})
	ctx.Step(`^the\ graph\ is\ no\ wider\ than\ the\ panel$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		if s.SvgW > s.Panel {
			return fmt.Errorf("drawing is %vpx wide in a %vpx panel", s.SvgW, s.Panel)
		}
		return nil
	})

	ctx.Step(`^every\ edge\ label\ is\ shown\ next\ to\ its\ edge$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		if s.Orientation != "ttb" {
			return fmt.Errorf("graph is drawn %q, want ttb", s.Orientation)
		}
		for i := 1; i <= 12; i++ {
			from, text := fmt.Sprintf("step-%02d", i), fmt.Sprintf("passed-%02d", i)
			var found *goLabel
			for k := range s.Labels {
				if s.Labels[k].From == from && s.Labels[k].Text == text {
					found = &s.Labels[k]
				}
			}
			if found == nil {
				return fmt.Errorf("no label %q on the edge from %s", text, from)
			}
			best := math.Inf(1)
			for _, e := range s.Edges {
				if e.From != from || e.To != found.To {
					continue
				}
				b := labelBox(*found)
				cx, cy := (b[0]+b[2])/2, (b[1]+b[3])/2
				for j := 0; j+1 < len(e.Pts); j++ {
					best = math.Min(best, distToSeg(cx, cy, e.Pts[j], e.Pts[j+1]))
				}
			}
			if best > 60 {
				return fmt.Errorf("label %q is %.0fpx from its edge", text, best)
			}
		}
		return nil
	})
	ctx.Step(`^no\ edge\ label\ overlaps\ a\ step\ box\ or\ another\ label$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		for i, l := range s.Labels {
			for _, n := range s.Nodes {
				if overlap(labelBox(l), nodeBox(n)) {
					return fmt.Errorf("label %q overlaps step %s", l.Text, n.ID)
				}
			}
			for _, m := range s.Labels[i+1:] {
				if overlap(labelBox(l), labelBox(m)) {
					return fmt.Errorf("labels %q and %q overlap", l.Text, m.Text)
				}
			}
		}
		return nil
	})

	ctx.Step(`^the\ fix\-loop\ and\ abort\ steps\ sit\ in\ separate\ lanes\ beside\ the\ spine$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		if s.Orientation != "ttb" {
			return fmt.Errorf("graph is drawn %q, want ttb", s.Orientation)
		}
		spine, err := gow.lastNode(s, "step-01")
		if err != nil {
			return err
		}
		lanes := map[string]float64{}
		for _, id := range []string{"fix", "abort"} {
			n, err := gow.lastNode(s, id)
			if err != nil {
				return err
			}
			if n.X < spine.X+spine.W {
				return fmt.Errorf("%s is not beside the spine", id)
			}
			lanes[id] = n.X
		}
		if lanes["fix"] == lanes["abort"] {
			return fmt.Errorf("fix and abort share a lane (x=%v)", lanes["fix"])
		}
		return nil
	})
	ctx.Step(`^no\ step\ box\ overlaps\ another$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		return gow.noNodeOverlap(s)
	})

	ctx.Step(`^a\ workflow\ drawn\ left\ to\ right\ in\ a\ wide\ panel$`, func() error {
		gow.wf = goChain(12, false).wf
		if err := gow.renderAt(4000); err != nil {
			return err
		}
		if gow.snaps[0].Orientation != "ltr" {
			return fmt.Errorf("start state is %q, want ltr", gow.snaps[0].Orientation)
		}
		return nil
	})
	ctx.Step(`^the\ panel\ is\ resized\ to\ be\ narrower\ than\ the\ drawing$`, func() error { return gow.renderAt(4000, 900) })
	ctx.Step(`^the\ graph\ is\ redrawn\ top\ to\ bottom$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		return gow.spine(s, "ttb", spineIDs(12)...)
	})
	ctx.Step(`^the\ panel\ is\ resized\ back\ to\ a\ wide\ width$`, func() error { return gow.renderAt(4000, 900, 4000) })
	ctx.Step(`^the\ graph\ is\ redrawn\ left\ to\ right$`, func() error {
		s, err := gow.last()
		if err != nil {
			return err
		}
		return gow.spine(s, "ltr", spineIDs(12)...)
	})

	var doc string
	ctx.Step(`^a\ person\ reads\ the\ web\ dashboard\ documentation$`, func() error {
		b, err := os.ReadFile(filepath.Join(removalRepoRoot(), "docs/web-dashboard.md"))
		doc = strings.Join(strings.Fields(string(b)), " ")
		return err
	})
	ctx.Step(`^it\ explains\ that\ large\ workflows\ are\ drawn\ top\ to\ bottom\ and\ others\ left\ to\ right$`, func() error {
		for _, want := range []string{"drawn left to right when it fits the panel", "drawn top to bottom instead"} {
			if !strings.Contains(doc, want) {
				return fmt.Errorf("docs/web-dashboard.md does not say %q", want)
			}
		}
		return nil
	})
}
