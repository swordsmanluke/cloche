// Browser test of the mailbox page: open a message (its row loses the unread
// mark and the nav count falls), Mark unread (both come back), send a reply
// (it shows in the thread), Delete (a confirm names the message; dismissing it
// deletes nothing), and no sideways scroll at 1440px and 375px. The real
// handler and templates run behind a real HTTP server (a Go test starts it).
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

const DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'mailbox-page-'));
let server = null;
let baseURL = '';
let serverError = '';
let browser;
let launchError = '';

async function startServer() {
    server = spawn('go', ['test', '-run', '^TestServeMailboxPage$', '-count=1', '-timeout', '6m', '.'], {
        cwd: __dirname, env: { ...process.env, CLOCHE_MAILBOX_PAGE_DIR: DIR }, stdio: 'ignore',
    });
    const urlFile = path.join(DIR, 'url');
    for (let i = 0; i < 600 && !fs.existsSync(urlFile); i++) {
        await new Promise((r) => setTimeout(r, 100));
    }
    if (!fs.existsSync(urlFile)) { serverError = 'the Go test did not start a server'; return; }
    baseURL = fs.readFileSync(urlFile, 'utf8');
}

function stopServer() {
    try { fs.writeFileSync(path.join(DIR, 'stop'), ''); } catch (e) { /* gone */ }
}
process.on('exit', () => { stopServer(); });

test.before(async () => {
    if (!chromium) return;
    try {
        browser = await chromium.launch();
    } catch (e) {
        launchError = 'no Chromium available (npx playwright install chromium): ' + String(e.message).split('\n')[0];
        return;
    }
    await startServer();
});
test.after(async () => {
    if (browser) await browser.close();
    stopServer();
    if (server) await new Promise((r) => { server.on('exit', r); setTimeout(r, 15000); });
    fs.rmSync(DIR, { recursive: true, force: true });
});

const why = () => skipReason || launchError;

// The server holds one mailbox for the whole file, so the steps run in order
// in one test.
test('open, mark unread, reply, delete and layout on the mailbox page', async (t) => {
    if (why()) { t.skip(why()); return; }
    assert.ok(!serverError, serverError);
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    const navCount = async () => {
        const el = await page.$('.rd-nav .mail-count');
        return el ? (await el.textContent()).trim() : '0';
    };
    const rowFor = (subject) => page.locator('a.mail-row', { hasText: subject });

    await page.goto(baseURL + '/mail/alerts');
    assert.equal(await navCount(), '1');
    assert.ok(await rowFor('Suite red').evaluate((e) => e.classList.contains('mail-unread')));

    // Open: the row loses its unread mark, the nav count falls.
    await rowFor('Suite red').click();
    await page.waitForSelector('.mail-detail-subject');
    assert.equal(await page.textContent('.mail-detail-subject'), 'Suite red');
    assert.ok(!(await rowFor('Suite red').evaluate((e) => e.classList.contains('mail-unread'))));
    assert.equal(await navCount(), '0');

    // Mark unread: both come back and the message stays open.
    await page.click('text=Mark unread');
    await page.waitForURL('**/mail/alerts?show=m1');
    assert.ok(await rowFor('Suite red').evaluate((e) => e.classList.contains('mail-unread')));
    assert.equal(await navCount(), '1');
    assert.equal(await page.textContent('.mail-detail-subject'), 'Suite red');

    // Reply: it appears in the thread; the human's own reply is not new mail.
    await page.fill('#mail-reply-body', 'On it, thanks');
    await page.click('text=Send reply');
    await page.waitForURL('**/mail/alerts?show=m1');
    assert.match(await page.textContent('.mail-detail'), /On it, thanks/);
    assert.equal(await page.locator('.mail-item').count(), 2);

    // Delete: the confirm names the message; dismissing deletes nothing.
    let asked = '';
    page.once('dialog', (d) => { asked = d.message(); return d.dismiss(); });
    await page.click('text=Delete');
    assert.match(asked, /Suite red/);
    await page.goto(baseURL + '/mail/alerts');
    assert.equal(await rowFor('Suite red').count(), 1);
    await rowFor('FYI').click();
    page.once('dialog', (d) => d.accept());
    await Promise.all([page.waitForURL(baseURL + '/mail/alerts'), page.click('text=Delete')]);
    assert.equal(await rowFor('FYI').count(), 0);

    // Layout: no sideways scroll at 1440 and 375, list and message open.
    for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: 900 });
        await page.goto(baseURL + '/mail/alerts/m1');
        await page.evaluate(() => document.fonts.ready);
        const m = await page.evaluate(() => ({
            sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth,
        }));
        assert.ok(m.sw <= m.cw, `the page scrolls sideways at ${width}: ${m.sw} > ${m.cw}`);
    }
    await page.close();
});
