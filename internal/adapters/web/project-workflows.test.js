// The project page's Workflows tab and header scripts (static/project.js,
// static/project-workflows.js) over the real templates, in jsdom with a small
// workflow fixture and a stubbed fetch.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const read = (p) => fs.readFileSync(path.join(__dirname, p), 'utf8');

const step = (name, type, extra) => Object.assign({ name, type, timeout: '90m', source: 'x' }, extra);
const DATA = {
    modules: ['saga'],
    workflows: [
        {
            name: 'develop', kind: 'container', file: '.cloche/develop.cloche', revision: '4b1c9aa',
            source: 'workflow develop {}\n', trendsURL: '/trends', entry_step: 'implement',
            steps: [
                step('implement', 'agent', {
                    file: '.cloche/prompts/implement.md', revision: 'e0ad5d4', edited: 'Nov 19',
                    source: Array.from({ length: 24 }, (_, i) => 'line ' + (i + 1)).join('\n') + '\n'
                }),
                step('test', 'script', { source: 'make test' })
            ],
            wires: [
                { from: 'implement', result: 'success', to: 'test' },
                { from: 'implement', result: 'fail', to: 'abort' },
                { from: 'test', result: 'success', to: 'done' }
            ]
        },
        {
            name: 'ask', kind: 'module', module: 'saga', file: '.cloche/modules/saga/module.cloche', revision: '1', source: 'workflow ask {}',
            trendsURL: '/trends', entry_step: 'ask', steps: [step('ask', 'script')], wires: [{ from: 'ask', result: 'success', to: 'done' }]
        }
    ]
};

// The page's template markup, enough of it for the scripts.
function markup(data = DATA) {
    const body = (file, name) => {
        const raw = read(file);
        return raw.slice(raw.indexOf('{{define "' + name + '"}}') + name.length + 13);
    };
    const page = body('templates/project_workflows.html', 'content');
    const dialog = body('templates/project_head.html', 'project-head').match(/<form method="post"[\s\S]*?<\/dialog>/)[0];
    return page.slice(0, page.indexOf('{{define "scripts"}}'))
        .replace('{{.Workflows}}', JSON.stringify(data))
        .replace('{{template "project-head" .Head}}', '<span id="pp-loop-pill"><span>Loop </span>Running</span><p id="pp-error" hidden></p>' +
            dialog.replace(/\{\{if \.Running\}\}(.*?)\{\{else\}\}.*?\{\{end\}\}/g, '$1').replace(/\{\{[^}]*\}\}/g, 'cloche'))
        .replace(/\{\{end\}\}/g, '');
}

const tick = () => new Promise((r) => setTimeout(r, 20));

function boot(fetchStub, query, data) {
    const dom = new JSDOM('<!DOCTYPE html><body>' + markup(data) + '</body>', { url: 'http://localhost/cloche/workflows' + (query || ''), runScripts: 'outside-only' });
    const w = dom.window;
    w.fetch = fetchStub || (() => Promise.reject(new TypeError('no fetch')));
    for (const js of ['static/workflow-dag.js', 'static/project.js', 'static/project-workflows.js']) w.eval(read(js));
    return w;
}

const text = (w, sel) => w.document.querySelector(sel).textContent;
const tabNames = (w) => [...w.document.querySelectorAll('#pw-tabs .pw-tab-name')].map((e) => e.textContent);
const node = (w, name) => w.document.querySelector('.dag-node[data-step="' + name + '"]');
const hot = (w) => [...w.document.querySelectorAll('path.dag-hot')].map((e) => e.dataset.from + '>' + e.dataset.to).sort();
const mouse = (w, type, el) => el.dispatchEvent(new w.MouseEvent(type, { bubbles: true }));
const click = (w, sel) => mouse(w, 'click', w.document.querySelector(sel));

test('the kind toggle swaps the workflow tabs, and an empty kind says what to do', () => {
    const w = boot();
    assert.deepEqual(tabNames(w), ['develop']);
    assert.equal(text(w, '#pw-path'), '.cloche/develop.cloche @ 4b1c9aa');
    click(w, '[data-kind="module"]');
    assert.deepEqual(tabNames(w), ['ask']);
    assert.equal(w.document.querySelector('[data-kind="module"]').getAttribute('aria-pressed'), 'true');
    click(w, '[data-kind="host"]');
    assert.deepEqual(tabNames(w), []);
    assert.match(text(w, '#pw-details'), /no host workflows. Choose another kind/);
    assert.equal(w.document.getElementById('pw-view-source').disabled, true);
});

const selectedSteps = (w) => [...w.document.querySelectorAll('.dag-node[aria-pressed="true"]')].map((n) => n.dataset.step);
const chosen = (w) => ({
    kind: w.document.querySelector('.pw-toggle [aria-pressed="true"]').dataset.kind,
    tab: [...w.document.querySelectorAll('#pw-tabs [aria-pressed="true"]')].map((b) => b.dataset.module + '/' + b.dataset.workflow).join()
});

test('a link naming a module workflow opens it under Modules', () => {
    // Two modules exporting the same name: the module picks between them.
    const twin = Object.assign({}, DATA.workflows[1], { module: 'other' });
    DATA.workflows.splice(1, 0, twin);
    try {
        const w = boot(null, '?module=saga&workflow=ask');
        assert.deepEqual(chosen(w), { kind: 'module', tab: 'saga/ask' });
        assert.equal(text(w, '#pw-path'), '.cloche/modules/saga/module.cloche @ 1');
        assert.ok(node(w, 'ask'));
    } finally {
        DATA.workflows.splice(1, 1);
    }
});

test('a link to an unknown module workflow shows the default view', () => {
    for (const query of ['?module=missing&workflow=ask', '?module=saga&workflow=nope', '?workflow=develop', '?module=saga']) {
        assert.deepEqual(chosen(boot(null, query)), { kind: 'container', tab: '/develop' }, query);
    }
});

test('a link naming a workflow and a step selects both, whatever the workflow kind', () => {
    const w = boot(null, '?workflow=develop&step=test');
    assert.deepEqual(chosen(w), { kind: 'container', tab: '/develop' });
    assert.deepEqual(selectedSteps(w), ['test']);
    assert.equal(text(w, '#pw-details h2'), 'test');
    // A workflow that is not a module's, listed after another kind's default.
    const host = Object.assign({}, DATA.workflows[0], { name: 'nightly', kind: 'host', steps: [step('sweep', 'script')], wires: [] });
    DATA.workflows.push(host);
    try {
        const h = boot(null, '?workflow=nightly&step=sweep');
        assert.deepEqual(chosen(h), { kind: 'host', tab: '/nightly' });
        assert.deepEqual(selectedSteps(h), ['sweep']);
    } finally {
        DATA.workflows.pop();
    }
});

test('a link naming only a workflow selects it with no step', () => {
    const w = boot(null, '?workflow=ask');
    assert.deepEqual(chosen(w), { kind: 'module', tab: 'saga/ask' });
    assert.deepEqual(selectedSteps(w), []);
});

test('an unknown workflow or step falls back to the default selection', () => {
    assert.deepEqual(chosen(boot(null, '?workflow=nope&step=test')), { kind: 'container', tab: '/develop' });
    assert.deepEqual(selectedSteps(boot(null, '?workflow=nope&step=test')), []);
    const w = boot(null, '?workflow=develop&step=nope');
    assert.deepEqual(chosen(w), { kind: 'container', tab: '/develop' });
    assert.deepEqual(selectedSteps(w), []);
});

test('every wire has a text alternative', () => {
    const w = boot();
    assert.deepEqual([...w.document.querySelectorAll('#pw-wires li')].map((li) => li.textContent), [
        'From implement, on success, go to test.',
        'From implement, on fail, go to abort.',
        'From test, on success, go to done.'
    ]);
});

const key = (w, name, k) => node(w, name).dispatchEvent(new w.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));

test('clicking a step selects it and its edges stay lit after the pointer leaves', () => {
    const w = boot();
    assert.deepEqual(selectedSteps(w), [], 'opens with nothing selected');
    assert.match(text(w, '#pw-details .pw-empty'), /No step selected/);
    mouse(w, 'click', node(w, 'test'));
    assert.equal(text(w, '#pw-details h2'), 'test');
    assert.equal(text(w, '.pw-results'), 'success -> done');
    assert.equal(text(w, '.pw-step-file'), 'inline command');
    mouse(w, 'mouseover', node(w, 'test'));
    mouse(w, 'mouseleave', w.document.getElementById('pw-graph'));
    assert.deepEqual(selectedSteps(w), ['test']);
    assert.deepEqual(hot(w), ['implement>test', 'test>done'], 'incoming and outgoing');
});

test('clicking the selected step clears the selection; the inspector shows its empty state', () => {
    const w = boot();
    mouse(w, 'click', node(w, 'implement'));
    assert.deepEqual(selectedSteps(w), ['implement']);
    mouse(w, 'click', node(w, 'implement'));
    assert.deepEqual(selectedSteps(w), []);
    assert.deepEqual(hot(w), []);
    assert.equal(w.document.querySelector('#pw-details h2'), null);
    assert.match(text(w, '#pw-details .pw-empty'), /No step selected/);
    assert.equal(text(w, '#pw-source'), '');
    click(w, '#pw-view-source');
    click(w, '#pw-view-source');
    assert.match(text(w, '#pw-details .pw-empty'), /No step selected/);
});

test('clicking another step moves the selection; at most one is selected', () => {
    const w = boot();
    for (const name of ['test', 'implement', 'test']) {
        mouse(w, 'click', node(w, name));
        assert.deepEqual(selectedSteps(w), [name]);
        assert.equal(w.document.querySelectorAll('.pw-selected').length, 1);
    }
    assert.deepEqual(hot(w), ['implement>test', 'test>done']);
});

const withStacks = () => {
    const wf = Object.assign({}, DATA.workflows[0], {
        steps: DATA.workflows[0].steps.concat([step('sub', 'workflow'), step('sub2', 'workflow')])
    });
    return Object.assign({}, DATA, { workflows: [wf].concat(DATA.workflows.slice(1)) });
};
const stacks = (w, cls) => [...w.document.querySelectorAll('.dag-stack.' + cls)].map((g) => g.dataset.stack);

test('a workflow step\'s back cards follow its hover', () => {
    const w = boot(null, '', withStacks());
    assert.equal(w.document.querySelectorAll('.dag-stack').length, 2);
    assert.deepEqual(stacks(w, 'dag-stack-hover'), []);
    mouse(w, 'mouseover', node(w, 'sub'));
    assert.deepEqual(stacks(w, 'dag-stack-hover'), ['sub']);
    mouse(w, 'mouseover', node(w, 'sub2'));
    assert.deepEqual(stacks(w, 'dag-stack-hover'), ['sub2']);
    mouse(w, 'mouseover', node(w, 'test'));
    assert.deepEqual(stacks(w, 'dag-stack-hover'), []);
    mouse(w, 'mouseover', node(w, 'sub'));
    const g = [...w.document.querySelectorAll('.dag-stack')][0].closest('svg').parentNode;
    g.dispatchEvent(new w.MouseEvent('mouseleave'));
    assert.deepEqual(stacks(w, 'dag-stack-hover'), []);
});

test('selecting a workflow step marks its back cards, and only those', () => {
    const w = boot(null, '', withStacks());
    mouse(w, 'click', node(w, 'sub'));
    assert.deepEqual(stacks(w, 'pw-selected'), ['sub']);
    mouse(w, 'click', node(w, 'sub2'));
    assert.deepEqual(stacks(w, 'pw-selected'), ['sub2']);
    mouse(w, 'click', node(w, 'test'));
    assert.deepEqual(stacks(w, 'pw-selected'), []);
});

test('Enter and Space toggle like a click', () => {
    const w = boot();
    key(w, 'implement', 'Enter');
    assert.deepEqual(selectedSteps(w), ['implement']);
    key(w, 'implement', ' ');
    assert.deepEqual(selectedSteps(w), []);
    key(w, 'test', ' ');
    assert.deepEqual(selectedSteps(w), ['test']);
    key(w, 'test', ' ');
    assert.deepEqual(selectedSteps(w), []);
    key(w, 'implement', 'Enter');
    assert.deepEqual(selectedSteps(w), ['implement']);
});

test('hovering another step previews its outgoing wires; the selection returns on leave', () => {
    const w = boot();
    mouse(w, 'click', node(w, 'implement'));
    mouse(w, 'mouseover', node(w, 'test'));
    assert.deepEqual(hot(w), ['test>done']);
    assert.deepEqual(selectedSteps(w), ['implement']);
    mouse(w, 'mouseleave', w.document.getElementById('pw-graph'));
    assert.deepEqual(hot(w), ['@start>implement', 'implement>abort', 'implement>test']);
});

test('the source viewer numbers lines, folds long files, and View source toggles the workflow file', () => {
    const w = boot();
    mouse(w, 'click', node(w, 'implement'));
    const visible = () => [...w.document.querySelectorAll('.pw-code li')].filter((li) => !li.hidden).length;
    assert.equal(visible(), 14);
    assert.equal(text(w, '.pw-more'), '10 more lines');
    click(w, '.pw-more');
    assert.equal(visible(), 24);
    assert.equal(w.document.querySelector('.pw-code li:last-child .pw-ln').textContent, '24');

    click(w, '#pw-view-source');
    assert.equal(text(w, '.pw-source-title'), '.cloche/develop.cloche');
    assert.equal(text(w, '.pw-code .pw-lt'), 'workflow develop {}');
    click(w, '#pw-view-source');
    assert.equal(text(w, '.pw-source-title'), '.cloche/prompts/implement.md');
});

test('Remove project confirms first: Cancel sends nothing, a refusal is shown', async () => {
    const calls = [];
    const w = boot((url, opts) => {
        calls.push([url, opts.method]);
        return Promise.resolve({ ok: false, json: () => Promise.resolve({ error: 'stop the loop first' }) });
    });
    const dialog = w.document.getElementById('pp-remove-dialog');
    click(w, '#pp-remove');
    assert.ok(dialog.hasAttribute('open'));
    click(w, '#pp-remove-cancel');
    assert.ok(!dialog.hasAttribute('open'));
    assert.deepEqual(calls, []);

    click(w, '#pp-remove');
    click(w, '#pp-remove-confirm');
    await tick();
    assert.deepEqual(calls, [['/api/projects/cloche', 'DELETE']]);
    assert.equal(text(w, '#pp-remove-error'), 'Could not remove the project: stop the loop first');
});

test('the loop button posts the action and updates the pill', async () => {
    const w = boot((url, opts) => {
        assert.equal(url, '/system/projects/cloche/loop');
        assert.equal(opts.body.toString(), 'action=stop');
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ running: false }) });
    });
    click(w, '#pp-loop-button');
    await tick();
    assert.equal(text(w, '#pp-loop-pill'), 'Loop Stopped');
    assert.equal(text(w, '#pp-loop-button'), 'Start loop');
});

test('the graph is drawn top to bottom when its left-to-right drawing is wider than the panel, and left to right otherwise', () => {
    const w = boot();
    const graph = w.document.getElementById('pw-graph');
    let width = 5000;
    Object.defineProperty(graph, 'clientWidth', { get: () => width });
    w.document.querySelector('#pw-tabs .pw-tab').click();
    assert.equal(graph.dataset.orientation, 'ltr');
    width = 700;
    w.dispatchEvent(new w.Event('resize'));
    assert.equal(graph.dataset.orientation, 'ttb');
    const front = (n) => [...node(w, n).querySelectorAll('.dag-node-rect')].pop();
    const ys = (n) => (front(n).getAttribute('points') || '').split(' ').map((p) => +p.split(',')[1]);
    const y = (n) => front(n).hasAttribute('y') ? +front(n).getAttribute('y') : Math.min(...ys(n));
    assert.ok(y('test') > y('implement'));
    assert.ok(+graph.querySelector('svg').getAttribute("width") <= 700);
    width = 5000;
    w.dispatchEvent(new w.Event('resize'));
    assert.equal(graph.dataset.orientation, 'ltr');
});

test('the graph names its steps and wires in words as well as colour', () => {
    const w = boot();
    const steps = [...w.document.querySelectorAll('#pw-graph [data-node]')].map((e) => e.getAttribute('data-node'));
    for (const s of ['implement', 'test', 'done', 'abort']) assert.ok(steps.includes(s), s);
    // Prompt and script steps differ in drawing, and the legend names both.
    const cls = (n) => node(w, n).querySelector('.dag-node-rect').getAttribute('class');
    assert.notEqual(cls('implement'), cls('test'));
    for (const word of ['prompt step', 'script step']) assert.ok(text(w, '.pw-legend').includes(word), word);
    const label = (from, to) => [...w.document.querySelectorAll('#pw-graph .dag-edge-label')].find((e) => e.dataset.from === from && e.dataset.to === to);
    assert.equal(label('implement', 'test').textContent, 'success');
});

test('selecting a step shows what it runs: type, results, timeout, file with revision, numbered source, Trends link', () => {
    const w = boot();
    mouse(w, 'click', node(w, 'implement'));
    assert.equal(text(w, '#pw-details h2'), 'implement');
    assert.equal(text(w, '#pw-details .pw-type'), 'prompt step');
    assert.equal(text(w, '.pw-results'), 'success -> test, fail -> abort');
    assert.equal(text(w, '.pw-timeout'), '90m');
    assert.match(text(w, '.pw-step-file'), /^\.cloche\/prompts\/implement\.md @ e0ad5d4/);
    assert.deepEqual([...w.document.querySelectorAll('.pw-code li .pw-ln')].map((e) => e.textContent).slice(0, 3), ['1', '2', '3']);
    assert.ok([...w.document.querySelectorAll('#pw-details a')].some((a) => a.textContent === 'Results by revision' && a.getAttribute('href').startsWith('/trends')));
    key(w, 'test', 'Enter');
    assert.equal(text(w, '#pw-details h2'), 'test');
    assert.equal(text(w, '#pw-details .pw-type'), 'script step');
    assert.equal(text(w, '.pw-code .pw-lt'), 'make test');
});

test('pressing w, i or l on the project page opens no other view', () => {
    const w = boot();
    for (const k of ['w', 'i', 'l']) {
        const ev = new w.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true });
        w.document.body.dispatchEvent(ev);
        assert.equal(ev.defaultPrevented, false, k);
    }
    assert.equal([...w.document.querySelectorAll('[class*="overlay"]')].filter((e) => !e.hidden).length, 0);
});

// A twelve step chain with a labelled result on every edge, optionally with a fix loop and an abort step.
function bigWorkflow(offPath) {
    const id = (i) => 'step-' + String(i).padStart(2, '0');
    const steps = [], wires = [];
    for (let i = 1; i <= 12; i++) {
        steps.push(step(id(i), 'script'));
        wires.push({ from: id(i), result: 'passed-' + String(i).padStart(2, '0'), to: i < 12 ? id(i + 1) : 'done' });
    }
    if (offPath) {
        steps.push(step('fix', 'agent'));
        wires.push({ from: id(5), result: 'fail', to: 'fix' }, { from: 'fix', result: 'success', to: id(5) }, { from: id(3), result: 'fail', to: 'abort' });
    }
    return { workflows: [{ name: 'big', kind: 'container', file: '.cloche/big.cloche', revision: 'abc', source: 'x', trendsURL: '/t', entry_step: id(1), steps, wires }] };
}

// The graph drawn top to bottom in a 900px panel: boxes, edges and labels.
function drawnTopToBottom(offPath) {
    const w = boot(undefined, undefined, bigWorkflow(offPath));
    const graph = w.document.getElementById('pw-graph');
    Object.defineProperty(graph, 'clientWidth', { get: () => 900 });
    w.dispatchEvent(new w.Event('resize'));
    assert.equal(graph.dataset.orientation, 'ttb');
    const num = (e, a) => parseFloat(e.getAttribute(a));
    const svg = graph.querySelector('svg');
    return {
        nodes: [...svg.querySelectorAll('[data-node]')].map((n) => {
            const r = n.querySelector('rect:last-of-type, polygon');
            if (r.tagName === 'polygon') {
                const pts = r.getAttribute('points').split(' ').map((p) => p.split(',').map(Number));
                const xs = pts.map((p) => p[0]), ys = pts.map((p) => p[1]);
                return { id: n.getAttribute('data-node'), x: Math.min(...xs), y: Math.min(...ys), w: Math.max(...xs) - Math.min(...xs), h: Math.max(...ys) - Math.min(...ys) };
            }
            return { id: n.getAttribute('data-node'), x: num(r, 'x'), y: num(r, 'y'), w: num(r, 'width'), h: num(r, 'height') };
        }),
        edges: [...svg.querySelectorAll('path.dag-edge')].map((p) => ({
            from: p.dataset.from, to: p.dataset.to,
            pts: p.getAttribute('d').split(/[ML]/).filter(Boolean).map((s) => s.trim().split(' ').map(Number)),
        })),
        labels: [...svg.querySelectorAll('text.dag-edge-label')].map((t) => ({
            from: t.dataset.from, to: t.dataset.to, text: t.textContent, x: num(t, 'x'), y: num(t, 'y'), anchor: t.getAttribute('text-anchor'),
        })),
    };
}

const overlaps = (a, b) => a[0] < b[2] && b[0] < a[2] && a[1] < b[3] && b[1] < a[3];
const nodeBox = (n) => [n.x, n.y, n.x + n.w, n.y + n.h];
// The label's text box, at the 6.6px a character the drawing allows for.
function labelBox(l) {
    const tw = l.text.length * 6.6;
    const x0 = l.anchor === 'middle' ? l.x - tw / 2 : l.anchor === 'end' ? l.x - tw : l.x;
    return [x0, l.y - 11, x0 + tw, l.y + 3];
}
function distToSegment(px, py, a, b) {
    const dx = b[0] - a[0], dy = b[1] - a[1], len = dx * dx + dy * dy;
    const t = len > 0 ? Math.max(0, Math.min(1, ((px - a[0]) * dx + (py - a[1]) * dy) / len)) : 0;
    return Math.hypot(px - (a[0] + t * dx), py - (a[1] + t * dy));
}

test('in the top-to-bottom drawing every edge label sits by its edge and overlaps no step box or label', () => {
    const d = drawnTopToBottom(false);
    for (let i = 1; i <= 12; i++) {
        const from = 'step-' + String(i).padStart(2, '0'), text = 'passed-' + String(i).padStart(2, '0');
        const label = d.labels.find((l) => l.from === from && l.text === text);
        assert.ok(label, 'no label ' + text + ' on the edge from ' + from);
        const b = labelBox(label), cx = (b[0] + b[2]) / 2, cy = (b[1] + b[3]) / 2;
        let best = Infinity;
        for (const e of d.edges.filter((e) => e.from === from && e.to === label.to)) {
            for (let j = 0; j + 1 < e.pts.length; j++) best = Math.min(best, distToSegment(cx, cy, e.pts[j], e.pts[j + 1]));
        }
        assert.ok(best <= 60, 'label ' + text + ' is ' + Math.round(best) + 'px from its edge');
    }
    d.labels.forEach((l, i) => {
        for (const n of d.nodes) assert.ok(!overlaps(labelBox(l), nodeBox(n)), 'label ' + l.text + ' overlaps step ' + n.id);
        for (const m of d.labels.slice(i + 1)) assert.ok(!overlaps(labelBox(l), labelBox(m)), 'labels ' + l.text + ' and ' + m.text + ' overlap');
    });
});

test('in the top-to-bottom drawing the fix loop and abort step sit in separate lanes beside the spine and no step boxes overlap', () => {
    const d = drawnTopToBottom(true);
    const byId = (id) => d.nodes.find((n) => n.id === id);
    const spine = byId('step-01');
    assert.ok(spine, 'no spine');
    for (const id of ['fix', 'abort']) {
        assert.ok(byId(id), 'no step ' + id);
        assert.ok(byId(id).x >= spine.x + spine.w, id + ' is not beside the spine');
    }
    assert.notEqual(byId('fix').x, byId('abort').x, 'fix and abort share a lane');
    d.nodes.forEach((a, i) => {
        for (const b of d.nodes.slice(i + 1)) assert.ok(!overlaps(nodeBox(a), nodeBox(b)), 'step boxes ' + a.id + ' and ' + b.id + ' overlap');
    });
});

// ---- tinted palette and silhouettes ----
{
    const css = read('static/style.css');
    const rule = (sel) => {
        const m = css.match(new RegExp('(?:^|\\n)' + sel.replace(/[.]/g, '\\.') + ' \\{([^}]*)\\}'));
        assert.ok(m, 'rule ' + sel);
        return m[1];
    };
    const PAL = { agent: ['#2d2757', '#8e7cf0'], script: ['#16293f', '#5aa9ff'], workflow: ['#0f3338', '#3fc1c9'], poll: ['#263040', '#8b95a5'] };
    test('graph steps use the tinted palette', () => {
        for (const [t, [bg, ln]] of Object.entries(PAL)) {
            const r = rule('.rd .pw-graph .dag-type-' + t);
            assert.match(r, new RegExp('fill: ' + bg)); assert.match(r, new RegExp('stroke: ' + ln));
        }
    });
    test('swatches use the palette and distinct shapes', () => {
        for (const [t, [bg, ln]] of Object.entries(PAL)) {
            // The fill and outline colours both appear in the swatch's rules (the
            // clipped swatches draw the fill in ::before and the outline in the box).
            const r = rule('.rd .pw-' + t) + (css.includes('.rd .pw-' + t + '::before {') ? rule('.rd .pw-' + t + '::before') : '');
            assert.ok(r.includes(bg), t + ' fill');
            assert.ok(r.includes(ln), t + ' outline');
        }
        assert.match(rule('.rd .pw-script'), /clip-path/);
        assert.match(rule('.rd .pw-poll'), /clip-path/);
        assert.match(rule('.rd .pw-workflow'), /box-shadow/);
        assert.notEqual(rule('.rd .pw-script').match(/clip-path:[^;]*/)[0], rule('.rd .pw-poll').match(/clip-path:[^;]*/)[0]);
        assert.match(rule('.rd .pw-swatch'), /border-radius/);
        for (const t of ['script', 'poll']) assert.ok(css.includes('.rd .pw-' + t + '::before'), 'inner fill for ' + t);
        const tpl = read('templates/project_workflows.html');
        for (const t of ['agent', 'script', 'poll', 'workflow']) assert.ok(tpl.includes('pw-swatch pw-' + t));
    });
    test('no undefined step-type colour variables or TODO remain', () => {
        assert.ok(!css.includes('TODO: the --dag-'));
        assert.doesNotMatch(css, /var\(--dag-(agent|script|poll|workflow)-(bg|ln)\)/);
    });
    test('selection stays amber and script differs from the green pills', () => {
        assert.match(rule('.rd .pw-graph .pw-selected .dag-node-rect'), /stroke: var\(--ac\)/);
        const s = rule('.rd .pw-graph .dag-type-script');
        assert.doesNotMatch(s, /#123b30|#2fd0a0/);
        assert.doesNotMatch(s, /--ok/);
    });
    test('back cards get the hover and selected strokes', () => {
        assert.match(rule('.dag-stack.dag-stack-hover .dag-node-rect'), /stroke-width: 2\.5/);
        // The selected rule matches any .dag-node-rect under .pw-selected, stack shapes included.
        assert.match(rule('.rd .pw-graph .pw-selected .dag-node-rect'), /stroke-width: 2\.5px/);
    });
    test('docs describe the palette and silhouettes', () => {
        const d = fs.readFileSync(path.join(__dirname, '../../../docs/web-dashboard.md'), 'utf8');
        assert.doesNotMatch(d, /coloured differently/);
        assert.match(d, /poll steps/); assert.match(d, /workflow steps/); assert.match(d, /cut corners/);
    });
}

test('workflow and step descriptions are drawn as text, not markup', () => {
    const data = JSON.parse(JSON.stringify(DATA));
    data.workflows[0].description = 'Builds <img src=x onerror=alert(1)> it.';
    data.workflows[0].steps[1].description = 'Runs <b>tests</b>.';
    const w = boot(null, '', data);
    assert.equal(text(w, '#pw-details .pw-desc'), 'Builds <img src=x onerror=alert(1)> it.');
    assert.equal(w.document.querySelector('#pw-details img'), null);
    click(w, '.dag-node[data-step="test"]');
    assert.equal(text(w, '#pw-details .pw-desc'), 'Runs <b>tests</b>.');
    assert.equal(w.document.querySelector('#pw-details b'), null);
});

test('a workflow without descriptions draws no description paragraph', () => {
    const w = boot();
    assert.equal(w.document.querySelector('#pw-details .pw-desc'), null);
    click(w, '.dag-node[data-step="test"]');
    assert.equal(w.document.querySelector('#pw-details .pw-desc'), null);
});
