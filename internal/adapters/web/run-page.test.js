// DOM tests for static/run-page.js: step selection, tab toggling with
// aria-pressed, Jump to first failure, Copy link.
// Run with: node --test run-page.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const html = `<body>
<a class="row run-step row-sel" href="?step=test" data-step="test" aria-current="step">test</a>
<a class="row run-step" href="?step=fix-1" data-step="fix-1">fix</a>
<section class="run-detail-pane" data-step="test" data-url="/p/tasks/t/runs/r?step=test">
  <button data-copy>Copy link</button>
  <button data-tab="input" aria-pressed="true">Input</button>
  <button data-tab="output" aria-pressed="false">Output</button>
  <button data-tab="log" aria-pressed="false">System log</button>
  <div data-pane="input"></div>
  <div data-pane="output" hidden><button data-jump>Jump</button>
    <div class="run-line">a</div><div class="run-line run-line-fail" id="f1">b</div><div class="run-line run-line-fail" id="f2">c</div></div>
  <div data-pane="log" hidden></div>
</section>
<section class="run-detail-pane" data-step="fix-1" hidden></section>
</body>`;

function load() {
    const dom = new JSDOM(html, { url: 'http://localhost/p/tasks/t/runs/r', runScripts: 'outside-only' });
    dom.window.eval(fs.readFileSync(path.join(__dirname, 'static/run-page.js'), 'utf8'));
    return dom.window;
}

test('clicking a row selects it and switches the detail', () => {
    const w = load();
    w.document.querySelector('[data-step="fix-1"].run-step').click();
    assert.equal(w.document.querySelector('.run-step[data-step="fix-1"]').classList.contains('row-sel'), true);
    assert.equal(w.document.querySelector('.run-step[data-step="test"]').classList.contains('row-sel'), false);
    assert.equal(w.document.querySelector('.run-detail-pane[data-step="fix-1"]').hidden, false);
    assert.equal(w.document.querySelector('.run-detail-pane[data-step="test"]').hidden, true);
    assert.match(w.location.search, /step=fix-1/);
});

test('tabs toggle with aria-pressed and show one pane', () => {
    const w = load();
    w.document.querySelector('[data-tab="output"]').click();
    const pressed = [...w.document.querySelectorAll('[data-tab]')].map((b) => b.getAttribute('aria-pressed'));
    assert.deepEqual(pressed, ['false', 'true', 'false']);
    assert.equal(w.document.querySelector('[data-pane="output"]').hidden, false);
    assert.equal(w.document.querySelector('[data-pane="input"]').hidden, true);
});

test('Jump to first failure scrolls the first failed line into view', () => {
    const w = load();
    const scrolled = [];
    w.Element.prototype.scrollIntoView = function () { scrolled.push(this.id); };
    w.document.querySelector('[data-jump]').click();
    assert.deepEqual(scrolled, ['f1']);
});

test('Copy link copies a URL that selects the step', async () => {
    const w = load();
    let copied = '';
    Object.defineProperty(w.navigator, 'clipboard', { value: { writeText: (s) => { copied = s; return Promise.resolve(); } } });
    w.document.querySelector('[data-copy]').click();
    assert.equal(copied, 'http://localhost/p/tasks/t/runs/r?step=test');
});

test('selecting a step dismisses the step-not-found error', () => {
    const dom = new JSDOM(html.replace('<body>', '<body><div id="step-missing" role="alert">Step not found</div>'),
        { url: 'http://localhost/p/tasks/t/runs/r?step=nope', runScripts: 'outside-only' });
    dom.window.eval(fs.readFileSync(path.join(__dirname, 'static/run-page.js'), 'utf8'));
    assert.equal(dom.window.document.getElementById('step-missing').hidden, false);
    dom.window.document.querySelector('[data-step="fix-1"].run-step').click();
    assert.equal(dom.window.document.getElementById('step-missing').hidden, true);
});

test('Stop asks first, naming the attempt, and posts to the run stop endpoint only when confirmed', async () => {
    const stopHtml = html.replace('<body>', '<body><div class="page-head"><div class="task-actions"><button type="button" data-action="stop" data-confirm="Stop the running attempt for this task? This stops Attempt 3." data-stop-url="/api/runs/r1/stop">Stop</button></div></div>');
    for (const answer of [false, true]) {
        const dom = new JSDOM(stopHtml, { url: 'http://localhost/p/tasks/t/runs/r1', runScripts: 'outside-only' });
        const w = dom.window, confirms = [], posts = [];
        w.confirm = (m) => { confirms.push(m); return answer; };
        w.fetch = (u, o) => {
            if (o && o.method === 'POST') posts.push(u);
            return Promise.resolve({ ok: true, json: () => Promise.resolve({}), text: () => Promise.resolve(stopHtml) });
        };
        w.eval(fs.readFileSync(path.join(__dirname, 'static/run-page.js'), 'utf8'));
        w.document.querySelector('[data-action="stop"]').click();
        await new Promise((r) => setTimeout(r, 30));
        assert.equal(confirms.length, 1);
        assert.match(confirms[0], /Attempt 3/);
        assert.match(confirms[0], /Stop the running attempt for this task\?/);
        assert.deepEqual(posts, answer ? ['/api/runs/r1/stop'] : []);
    }
});
