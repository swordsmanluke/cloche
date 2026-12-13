// The project page's Modules tab script (static/project-modules.js) over the
// real template's module rows, in jsdom: selecting a workflow draws its graph
// directly below its module, one graph per module, and selecting it again hides it.
// Run with: node --test project-modules.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const read = (p) => fs.readFileSync(path.join(__dirname, p), 'utf8');

const MODULES = { 'beads-tasks': ['claim-task', 'close-task'], saga: ['ask'] };
const workflow = (module, name) => ({
    name, kind: 'module', module, file: name + '.cloche', source: '', entry_step: name + '-step',
    steps: [{ name: name + '-step', type: 'script', timeout: '1m', source: 'true' }],
    wires: [{ from: name + '-step', result: 'success', to: 'done' }],
});

// page renders the template's module row group for each module, with its chips.
function page() {
    const tpl = read('templates/project_modules.html');
    const group = tpl.slice(tpl.indexOf('{{range .Modules}}') + 18, tpl.indexOf('                {{end}}\n            </div>'));
    const groups = Object.entries(MODULES).map(([name, flows]) => group
        .replace(/\{\{range \.Workflows\}\}.*?\{\{end\}\}/s, flows.map((f) => `<a class="btn pm-chip" href="/p/workflows?module=${name}" data-workflow="${f}">${f}</a>`).join(''))
        .replace(/\{\{\.Name\}\}/g, name).replace(/\{\{[^}]*\}\}/g, '')).join('');
    const data = { workflows: Object.entries(MODULES).flatMap(([m, flows]) => flows.map((f) => workflow(m, f))) };
    return `<body><div role="table">${groups}</div><script type="application/json" id="pm-data">${JSON.stringify(data)}</script></body>`;
}

function boot() {
    const dom = new JSDOM(page(), { url: 'http://localhost/cloche/modules', runScripts: 'outside-only' });
    for (const js of ['static/workflow-dag.js', 'static/project-modules.js']) dom.window.eval(read(js));
    return dom.window;
}

const group = (w, m) => w.document.querySelector(`.pm-group[data-module="${m}"]`);
const chip = (w, m, f) => group(w, m).querySelector(`.pm-chip[data-workflow="${f}"]`);
// click returns whether the browser would have followed the link.
const click = (w, m, f) => chip(w, m, f).dispatchEvent(new w.MouseEvent('click', { bubbles: true, cancelable: true }));
const graphs = (w, m) => [...group(w, m).querySelectorAll('.pm-graph')].filter((e) => !e.hidden && e.querySelector('svg'));
const steps = (g) => [...g.querySelectorAll('.dag-node')].map((n) => n.dataset.step);

test('selecting a workflow stays on the tab and draws its graph directly below its module only', () => {
    const w = boot();
    assert.equal(click(w, 'beads-tasks', 'claim-task'), false, 'the link must not navigate');
    const g = graphs(w, 'beads-tasks');
    assert.equal(g.length, 1);
    assert.equal(g[0].dataset.workflow, 'claim-task');
    assert.ok(steps(g[0]).includes('claim-task-step'));
    const next = group(w, 'beads-tasks').querySelector('.pm-row').nextElementSibling;
    assert.ok(next.classList.contains('pm-graph-row') && !next.hidden && next.contains(g[0]));
    assert.equal(graphs(w, 'saga').length, 0);
    assert.equal(chip(w, 'beads-tasks', 'claim-task').getAttribute('aria-pressed'), 'true');
});

test('a module shows one graph at a time and each module keeps its own', () => {
    const w = boot();
    click(w, 'beads-tasks', 'claim-task');
    click(w, 'saga', 'ask');
    click(w, 'beads-tasks', 'close-task');
    const g = graphs(w, 'beads-tasks');
    assert.equal(g.length, 1);
    assert.equal(g[0].dataset.workflow, 'close-task');
    assert.ok(steps(g[0]).includes('close-task-step') && !steps(g[0]).includes('claim-task-step'));
    assert.equal(graphs(w, 'saga')[0].dataset.workflow, 'ask');
    assert.equal(chip(w, 'beads-tasks', 'claim-task').getAttribute('aria-pressed'), 'false');
});

test('selecting the selected workflow again hides its graph', () => {
    const w = boot();
    click(w, 'beads-tasks', 'claim-task');
    click(w, 'beads-tasks', 'claim-task');
    assert.equal(graphs(w, 'beads-tasks').length, 0);
    assert.equal(chip(w, 'beads-tasks', 'claim-task').getAttribute('aria-pressed'), 'false');
});
