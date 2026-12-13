// DOM tests for static/run-logs.js, the Logs tab of the Run page: paging
// older lines in as the viewer scrolls up, jumping to a step older than the
// loaded lines, the Errors only filter and a malformed #step= hash.
// The page's fetch is answered by a fake logs API over a synthetic log. jsdom
// does not lay out, so the well gets a simple model: every visible row is 20px
// tall and the viewport is 300px, which the page's own scroll arithmetic runs on.
// Run with: node --test run-logs.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const H = 20, VIEW = 300;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const script = fs.readFileSync(path.join(__dirname, 'static/run-logs.js'), 'utf8');

const html = `<body>
<button data-main-tab="steps" aria-selected="false">Steps</button><button data-main-tab="logs" aria-selected="true">Logs</button>
<div id="panel-steps" hidden></div>
<div id="panel-logs" data-api="/api/attempts/a/logs" hidden>
  <nav class="logs-side"><button class="logs-step" data-log-step="implement" data-name="implement" data-nth="1" data-hue="0" data-started="00:00:40"></button></nav>
  <div class="logs-head"><span data-count></span><button data-errors aria-pressed="false">Errors only</button></div>
  <div data-jump-note hidden></div><div data-state hidden></div>
  <div data-well></div>
</div></body>`;

// logOf builds an n-line log: a step_started line for step at index `at`
// (when given) that owns every line after it, and error lines at `failed`.
function logOf(n, { step, at, failed = [] } = {}) {
    const lines = [];
    for (let i = 0; i < n; i++) {
        const ts = new Date(Date.UTC(2026, 0, 1, 0, 0, i)).toISOString();
        const own = step && i >= at ? { step_name: step } : {};
        if (step && i === at) { lines.push({ type: 'status', content: 'step_started: ' + step, timestamp: ts, ...own }); }
        else if (failed.includes(i)) { lines.push({ type: 'script', content: 'error: broken thing ' + i, timestamp: ts, ...own }); }
        else { lines.push({ type: 'script', content: 'line ' + i, timestamp: ts, ...own }); }
    }
    return { lines, step_starts: step ? [{ name: step, index: at }] : [] };
}

// open loads the page at the given URL tail with log as the attempt's log.
// failApi makes every request answer 500.
async function open(log, { tail = '?tab=logs', failApi = false } = {}) {
    const dom = new JSDOM(html, { url: 'http://localhost/p/runs/r' + tail, runScripts: 'outside-only', pretendToBeVisual: true });
    const w = dom.window, d = w.document;
    const reqs = [], queue = [];
    const ctl = { hold: false, fail: false };
    const answer = (url) => {
        const end = url.searchParams.get('end');
        const total = log.lines.length;
        const stop = end === null ? total : Number(end);
        const start = Math.max(0, stop - Number(url.searchParams.get('limit')));
        return { ok: true, status: 200, json: async () => ({ start, end: stop, total, lines: log.lines.slice(start, stop), step_starts: log.step_starts }) };
    };
    w.fetch = (u) => {
        const url = new URL(u, 'http://localhost');
        reqs.push({ end: url.searchParams.get('end'), limit: url.searchParams.get('limit') });
        const run = () => (failApi || (ctl.fail && url.searchParams.get('end') !== null)
            ? Promise.resolve({ ok: false, status: 500, json: () => Promise.reject(new Error('500')) })
            : Promise.resolve(answer(url)));
        return ctl.hold && url.searchParams.get('end') !== null ? new Promise((res) => queue.push(() => res(run()))) : run();
    };
    const well = d.querySelector('[data-well]');
    const visible = () => [...well.children].filter((c) => !c.hidden);
    const offs = (el) => { let y = 0; for (const c of well.children) { if (c === el) { return y; } if (!c.hidden) { y += H; } } return 0; };
    const maxTop = () => Math.max(0, visible().length * H - VIEW);
    let top = 0;
    Object.defineProperty(w.HTMLElement.prototype, 'offsetTop', { configurable: true, get() { return this.parentElement === well ? offs(this) : 0; } });
    Object.defineProperty(well, 'scrollHeight', { get: () => visible().length * H });
    Object.defineProperty(well, 'clientHeight', { get: () => VIEW });
    Object.defineProperty(well, 'scrollTop', {
        get: () => Math.min(top, maxTop()),
        set(v) { top = Math.max(0, Math.min(v, maxTop())); setTimeout(() => well.dispatchEvent(new w.Event('scroll')), 0); },
    });
    w.Element.prototype.scrollIntoView = function () { well.scrollTop = this.offsetTop; };
    w.eval(script);
    await sleep(50);
    const page = {
        d, well, reqs, ctl,
        indexes: () => [...well.querySelectorAll('.log-line')].map((r) => Number(r.getAttribute('data-index'))),
        line: (i) => well.querySelector(`.log-line[data-index="${i}"]`),
        divider: () => well.querySelector('.log-divider'),
        side: () => d.querySelector('[data-log-step]'),
        note: () => d.querySelector('[data-jump-note]'),
        state: () => d.querySelector('[data-state]'),
        // Without moving through the page's scroll handler.
        silentScroll: (v) => { top = Math.max(0, Math.min(v, maxTop())); },
        scrollTo: async (v) => { well.scrollTop = v; await sleep(20); },
        release: async () => { ctl.hold = false; while (queue.length) { queue.shift()(); } await sleep(150); },
        edgeText: () => [...well.children].filter((c) => !c.classList.contains('log-line') && !c.classList.contains('log-divider')).map((c) => c.textContent.trim()),
        rowsText: () => [...well.children].filter((c) => !c.hidden).map((c) => c.textContent.trim()),
    };
    return page;
}

test('scrolling near the top prefetches the previous 100 lines and keeps the viewport still', async () => {
    const p = await open(logOf(350));
    assert.deepEqual([p.indexes()[0], p.indexes().at(-1)], [250, 349]);
    p.silentScroll(p.line(260).offsetTop);
    p.ctl.hold = true;
    await p.scrollTo(150);
    const before = p.line(260).offsetTop - p.well.scrollTop;
    assert.ok(p.reqs.some((r) => r.end === '250' && r.limit === '100'), JSON.stringify(p.reqs));
    assert.ok(p.edgeText().includes('Loading earlier lines'));
    await p.release();
    const idx = p.indexes();
    assert.deepEqual([idx[0], idx.at(-1), idx.length], [150, 349, 200]);
    assert.equal(p.line(260).offsetTop - p.well.scrollTop, before);
});

test('reaching the first line shows Start of log and sends no further request', async () => {
    const p = await open(logOf(150));
    await p.scrollTo(150);
    await p.release();
    assert.equal(p.indexes()[0], 0);
    assert.equal(p.well.firstChild.textContent, 'Start of log');
    const n = p.reqs.length;
    await p.scrollTo(0);
    await p.scrollTo(100);
    await p.scrollTo(0);
    assert.equal(p.reqs.length, n);
});

test('a failed page fetch shows an inline Retry, keeps the lines, and recovers', async () => {
    const p = await open(logOf(350));
    p.ctl.fail = true;
    await p.scrollTo(150);
    const retry = p.well.querySelector('[data-retry]');
    assert.ok(retry);
    assert.equal(p.rowsText().some((t) => t.includes('Loading earlier lines')), false);
    assert.equal(p.indexes().length, 100);
    p.ctl.fail = false;
    retry.click();
    await sleep(100);
    assert.deepEqual([p.indexes()[0], p.indexes().length], [150, 200]);
    assert.equal(p.well.querySelector('[data-retry]'), null);
    assert.equal(p.rowsText().some((t) => t.includes('Loading earlier lines')), false);
});

test('jumping to a step older than the loaded range loads pages back to its start and lands on its divider', async () => {
    const p = await open(logOf(450, { step: 'implement', at: 40 }));
    assert.equal(p.indexes()[0], 350);
    p.ctl.hold = true;
    p.side().click();
    await sleep(20);
    assert.ok(p.side().querySelector('.logs-spin'));
    await p.release();
    // Pages walk back from 350 and the last one stops exactly at the step's start;
    // landing on the divider near the top may prefetch more after that.
    assert.deepEqual(p.reqs.filter((r) => r.end !== null).slice(0, 4).map((r) => [r.end, r.limit]),
        [['350', '100'], ['250', '100'], ['150', '100'], ['50', '10']]);
    assert.ok(p.indexes()[0] <= 40);
    assert.equal(p.side().querySelector('.logs-spin'), null);
    assert.equal(p.side().getAttribute('aria-busy'), null);
    assert.equal(p.divider().offsetTop, p.well.scrollTop);
    assert.ok(p.divider().textContent.startsWith('implement '));
    assert.equal(p.side().getAttribute('aria-current'), 'true');
});

// A jump while a prefetch is in flight waits for it instead of saying the step
// is not loaded; if the prefetch fails the page error with Retry shows instead.
for (const outcome of ['answered', 'fails']) {
    test('a jump to an older step during a prefetch waits; the prefetch ' + outcome, async () => {
        const p = await open(logOf(450, { step: 'implement', at: 40 }));
        p.silentScroll(1000);
        p.ctl.hold = true;
        await p.scrollTo(150);
        assert.ok(p.reqs.some((r) => r.end === '350'));
        p.side().click();
        await sleep(20);
        assert.equal(p.note().textContent.includes('is not in the loaded lines'), false);
        if (outcome === 'answered') {
            await p.release();
            assert.ok(p.indexes()[0] <= 40);
            assert.equal(p.divider().offsetTop, p.well.scrollTop);
            assert.equal(p.side().getAttribute('aria-current'), 'true');
        } else {
            p.ctl.fail = true;
            await p.release();
            assert.ok(p.well.querySelector('[data-retry]'));
            assert.equal(p.note().textContent.includes('is not in the loaded lines'), false);
        }
    });
}

// Errors only: the failed lines alone, or a message when there are none.
for (const [name, failed] of [['failed lines', [300, 340, 320]], ['no failed lines', []]]) {
    test('Errors only with ' + name, async () => {
        const p = await open(logOf(350, { failed }));
        const btn = p.d.querySelector('[data-errors]');
        btn.click();
        assert.equal(btn.getAttribute('aria-pressed'), 'true');
        const shown = [...p.well.querySelectorAll('.log-line')].filter((r) => !r.hidden);
        if (failed.length) {
            assert.deepEqual(shown.map((r) => Number(r.getAttribute('data-index'))), [...failed].sort((a, b) => a - b));
            assert.ok(shown.every((r) => r.textContent.includes('error:')));
        } else {
            assert.equal(shown.length, 0);
            assert.ok(p.rowsText().includes('No failed lines'));
            btn.click();
            assert.equal([...p.well.querySelectorAll('.log-line')].filter((r) => !r.hidden).length, 100);
            assert.equal(p.rowsText().includes('No failed lines'), false);
        }
    });
}

test('a malformed #step= hash is ignored and the log lines still show', async () => {
    for (const tail of ['?tab=logs#step=%', '?tab=logs#step=%E0%A4%A']) {
        const p = await open(logOf(300, { step: 'implement', at: 10 }), { tail });
        assert.ok(p.indexes().length > 0, tail);
        assert.equal(p.state().hidden, true, tail);
        assert.equal(p.state().textContent.includes('Could not load the log'), false, tail);
        assert.equal(p.side().getAttribute('aria-current'), null, tail);
    }
});

test('a genuine log load failure still shows the error state', async () => {
    const p = await open(logOf(20), { tail: '?tab=logs#step=test', failApi: true });
    assert.equal(p.state().hidden, false);
    assert.ok(p.state().textContent.includes('Could not load the log'));
});
