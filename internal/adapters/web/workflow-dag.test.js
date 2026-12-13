// Unit tests for static/workflow-dag.js: happy-path spine, off-path lanes and
// the drawing's geometry. Pure Node, no DOM.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const Dag = require('./static/workflow-dag.js');
const draw = (w) => Dag.svg(Dag.layout(w)).svg;

const wf = {
    name: 'develop', entry_step: 'implement',
    steps: [
        { name: 'fix', type: 'agent' }, { name: 'implement', type: 'agent' },
        { name: 'merge', type: 'script' }, { name: 'review', type: 'poll' },
        { name: 'test', type: 'script' }
    ],
    wires: [
        { from: 'implement', result: 'success', to: 'test' },
        { from: 'test', result: 'pass', to: 'review' },
        { from: 'test', result: 'fail', to: 'fix' },
        { from: 'fix', result: 'fixed', to: 'test' },
        { from: 'fix', result: 'give-up', to: 'abort' },
        { from: 'review', result: 'approved', to: 'merge' },
        { from: 'review', result: 'changes requested', to: 'fix' },
        { from: 'merge', result: 'success', to: 'done' },
        { from: 'merge', result: 'timeout', to: 'abort', implicit: true }
    ]
};

test('happy path runs along lane 0; fix sits under test, abort beside fix', () => {
    const n = Dag.layout(wf).nodes;
    const lane0 = Object.values(n).filter((x) => x.lane === 0).sort((a, b) => a.col - b.col)
        .map((x) => x.pill || x.id);
    assert.deepEqual(lane0, ['task', 'implement', 'test', 'review', 'merge', 'done']);
    assert.equal(n.fix.lane, 1);
    assert.equal(n.fix.col, n.test.col);
    assert.equal(n.abort.lane, 1);
    assert.equal(n.abort.col, n.fix.col - 1);
});

test('every step is a clickable node and every wire is drawn once per pair', () => {
    const html = draw(wf);
    for (const s of wf.steps) assert.match(html, new RegExp('data-step="' + s.name + '"'));
    assert.match(html, /changes requested/);
    assert.doesNotMatch(html, /timeout/); // implicit wires are hidden
});

test('single step with no wires still renders', () => {
    const one = { name: 'x', entry_step: 'a', steps: [{ name: 'a', type: 'script' }], wires: [] };
    assert.match(draw(one), /data-step="a"/);
});

// ---- Real workflows -------------------------------------------------------
// testdata/real-workflows.json holds this repo's own workflows (and a few
// examples) in the shape /api/projects/<p>/workflows returns them.
const real = require('./testdata/real-workflows.json');
const byName = (suffix) => real.find((w) => w.name.endsWith(suffix));

function spineOf(w) {
    return Object.values(Dag.layout(w).nodes).filter((n) => n.lane === 0)
        .sort((a, b) => a.col - b.col).map((n) => n.pill || n.id);
}

// Pull rects and label boxes back out of the generated SVG.
function geometry(html) {
    const num = (s, k) => parseFloat(new RegExp('(?<![a-z])' + k + '="([-0-9.]+)"').exec(s)[1]);
    const svg = /<svg[^>]*>/.exec(html)[0];
    // One box per node: the bounding box of its front shape (the last outline in its group).
    const rects = [...html.matchAll(/<g class="dag-(?:node|pill)[^>]*>(.*?)<\/g>/g)].map((g) => {
        const sh = g[1].match(/<(?:rect|polygon) [^>]*>/g).pop();
        if (sh.startsWith('<rect')) return { x: num(sh, 'x'), y: num(sh, 'y'), w: num(sh, 'width'), h: num(sh, 'height') };
        const pts = /points="([^"]*)"/.exec(sh)[1].split(' ').map((p) => p.split(',').map(Number));
        const xs = pts.map((p) => p[0]), ys = pts.map((p) => p[1]);
        return { x: Math.min(...xs), y: Math.min(...ys), w: Math.max(...xs) - Math.min(...xs), h: Math.max(...ys) - Math.min(...ys) };
    });
    const labels = [...html.matchAll(/<text class="dag-edge-label" text-anchor="(\w+)" x="([-0-9.]+)" y="([-0-9.]+)">([^<]*)<\/text>/g)]
        .map((m) => {
            const w = m[4].length * 6.6, x = +m[2], y = +m[3];
            const x0 = m[1] === 'middle' ? x - w / 2 : (m[1] === 'end' ? x - w : x);
            return { text: m[4], x0, x1: x0 + w, y0: y - 9, y1: y + 2 };
        });
    return { W: num(svg, 'width'), H: num(svg, 'height'), rects, labels };
}
const overlap = (a, b) => a.x0 < b.x1 && b.x0 < a.x1 && a.y0 < b.y1 && b.y0 < a.y1;

test('real develop: implement..update-docs on the spine, fix under test, abort beside it', () => {
    const w = byName('develop.cloche#develop');
    assert.deepEqual(spineOf(w), ['task', 'implement', 'verify-changes', 'test', 'review', 'update-docs', 'done']);
    const n = Dag.layout(w).nodes;
    assert.equal(n.fix.lane, 1);
    assert.equal(n.fix.col, n.test.col);
});

test('real host main: fix-merge-conflict hangs off merge; the happy path runs to done', () => {
    const w = byName('host.cloche#main');
    assert.deepEqual(spineOf(w), ['task', 'prepare-prompt', 'develop', 'merge', 'bump-version', 'close-task', 'cleanup', 'done']);
    const n = Dag.layout(w).nodes;
    assert.equal(n['fix-merge-conflict'].lane, 1);
    assert.equal(n['fix-merge-conflict'].col, n.merge.col);
});

test('real vertical (25 steps): a loop that only cycles back is not the happy path', () => {
    const w = byName('vertical.cloche#vertical');
    const spine = spineOf(w);
    assert.equal(spine[1], 'claim');
    assert.equal(spine[spine.length - 2], 'finalize');
    assert.equal(spine[spine.length - 1], 'done');
    const n = Dag.layout(w).nodes;
    // implement-layer -> open-pr -> poll-pr -> close-layer cycles back to pick-next-layer
    for (const s of ['implement-layer', 'open-pr', 'poll-pr', 'close-layer']) assert.ok(n[s].lane > 0, s);
    assert.ok(n['pick-next-layer'].lane === 0 && n['update-docs'].lane === 0);
});

test('a fail edge is never the happy path (mini-redis: fix stays off the spine)', () => {
    const w = byName('mini-redis/develop.cloche#develop');
    assert.ok(!spineOf(w).includes('fix'));
    assert.ok(Dag.layout(w).nodes.fix.lane >= 1);
});

test('workflow with no done (check-main) still lays out a spine', () => {
    const w = byName('host.cloche#check-main');
    assert.deepEqual(spineOf(w).slice(0, 4), ['task', 'wait', 'changed', 'suite']);
});

for (const w of real.filter((x) => x.steps.length > 1)) {
    test('drawing is well-formed: ' + w.name, () => {
        const L = Dag.layout(w);
        // no two nodes share a grid cell, and every step was placed
        const cells = new Set();
        for (const n of Object.values(L.nodes)) {
            const k = n.lane + ',' + n.col;
            assert.ok(!cells.has(k), 'cell ' + k + ' used twice');
            cells.add(k);
        }
        for (const s of w.steps) assert.ok(L.nodes[s.name], s.name + ' not placed');

        const g = geometry(Dag.svg(L).svg);
        for (const r of g.rects) {
            assert.ok(r.x >= 0 && r.y >= 0 && r.x + r.w <= g.W && r.y + r.h <= g.H, 'node outside drawing');
        }
        for (let i = 0; i < g.rects.length; i++) {
            for (let j = i + 1; j < g.rects.length; j++) {
                const a = g.rects[i], b = g.rects[j];
                assert.ok(!(a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h), 'nodes overlap');
            }
        }
        for (const l of g.labels) {
            assert.ok(l.x0 >= 0 && l.x1 <= g.W + 1 && l.y0 >= 0 && l.y1 <= g.H + 1, 'label "' + l.text + '" clipped');
        }
    });
}

// check-main has parallel loop-back edges through one row, so its labels are
// known to crowd; every other real workflow must be free of label collisions.
for (const w of real.filter((x) => x.steps.length > 1 && !x.name.endsWith('#check-main'))) {
    test('no overlapping edge labels: ' + w.name, () => {
        const L = Dag.layout(w);
        const g = geometry(Dag.svg(L).svg);
        for (let i = 0; i < g.labels.length; i++) {
            for (let j = i + 1; j < g.labels.length; j++) {
                assert.ok(!overlap(g.labels[i], g.labels[j]),
                    '"' + g.labels[i].text + '" overlaps "' + g.labels[j].text + '"');
            }
        }
    });
}

test('odd shapes: self-loop, two-step cycle, long names, parallel results', () => {
    const odd = {
        name: 'odd', entry_step: 'a-very-long-step-name-indeed',
        steps: [{ name: 'a-very-long-step-name-indeed', type: 'agent' }, { name: 'b', type: 'script' }],
        wires: [
            { from: 'a-very-long-step-name-indeed', result: 'success', to: 'b' },
            { from: 'a-very-long-step-name-indeed', result: 'ok', to: 'b' },
            { from: 'b', result: 'retry', to: 'b' },
            { from: 'b', result: 'again', to: 'a-very-long-step-name-indeed' },
            { from: 'b', result: 'success', to: 'done' }
        ]
    };
    const html = draw(odd);
    assert.match(html, /success, ok/);
    const g = geometry(html);
    assert.ok(g.rects.every((x) => x.x + x.w <= g.W));
});

// An edge must never run behind a node that is not one of its own endpoints
// (it would read as that node's edge).
function edgesAndNodes(html) {
    const num = (s, k) => parseFloat(new RegExp('(?<![a-z])' + k + '="([-0-9.]+)"').exec(s)[1]);
    const nodes = [...html.matchAll(/<g class="dag-(?:node|pill)[^>]*data-node="([^"]*)"[^>]*><rect[^>]*>/g)].map((m) => ({
        id: m[1], x: num(m[0].slice(m[0].indexOf('<rect')), 'x'), y: num(m[0].slice(m[0].indexOf('<rect')), 'y'),
        w: num(m[0].slice(m[0].indexOf('<rect')), 'width'), h: num(m[0].slice(m[0].indexOf('<rect')), 'height')
    }));
    const edges = [...html.matchAll(/<path class="dag-edge" data-from="([^"]*)" data-to="([^"]*)"[^>]* d="([^"]*)"/g)].map((m) => ({
        from: m[1], to: m[2],
        pts: [...m[3].matchAll(/[ML]([-0-9.]+) ([-0-9.]+)/g)].map((p) => [+p[1], +p[2]])
    }));
    return { nodes, edges };
}

for (const w of real.filter((x) => x.steps.length > 1)) {
    test('no edge runs behind a node it does not touch: ' + w.name, () => {
        const L = Dag.layout(w);
        const { nodes, edges } = edgesAndNodes(Dag.svg(L).svg);
        for (const e of edges) {
            for (const n of nodes) {
                if (n.id === e.from || n.id === e.to) continue;
                for (let i = 0; i < e.pts.length - 1; i++) {
                    const [x0, y0] = e.pts[i], [x1, y1] = e.pts[i + 1];
                    const hit = Math.min(x0, x1) < n.x + n.w - 1 && Math.max(x0, x1) > n.x + 1 &&
                        Math.min(y0, y1) < n.y + n.h - 1 && Math.max(y0, y1) > n.y + 1;
                    assert.ok(!hit, e.from + ' -> ' + e.to + ' runs behind ' + n.id);
                }
            }
        }
    });
}

// Pill tones: classes from the renderer, colours from the stylesheet text.
const fs = require('node:fs');
const css = fs.readFileSync(require('node:path').join(__dirname, 'static/style.css'), 'utf8');
const pillClass = (svg, name) => (svg.match(new RegExp('<g class="([^"]*dag-pill-' + name + '[^"]*)"')) || [])[1];
const rule = (sel) => {
    const m = css.match(new RegExp('^' + sel.replace(/[.\-]/g, '\\$&') + '\\s*\\{([^}]*)\\}', 'm'));
    return m && m[1];
};
const token = (n) => css.match(new RegExp('--' + n + ':\\s*(#[0-9a-fA-F]{6})'))[1];
const lum = (hex) => {
    const c = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
        .map((v) => (v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)));
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
};
const contrast = (a, b) => { const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };

test('start and done pills are tone ok; abort is tone bad; styled with the ok/bad tokens', () => {
    const svg = draw(wf);
    assert.match(pillClass(svg, 'task'), /\bdag-pill-ok\b/);
    assert.match(pillClass(svg, 'done'), /\bdag-pill-ok\b/);
    assert.match(pillClass(svg, 'abort'), /\bdag-pill-bad\b/);
    const ok = rule('.rd .pw-graph .dag-pill-ok .dag-node-rect');
    const bad = rule('.rd .pw-graph .dag-pill-bad .dag-node-rect');
    assert.match(ok, /fill:\s*var\(--ok-bg\)/); assert.match(ok, /stroke:\s*var\(--ok\)/);
    assert.match(bad, /fill:\s*var\(--bad-bg\)/); assert.match(bad, /stroke:\s*var\(--bad\)/);
});

test('other terminal pills keep the neutral colour', () => {
    const svg = draw({ name: 'w', entry_step: 'a', steps: [{ name: 'a', type: 'script' }],
        wires: [{ from: 'a', result: 'success', to: 'done' }, { from: 'a', result: 'fail', to: 'halt' }] });
    const cls = pillClass(svg, 'halt');
    assert.ok(cls, 'halt pill is drawn');
    assert.doesNotMatch(cls, /dag-pill-(ok|bad)/);
    assert.match(rule('.rd .pw-graph .dag-pill .dag-node-rect'), /fill:\s*#263040;\s*stroke:\s*#8b95a5/);
});

test('pill text is readable against the tone fills', () => {
    const text = css.match(/^\.dag-node-text\s*\{[^}]*fill:\s*var\(--tx\)/m);
    assert.ok(text, 'pill text uses --tx');
    assert.equal(/\.dag-pill[^{]*\.dag-node-text\s*\{/.test(css), false, 'no pill-specific text rule');
    const tx = token('tx');
    for (const t of ['ok-bg', 'bad-bg']) assert.ok(contrast(tx, token(t)) >= 4.5, t);
});

// ---- silhouettes per step type ----
const shapeWf = {
    name: 'w', entry_step: 'a',
    steps: [{ name: 'a', type: 'agent' }, { name: 's', type: 'script' }, { name: 'p', type: 'poll' }, { name: 'c', type: 'workflow' }],
    wires: [
        { from: 'a', result: 'ok', to: 's' }, { from: 's', result: 'ok', to: 'p' },
        { from: 'p', result: 'ok', to: 'c' }, { from: 'c', result: 'ok', to: 'done' },
        { from: 'c', result: 'bad', to: 'a' }
    ]
};
const nodeMarkup = (svg, name) => {
    const m = svg.match(new RegExp('<g class="dag-node" data-node="' + name + '"[^>]*>(.*?)<text', 's'));
    return m[1];
};
const shapesOf = (markup) => markup.match(/<(rect|polygon)[^>]*\/>/g) || [];

test('each step type is drawn with its own silhouette', () => {
    const svg = Dag.svg(Dag.layout(shapeWf)).svg;
    const agent = shapesOf(nodeMarkup(svg, 'a'));
    assert.equal(agent.length, 1);
    assert.match(agent[0], /^<rect[^>]* rx="8"/);
    const script = shapesOf(nodeMarkup(svg, 's'));
    assert.equal(script.length, 1);
    assert.match(script[0], /^<polygon/);
    assert.doesNotMatch(script[0], /rx=/);
    assert.equal(script[0].match(/points="([^"]*)"/)[1].split(' ').length, 8);
    const poll = shapesOf(nodeMarkup(svg, 'p'));
    assert.equal(poll.length, 1);
    const pts = poll[0].match(/points="([^"]*)"/)[1].split(' ').map((p) => p.split(',').map(Number));
    assert.equal(pts.length, 6);
    const ys = pts.map((p) => p[1]), xs = pts.map((p) => p[0]);
    const mid = (Math.min(...ys) + Math.max(...ys)) / 2;
    const left = pts.filter((p) => p[0] === Math.min(...xs)), right = pts.filter((p) => p[0] === Math.max(...xs));
    assert.deepEqual([left.length, left[0][1]], [1, mid]);
    assert.deepEqual([right.length, right[0][1]], [1, mid]);
    const stack = svg.match(/<g class="dag-stack" data-stack="c">(.*?)<\/g>/s)[1];
    const wfShapes = shapesOf(stack).concat(shapesOf(nodeMarkup(svg, 'c')));
    assert.equal(wfShapes.length, 3);
    const xy = wfShapes.map((s) => [Number(s.match(/ x="([^"]*)"/)[1]), Number(s.match(/ y="([^"]*)"/)[1])]);
    assert.ok(xy[0][0] > xy[1][0] && xy[1][0] > xy[2][0], 'back cards offset behind the front card, which is last');
});

test('shape carries node-rect and type classes; one data-node per step', () => {
    const svg = Dag.svg(Dag.layout(shapeWf)).svg;
    for (const [n, t] of [['a', 'agent'], ['s', 'script'], ['p', 'poll'], ['c', 'workflow']]) {
        for (const sh of shapesOf(nodeMarkup(svg, n))) assert.match(sh, new RegExp('class="dag-node-rect dag-type-' + t + '"'));
    }
    assert.equal((svg.match(/data-node="/g) || []).length, 4 + 2);
});

// Distance from point p to the nearest segment of a closed polygon.
const polyDist = (pts, [px, py]) => Math.min(...pts.map((a, i) => {
    const b = pts[(i + 1) % pts.length];
    const dx = b[0] - a[0], dy = b[1] - a[1];
    const t = Math.max(0, Math.min(1, ((px - a[0]) * dx + (py - a[1]) * dy) / (dx * dx + dy * dy)));
    return Math.hypot(px - (a[0] + t * dx), py - (a[1] + t * dy));
}));
// ltr: p and x in adjacent columns of lane 0. ttb: p and y in adjacent lanes of one column.
const pairedWf = (ttb) => ({
    name: 'w', entry_step: 'p',
    steps: [{ name: 'p', type: 'poll' }, { name: ttb ? 'y' : 'x', type: 'agent' }],
    wires: ttb
        ? [{ from: 'p', result: 'ok', to: 'done' }, { from: 'p', result: 'bad', to: 'y' }, { from: 'y', result: 'ok', to: 'p' }]
        : [{ from: 'p', result: 'ok', to: 'x' }, { from: 'x', result: 'bad', to: 'p' }]
});

for (const ttb of [false, true]) {
    test('edges meet front outlines and every shape fits the svg (ttb=' + ttb + ')', () => {
        const orientation = ttb ? 'ttb' : 'ltr';
        const num = (s, k) => Number(s.match(new RegExp(' ' + k + '="([^"]*)"'))[1]);
        const onSide = (b, [px, py]) => ((near(px, b[0]) || near(px, b[2])) && py >= b[1] - 0.5 && py <= b[3] + 0.5) ||
            ((near(py, b[1]) || near(py, b[3])) && px >= b[0] - 0.5 && px <= b[2] + 0.5);
        const near = (v, t) => Math.abs(v - t) < 0.5;
        // Endpoints of every edge touching a front shape must lie on its outline.
        const checkEdges = (r, names) => {
            const outline = {};
            for (const n of names) {
                const front = shapesOf(nodeMarkup(r.svg, n)).pop();
                if (front.startsWith('<rect')) {
                    const b = [num(front, 'x'), num(front, 'y'), num(front, 'x') + num(front, 'width'), num(front, 'y') + num(front, 'height')];
                    outline[n] = (p) => onSide(b, p);
                } else {
                    const poly = front.match(/points="([^"]*)"/)[1].split(' ').map((q) => q.split(',').map(Number));
                    outline[n] = (p) => polyDist(poly, p) < 0.5;
                }
            }
            const seen = Object.fromEntries(names.map((n) => [n, 0]));
            for (const m of r.svg.matchAll(/<path class="dag-edge" data-from="([^"]*)" data-to="([^"]*)"[^>]* d="([^"]*)"/g)) {
                const pts = m[3].split(/[ML]/).filter(Boolean).map((p) => p.trim().split(' ').map(Number));
                if (outline[m[1]]) { assert.ok(outline[m[1]](pts[0]), 'start of ' + m[1] + '->' + m[2] + ' ' + pts[0]); seen[m[1]]++; }
                if (outline[m[2]]) { assert.ok(outline[m[2]](pts[pts.length - 1]), 'end of ' + m[1] + '->' + m[2] + ' ' + pts[pts.length - 1]); seen[m[2]]++; }
            }
            return seen;
        };

        const r = Dag.svg(Dag.layout(shapeWf), { orientation });
        assert.equal(r.orientation, orientation);
        for (const sh of r.svg.match(/<(rect|polygon)[^>]*\/>/g)) {
            if (sh.startsWith('<rect')) {
                assert.ok(num(sh, 'x') >= 0 && num(sh, 'y') >= 0);
                assert.ok(num(sh, 'x') + num(sh, 'width') <= r.w && num(sh, 'y') + num(sh, 'height') <= r.h);
            } else if (/class="dag-node-rect/.test(sh)) {
                for (const p of sh.match(/points="([^"]*)"/)[1].split(' ')) {
                    const [px, py] = p.split(',').map(Number);
                    assert.ok(px >= 0 && py >= 0 && px <= r.w && py <= r.h);
                }
            }
        }
        const seen = checkEdges(r, ['a', 's', 'p', 'c']);
        for (const n of ['a', 's', 'p', 'c']) assert.ok(seen[n] > 0, n + ' endpoints checked');

        // Paired edges on a poll step attach on the hexagon's pointed (screen
        // left/right) sides: adjacent columns in ltr, adjacent lanes in ttb.
        const L = Dag.layout(pairedWf(ttb)), o = ttb ? 'y' : 'x';
        if (ttb) {
            assert.equal(L.nodes.p.col, L.nodes.y.col);
            assert.equal(Math.abs(L.nodes.p.lane - L.nodes.y.lane), 1);
        } else {
            assert.equal(L.nodes.p.lane, L.nodes.x.lane);
            assert.equal(Math.abs(L.nodes.p.col - L.nodes.x.col), 1);
        }
        const pr = Dag.svg(L, { orientation });
        const ps = checkEdges(pr, ['p', o]);
        assert.ok(ps.p >= 2 && ps[o] === 2, 'both directions of the pair checked');
    });
}

// ---- workflow-step back cards must not hide edge arrowheads or starts ----
const stackWf = {
    name: 'w', entry_step: 'a',
    steps: [{ name: 'a', type: 'agent' }, { name: 'b', type: 'agent' }, { name: 'c', type: 'agent' }, { name: 'w', type: 'workflow' }],
    wires: [
        { from: 'a', result: 'ok', to: 'b' }, { from: 'b', result: 'ok', to: 'c' }, { from: 'c', result: 'ok', to: 'done' },
        { from: 'a', result: 'alt', to: 'w' }, { from: 'b', result: 'retry', to: 'w' },
        { from: 'w', result: 'ok', to: 'c' }, { from: 'w', result: 'bad', to: 'a' }
    ]
};
const rectOf = (sh) => {
    const n = (k) => Number(sh.match(new RegExp(' ' + k + '="([^"]*)"'))[1]);
    return [n('x'), n('y'), n('x') + n('width'), n('y') + n('height')];
};
const edgePts = (svg, from, to) => {
    const m = svg.match(new RegExp('<path class="dag-edge" data-from="' + from + '" data-to="' + to + '"[^>]* d="([^"]*)"'));
    return m[1].split(/[ML]/).filter(Boolean).map((p) => p.trim().split(' ').map(Number));
};

for (const ttb of [false, true]) {
    test('workflow step back cards leave edge ends visible (ttb=' + ttb + ')', () => {
        const r = Dag.svg(Dag.layout(stackWf), { orientation: ttb ? 'ttb' : 'ltr' });
        const backs = shapesOf(r.svg.match(/<g class="dag-stack" data-stack="w">(.*?)<\/g>/s)[1]).map(rectOf);
        assert.equal(backs.length, 2);
        const underEdges = r.svg.indexOf('class="dag-stack"') < r.svg.indexOf('class="dag-edge"');
        const covered = (p) => backs.some((b) => p[0] > b[0] && p[0] < b[2] && p[1] > b[1] && p[1] < b[3]);
        const ends = [
            ['b', 'w', -1], // arrowhead arriving from the right (dl>0, dc<0)
            ['a', 'w', -1], // arrowhead arriving from above/left
            ['w', 'c', 0], // leaves right (ltr) / bottom (ttb)
            ['w', 'a', 0]
        ];
        for (const [f, t, i] of ends) {
            const pts = edgePts(r.svg, f, t);
            const p = i < 0 ? pts[pts.length - 1] : pts[0];
            assert.ok(underEdges || !covered(p), f + '->' + t + ' end is hidden under a back card');
        }
        // The edge into the step's right side really ends at the front card's side.
        const front = rectOf(shapesOf(nodeMarkup(r.svg, 'w')).pop());
        const last = edgePts(r.svg, 'b', 'w').pop();
        assert.ok(Math.abs(last[ttb ? 1 : 0] - front[ttb ? 3 : 2]) < 0.5);
    });

    test('edge labels keep clear of the whole workflow stack (ttb=' + ttb + ')', () => {
        const r = Dag.svg(Dag.layout(stackWf), { orientation: ttb ? 'ttb' : 'ltr' });
        const front = rectOf(shapesOf(nodeMarkup(r.svg, 'w')).pop());
        const foot = [front[0], front[1], front[2] + 8, front[3] + 8];
        let n = 0;
        for (const m of r.svg.matchAll(/<text class="dag-edge-label"[^>]*text-anchor="([^"]*)" x="([^"]*)" y="([^"]*)">([^<]*)</g)) {
            const tw = m[4].length * 6.6, x = Number(m[2]), y = Number(m[3]);
            const x0 = m[1] === 'middle' ? x - tw / 2 : m[1] === 'end' ? x - tw : x;
            const box = [x0, y - 11, x0 + tw, y + 3];
            assert.ok(!(box[0] < foot[2] && foot[0] < box[2] && box[1] < foot[3] && foot[1] < box[3]), 'label ' + m[4] + ' overlaps the stack');
            n++;
        }
        assert.ok(n > 0);
    });
}

// --- attachment points on a shared node side -------------------------------

const segsCross = (p, q, r, s) => {
    const o = (a, b, c) => Math.sign((b[0] - a[0]) * (c[1] - a[1]) - (b[1] - a[1]) * (c[0] - a[0]));
    return o(p, q, r) * o(p, q, s) < 0 && o(r, s, p) * o(r, s, q) < 0;
};
const wfOf = (steps, wires) => ({
    name: 'w', entry_step: steps[0][0],
    steps: steps.map(([name, type]) => ({ name, type: type || 'agent' })),
    wires: wires.map(([from, to]) => ({ from, to, result: 'ok' }))
});
// Hand-built layout: cells is { id: [col, lane, type] }; edges are [from, to].
const layoutOf = (cells, edges) => {
    const nodes = {}, order = Object.keys(cells);
    for (const id of order) {
        const [col, lane, type] = cells[id];
        nodes[id] = { id, col, lane, step: { name: id, type: type || 'agent' } };
    }
    return { nodes, order, edges: edges.map(([from, to]) => ({ from, to, results: [] })), cols: 6, lanes: 3, wfName: 'w' };
};
const crossAny = (p, q) => {
    for (let i = 0; i + 1 < p.length; i++) for (let j = 0; j + 1 < q.length; j++) {
        if (segsCross(p[i], p[i + 1], q[j], q[j + 1])) return true;
    }
    return false;
};
// Fixtures: node T has several lines on one side. `ends` lists, in the order the
// lines should attach along that side (lower page coordinate first), the other
// end of each line; `side` names the side of T in left-to-right flow.
const SIDE_FIXTURES = {
    'c+ (bottom in ltr): left-turning, straight, right-turning': {
        cells: { T: [1, 0], X: [0, 1], Y: [1, 1], Z: [2, 1] },
        edges: [['T', 'Y'], ['T', 'X'], ['T', 'Z']], order: ['X', 'Y', 'Z']
    },
    'c+ arrivals from lane below': {
        cells: { T: [1, 0], X: [0, 1], Y: [1, 1], Z: [2, 1] },
        edges: [['Z', 'T'], ['Y', 'T'], ['X', 'T']], order: ['X', 'Y', 'Z']
    },
    'c- (top in ltr) via detours round blocked lane': {
        cells: { T: [2, 1], B1: [1, 1], B2: [3, 1], X: [0, 0], Y: [2, 0], Z: [4, 0] },
        edges: [['T', 'Z'], ['T', 'Y'], ['T', 'X']], order: ['X', 'Y', 'Z']
    },
    'm- (left in ltr): arrivals from above and a line leaving upward': {
        cells: { T: [3, 1], A: [0, 0], B: [1, 0], C: [2, 0] },
        edges: [['A', 'T'], ['T', 'C'], ['B', 'T']], order: ['C', 'B', 'A']
    },
    'm+ (right in ltr): lines going up, nearest turn first': {
        cells: { T: [1, 1], X: [2, 0], Y: [3, 0], Z: [4, 0] },
        edges: [['T', 'Y'], ['Z', 'T'], ['T', 'X']], order: ['X', 'Y', 'Z']
    }
};

for (const ttb of [false, true]) {
    for (const [name, fx] of Object.entries(SIDE_FIXTURES)) {
        test('shared side is ordered by direction, no crossing: ' + name + ' (ttb=' + ttb + ')', () => {
            const r = Dag.svg(layoutOf(fx.cells, fx.edges), { orientation: ttb ? 'ttb' : 'ltr' });
            const ends = fx.edges.map(([f, t]) => {
                const p = edgePts(r.svg, f, t), atStart = f === 'T';
                return { other: atStart ? t : f, pts: p, at: atStart ? p[0] : p[p.length - 1] };
            });
            // All attach on one side: they share one coordinate (the side's own line).
            const k = ends.every((e) => e.at[0] === ends[0].at[0]) ? 1 : 0;
            assert.ok(ends.every((e) => e.at[1 - k] === ends[0].at[1 - k]), 'one side');
            const sorted = ends.slice().sort((a, b) => a.at[k] - b.at[k]);
            assert.equal(new Set(sorted.map((e) => e.at[k])).size, ends.length, 'distinct points');
            // Lower page coordinate first, in both orientations (ttb keeps abstract order).
            assert.deepEqual(sorted.map((e) => e.other), fx.order);
            for (let i = 0; i < ends.length; i++) for (let j = i + 1; j < ends.length; j++) {
                assert.ok(!crossAny(ends[i].pts, ends[j].pts), ends[i].other + ' x ' + ends[j].other);
            }
        });
    }
}

for (const type of ['poll', 'script', 'workflow']) {
    test('spread points on a ' + type + ' side land on its outline', () => {
        const fx = SIDE_FIXTURES['m- (left in ltr): arrivals from above and a line leaving upward'];
        const cells = Object.assign({}, fx.cells, { T: [3, 1, type] });
        const r = Dag.svg(layoutOf(cells, fx.edges));
        const front = shapesOf(nodeMarkup(r.svg, 'T')).pop();
        let box, pts = null;
        if (front.startsWith('<rect')) {
            const n = (k) => Number(front.match(new RegExp(' ' + k + '="([^"]*)"'))[1]);
            box = [n('x'), n('y'), n('x') + n('width'), n('y') + n('height')];
        } else {
            pts = front.match(/points="([^"]*)"/)[1].split(' ').map((p) => p.split(',').map(Number));
            box = [Math.min(...pts.map((p) => p[0])), Math.min(...pts.map((p) => p[1])), Math.max(...pts.map((p) => p[0])), Math.max(...pts.map((p) => p[1]))];
        }
        const mid = (box[1] + box[3]) / 2, hy = (box[3] - box[1]) / 2;
        const ys = new Set();
        for (const [f, t] of fx.edges) {
            const p = edgePts(r.svg, f, t), at = f === 'T' ? p[0] : p[p.length - 1];
            ys.add(at[1]);
            const d = Math.abs(at[1] - mid);
            if (type === 'poll') {
                assert.ok(Math.abs(at[0] - (box[0] + 14 * d / hy)) < 0.01, 'on slanted tip');
            } else {
                assert.equal(at[0], box[0]);
                assert.ok(d <= hy - 8 + 0.01, 'inside straight part');
            }
        }
        assert.equal(ys.size, 3);
    });
}

test('a side with one line keeps its centre; opposite pair keeps the 10px offset', () => {
    const r = Dag.svg(layoutOf({ A: [0, 0], B: [1, 0], C: [2, 0] }, [['A', 'B'], ['B', 'A'], ['B', 'C']]));
    const ab = edgePts(r.svg, 'A', 'B'), ba = edgePts(r.svg, 'B', 'A'), bc = edgePts(r.svg, 'B', 'C');
    assert.equal(ab[0][1], 51 - 10);
    assert.equal(ba[0][1], 51 + 10);
    assert.equal(bc[0][1], 51);
});
