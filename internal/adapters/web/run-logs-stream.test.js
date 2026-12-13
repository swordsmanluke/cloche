// DOM tests for static/run-logs.js in follow mode: the live stream, replay
// dedupe, Reconnect and the closing row. The page is a hand-built Run page
// whose logs API and EventSource are fakes over one in-memory log, like the
// real stream: on connect it replays the log (from its first line, or from a
// skip announced by a meta event, or only its last `cover` lines), then
// delivers what a test emits. jsdom has no layout, so rows are 20px tall in a
// 300px well.
// Run with: node --test run-logs.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const T0 = Date.UTC(2026, 10, 19, 9, 0, 0);
const stamp = (i) => new Date(T0 + i * 1000).toISOString().replace('.000Z', 'Z');
const entry = (i, type, content) => ({ timestamp: stamp(i), type, content });
const lineText = (i) => 'line ' + String(i).padStart(3, '0');
const plain = (n) => Array.from({ length: n }, (_, i) => entry(i, 'script', lineText(i)));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const FAILED = { word: 'failed', where: 'develop > test', at: '09:20:03' };
const STOP_BUTTON = '<button type="button" class="btn" data-action="stop" data-confirm="Stop the running attempt for this task? This stops Attempt 3." data-stop-url="/api/runs/r1/stop">Stop</button>';

function sideButton(name, pill) {
    return '<button type="button" class="logs-step hue-0" data-log-step="' + name + '" data-name="' + name + '" data-nth="1" data-hue="0" data-started="09:00:00">' +
        '<span class="logs-step-name">' + name + '</span><span class="logs-step-meta"><span class="pill p-info">' + pill + '</span> <span class="mono"></span></span></button>';
}

// pageHtml is the Run page as the server renders it: live (with Stop) while
// the attempt runs, then with data-end attributes once it has ended.
function pageHtml({ sidebar = [], end = null }) {
    const attrs = end ? ' data-end="' + end.word + '" data-end-where="' + end.where + '" data-end-at="' + end.at + '"' : ' data-live';
    return '<body><div class="page-head"><div class="task-actions">' + (end ? '' : STOP_BUTTON) + '</div></div>' +
        '<button type="button" data-main-tab="steps" aria-selected="false">Steps</button><button type="button" data-main-tab="logs" aria-selected="true">Logs</button>' +
        '<div id="panel-steps" hidden></div>' +
        '<div id="panel-logs" class="logs-panel" data-logs data-api="/api/attempts/a1/logs" data-stream="/api/attempts/a1/stream"' + attrs + '>' +
        '<nav class="logs-side">' + sidebar.map((n) => sideButton(n, 'running')).join('') + '</nav>' +
        '<span data-count></span><button type="button" data-follow aria-pressed="false">Follow tail</button><button type="button" data-errors aria-pressed="false">Errors only</button>' +
        '<div data-jump-note hidden></div><div data-state hidden></div>' +
        '<div data-banner hidden><span>Live updates paused</span> <button type="button" data-reconnect>Reconnect</button></div>' +
        '<div data-well></div><button type="button" data-newpill hidden></button></div></body>';
}

// openLogs opens the Logs tab of a running attempt whose log holds `log`.
async function openLogs(log, { sidebar = [], ended = null } = {}) {
    const world = { log: log.slice(), skip: null, cover: 0, ended, posts: [], confirms: [], answer: false, pageFetches: 0, failPages: 0, reqs: [], sources: [] };
    const dom = new JSDOM(pageHtml({ sidebar }), { url: 'http://localhost/p/tasks/t/runs/r1?tab=logs', runScripts: 'outside-only', pretendToBeVisual: true });
    const w = dom.window, d = w.document;
    const ok = (body) => Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve(body), text: () => Promise.resolve(body) });
    const stepAt = (i) => { for (let j = i; j >= 0; j--) { const m = /^step_started: (.*)$/.exec(world.log[j].content); if (m) return m[1]; } return ''; };
    const logsApi = (q) => {
        const total = world.log.length;
        let start, end;
        if (q.has('from')) { start = Math.min(Number(q.get('from')), total); end = total; }
        else { end = q.has('end') ? Math.min(Number(q.get('end')), total) : total; start = Math.max(0, end - (Number(q.get('limit')) || total)); }
        const stepStarts = [];
        world.log.forEach((l, i) => { const m = /^step_started: (.*)$/.exec(l.content); if (m) stepStarts.push({ name: m[1], index: i }); });
        return { lines: world.log.slice(start, end).map((l, i) => ({ ...l, step_name: stepAt(start + i) })), total, start, end, step_starts: stepStarts };
    };
    w.fetch = (u, o) => {
        const url = new URL(u, 'http://localhost');
        if (o && o.method === 'POST') { world.posts.push(url.pathname); return ok({}); }
        world.reqs.push(url.pathname + url.search);
        if (url.pathname.startsWith('/api/')) return ok(logsApi(url.searchParams));
        world.pageFetches++;
        if (world.endOnFetch && world.pageFetches >= world.endOnFetch) world.ended = FAILED; // the run turns terminal meanwhile
        if (world.failPages > 0) { world.failPages--; return Promise.reject(new Error('network down')); }
        return ok(pageHtml({ sidebar, end: world.ended }));
    };
    w.confirm = (m) => { world.confirms.push(m); return world.answer; };
    // The finish retry waits 500ms between tries; keep the tests quick.
    w.setTimeout = (fn, ms) => setTimeout(fn, ms >= 400 ? 3 : ms);
    class FakeES {
        constructor(url) {
            this.url = url; this.closed = false; this.l = {};
            world.sources.push(this);
            setTimeout(() => {
                if (this.closed) return;
                const history = world.cover ? world.log.slice(-world.cover) : world.log;
                if (world.skip !== null && this.l.meta) this.l.meta({ data: JSON.stringify({ total_lines: history.length, skipped: world.skip }) });
                for (const h of (world.skip === null ? history : history.slice(world.skip))) this.msg(h);
                if (this.l.live) this.l.live({});
            }, 5);
        }
        addEventListener(t, f) { this.l[t] = f; }
        close() { this.closed = true; }
        msg(o) { if (!this.closed && this.onmessage) this.onmessage({ data: JSON.stringify(o) }); }
    }
    w.EventSource = FakeES;

    const H = 20, VIEW = 300;
    let top = 0;
    const well = d.querySelector('[data-well]');
    const visible = () => [...well.children].filter((c) => !c.hidden);
    const offs = (el) => { let y = 0; for (const c of well.children) { if (c === el) return y; if (!c.hidden) y += H; } return 0; };
    const maxTop = () => Math.max(0, visible().length * H - VIEW);
    Object.defineProperty(w.HTMLElement.prototype, 'offsetTop', { configurable: true, get() { return this.parentElement === well ? offs(this) : 0; } });
    Object.defineProperty(well, 'scrollHeight', { get: () => visible().length * H });
    Object.defineProperty(well, 'clientHeight', { get: () => VIEW });
    Object.defineProperty(well, 'scrollTop', {
        get: () => Math.min(top, maxTop()),
        set(v) { top = Math.max(0, Math.min(v, maxTop())); setTimeout(() => well.dispatchEvent(new w.Event('scroll')), 0); },
    });
    w.Element.prototype.scrollIntoView = function () { well.scrollTop = this.offsetTop; };

    for (const s of ['run-page.js', 'run-logs.js']) w.eval(fs.readFileSync(path.join(__dirname, 'static', s), 'utf8'));
    await sleep(100);

    const txt = (e) => (e ? e.textContent.replace(/\s+/g, ' ').trim() : '');
    const t = {
        world, w, d, well, maxTop,
        add: (...ls) => { world.log.push(...ls); },
        // emit has the open stream deliver lines, which must also be in the log.
        async emit(ls) { world.log.push(...ls); const s = world.sources.filter((x) => !x.closed).pop(); ls.forEach((l) => s.msg(l)); await sleep(40); },
        async click(label) { [...d.querySelectorAll('button')].find((b) => txt(b) === label && !b.closest('[hidden]')).click(); await sleep(60); },
        async drop() { world.sources.filter((x) => !x.closed).pop().onerror({}); await sleep(30); },
        // replay drops the stream and reconnects, which replays the log from the stream's start.
        async replay({ skip = null, cover = 0 } = {}) { world.skip = skip; world.cover = cover; await t.drop(); await t.click('Reconnect'); },
        async scrollTo(v) { well.scrollTop = v; await sleep(60); },
        rows: () => [...well.children].filter((c) => c.getAttribute('data-index') !== null).map((c) => ({ index: Number(c.getAttribute('data-index')), text: txt(c) })),
        count: (s) => t.rows().filter((r) => r.text.endsWith(s)).length,
        side: () => [...d.querySelectorAll('[data-log-step]')].map((b) => ({ name: b.getAttribute('data-name'), pills: [...b.querySelectorAll('.pill')].map(txt) })),
        pressed: (label) => [...d.querySelectorAll('button')].find((b) => txt(b) === label).getAttribute('aria-pressed'),
        pill: () => ({ shown: !d.querySelector('[data-newpill]').hidden, text: txt(d.querySelector('[data-newpill]')) }),
        banner: () => ({ shown: !d.querySelector('[data-banner]').hidden, text: txt(d.querySelector('[data-banner] span')), buttons: [...d.querySelectorAll('[data-banner] button')].map(txt) }),
        actions: () => [...d.querySelectorAll('.page-head .task-actions button')].map(txt),
        openStreams: () => world.sources.filter((s) => !s.closed).map((s) => s.url),
        lastRow: () => txt(well.lastElementChild),
        noneTwice() {
            const texts = t.rows().map((r) => r.text);
            assert.equal(new Set(texts).size, texts.length, 'a line is shown twice');
        },
    };
    return t;
}

const SAME = 'repeated output';
// A log whose window (the last 100 of 150 lines) starts with a line that
// equals an earlier one: two SAME lines sharing one timestamp.
const dupLog = (first) => [...plain(first).slice(0, first), entry(50, 'script', SAME), entry(50, 'script', SAME), ...Array.from({ length: 150 - first - 2 }, (_, k) => entry(first + 2 + k, 'script', lineText(first + 2 + k)))];

test('a replay dedupes by position: identical lines around the window edge are neither duplicated nor swallowed', async (tt) => {
    for (const c of [
        // SAME on the first two window lines (50, 51)
        { name: 'both identical lines in the window, new identical line after the replay', log: dupLog(50), newLine: true, want: 3 },
        // SAME as the last earlier line (49) and the window's first (50)
        { name: 'identical line just before the window, replay only', log: dupLog(49), newLine: false, want: 1 },
        { name: 'identical line just before the window, new identical line after the replay', log: dupLog(49), newLine: true, want: 2 },
    ]) {
        await tt.test(c.name, async () => {
            const t = await openLogs(c.log);
            assert.deepEqual([t.rows()[0].index, t.rows().length], [50, 100]);
            await t.replay();
            if (c.newLine) await t.emit([entry(c.log.length, 'script', SAME)]);
            assert.equal(t.count(SAME), c.want);
            if (!c.newLine) {
                assert.deepEqual(t.rows().map((r) => r.index), Array.from({ length: 100 }, (_, i) => 50 + i), 'each window line once');
            }
        });
    }
});

test('a tail-limited replay announced by a meta event does not swallow a new line', async () => {
    const t = await openLogs(plain(1500));
    assert.equal(t.rows().length, 100);
    await t.replay({ skip: 500 });
    await t.emit([entry(1500, 'script', 'fresh line')]);
    assert.equal(t.count('fresh line'), 1);
});

test('a reconnect with a different skip count shows lines logged meanwhile once', async () => {
    const t = await openLogs(plain(1500));
    await t.replay({ skip: 500 });
    await t.drop();
    const down = Array.from({ length: 20 }, (_, i) => entry(1500 + i, 'script', 'while down ' + i));
    t.add(...down);
    t.world.skip = 520;
    await t.click('Reconnect');
    for (const l of down) assert.equal(t.count(l.content), 1, l.content);
    t.noneTwice();
});

test('a stream that covers fewer lines than the API catches up from the API', async (tt) => {
    for (const c of [
        { name: 'reset event', stream: async (t) => { t.world.cover = 300; t.world.sources.filter((s) => !s.closed).pop().l.reset({}); } },
        { name: 'short replay with no reset or skip announcement', stream: async (t) => { await t.replay({ cover: 900 }); } },
    ]) {
        await tt.test(c.name, async () => {
            const n = c.name === 'reset event' ? 1500 : 1200;
            const t = await openLogs(plain(n));
            assert.equal(t.rows().length, 100);
            await c.stream(t);
            await t.emit([entry(n, 'script', 'new line')]);
            assert.equal(t.count('new line'), 1);
            t.noneTwice();
            assert.ok(t.world.reqs.includes('/api/attempts/a1/logs?from=' + n), 'asked the logs API for the lines after the window: ' + t.world.reqs);
        });
    }
});

const CLOSING = 'Attempt failed at develop > test · 09:20:03';

test('finish: a first refresh that still reads running is retried until the outcome is known', async () => {
    const t = await openLogs(plain(30));
    t.world.endOnFetch = 2; // the first refetch still reads running
    t.world.sources.pop().l.done({});
    await sleep(100);
    assert.ok(t.world.pageFetches > 1, 'the run page was fetched ' + t.world.pageFetches + ' time(s)');
    assert.equal(t.lastRow(), CLOSING);
    assert.ok(!t.actions().includes('Stop'));
});

test('finish: a failed refresh is retried and the closing row still names the outcome', async () => {
    const t = await openLogs(plain(30), { ended: FAILED });
    t.world.failPages = 1;
    t.world.sources.pop().l.done({});
    await sleep(100);
    assert.ok(t.world.pageFetches >= 2);
    assert.equal(t.lastRow(), CLOSING);
    assert.ok(!t.actions().includes('Stop'));
});

test('finish: a run that never becomes terminal stops being retried after a few attempts', async () => {
    const t = await openLogs(plain(30));
    t.world.sources.pop().l.done({});
    await sleep(200);
    const n = t.world.pageFetches;
    assert.ok(n > 1 && n <= 10, 'fetched ' + n + ' times');
    await sleep(100);
    assert.equal(t.world.pageFetches, n);
});

test('a running attempt opens pinned to the tail and appends live lines', async () => {
    const t = await openLogs(plain(200));
    assert.equal(t.pressed('Follow tail'), 'true');
    assert.equal(t.well.scrollTop, t.maxTop());
    assert.deepEqual(t.openStreams(), ['/api/attempts/a1/stream']);
    await t.emit([entry(200, 'script', lineText(200)), entry(201, 'script', lineText(201)), entry(202, 'script', lineText(202))]);
    assert.deepEqual(t.rows().slice(-4).map((r) => r.index), [199, 200, 201, 202]);
    assert.ok(t.rows().slice(-3).every((r, i) => r.text.endsWith(lineText(200 + i))));
    assert.equal(t.well.scrollTop, t.maxTop());
});

test('scrolling up turns Follow off and counts new lines in a pill until it is clicked', async () => {
    const t = await openLogs(plain(200));
    await t.scrollTo(0);
    assert.equal(t.pressed('Follow tail'), 'false');
    const before = t.well.scrollTop;
    await t.emit(Array.from({ length: 4 }, (_, i) => entry(200 + i, 'script', lineText(200 + i))));
    assert.deepEqual(t.pill(), { shown: true, text: '4 new lines ↓' });
    assert.equal(t.well.scrollTop, before, 'the viewport has not moved');
    t.d.querySelector('[data-newpill]').click();
    await sleep(30);
    assert.equal(t.well.scrollTop, t.maxTop());
    assert.equal(t.pressed('Follow tail'), 'true');
    assert.equal(t.pill().shown, false);
});

test('the sidebar gains steps live and marks the current step running', async () => {
    const t = await openLogs([entry(0, 'status', 'step_started: implement'), ...plain(4).slice(1)], { sidebar: ['implement'] });
    await t.emit([entry(4, 'status', 'step_started: test')]);
    assert.deepEqual(t.side().map((s) => s.name), ['implement', 'test']);
    assert.deepEqual(t.side().map((s) => s.pills), [['done'], ['running']]);
});

test('when the attempt ends the stream closes and a final row appears', async () => {
    const t = await openLogs([entry(0, 'status', 'step_started: test'), ...plain(30).slice(1)]);
    t.world.ended = FAILED;
    t.world.sources.pop().l.done({});
    await sleep(100);
    assert.deepEqual(t.openStreams(), []);
    assert.equal(t.pressed('Follow tail'), 'false');
    assert.equal(t.lastRow(), CLOSING);
    assert.ok(!t.actions().includes('Stop'));
});

test('a dropped stream shows a banner and Reconnect refetches without duplicates', async () => {
    const t = await openLogs(plain(121));
    await t.drop();
    assert.deepEqual(t.banner(), { shown: true, text: 'Live updates paused', buttons: ['Reconnect'] });
    t.add(...Array.from({ length: 5 }, (_, i) => entry(121 + i, 'script', lineText(121 + i))));
    await t.click('Reconnect');
    assert.ok(t.world.reqs.some((r) => r.includes('from=121')), String(t.world.reqs));
    const idx = t.rows().map((r) => r.index);
    assert.equal(idx.at(-1), 125);
    assert.ok(idx.every((v, i) => i === 0 || v === idx[i - 1] + 1), 'lines are consecutive');
    t.rows().forEach((r) => assert.ok(r.text.endsWith(lineText(r.index))));
    t.noneTwice();
    assert.equal(t.banner().shown, false);
    assert.deepEqual(t.openStreams(), ['/api/attempts/a1/stream']);
});
