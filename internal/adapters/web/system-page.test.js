// jsdom test for static/system.js: the idle toggle and loop buttons of the
// System page enhance in place. Run with `npm test` from this directory.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { JSDOM } = require('jsdom');
const fs = require('node:fs');
const path = require('node:path');

const SCRIPT = fs.readFileSync(path.join(__dirname, 'static/system.js'), 'utf8');

const PAGE = `<p id="sys-error" role="alert" hidden></p><section class="panel"><div id="sys-table">
<div class="row sys-project" data-idle="false"><span data-loop-pill class="pill p-ok">Running</span><span data-right-now>2 running</span><span data-concurrency>2 of 2</span>
<form method="post" action="/system/projects/a/loop" data-loop-form><input type="hidden" name="action" value="stop">
<button type="submit" class="btn" aria-label="Stop loop for a"><span data-loop-label>Stop loop</span></button></form></div>
<div class="row sys-project" data-idle="true" hidden><span>idle one</span></div></div>
<form method="get" action="/system"><button type="submit" id="sys-idle-toggle" aria-expanded="false" data-idle-count="1">Show 1 idle projects</button></form></section>`;

function load(fetchImpl) {
    const dom = new JSDOM('<body>' + PAGE + '</body>', { runScripts: 'outside-only' });
    dom.window.fetch = fetchImpl;
    dom.window.eval(SCRIPT);
    return dom.window;
}

test('the idle toggle shows and hides idle rows and flips aria-expanded', () => {
    const w = load(() => Promise.reject(new Error('unused')));
    const btn = w.document.getElementById('sys-idle-toggle');
    const idle = w.document.querySelector('[data-idle="true"]');
    btn.closest('form').dispatchEvent(new w.Event('submit', { cancelable: true }));
    assert.equal(idle.hidden, false);
    assert.equal(btn.getAttribute('aria-expanded'), 'true');
    assert.equal(btn.textContent, 'Hide 1 idle projects');
    btn.closest('form').dispatchEvent(new w.Event('submit', { cancelable: true }));
    assert.equal(idle.hidden, true);
    assert.equal(btn.getAttribute('aria-expanded'), 'false');
});

test('the loop button flips pill, label, aria-label and next action from the reply', async () => {
    const w = load(() => Promise.resolve({ ok: true, json: () => Promise.resolve({ running: false, name: 'a', rightNow: 'not picking up tasks', concurrency: '2 of 3' }) }));
    const form = w.document.querySelector('[data-loop-form]');
    form.dispatchEvent(new w.Event('submit', { cancelable: true }));
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(w.document.querySelector('[data-loop-pill]').textContent, 'Stopped');
    assert.match(w.document.querySelector('[data-loop-pill]').className, /p-warn/);
    assert.equal(w.document.querySelector('[data-loop-label]').textContent, 'Start loop');
    assert.equal(form.querySelector('button').getAttribute('aria-label'), 'Start loop for a');
    assert.equal(form.elements.action.value, 'start');
    assert.equal(w.document.querySelector('[data-right-now]').textContent, 'not picking up tasks');
    assert.equal(w.document.querySelector('[data-concurrency]').textContent, '2 of 3');
});

test('a refused toggle shows the reason and next action and leaves the row alone', async () => {
    const w = load(() => Promise.resolve({ ok: false, json: () => Promise.resolve({ error: 'Could not stop the loop for a. Run `cloche loop stop` to retry.' }) }));
    const form = w.document.querySelector('[data-loop-form]');
    form.dispatchEvent(new w.Event('submit', { cancelable: true }));
    await new Promise((r) => setTimeout(r, 0));
    const box = w.document.getElementById('sys-error');
    assert.equal(box.hidden, false);
    assert.match(box.textContent, /Run `cloche loop stop` to retry/);
    assert.equal(w.document.querySelector('[data-loop-pill]').textContent, 'Running');
    assert.equal(form.querySelector('button').disabled, false);
});

test('an unreachable daemon offers a next action', async () => {
    const w = load(() => Promise.reject(new TypeError('failed to fetch')));
    w.document.querySelector('[data-loop-form]').dispatchEvent(new w.Event('submit', { cancelable: true }));
    await new Promise((r) => setTimeout(r, 0));
    assert.match(w.document.getElementById('sys-error').textContent, /cloche doctor/);
});
