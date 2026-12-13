'use strict';
const test = require('node:test');
const assert = require('node:assert');
const { JSDOM } = require('jsdom');

function boot(html) {
    const dom = new JSDOM('<body>' + html + '</body>');
    return { dom, api: require('./static/project-tasks.js')(dom.window) };
}
const rows = (keys) => '<div id="r">' + keys.map((k) => '<div data-key="' + k + '"><a href="#">' + k + '</a><span>' + k + '</span></div>').join('') + '</div>';

test('formatTick matches the Recent duration format', () => {
    const { api } = boot('');
    assert.strictEqual(api.formatTick(45), '45s');
    assert.strictEqual(api.formatTick(125), '2m 05s');
    assert.strictEqual(api.formatTick(3900), '1h 05m');
});

test('morph keeps keyed nodes, and so focus, when rows are added and removed', () => {
    const { dom, api } = boot(rows(['a', 'b', 'c']));
    const doc = dom.window.document;
    const b = doc.querySelector('[data-key="b"] a');
    b.focus();
    const next = new dom.window.DOMParser().parseFromString(rows(['x', 'b', 'c2']).replace('>b</span>', '>B</span>'), 'text/html');
    api.morph(doc.getElementById('r'), next.getElementById('r'));
    assert.deepStrictEqual([...doc.querySelectorAll('#r > div')].map((d) => d.dataset.key), ['x', 'b', 'c2']);
    assert.strictEqual(doc.querySelector('[data-key="b"] a'), b);
    assert.strictEqual(doc.activeElement, b);
    assert.strictEqual(doc.querySelector('[data-key="b"] span').textContent, 'B');
});

test('morph leaves data-live-skip elements alone', () => {
    const { dom, api } = boot('<div id="r"><p data-live-skip hidden>keep</p></div>');
    const doc = dom.window.document;
    const next = new dom.window.DOMParser().parseFromString('<div id="r"><p data-live-skip>other</p></div>', 'text/html');
    api.morph(doc.getElementById('r'), next.getElementById('r'));
    assert.strictEqual(doc.querySelector('p').textContent, 'keep');
    assert.ok(doc.querySelector('p').hidden);
});

const fs = require('node:fs');
const path = require('node:path');
const parse = (dom, html) => new dom.window.DOMParser().parseFromString('<body>' + html + '</body>', 'text/html');
const runRow = (id, step, extra) => '<div class="row status-row"><span class="status-task"><span class="status-title">T</span></span><span>wf</span><span class="mono">' + step + '</span><span>' + (extra || '') + '</span><span><button class="btn" data-cancel-target="' + id + '" data-stop-url="/stop/' + id + '">Cancel</button></span></div>';

test('morph keeps a button disabled while its request is in flight', () => {
    const { dom, api } = boot('<div id="r"><button data-do="x">Go</button></div>');
    const doc = dom.window.document;
    const b = doc.querySelector('button');
    b.disabled = true;
    b.setAttribute('data-inflight', '');
    api.morph(doc.getElementById('r'), parse(dom, '<div id="r"><button data-do="x">Go</button></div>').getElementById('r'));
    assert.ok(b.disabled);
    assert.ok(b.hasAttribute('data-inflight'));
});

test('morph still follows the server for buttons the page did not disable', () => {
    const { dom, api } = boot('<div id="r"><button>Go</button></div>');
    const doc = dom.window.document;
    api.morph(doc.getElementById('r'), parse(dom, '<div id="r"><button disabled>Go</button></div>').getElementById('r'));
    assert.ok(doc.querySelector('button').disabled);
});

test('status.js marks in-flight Cancel clicks so the morph keeps them disabled', () => {
    const dom = new JSDOM('<body><div id="r">' + runRow('a', 's') + '</div></body>', { runScripts: 'outside-only' });
    const w = dom.window;
    w.confirm = () => true;
    w.fetch = () => new Promise(() => {});
    w.eval(fs.readFileSync(path.join(__dirname, 'static/status.js'), 'utf8'));
    const api = require('./static/project-tasks.js')(w);
    const btn = w.document.querySelector('button');
    btn.click();
    assert.ok(btn.disabled);
    api.morph(w.document.getElementById('r'), parse(dom, '<div id="r">' + runRow('a', 's') + '</div>').getElementById('r'));
    assert.ok(btn.disabled);
});

test('Running rows without a task id are matched by run id', () => {
    const { dom, api } = boot('<div id="r">' + runRow('r1', 'one') + runRow('r2', 'two') + '</div>');
    const doc = dom.window.document;
    const [a, b] = doc.querySelectorAll('.status-row');
    // the server now lists them in the other order, with new steps
    api.morph(doc.getElementById('r'), parse(dom, '<div id="r">' + runRow('r2', 'two!') + runRow('r1', 'one!') + '</div>').getElementById('r'));
    const now = [...doc.querySelectorAll('.status-row')];
    assert.strictEqual(now.length, 2);
    assert.strictEqual(now[0], b);
    assert.strictEqual(now[1], a);
    assert.strictEqual(b.querySelector('.mono').textContent, 'two!');
    assert.strictEqual(a.querySelector('.mono').textContent, 'one!');
});

test('rows with duplicate or empty keys are matched by position', () => {
    const html = (s1, s2) => '<div id="r"><div class="status-row"><a class="status-title" href="/p/tasks/t">t</a><i>' + s1 + '</i></div><div class="status-row"><a class="status-title" href="/p/tasks/t">t</a><i>' + s2 + '</i></div></div>';
    const { dom, api } = boot(html('a', 'b'));
    const doc = dom.window.document;
    const [r1, r2] = doc.querySelectorAll('.status-row');
    api.morph(doc.getElementById('r'), parse(dom, html('a', 'B')).getElementById('r'));
    const now = [...doc.querySelectorAll('.status-row')];
    assert.deepStrictEqual(now, [r1, r2]);
    assert.deepStrictEqual(now.map((r) => r.querySelector('i').textContent), ['a', 'B']);
});

test('attention rows with the same kind and title keep their own data', () => {
    const row = (reason) => '<div class="attn-row" data-kind="k"><a class="attn-title">same</a><span class="why">' + reason + '</span></div>';
    const { dom, api } = boot('<div id="r">' + row('one') + row('two') + '</div>');
    const doc = dom.window.document;
    api.morph(doc.getElementById('r'), parse(dom, '<div id="r">' + row('one') + row('TWO') + '</div>').getElementById('r'));
    assert.deepStrictEqual([...doc.querySelectorAll('.why')].map((e) => e.textContent), ['one', 'TWO']);
});
