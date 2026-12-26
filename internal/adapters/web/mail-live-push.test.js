// Browser test of the Mail pages' push updates: mail sent on the daemon side
// (not through the page) shows in the open mailbox's list, on the cards page
// and in the header count well inside the polling interval, over a real
// EventSource against the real handler and mail store (a Go test starts it).
//
// Needs `npx playwright install chromium`. Without the playwright package or a
// Chromium it SKIPS instead of failing. Run with `npm run test:e2e`.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { spawn } = require('node:child_process');

let chromium = null;
let skipReason = '';
try {
    ({ chromium } = require('playwright'));
} catch (e) {
    skipReason = 'playwright is not installed (npm install in internal/adapters/web)';
}

const DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'mail-live-push-'));
// Far below the 5 s polling fallback: only a push can meet it.
const PUSH_MS = 2000;
let baseURL = '';
let browser;

async function startServer() {
    spawn('go', ['test', '-run', '^TestServeMailLive$', '-count=1', '-timeout', '6m', '.'], {
        cwd: __dirname, env: { ...process.env, CLOCHE_MAIL_LIVE_DIR: DIR }, stdio: 'ignore',
    });
    const urlFile = path.join(DIR, 'url');
    for (let i = 0; i < 600 && !fs.existsSync(urlFile); i++) {
        await new Promise((r) => setTimeout(r, 100));
    }
    if (!fs.existsSync(urlFile)) { skipReason = 'the Go test did not start a server'; return; }
    baseURL = fs.readFileSync(urlFile, 'utf8');
}
const stopServer = () => { try { fs.writeFileSync(path.join(DIR, 'stop'), ''); } catch (e) { /* gone */ } };
process.on('exit', stopServer);

// send has the daemon side store a message with this subject; reply has it
// reply to the first message with this body.
const send = (subject) => fs.writeFileSync(path.join(DIR, 'send'), subject);
const reply = (body) => fs.writeFileSync(path.join(DIR, 'reply'), body);

test.before(async () => {
    if (!chromium) return;
    try {
        browser = await chromium.launch();
    } catch (e) {
        skipReason = 'no Chromium available (npx playwright install chromium): ' + String(e.message).split('\n')[0];
        return;
    }
    await startServer();
});
test.after(async () => {
    if (browser) await browser.close();
    stopServer();
});

// open loads a page and waits until its event stream is connected.
async function open(url) {
    const page = await browser.newPage();
    const polled = [];
    page.on('request', (r) => { if (r.url().includes('/mail-live/')) polled.push(new URL(r.url()).pathname); });
    const stream = page.waitForResponse((r) => r.url().endsWith('/mail-live/events') && r.status() === 200);
    await page.goto(baseURL + url);
    await stream;
    return { page, polled };
}

test('new mail shows in an open mailbox list and the header count without waiting for a poll', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const { page } = await open('/mail/ops');
    await page.locator('#mailbox-list', { hasText: 'first message' }).waitFor();
    assert.equal((await page.locator('#mail-nav-count').innerText()).trim(), '1');

    send('pushed to the list');
    await page.locator('#mailbox-list', { hasText: 'pushed to the list' }).waitFor({ timeout: PUSH_MS });
    await page.waitForFunction(() => document.getElementById('mail-nav-count').innerText.trim() === '2', null, { timeout: PUSH_MS });
    await page.close();
});

test('new mail shows on the cards page, and an idle page makes no requests', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const { page, polled } = await open('/mail');
    await page.locator('#mail-cards .mail-count').waitFor();
    const before = Number(await page.locator('#mail-cards .mail-count').innerText());

    // nothing changes: nothing is fetched (a polling page would fetch at 5 s)
    await page.waitForLoadState('networkidle');
    const idleFrom = polled.length;
    await page.waitForTimeout(6000);
    assert.deepEqual(polled.slice(idleFrom), [], 'an idle page fetched fragments');

    send('pushed to the cards');
    await page.locator('#mail-cards', { hasText: 'pushed to the cards' }).waitFor({ timeout: PUSH_MS });
    assert.equal(Number(await page.locator('#mail-cards .mail-count').innerText()), before + 1);
    await page.close();
});

test('the header count follows new mail on a page that is not a Mail page', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const { page } = await open('/projects');
    const before = Number((await page.locator('#mail-nav-count').innerText()).trim() || '0');
    send('pushed while elsewhere');
    await page.waitForFunction((n) => document.getElementById('mail-nav-count').innerText.trim() === String(n), before + 1, { timeout: PUSH_MS });
    await page.close();
});

// Last: it answers the first message, which can be done once.
test('a reply that arrives shows in the open message; a half-written reply is kept', async (t) => {
    if (skipReason) return t.skip(skipReason);
    const { page } = await open('/mail/ops');
    await page.locator('#mailbox-list a', { hasText: 'first message' }).click();
    await page.waitForResponse((r) => r.url().endsWith('/mail-live/events') && r.status() === 200);
    await page.locator('#mail-thread').waitFor();
    assert.equal(await page.locator('#mail-reply-expects').isVisible(), true);
    await page.locator('#mail-reply-body').fill('half a reply');

    reply('answered from the CLI');
    await page.locator('#mail-thread', { hasText: 'answered from the CLI' }).waitFor({ timeout: PUSH_MS });
    assert.equal(await page.locator('#mail-reply-body').inputValue(), 'half a reply');
    assert.equal(await page.locator('#mail-reply-expects').isVisible(), false);
    const action = await page.locator('form.mail-reply').getAttribute('action');
    assert.equal(action, await page.locator('#mail-thread').getAttribute('data-reply-action'));
    assert.doesNotMatch(action, new RegExp(page.url().split('/').pop() + '/reply$'), 'the box answers the new last message');
    await page.close();
});
