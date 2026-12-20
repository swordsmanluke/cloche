// jsdom test for static/mail-live.js: list fragments and the header count are
// replaced on each poll; typing, focus and the open item are left alone.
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

test('pages without a list (New mail, New mailbox) make no request and no timer', async () => {
    let calls = 0;
    const { timers } = load('<body>' + nav(1) + '<form><textarea>x</textarea></form></body>', () => { calls++; return ok(''); });
    assert.equal(timers.length, 0);
    assert.equal(calls, 0);
});
