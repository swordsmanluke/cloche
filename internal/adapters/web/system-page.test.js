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

const row = (id, hidden) => `<div class="ret-row" data-container="${id}"${hidden ? ' hidden' : ''}>
<button type="button" data-delete="${id}" data-url="/system/containers/${id}" data-confirm="Delete container ${id}?">Delete…</button></div>`;
const section = (rows) => `<section id="retained"><h2 id="retained-h" tabindex="-1">Retained containers</h2>
<button type="button" id="retained-refresh" data-refresh data-url="/system/retained/refresh">Refresh</button>
<p id="retained-error" role="alert" hidden></p><p id="retained-status" role="status" hidden></p><div id="retained-table">${rows}</div>
<form method="get" action="/system"><button type="submit" id="retained-toggle" aria-expanded="false" data-more="1">Show 1 more</button></form></section>`;

function loadRetained(fetchImpl, answer) {
    const dom = new JSDOM('<body>' + section(row('big') + row('small', true)) + '</body>', { runScripts: 'outside-only' });
    const calls = { confirms: [], requests: [] };
    dom.window.confirm = (m) => { calls.confirms.push(m); return answer; };
    dom.window.fetch = (url, opts) => { calls.requests.push(opts.method + ' ' + url); return fetchImpl(); };
    dom.window.eval(SCRIPT);
    return { w: dom.window, calls };
}

const settle = () => new Promise((r) => setTimeout(r, 0));

test('a dismissed delete confirmation sends nothing', () => {
    const { w, calls } = loadRetained(() => Promise.reject(new Error('unused')), false);
    w.document.querySelector('[data-delete="big"]').click();
    assert.deepEqual(calls.confirms, ['Delete container big?']);
    assert.deepEqual(calls.requests, []);
});

test('show more toggles the rows behind the button', () => {
    const { w } = loadRetained(() => Promise.reject(new Error('unused')), false);
    const btn = w.document.getElementById('retained-toggle');
    btn.click();
    assert.equal(w.document.querySelector('[data-container="small"]').hidden, false);
    assert.equal(btn.textContent, 'Show fewer');
    btn.click();
    assert.equal(w.document.querySelector('[data-container="small"]').hidden, true);
    assert.equal(w.document.querySelector('[data-container="big"]').hidden, false);
    assert.equal(btn.textContent, 'Show 1 more');
});

test('a confirmed delete swaps in the reply, keeping the list open, and later deletes still work', async () => {
    const { w, calls } = loadRetained(() => Promise.resolve({ ok: true, text: () => Promise.resolve(section(row('small'))) }), true);
    w.document.getElementById('retained-toggle').click();
    w.document.querySelector('[data-delete="big"]').click();
    await settle();
    assert.equal(w.document.querySelector('[data-container="big"]'), null);
    assert.equal(w.document.activeElement.id, 'retained-h');
    w.document.querySelector('[data-delete="small"]').click();
    assert.deepEqual(calls.requests, ['DELETE /system/containers/big?more=1', 'DELETE /system/containers/small']);
});

test('a failed delete keeps the row and shows what to do', async () => {
    const { w } = loadRetained(() => Promise.resolve({ ok: false, json: () => Promise.resolve({ error: 'Could not delete container big. Try again.' }) }), true);
    const btn = w.document.querySelector('[data-delete="big"]');
    btn.click();
    await settle();
    const box = w.document.getElementById('retained-error');
    assert.equal(box.hidden, false);
    assert.match(box.textContent, /Try again/);
    assert.equal(btn.disabled, false);
});

test('a partly failed delete shows what is left and the error', async () => {
    const section = '<section id="retained"><h2 id="retained-h" tabindex="-1">R</h2>' +
        '<p id="retained-error" role="alert" hidden></p><div class="ret-row" data-container="small"></div></section>';
    const { w } = loadRetained(() => Promise.resolve({ ok: false, json: () => Promise.resolve({ error: 'Could not delete the containers of cloche. Try again.', section }) }), true);
    w.document.querySelector('[data-delete="big"]').click();
    await new Promise((r) => setTimeout(r, 0));
    assert.deepEqual([...w.document.querySelectorAll('.ret-row')].map((r) => r.dataset.container), ['small']);
    const box = w.document.getElementById('retained-error');
    assert.equal(box.hidden, false);
    assert.match(box.textContent, /Try again/);
});

const busy = (w) => ({
    spinners: w.document.querySelectorAll('.sys-spinner').length,
    big: w.document.querySelector('[data-delete="big"]'),
    small: w.document.querySelector('[data-delete="small"]'),
});

test('a delete in flight shows a busy state on its own row only, and disables the controls', async () => {
    const { w } = loadRetained(() => new Promise(() => {}), true);
    w.document.getElementById('retained-toggle').click();
    w.document.querySelector('[data-delete="big"]').click();
    await settle();
    const { big, small, spinners } = busy(w);
    assert.equal(spinners, 1);
    assert.equal(big.querySelector('.sys-spinner') !== null, true);
    assert.match(big.textContent, /Deleting/);
    assert.equal(big.getAttribute('aria-busy'), 'true');
    assert.equal(big.disabled, true);
    assert.equal(small.querySelector('.sys-spinner'), null);
    assert.doesNotMatch(small.textContent, /Deleting/);
    assert.equal(small.disabled, true, 'the other delete buttons are disabled too');
});

test('a successful delete leaves no spinner and removes the row', async () => {
    const { w } = loadRetained(() => Promise.resolve({ ok: true, text: () => Promise.resolve(section(row('small'))) }), true);
    w.document.querySelector('[data-delete="big"]').click();
    await settle();
    assert.equal(busy(w).spinners, 0);
    assert.equal(w.document.querySelector('[data-container="big"]'), null);
});

test('a failed delete shows the error, clears the busy state and re-enables the button', async () => {
    const { w } = loadRetained(() => Promise.resolve({ ok: false, json: () => Promise.resolve({ error: 'docker: removal in progress' }) }), true);
    w.document.querySelector('[data-delete="big"]').click();
    await settle();
    const { big, spinners } = busy(w);
    assert.equal(w.document.getElementById('retained-error').textContent, 'docker: removal in progress');
    assert.equal(w.document.getElementById('retained-error').hidden, false);
    assert.equal(spinners, 0);
    assert.equal(big.disabled, false);
    assert.equal(big.hasAttribute('aria-busy'), false);
    assert.doesNotMatch(big.textContent, /Deleting/);
    assert.notEqual(w.document.querySelector('[data-container="big"]'), null);
});

const clickBig = async (fetchImpl) => {
    const { w } = loadRetained(fetchImpl, true);
    const btn = w.document.querySelector('[data-delete="big"]');
    btn.click();
    await settle();
    return { w, btn, box: w.document.getElementById('retained-error'), status: w.document.getElementById('retained-status') };
};

test('a delete in flight says it is still in progress, until the request settles', async () => {
    const { w, status } = await clickBig(() => new Promise(() => {}));
    assert.equal(status.hidden, false);
    assert.match(status.textContent, /still in progress/);
    assert.equal(w.document.getElementById('retained-error').hidden, true);
});

test('a dropped connection says the daemon could not be reached', async () => {
    const { box, status, btn } = await clickBig(() => Promise.reject(new TypeError('failed to fetch')));
    assert.match(box.textContent, /Could not reach the daemon/);
    assert.equal(status.hidden, true);
    assert.equal(btn.disabled, false);
});

test('a non-JSON error answer names the status, not the daemon being unreachable', async () => {
    const { box } = await clickBig(() => Promise.resolve({ ok: false, status: 502, json: () => Promise.reject(new SyntaxError('Unexpected token <')) }));
    assert.match(box.textContent, /status 502/);
    assert.doesNotMatch(box.textContent, /Could not reach/);
});

test('a JSON answer without an error is an HTTP failure too', async () => {
    const { box } = await clickBig(() => Promise.resolve({ ok: false, status: 503, json: () => Promise.resolve({}) }));
    assert.match(box.textContent, /status 503/);
});

test('a reply the page cannot redraw says the delete may have succeeded', async () => {
    const { box, btn } = await clickBig(() => Promise.resolve({ ok: true, text: () => Promise.resolve('<p>nothing</p>') }));
    assert.match(box.textContent, /may have succeeded/);
    assert.match(box.textContent, /Reload/);
    assert.doesNotMatch(box.textContent, /Could not reach/);
    assert.equal(btn.disabled, false);
});

test('a refusal from the server is shown verbatim', async () => {
    const { box } = await clickBig(() => Promise.resolve({ ok: false, status: 500, json: () => Promise.resolve({ error: 'docker is down' }) }));
    assert.equal(box.textContent, 'docker is down');
});

test('a partly failed delete shows the error with how many were removed', async () => {
    const sec = '<section id="retained"><h2 id="retained-h" tabindex="-1">R</h2><p id="retained-error" role="alert" hidden></p><div class="ret-row" data-container="small"></div></section>';
    const { box } = await clickBig(() => Promise.resolve({ ok: false, status: 500, json: () => Promise.resolve({ error: '60 of 70 could not be removed: device busy', removed: 10, failed: 60, section: sec }) }));
    assert.match(box.textContent, /60 of 70 could not be removed/);
    assert.match(box.textContent, /10 removed/);
});

test('a successful delete says how many containers were removed', async () => {
    const { w, status } = await clickBig(() => Promise.resolve({ ok: true, headers: { get: () => '70' }, text: () => Promise.resolve(section(row('small'))) }));
    const st = w.document.getElementById('retained-status');
    assert.equal(st.hidden, false);
    assert.equal(st.textContent, 'Removed 70 containers.');
});

const REFRESHED = '<section id="retained"><h2 id="retained-h" tabindex="-1">Retained containers</h2>' +
    '<button type="button" id="retained-refresh" data-refresh data-url="/system/retained/refresh">Refresh</button>' +
    '<p id="retained-error" role="alert" hidden></p><p id="retained-status" role="status" hidden></p><div class="ret-row" data-container="fresh"></div></section>';

const clickRefresh = async (fetchImpl) => {
    const { w, calls } = loadRetained(fetchImpl, true);
    const btn = w.document.getElementById('retained-refresh');
    btn.click();
    await settle();
    return { w, calls, btn };
};

test('the Refresh control is a real button, so the keyboard works', () => {
    const { w } = loadRetained(() => Promise.reject(new Error('unused')), true);
    const btn = w.document.getElementById('retained-refresh');
    assert.equal(btn.tagName, 'BUTTON');
    assert.equal(btn.type, 'button');
});

test('Refresh in flight disables the buttons and says it is refreshing', async () => {
    const { w, calls, btn } = await clickRefresh(() => new Promise(() => {}));
    assert.deepEqual(calls.requests, ['POST /system/retained/refresh']);
    assert.equal(btn.disabled, true);
    assert.equal(btn.getAttribute('aria-busy'), 'true');
    assert.equal(w.document.querySelector('[data-delete="big"]').disabled, true);
    const status = w.document.getElementById('retained-status');
    assert.equal(status.hidden, false);
    assert.match(status.textContent, /Refreshing/);
});

test('Refresh swaps the section in and moves focus to the heading', async () => {
    const { w } = await clickRefresh(() => Promise.resolve({ ok: true, text: () => Promise.resolve(REFRESHED) }));
    assert.notEqual(w.document.querySelector('[data-container="fresh"]'), null);
    assert.equal(w.document.querySelector('[data-container="big"]'), null);
    assert.equal(w.document.getElementById('retained-refresh').disabled, false);
    assert.equal(w.document.activeElement.id, 'retained-h');
});

test('a failed Refresh shows the error and re-enables the buttons', async () => {
    const { w, btn } = await clickRefresh(() => Promise.reject(new TypeError('failed to fetch')));
    const box = w.document.getElementById('retained-error');
    assert.equal(box.hidden, false);
    assert.match(box.textContent, /Could not refresh/);
    assert.equal(btn.disabled, false);
    assert.equal(btn.hasAttribute('aria-busy'), false);
    assert.equal(w.document.getElementById('retained-status').hidden, true);
    assert.equal(w.document.querySelector('[data-delete="big"]').disabled, false);
});

test('a Refresh reply that is not the section leaves the old one', async () => {
    const { w, btn } = await clickRefresh(() => Promise.resolve({ ok: true, text: () => Promise.resolve('<p>oops</p>') }));
    assert.notEqual(w.document.querySelector('[data-container="big"]'), null);
    assert.equal(w.document.getElementById('retained-error').hidden, false);
    assert.equal(btn.disabled, false);
});
