// Unit tests for the Status page's Needs attention row actions (static/status.js):
// the inline Reply / Run once forms, the request each control sends, and how a
// failure (such as 501 not available) is shown on the row. Runs the real script in
// a jsdom window against a stubbed fetch.
//
// Run with: npm test (from internal/adapters/web/)
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const SRC = fs.readFileSync(path.join(__dirname, 'static/status.js'), 'utf8');

const ROW = `<div class="row attn-row" data-kind="failed-repeat"><div class="attn-main">
  <a class="attn-title" href="/p/t-1">Title</a>
  <div class="attn-form" hidden></div><div class="attn-msg" role="status" aria-live="polite" hidden></div></div>
  <div class="attn-actions">
  <button type="button" class="lnk" data-do="Compare attempts" disabled data-note="not built">Compare attempts</button>
  <button type="button" class="btn" data-do="Run once" data-act="run-once" data-url="/api/projects/p/tasks/t-1/run-once">Run once</button>
  <button type="button" class="btn" data-do="Release claim" data-act="post" data-url="/api/projects/p/tasks/t-1/release" data-confirm="Release?">Release claim</button>
  <button type="button" class="btn" data-do="Reply" data-act="reply" data-url="/api/runs/r1/thread/reply">Reply</button>
  <button type="button" class="btn" data-do="Mute" data-act="mute" data-url="/api/projects/p/attention/mute" data-key="k:1">Mute</button>
  </div></div>`;

function setup(respond, confirmAnswer = true) {
    const dom = new JSDOM('<body>' + ROW + '</body>', { runScripts: 'outside-only', url: 'http://localhost/' });
    const w = dom.window;
    const calls = [];
    w.fetch = (url, opts) => {
        calls.push({ url, opts });
        return Promise.resolve(respond(url, opts));
    };
    w.confirm = () => confirmAnswer;
    w.eval(SRC);
    const btn = (label) => w.document.querySelector(`[data-do="${label}"]`);
    const msg = () => w.document.querySelector('.attn-msg');
    const settle = () => new Promise((r) => setTimeout(r, 10));
    return { w, calls, btn, msg, settle };
}

const res = (status, text) => ({ ok: status < 400, status, text: () => Promise.resolve(text) });

test('Release claim confirms, posts to its endpoint with no body', async () => {
    const t = setup(() => res(200, '{}'));
    t.btn('Release claim').click();
    await t.settle();
    assert.equal(t.calls.length, 1);
    assert.equal(t.calls[0].url, '/api/projects/p/tasks/t-1/release');
    assert.equal(t.calls[0].opts.method, 'POST');
    assert.equal(t.calls[0].opts.body, undefined);
});

test('a declined confirmation sends nothing', async () => {
    const t = setup(() => res(200, '{}'), false);
    t.btn('Release claim').click();
    await t.settle();
    assert.equal(t.calls.length, 0);
});

test('Mute sends the item key as JSON', async () => {
    const t = setup(() => res(200, '{}'));
    t.btn('Mute').click();
    await t.settle();
    assert.equal(t.calls[0].url, '/api/projects/p/attention/mute');
    assert.deepEqual(JSON.parse(t.calls[0].opts.body), { key: 'k:1' });
});

test('Run once asks for a workflow, then posts it', async () => {
    const t = setup(() => res(200, '{"run_id":"r"}'));
    t.btn('Run once').click();
    const form = t.w.document.querySelector('.attn-form');
    assert.equal(form.hidden, false);
    // Submitting empty shows a message and sends nothing.
    form.querySelector('button').click();
    assert.equal(t.calls.length, 0);
    assert.match(t.msg().textContent, /Workflow is required/);

    form.querySelector('input').value = 'develop';
    form.querySelector('button').click();
    await t.settle();
    assert.equal(t.calls[0].url, '/api/projects/p/tasks/t-1/run-once');
    assert.deepEqual(JSON.parse(t.calls[0].opts.body), { workflow: 'develop' });
});

test('Reply posts the typed text', async () => {
    const t = setup(() => res(204, ''));
    t.btn('Reply').click();
    const form = t.w.document.querySelector('.attn-form');
    form.querySelector('textarea').value = 'go ahead';
    form.querySelector('button').click();
    await t.settle();
    assert.equal(t.calls[0].url, '/api/runs/r1/thread/reply');
    assert.deepEqual(JSON.parse(t.calls[0].opts.body), { body: 'go ahead' });
});

test('a 501 shows "Not available" on the row and the buttons come back', async () => {
    const t = setup(() => res(501, '{"error":"close in tracker isn\'t available","hint":"define a close-task workflow"}'));
    t.btn('Release claim').click();
    await t.settle();
    assert.equal(t.msg().hidden, false);
    assert.match(t.msg().textContent, /^Not available: close in tracker isn't available \(define a close-task workflow\)/);
    assert.ok(t.msg().classList.contains('attn-msg-bad'));
    assert.equal(t.btn('Release claim').disabled, false);
    assert.equal(t.btn('Compare attempts').disabled, true, 'a control with no page stays disabled');
});

test('another failure shows its status and text; a network error says so', async () => {
    let t = setup(() => res(500, 'boom'));
    t.btn('Mute').click();
    await t.settle();
    assert.equal(t.msg().textContent, 'Failed (500): boom');

    t = setup(() => Promise.reject(new TypeError('Failed to fetch')));
    t.btn('Mute').click();
    await t.settle();
    assert.equal(t.msg().textContent, 'Could not reach the daemon.');
});

test('a disabled control does nothing', async () => {
    const t = setup(() => res(200, '{}'));
    t.btn('Compare attempts').click();
    await t.settle();
    assert.equal(t.calls.length, 0);
});
