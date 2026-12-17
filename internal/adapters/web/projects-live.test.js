// jsdom test for static/projects.js: the Projects table body is replaced with
// /projects/rows on each poll. Run with `npm test` from this directory.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { JSDOM } = require('jsdom');
const fs = require('node:fs');
const path = require('node:path');

const SCRIPT = fs.readFileSync(path.join(__dirname, 'static/projects.js'), 'utf8');
const rows = (n) => `<tbody id="projects-rows"><tr class="prj-row"><td>${n}</td></tr></tbody>`;

function load(fetchImpl, withTable = true) {
    const dom = new JSDOM('<body>' + (withTable ? '<table>' + rows(1) + '</table>' : '') + '</body>', { runScripts: 'outside-only' });
    const timers = [];
    dom.window.setTimeout = (fn, ms) => { timers.push({ fn, ms }); return timers.length; };
    dom.window.fetch = fetchImpl;
    dom.window.eval(SCRIPT);
    return { w: dom.window, timers };
}
const tick = () => new Promise((r) => setImmediate(r));
const cell = (w) => w.document.querySelector('#projects-rows td').textContent;

test('each tick fetches /projects/rows and swaps the rows in', async () => {
    const urls = [];
    const { w, timers } = load((u) => { urls.push(u); return Promise.resolve({ ok: true, text: () => Promise.resolve(rows(2)) }); });
    assert.equal(timers.length, 1);
    timers.shift().fn();
    await tick(); await tick();
    assert.deepEqual(urls, ['/projects/rows']);
    assert.equal(cell(w), '2');
    assert.equal(timers.length, 1, 'the next poll is scheduled');
});

test('a failed fetch keeps the old rows and schedules the next poll', async () => {
    const { w, timers } = load(() => Promise.reject(new Error('down')));
    timers.shift().fn();
    await tick(); await tick();
    assert.equal(cell(w), '1');
    assert.equal(timers.length, 1);
});

test('an error status keeps the old rows', async () => {
    const { w, timers } = load(() => Promise.resolve({ ok: false, status: 500, text: () => Promise.resolve('boom') }));
    timers.shift().fn();
    await tick(); await tick();
    assert.equal(cell(w), '1');
    assert.equal(timers.length, 1);
});

test('without the table it does nothing', () => {
    const { timers } = load(() => assert.fail('no fetch'), false);
    assert.equal(timers.length, 0);
});
