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
function markup() {
    const body = (file, name) => {
        const raw = read(file);
        return raw.slice(raw.indexOf('{{define "' + name + '"}}') + name.length + 13);
    };
    const page = body('templates/project_workflows.html', 'content');
    const dialog = body('templates/project_head.html', 'project-head').match(/<form method="post"[\s\S]*?<\/dialog>/)[0];
    return page.slice(0, page.indexOf('{{define "scripts"}}'))
        .replace('{{.Workflows}}', JSON.stringify(DATA))
        .replace('{{template "project-head" .Head}}', '<span id="pp-loop-pill"><span>Loop </span>Running</span><p id="pp-error" hidden></p>' +
            dialog.replace(/\{\{if \.Running\}\}(.*?)\{\{else\}\}.*?\{\{end\}\}/g, '$1').replace(/\{\{[^}]*\}\}/g, 'cloche'))
        .replace(/\{\{end\}\}/g, '');
}

const tick = () => new Promise((r) => setTimeout(r, 20));

function boot(fetchStub, query) {
    const dom = new JSDOM('<!DOCTYPE html><body>' + markup() + '</body>', { url: 'http://localhost/cloche/workflows' + (query || ''), runScripts: 'outside-only' });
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

test('every wire has a text alternative', () => {
    const w = boot();
    assert.deepEqual([...w.document.querySelectorAll('#pw-wires li')].map((li) => li.textContent), [
        'From implement, on success, go to test.',
        'From implement, on fail, go to abort.',
        'From test, on success, go to done.'
    ]);
});

const key = (w, name, k) => node(w, name).dispatchEvent(new w.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
const selectedSteps = (w) => [...w.document.querySelectorAll('.dag-node[aria-pressed="true"]')].map((n) => n.dataset.step);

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
    const y = (n) => +node(w, n).querySelector('rect').getAttribute('y');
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
    const cls = (n) => node(w, n).querySelector('rect').getAttribute('class');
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
