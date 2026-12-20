// Layout test for the Q&A mailbox page: no sideways page scroll from 375px to
// 1440px with long words, a wide image, wide code and an html frame. Served by
// the real handler (mail_qa_fixture_test.go). Skips without Chromium or Go.
'use strict';
const nodeTest = require('node:test');
const assert = require('node:assert/strict');
const { startFixture } = require('./mail-qa-fixture');

let chromium = null;
let skipReason = '';
try { ({ chromium } = require('playwright')); } catch (e) { skipReason = 'playwright is not installed'; }
const test = (name, fn) => nodeTest(name, async (t) => { if (skipReason) { t.skip(skipReason); return; } return fn(t); });

for (const width of [375, 600, 1024, 1440]) {
    test(`the open batch has no page-level horizontal overflow at ${width}px`, async (t) => {
        let browser;
        try { browser = await chromium.launch(); } catch (e) { t.skip('no Chromium available: ' + e.message.split('\n')[0]); return; }
        let fixture;
        try { fixture = await startFixture('layout'); } catch (e) { await browser.close(); t.skip('no Go fixture: ' + e.message.slice(0, 200)); return; }
        try {
            for (const path of ['/mail/cloche%20questions', '/mail/cloche%20questions/m-1']) {
                const page = await browser.newPage({ viewport: { width, height: 800 } });
                await page.goto(fixture.url + path);
                await page.evaluate(() => document.fonts.ready);
                const m = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }));
                assert.ok(m.sw <= m.cw, `${path} scrolls sideways: ${m.sw} > ${m.cw}`);
                if (path.endsWith('/m-1')) {
                    assert.equal(await page.locator('iframe.qa-frame').count(), 1);
                    const img = await page.locator('.mail-img').first().boundingBox();
                    assert.ok(img.width <= width, 'the wide image is scaled to the page');
                }
                await page.close();
            }
        } finally {
            fixture.stop();
            await browser.close();
        }
    });
}
