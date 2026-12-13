// Driver for features/dashboard_live_updates_test.go. A long-lived process:
// reads one JSON command per line on stdin, answers one JSON line on stdout.
// It boots the real page (templates, static scripts) served by a real handler
// in jsdom, with real fetch to that server but a manual clock, so "5 seconds
// pass" takes no real time. Not a test; the godog steps assert on its output.
//
// Commands: {cmd:"open", url} | {cmd:"advance", ms} | {cmd:"visible", value}
//         | {cmd:"mark"} (scroll down and focus the link in a running row
//           of the second row) | {cmd:"snapshot"} | {cmd:"quit"}
'use strict';

const readline = require('node:readline');
const { JSDOM, VirtualConsole } = require('jsdom');

const clock = { now: Date.now(), timers: [], seq: 0 };
const real = { setTimeout };
const stats = { inflight: 0, requests: [], reloads: 0, streams: 0, scrollTo: 0, scrollTopWrites: 0, errors: [] };
let dom = null;
const RUN = 'section[aria-labelledby="running-title"]', ATTN = 'section[aria-labelledby="attn-title"]';

const settle = async () => {
    for (let quiet = 0; quiet < 3;) {
        await new Promise((r) => real.setTimeout(r, 15));
        quiet = stats.inflight === 0 ? quiet + 1 : 0;
    }
};

function install(window, base) {
    const addTimer = (fn, ms, repeat) => {
        const t = { id: ++clock.seq, at: clock.now + Math.max(0, ms || 0), fn, repeat: repeat ? Math.max(1, ms) : 0 };
        clock.timers.push(t);
        return t.id;
    };
    window.setTimeout = (fn, ms) => addTimer(fn, ms, false);
    window.setInterval = (fn, ms) => addTimer(fn, ms, true);
    window.clearTimeout = window.clearInterval = (id) => { clock.timers = clock.timers.filter((t) => t.id !== id); };
    const NativeDate = window.Date;
    window.Date = class extends NativeDate {
        constructor(...a) { if (a.length) super(...a); else super(clock.now); }
        static now() { return clock.now; }
    };
    window.fetch = (url, opts = {}) => {
        const abs = new URL(url, base).href;
        stats.requests.push(new URL(abs).pathname + new URL(abs).search);
        stats.inflight++;
        return fetch(abs, { headers: opts.headers, method: opts.method, signal: opts.signal }).finally(() => { stats.inflight--; });
    };
    window.EventSource = class { constructor() { stats.streams++; } close() { stats.streams--; } };
    window.scrollTo = () => { stats.scrollTo++; };
    let hidden = false;
    Object.defineProperty(window.document, 'hidden', { get: () => hidden, configurable: true });
    Object.defineProperty(window.document, 'visibilityState', { get: () => (hidden ? 'hidden' : 'visible'), configurable: true });
    window.__setHidden = (v) => { hidden = v; window.document.dispatchEvent(new window.Event('visibilitychange')); };
    // jsdom does no layout: scrollTop is plain storage here, and writes to the
    // page's scrolling element are counted so a page that moves it is caught.
    Object.defineProperty(window.Element.prototype, 'scrollTop', {
        get() { return this.__top || 0; },
        set(v) { if (this === window.document.documentElement) stats.scrollTopWrites++; this.__top = v; },
        configurable: true,
    });
    window.__marker = 'same-page';
}

async function advance(ms) {
    const end = clock.now + ms;
    for (;;) {
        await settle();
        const due = clock.timers.filter((t) => t.at <= end).sort((a, b) => a.at - b.at || a.id - b.id)[0];
        if (!due) break;
        clock.now = Math.max(clock.now, due.at);
        if (due.repeat) due.at += due.repeat; else clock.timers = clock.timers.filter((t) => t !== due);
        try { due.fn(); } catch (e) { stats.errors.push(String(e)); }
    }
    clock.now = end;
    await settle();
}

const text = (e) => (e ? e.textContent.replace(/\s+/g, ' ').trim() : '');

function snapshot() {
    const w = dom.window, d = w.document;
    
    const running = [...d.querySelectorAll(RUN + ' .status-row:not(.status-head)')].map((r) => {
        const cells = [...r.children].map(text);
        return { key: 'run:' + ((r.querySelector('a.status-title') || {}).getAttribute ? r.querySelector('a.status-title').getAttribute('href').split('/').pop() : ''), title: text(r.querySelector('.status-title')), step: cells[2], inStep: cells[3], elapsed: cells[4], cancel: !!r.querySelector('[data-cancel-target]') };
    });
    const focused = d.activeElement && d.activeElement !== d.body ? d.activeElement : null;
    return {
        marker: w.__marker || '',
        running,
        queued: [...d.querySelectorAll(RUN + ' .status-queued')].map((r) => text(r.querySelector('.status-title, .mono'))),
        runningHeading: text(d.querySelector('#running-title .sec-count')),
        attention: [...d.querySelectorAll(ATTN + ' .attn-row')].map((r) => text(r.querySelector('.attn-title'))),
        attentionPresent: !!d.querySelector(ATTN),
        recent: [...d.querySelectorAll('#recent-rows .rd-recent-row')].map((r) => ({ id: r.dataset.id, outcome: r.dataset.outcome, title: text(r.querySelector('.rd-recent-title')) })),
        focusedMarked: !!focused && focused === w.__marked,
        markedNodeSame: !!w.__marked && w.__marked.isConnected,
        scrollTo: stats.scrollTo,
        scrollTopWrites: stats.scrollTopWrites,
        scrollTop: d.documentElement.scrollTop,
        reloads: stats.reloads,
        requests: stats.requests.length,
        inflight: stats.inflight,
        streams: stats.streams,
        pendingTimers: clock.timers.length,
        hidden: d.hidden,
        errors: stats.errors,
    };
}

const commands = {
    async open({ url }) {
        const vc = new VirtualConsole();
        vc.on('jsdomError', (e) => { if (/navigation/i.test(e.message)) stats.reloads++; else stats.errors.push(e.message); });
        dom = await JSDOM.fromURL(url, {
            runScripts: 'dangerously', resources: 'usable', pretendToBeVisual: false, virtualConsole: vc,
            beforeParse: (w) => install(w, url),
        });
        await new Promise((r) => (dom.window.document.readyState === 'complete' ? r() : dom.window.addEventListener('load', r)));
        await advance(0);
    },
    advance: ({ ms }) => advance(ms),
    async visible({ value }) { dom.window.__setHidden(!value); await advance(0); },
    async mark() {
        const w = dom.window, d = w.document;
        const rows = [...d.querySelectorAll(RUN + ' .status-row:not(.status-head)')];
        const link = (rows[1] || rows[0]).querySelector('a');
        link.focus();
        w.__marked = link;
        d.documentElement.scrollTop = 420;
        stats.scrollTopWrites = 0; // writes after this point are the page's own
    },
};

readline.createInterface({ input: process.stdin }).on('line', async (line) => {
    let out;
    try {
        const c = JSON.parse(line);
        if (c.cmd === 'quit') process.exit(0);
        if (c.cmd !== 'snapshot') await commands[c.cmd](c);
        out = { ok: true, state: snapshot0(c) };
    } catch (e) { out = { ok: false, error: String(e.stack || e) }; }
    process.stdout.write(JSON.stringify(out) + '\n');
});
function snapshot0() { return dom ? snapshot() : null; }
