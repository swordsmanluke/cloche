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

// ---- the live refresh loop, on a manual clock and a stubbed fetch ----

const { VirtualConsole } = require('jsdom');
const liveCell = (s) => '<span>' + s + '</span>';
const liveRow = (id, step, elapsed) => '<div class="row status-row"><span class="status-task"><a class="status-title" href="/demo/tasks/' + id + '">Title of ' + id + '</a></span>' +
    liveCell('develop') + liveCell(step) + liveCell('30s') + liveCell(elapsed) + '<span><button class="btn" data-cancel-target="' + id + '-run">Cancel</button></span></div>';
const queuedRow = (id) => '<div class="status-queued"><a class="status-title" href="/demo/tasks/' + id + '">Title of ' + id + '</a><button class="btn" data-cancel-target="' + id + '">Cancel</button></div>';
// tasks: [{id, step, sec}] running; queued: [id]. The page the server renders for them.
function livePage({ running = [], queued = [] }) {
    const ticks = running.map((r) => '<i data-href="/demo/tasks/' + r.id + '" data-in-step="30" data-elapsed="' + r.sec + '"></i>').join('');
    return '<body><div id="live-ticks" hidden>' + ticks + '</div><section aria-labelledby="running-title"><h2 id="running-title">Running</h2>' +
        '<div class="row status-row status-head"><span>Task</span></div>' +
        running.map((r) => liveRow(r.id, r.step, '2m 00s')).join('') + queued.map(queuedRow).join('') + '</section></body>';
}

// bootLive opens the page `server.page` in jsdom with a manual clock. The
// page's fetches are answered from server.page at the time they are made.
function bootLive(server) {
    const reloads = [];
    const vc = new VirtualConsole();
    vc.on('jsdomError', (e) => { if (/navigation/i.test(e.message)) reloads.push(e.message); });
    const dom = new JSDOM(server.page, { url: 'http://x/demo', runScripts: 'outside-only', virtualConsole: vc });
    const w = dom.window;
    const clock = { now: 1e12, timers: [], seq: 0 };
    w.setTimeout = (fn, ms) => { clock.timers.push({ id: ++clock.seq, at: clock.now + ms, fn }); return clock.seq; };
    w.clearTimeout = (id) => { clock.timers = clock.timers.filter((t) => t.id !== id); };
    const NativeDate = w.Date;
    w.Date = class extends NativeDate { static now() { return clock.now; } };
    const live = { requests: 0, recentRefreshes: 0, hidden: false };
    w.fetch = () => { live.requests++; return Promise.resolve({ ok: true, text: () => Promise.resolve(server.page) }); };
    w.StatusRecentState = { refresh() { live.recentRefreshes++; } };
    Object.defineProperty(w.document, 'hidden', { get: () => live.hidden });
    Object.defineProperty(w.document, 'visibilityState', { get: () => (live.hidden ? 'hidden' : 'visible') });
    const flush = () => new Promise((r) => setImmediate(r));
    Object.assign(live, {
        dom, clock, reloads, flush,
        setHidden: async (v) => { live.hidden = v; w.document.dispatchEvent(new w.Event('visibilitychange')); await flush(); },
        async advance(ms) {
            const end = clock.now + ms;
            for (;;) {
                await flush();
                const due = clock.timers.filter((t) => t.at <= end).sort((a, b) => a.at - b.at || a.id - b.id)[0];
                if (!due) break;
                clock.now = Math.max(clock.now, due.at);
                clock.timers = clock.timers.filter((t) => t !== due);
                due.fn();
            }
            clock.now = end;
            await flush();
        },
        rows: () => [...w.document.querySelectorAll('section[aria-labelledby="running-title"] .status-row:not(.status-head)')].map((r) => ({
            title: r.querySelector('.status-title').textContent, step: r.children[2].textContent, elapsed: r.children[4].textContent,
        })),
        queued: () => [...w.document.querySelectorAll('.status-queued .status-title')].map((a) => a.textContent),
    });
    require('./static/project-tasks.js')(w);
    return live;
}

test('live: a task that starts appears in Running without a reload', async () => {
    const server = { page: livePage({}) };
    const live = bootLive(server);
    assert.deepStrictEqual(live.rows(), []);
    server.page = livePage({ running: [{ id: 't1', step: 'implement', sec: 300 }] });
    await live.advance(3500);
    assert.deepStrictEqual(live.rows().map((r) => [r.title, r.step]), [['Title of t1', 'implement']]);
    assert.strictEqual(live.reloads.length, 0);
});

test('live: queued and running rows move between sections and Recent is refreshed', async () => {
    const server = { page: livePage({ running: [{ id: 'r1', step: 'implement', sec: 300 }], queued: ['q1'] }) };
    const live = bootLive(server);
    assert.deepStrictEqual(live.queued(), ['Title of q1']);
    server.page = livePage({ running: [{ id: 'q1', step: 'implement', sec: 0 }] });
    await live.advance(3500);
    assert.deepStrictEqual(live.queued(), []);
    assert.deepStrictEqual(live.rows().map((r) => r.title), ['Title of q1']);
    assert.ok(live.recentRefreshes > 0, 'the Recent table is asked to refresh after an update');
    assert.strictEqual(live.reloads.length, 0);
});

test('live: elapsed times keep ticking between updates', async () => {
    const server = { page: livePage({ running: [{ id: 't1', step: 'implement', sec: 120 }] }) };
    const live = bootLive(server);
    await live.advance(0);
    assert.strictEqual(live.rows()[0].elapsed, '2m 00s');
    await live.advance(5000);
    assert.strictEqual(live.rows()[0].elapsed, '2m 05s');
});

test('live: updates stop while hidden and resume, fetching at once, when shown', async () => {
    const server = { page: livePage({ running: [{ id: 't1', step: 'implement', sec: 120 }] }) };
    const live = bootLive(server);
    await live.advance(3500);
    const before = live.requests;
    assert.ok(before > 0);
    await live.setHidden(true);
    server.page = livePage({ running: [{ id: 't1', step: 'never-shown', sec: 120 }] });
    await live.advance(60000);
    assert.strictEqual(live.requests, before, 'no polling while hidden');
    assert.strictEqual(live.clock.timers.length, 0, 'no timer is pending while hidden');
    assert.strictEqual(live.rows()[0].step, 'implement');
    await live.setHidden(false);
    assert.ok(live.requests > before, 'shown again: fetches without waiting out an interval');
    assert.strictEqual(live.rows()[0].step, 'never-shown');
    server.page = livePage({ running: [{ id: 't1', step: 'after-resume', sec: 120 }] });
    await live.advance(3500);
    assert.strictEqual(live.rows()[0].step, 'after-resume');
});
