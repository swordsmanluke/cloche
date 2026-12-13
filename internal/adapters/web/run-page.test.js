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

// jsdom does not lay out, so the phone-width stacking is checked on the
// stylesheet: the two columns wrap, and neither may force the page wider.
test('steps table and step detail stack on a narrow screen', () => {
    const css = fs.readFileSync(path.join(__dirname, 'static/style.css'), 'utf8');
    for (const re of [/\.rd \.run-cols \{[^}]*flex-wrap: wrap/, /\.rd \.run-steps \{[^}]*flex: 1 1 600px[^}]*min-width: 0/, /\.rd \.run-detail \{[^}]*min-width: 0/]) {
        assert.match(css, re);
    }
});

// Stop: the header button asks first, POSTs to its data-stop-url, then swaps
// the header, banner, facts and Attempts table for the freshly fetched page.
const stopPage = (running) => `<body>
<div class="page-head"><div class="task-actions">${running ? '<button class="btn" data-action="stop" data-confirm="Stop it? This stops Attempt 1." data-stop-url="/api/runs/r1/stop">Stop</button>' : ''}</div></div>
<div id="run-action-status" role="alert" hidden></div>
<div class="task-banner" role="status"><span>${running ? 'Running' : 'Cancelled'}</span></div>
<dl class="task-facts"></dl>
<section aria-labelledby="att-title"><div class="panel"><span class="pill">${running ? 'Running' : 'Cancelled'}</span></div></section>
</body>`;

function loadStop({ confirm, reply }) {
    const dom = new JSDOM(stopPage(true), { url: 'http://localhost/p/tasks/t/runs/r1', runScripts: 'outside-only' });
    const w = dom.window;
    const calls = [], confirms = [];
    w.confirm = (m) => { confirms.push(m); return confirm; };
    w.fetch = (u, o) => { calls.push([new URL(u, w.location.href).pathname, (o && o.method) || 'GET']); return reply(u, o); };
    w.eval(fs.readFileSync(path.join(__dirname, 'static/run-page.js'), 'utf8'));
    return { w, calls, confirms, stopBtn: () => w.document.querySelector('[data-action="stop"]') };
}
const json = (ok, body) => Promise.resolve({ ok, json: () => Promise.resolve(body) });
const settle = () => new Promise((r) => setTimeout(r, 20));

test('declining the Stop confirmation sends nothing', async () => {
    const s = loadStop({ confirm: false, reply: () => assert.fail('no request expected') });
    s.stopBtn().click();
    await settle();
    assert.deepEqual(s.confirms, ['Stop it? This stops Attempt 1.']);
    assert.deepEqual(s.calls, []);
    assert.equal(s.stopBtn().disabled, false);
});

test('confirming Stop posts to the button URL and updates the page in place', async () => {
    const s = loadStop({
        confirm: true,
        reply: (u, o) => (o && o.method === 'POST'
            ? json(true, {})
            : Promise.resolve({ ok: true, text: () => Promise.resolve(stopPage(false)) })),
    });
    s.w.document.body.setAttribute('data-marker', 'same-document');
    s.stopBtn().click();
    await settle();
    assert.deepEqual(s.calls[0], ['/api/runs/r1/stop', 'POST']);
    assert.equal(s.w.document.body.getAttribute('data-marker'), 'same-document');
    assert.equal(s.w.document.querySelector('.task-banner').textContent.trim(), 'Cancelled');
    assert.equal(s.w.document.querySelector('.panel .pill').textContent, 'Cancelled');
    assert.equal(s.stopBtn(), null);
});

test('a failed Stop is shown in the banner and leaves the page as it was', async () => {
    const s = loadStop({ confirm: true, reply: () => json(false, { error: 'daemon refused to stop ck-42' }) });
    s.stopBtn().click();
    await settle();
    const box = s.w.document.getElementById('run-action-status');
    assert.equal(box.hidden, false);
    assert.match(box.textContent, /Stop did not work/);
    assert.match(box.textContent, /daemon refused to stop ck-42/);
    assert.equal(s.w.document.querySelector('.task-banner').textContent.trim(), 'Running');
    assert.equal(s.stopBtn().disabled, false, 'Stop can be tried again');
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
