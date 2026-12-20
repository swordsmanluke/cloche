// Browser test: answering a question batch on the Mailbox page. The page is
// served by the real handler over a fake mail source (mail_qa_fixture_test.go).
// Skips without Chromium or Go, as the other browser tests do.
'use strict';
const nodeTest = require('node:test');
const assert = require('node:assert/strict');
const { startFixture } = require('./mail-qa-fixture');

let chromium = null;
let skipReason = '';
try { ({ chromium } = require('playwright')); } catch (e) { skipReason = 'playwright is not installed'; }
const test = (name, fn) => nodeTest(name, async (t) => { if (skipReason) { t.skip(skipReason); return; } return fn(t); });

test('picking options, typing an other and submitting answers the batch, which is then read-only', async (t) => {
    let browser;
    try { browser = await chromium.launch(); } catch (e) { t.skip('no Chromium available: ' + e.message.split('\n')[0]); return; }
    let fixture;
    try { fixture = await startFixture('answer'); } catch (e) { await browser.close(); t.skip('no Go fixture: ' + e.message.slice(0, 200)); return; }
    try {
        const page = await browser.newPage({ viewport: { width: 1024, height: 800 } });
        await page.goto(fixture.url + '/mail/cloche%20questions/m-1');
        assert.equal(await page.locator('button:has-text("Submit answers")').count(), 1);
        // The html attachment is framed and cannot run its script.
        const frame = page.locator('iframe.qa-frame');
        assert.equal(await frame.getAttribute('sandbox'), '');
        assert.notEqual(await page.title(), 'ran');

        await page.getByLabel('Two fields', { exact: false }).check();
        await page.locator('input[name="sel-m-1.2"][value="JSON"]').check();
        await page.getByLabel('Other answer for question 2').fill('a note');

        const [req] = await Promise.all([
            page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/m-1/answer')),
            page.click('button:has-text("Submit answers")'),
        ]);
        const form = new URLSearchParams(req.postData());
        assert.equal(form.get('sel-m-1.1'), 'Two fields');
        assert.equal(form.get('sel-m-1.2'), 'JSON');
        assert.equal(form.get('other-m-1.2'), 'a note');

        await page.waitForLoadState('load');
        assert.equal(await page.locator('button:has-text("Submit answers")').count(), 0);
        assert.equal(await page.locator('input[type=radio], input[type=text]').count(), 0);
        const text = await page.locator('.qa-batch').innerText();
        assert.match(text, /Two fields/);
        assert.match(text, /JSON; a note/);
    } finally {
        fixture.stop();
        await browser.close();
    }
});
