// jsdom test for static/mail-live.js: list fragments and the header count are
// replaced when the event stream says mail changed (or on each poll, without
// a stream); typing, focus and the open item are left alone. jsdom has no
// EventSource, so load() exercises the polling fallback and loadStream() the
// stream.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { JSDOM } = require('jsdom');
const fs = require('node:fs');
const path = require('node:path');

const SCRIPT = fs.readFileSync(path.join(__dirname, 'static/mail-live.js'), 'utf8');
const nav = (n) => `<span id="mail-nav-count" data-live="/mail-live/nav">${n ? ' <span class="pill">' + n + '</span>' : ''}</span>`;
const list = (rows) => `<nav id="mailbox-list" data-live="/mail-live/box/list" data-open="m2">${rows}</nav>`;
const PAGE = '<body><header>' + nav(1) + '</header>' + list('<a href="/mail/box/m1">one</a><a href="/mail/box/m2" aria-current="true">two</a>') +
    '<section id="detail"><textarea id="reply">draft</textarea></section></body>';

function load(html, fetchImpl) {
    const dom = new JSDOM(html, { runScripts: 'outside-only' });
    const timers = [];
    dom.window.setTimeout = (fn, ms) => { timers.push({ fn, ms }); return timers.length; };
    dom.window.fetch = fetchImpl;
    dom.window.eval(SCRIPT);
    return { w: dom.window, timers };
}
const tick = async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r)); };
const ok = (body) => Promise.resolve({ ok: true, text: () => Promise.resolve(body) });

test('each tick fetches the fragments and swaps them in, every few seconds', async () => {
    const urls = [];
    const { w, timers } = load(PAGE, (u) => {
        urls.push(u);
        return ok(u === '/mail-live/nav' ? nav(7) : list('<a href="/mail/box/m3">three</a><a href="/mail/box/m2" aria-current="true">two</a>'));
    });
    assert.equal(timers.length, 1);
    assert.ok(timers[0].ms >= 1000 && timers[0].ms <= 10000, 'a few seconds');
    timers.shift().fn();
    await tick();
    assert.deepEqual(urls.sort(), ['/mail-live/box/list?open=m2', '/mail-live/nav']);
    assert.match(w.document.getElementById('mailbox-list').textContent, /three/);
    assert.equal(w.document.querySelector('#mail-nav-count .pill').textContent, '7');
    assert.equal(timers.length, 1, 'the next poll is scheduled');
});

test('a failed poll keeps what is on screen and retries', async () => {
    for (const f of [() => Promise.reject(new Error('down')), () => Promise.resolve({ ok: false, status: 500, text: () => Promise.resolve('x') })]) {
        const { w, timers } = load(PAGE, f);
        const before = w.document.body.innerHTML;
        timers.shift().fn();
        await tick();
        assert.equal(w.document.body.innerHTML, before);
        assert.equal(timers.length, 1);
    }
});

test('typed text, focus and the open item survive a swap; only the lists change', async () => {
    const { w, timers } = load(PAGE, (u) => ok(u === '/mail-live/nav' ? nav(2) : list('<a href="/mail/box/m2" aria-current="true">two</a>')));
    const ta = w.document.getElementById('reply');
    ta.value = 'half a reply';
    ta.focus();
    const detail = w.document.getElementById('detail');
    timers.shift().fn();
    await tick();
    assert.equal(w.document.getElementById('reply'), ta, 'same element');
    assert.equal(ta.value, 'half a reply');
    assert.equal(w.document.activeElement, ta);
    assert.equal(w.document.getElementById('detail'), detail);
    assert.equal(w.document.querySelector('#mailbox-list [aria-current]').getAttribute('href'), '/mail/box/m2');
});

test('scroll position and focus on a row are kept', async () => {
    const { w, timers } = load(PAGE, (u) => ok(u === '/mail-live/nav' ? nav(1) : list('<a href="/mail/box/m1">one</a><a href="/mail/box/m2" aria-current="true">two</a>')));
    w.document.getElementById('mailbox-list').scrollTop = 40;
    w.document.querySelector('#mailbox-list a').focus();
    timers.shift().fn();
    await tick();
    const l = w.document.getElementById('mailbox-list');
    assert.equal(l.scrollTop, 40);
    assert.equal(w.document.activeElement.getAttribute('href'), '/mail/box/m1');
});

test('the cards page polls its cards', async () => {
    const urls = [];
    const { w, timers } = load('<body>' + nav(0) + '<div id="mail-cards" data-live="/mail-live/cards">old</div></body>',
        (u) => { urls.push(u); return ok(u === '/mail-live/nav' ? nav(3) : '<div id="mail-cards" data-live="/mail-live/cards">new</div>'); });
    timers.shift().fn();
    await tick();
    assert.ok(urls.includes('/mail-live/cards'));
    assert.equal(w.document.getElementById('mail-cards').textContent, 'new');
});

test('without a stream, a page with only the header count neither polls nor fetches', async () => {
    let calls = 0;
    const { timers } = load('<body>' + nav(1) + '<form><textarea>x</textarea></form></body>', () => { calls++; return ok(''); });
    assert.equal(timers.length, 0);
    assert.equal(calls, 0);
});

// --- with an event stream ---

function loadStream(html, fetchImpl) {
    const dom = new JSDOM(html, { runScripts: 'outside-only' });
    const w = dom.window;
    const timers = [], streams = [];
    w.setTimeout = (fn, ms) => { timers.push({ fn, ms }); return timers.length; };
    w.fetch = fetchImpl;
    w.EventSource = class {
        constructor(url) { this.url = url; this.readyState = 0; this.closed = false; this.on = {}; streams.push(this); }
        addEventListener(name, fn) { this.on[name] = fn; }
        emit(name) { this.on[name]({ type: name }); }
        close() { this.closed = true; this.readyState = 2; }
    };
    let hidden = false;
    Object.defineProperty(w.document, 'hidden', { get: () => hidden, configurable: true });
    const setHidden = (v) => { hidden = v; w.document.dispatchEvent(new w.Event('visibilitychange')); };
    w.eval(SCRIPT);
    return { w, timers, streams, setHidden };
}
const rows = (n) => list(`<a href="/mail/box/m${n}">row ${n}</a>`);

test('with a stream the page fetches on ready and on every mail event, and never polls', async () => {
    let n = 0;
    const urls = [];
    const { w, timers, streams } = loadStream(PAGE, (u) => { urls.push(u); return ok(u === '/mail-live/nav' ? nav(++n) : rows(n)); });
    assert.equal(streams.length, 1);
    assert.equal(streams[0].url, '/mail-live/events');
    assert.equal(urls.length, 0, 'nothing is fetched until the stream speaks');
    streams[0].emit('ready');
    await tick();
    assert.deepEqual(urls.sort(), ['/mail-live/box/list?open=m2', '/mail-live/nav']);
    streams[0].emit('mail');
    await tick();
    assert.equal(urls.length, 4);
    assert.equal(w.document.querySelector('#mail-nav-count .pill').textContent, '2');
    assert.equal(timers.length, 0, 'no polling timer');
});

test('changes that arrive during a fetch cause exactly one more, so the last state is shown', async () => {
    const pending = [];
    let served = 0;
    const { w, streams } = loadStream('<body>' + list('old') + '</body>', () => new Promise((resolve) => {
        pending.push(() => resolve({ ok: true, text: () => Promise.resolve(rows(++served)) }));
    }));
    streams[0].emit('ready');
    streams[0].emit('mail');
    streams[0].emit('mail');
    streams[0].emit('mail');
    await tick();
    assert.equal(pending.length, 1, 'one fetch in flight, the rest coalesced');
    pending.shift()();
    await tick();
    assert.equal(pending.length, 1, 'one follow-up fetch');
    pending.shift()();
    await tick();
    assert.equal(pending.length, 0);
    assert.match(w.document.getElementById('mailbox-list').textContent, /row 2/);
});

test('a hidden tab closes the stream; showing it again reconnects and fetches', async () => {
    const urls = [];
    const { streams, setHidden } = loadStream(PAGE, (u) => { urls.push(u); return ok(u === '/mail-live/nav' ? nav(1) : rows(1)); });
    setHidden(true);
    assert.equal(streams[0].closed, true);
    setHidden(false);
    assert.equal(streams.length, 2, 'a new stream');
    streams[1].emit('ready');
    await tick();
    assert.equal(urls.length, 2);
});

test('a reconnecting stream is left to the browser; a refused one falls back to polling', async () => {
    const { timers, streams, setHidden } = loadStream(PAGE, () => ok(nav(1)));
    streams[0].readyState = 0; // CONNECTING: the browser retries
    streams[0].onerror();
    assert.equal(timers.length, 0);
    assert.equal(streams.length, 1);
    streams[0].readyState = 2; // CLOSED: e.g. 501 from a daemon without a watcher
    streams[0].onerror();
    assert.equal(timers.length, 1, 'polling started');
    assert.ok(timers[0].ms >= 1000 && timers[0].ms <= 10000);
    setHidden(true);
    setHidden(false);
    assert.equal(streams.length, 1, 'no new stream once polling');
    timers.shift().fn();
    await tick();
    assert.equal(timers.length, 1, 'the next poll is scheduled');
});

test('a page with only the header count holds a stream and refreshes the count alone', async () => {
    const urls = [];
    const { w, streams, timers } = loadStream('<body>' + nav(1) + '<form><textarea id="t">x</textarea></form></body>', (u) => { urls.push(u); return ok(nav(4)); });
    assert.equal(streams.length, 1);
    w.document.getElementById('t').value = 'typing';
    streams[0].emit('mail');
    await tick();
    assert.deepEqual(urls, ['/mail-live/nav']);
    assert.equal(w.document.querySelector('#mail-nav-count .pill').textContent, '4');
    assert.equal(w.document.getElementById('t').value, 'typing');
    // a refused stream there does not start polling
    streams[0].readyState = 2;
    streams[0].onerror();
    assert.equal(timers.length, 0);
});

test('a page with no header count and no list does nothing', () => {
    const { streams, timers } = loadStream('<body><p>plain</p></body>', () => ok(''));
    assert.equal(streams.length, 0);
    assert.equal(timers.length, 0);
});

// --- the open thread ---

const thread = (rev, action, expects, items) =>
    `<div id="mail-thread" data-live="/mail-live/box/thread/m1" data-rev="${rev}" data-reply-action="${action}" data-expects="${expects}">${items}</div>`;
const THREAD_PAGE = '<body>' + thread('m1 true', '/mail/box/m1/reply', 'true', '<article>question</article><video id="v"></video>') +
    '<form class="mail-reply" method="post" action="/mail/box/m1/reply"><label>Reply <span id="mail-reply-expects" class="pill">expects a reply</span></label>' +
    '<textarea id="reply"></textarea></form></body>';

test('a reply that arrives shows in the open thread; the reply box keeps its text and answers the new last message', async () => {
    const { w, streams } = loadStream(THREAD_PAGE, () => ok(thread('m1 r1 false', '/mail/box/r1/reply', 'false', '<article>question</article><article>the answer</article>')));
    const ta = w.document.getElementById('reply');
    ta.value = 'half a reply';
    ta.focus();
    let resized = 0;
    w.addEventListener('resize', () => { resized++; });
    streams[0].emit('mail');
    await tick();
    assert.match(w.document.getElementById('mail-thread').textContent, /the answer/);
    assert.equal(w.document.getElementById('reply'), ta, 'same textarea');
    assert.equal(ta.value, 'half a reply');
    assert.equal(w.document.activeElement, ta);
    assert.equal(w.document.querySelector('form.mail-reply').getAttribute('action'), '/mail/box/r1/reply');
    const pill = w.document.getElementById('mail-reply-expects');
    assert.equal(pill.hidden, true);
    assert.equal(pill.textContent, '');
    assert.equal(resized, 1, 'attachment layout runs again');
});

test('an unchanged thread is not replaced, so its media keeps playing', async () => {
    const { w, streams } = loadStream(THREAD_PAGE, () => ok(thread('m1 true', '/mail/box/m1/reply', 'true', '<article>question</article><video id="v"></video>')));
    const video = w.document.getElementById('v');
    streams[0].emit('ready');
    streams[0].emit('mail');
    await tick();
    assert.equal(w.document.getElementById('v'), video, 'same element');
});

test('an open batch answered elsewhere gets a notice; the answer form is untouched', async () => {
    const state = (rev, body) => `<p id="qa-live-state" data-live="/mail-live/qa/state/b1" data-rev="${rev}"${rev === 'open' ? ' hidden' : ''}>${body}</p>`;
    const { w, streams } = loadStream('<body>' + state('open', '') + '<form id="qa-form"><textarea id="note"></textarea></form></body>',
        () => ok(state('answered', 'This batch has been answered since you opened it.')));
    const note = w.document.getElementById('note');
    note.value = 'my notes';
    streams[0].emit('mail');
    await tick();
    const p = w.document.getElementById('qa-live-state');
    assert.equal(p.hidden, false);
    assert.match(p.textContent, /has been answered/);
    assert.equal(w.document.getElementById('note'), note);
    assert.equal(note.value, 'my notes');
});
