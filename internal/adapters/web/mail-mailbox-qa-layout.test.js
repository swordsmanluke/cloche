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

for (const width of [375, 400, 600, 1024, 1400, 1440]) {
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
                    const panels = await page.locator('section.qa-card').evaluateAll((els) => els.map((e) => {
                        const r = e.getBoundingClientRect(), c = getComputedStyle(e);
                        return { top: r.top, bottom: r.bottom, border: c.borderTopWidth, bg: c.backgroundColor };
                    }));
                    assert.ok(panels.length >= 2);
                    for (const p of panels) assert.ok(p.border !== '0px' || p.bg !== 'rgba(0, 0, 0, 0)', 'a question panel has a border or background');
                    for (let i = 1; i < panels.length; i++) assert.ok(panels[i].top > panels[i - 1].bottom, 'panels do not touch');
                    const frame = await page.locator('iframe.qa-frame').boundingBox();
                    const panel = await page.locator('section.qa-card').first().boundingBox();
                    assert.ok(frame.height >= 0.45 * 800, `the frame is tall: ${frame.height}`);
                    assert.ok(frame.width >= 0.5 * panel.width - 40, 'the frame is the wide column');
                    const resize = await page.locator('textarea.qa-other').first().evaluate((e) => getComputedStyle(e).resize);
                    assert.equal(resize, 'vertical');
                    const g = await page.evaluate(() => {
                        const box = (el) => el.getBoundingClientRect();
                        const card = document.querySelector('.qa-card');
                        const media = card.querySelector('.qa-media'), ans = card.querySelector('.qa-answer');
                        const cols = card.querySelector('.qa-cols');
                        const plain = [...document.querySelectorAll('.qa-cols:not(.has-media)')][0];
                        const opts = [...card.querySelectorAll('.qa-option')].map(box);
                        const bar = document.getElementById('qa-bar');
                        const last = [...document.querySelectorAll('.qa-card')].pop();
                        return {
                            media: box(media), ans: box(ans), cols: box(cols), plainAns: box(plain.querySelector('.qa-answer')), plain: box(plain),
                            optTops: opts.map((o) => o.top), optW: opts.map((o) => o.width), ansW: box(ans).width,
                            taW: box(card.querySelector('textarea')).width,
                            barPos: getComputedStyle(bar).position, barBottom: box(bar).bottom, vh: window.innerHeight,
                            lastBottom: box(last).bottom + window.scrollY, docH: document.documentElement.scrollHeight, barH: box(bar).height,
                            promptFont: getComputedStyle(card.querySelector('.qa-prompt')).fontFamily,
                            idFont: getComputedStyle(document.querySelector('.qa-sender')).fontFamily,
                        };
                    });
                    if (width >= 1024) {
                        assert.ok(g.media.right <= g.ans.left + 1, 'media left of the answer');
                        const ratio = g.media.width / g.cols.width;
                        assert.ok(Math.abs(ratio - 0.6) <= 0.05, `media is about three fifths: ${ratio}`);
                    } else if (width <= 600) {
                        assert.ok(g.ans.top >= g.media.bottom - 1, 'columns stack, attachment first');
                    }
                    assert.ok(Math.abs(g.plainAns.width - g.plain.width) <= 1, 'no-attachment card is one full-width column');
                    assert.ok(g.optTops.every((t, i) => i === 0 || t > g.optTops[i - 1]), 'options are stacked');
                    for (const w of g.optW) assert.ok(Math.abs(w - g.ansW) <= 1, 'option rows span the column');
                    assert.ok(Math.abs(g.taW - g.ansW) <= 1, 'notes box spans the column');
                    assert.equal(g.barPos, 'fixed');
                    assert.ok(Math.abs(g.barBottom - g.vh) <= 1, 'bar sits at the bottom of the viewport');
                    assert.ok(g.docH - g.lastBottom >= g.barH, 'the bar does not cover the last card');
                    assert.notEqual(g.promptFont, g.idFont, 'prose is sans-serif, ids monospace');
                }
                await page.close();
            }
        } finally {
            fixture.stop();
            await browser.close();
        }
    });
}
