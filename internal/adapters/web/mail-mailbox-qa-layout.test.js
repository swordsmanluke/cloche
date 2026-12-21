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
                    assert.ok(frame.height >= 300 && frame.height <= 400, `the frame is moderate: ${frame.height}`);
                    assert.ok(frame.width >= 0.5 * panel.width - 40, 'the frame is the wide column');
                    const sc = await page.evaluate(() => {
                        const f = document.querySelector('iframe.qa-frame'), b = f.parentElement;
                        const fr = f.getBoundingClientRect(), br = b.getBoundingClientRect();
                        return { layout: f.offsetWidth, boxW: br.width, boxRight: br.right, frRight: fr.right, frW: fr.width, boxSW: b.scrollWidth, boxCW: b.clientWidth, scaled: b.classList.contains('is-scaled') };
                    });
                    assert.ok(sc.scaled, 'the script scaled the frame');
                    assert.ok(sc.layout >= 900 || sc.layout >= sc.boxW, `laid out wide: ${sc.layout}`);
                    assert.ok(Math.abs(sc.frW - sc.boxW) <= 1, `scaled frame fills the column: ${sc.frW} vs ${sc.boxW}`);
                    assert.ok(sc.frRight <= sc.boxRight + 1, 'the frame is not cut off on the right');
                    assert.ok(sc.boxSW <= sc.boxCW + 1, 'no sideways scroll in the frame box');
                    assert.ok(frame.height <= 0.5 * 800 + 1, 'no taller than half the window');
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

for (const width of [400, 1400]) {
    test(`batch crumb, frame height and bar progress at ${width}px`, async (t) => {
        let browser;
        try { browser = await chromium.launch(); } catch (e) { t.skip('no Chromium available: ' + e.message.split('\n')[0]); return; }
        let fixture;
        try { fixture = await startFixture('layout'); } catch (e) { await browser.close(); t.skip('no Go fixture: ' + e.message.slice(0, 200)); return; }
        try {
            const page = await browser.newPage({ viewport: { width, height: 700 } });
            await page.goto(fixture.url + '/mail/cloche%20questions/m-1');
            await page.evaluate(() => document.fonts.ready);
            const g = await page.evaluate(() => {
                const box = (el) => el.getBoundingClientRect();
                const crumb = [...document.querySelectorAll('.qa-crumb > *')];
                const prog = box(document.querySelector('.qa-prog')), text = box(document.getElementById('qa-count'));
                const btn = box(document.querySelector('#qa-bar .btn'));
                return { slash: box(crumb[1]), name: box(crumb[2]), pill: box(crumb[3]), prog, text, btn, frame: box(document.querySelector('iframe.qa-frame')).height };
            });
            assert.ok(g.name.left - g.slash.right < 20, `mailbox name sits next to "Mail /": ${g.name.left - g.slash.right}`);
            assert.ok(g.pill.left >= g.name.right, 'the pill follows the name');
            assert.ok(g.frame <= 700, `frame is at most one screen: ${g.frame}`);
            if (width === 400) {
                assert.ok(g.prog.bottom <= g.btn.top + 1, 'progress is above the buttons');
                assert.ok(g.text.height < 40, `progress text is one line: ${g.text.height}`);
            } else {
                assert.ok(g.prog.right <= g.btn.left + 1, 'progress stays beside the buttons');
            }
        } finally { await fixture.stop(); await browser.close(); }
    });
}

for (const width of [400, 1400]) {
    test(`the last card clears the bottom bar when scrolled to the end at ${width}px`, async (t) => {
        let browser;
        try { browser = await chromium.launch(); } catch (e) { t.skip('no Chromium available: ' + e.message.split('\n')[0]); return; }
        let fixture;
        try { fixture = await startFixture('layout'); } catch (e) { await browser.close(); t.skip('no Go fixture: ' + e.message.slice(0, 200)); return; }
        try {
            const page = await browser.newPage({ viewport: { width, height: 700 } });
            await page.goto(fixture.url + '/mail/cloche%20questions/m-1');
            await page.evaluate(() => document.fonts.ready);
            await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
            const g = await page.evaluate(() => {
                const last = [...document.querySelectorAll('.qa-card')].pop();
                return { cardBottom: last.getBoundingClientRect().bottom, barTop: document.getElementById('qa-bar').getBoundingClientRect().top };
            });
            assert.ok(g.cardBottom <= g.barTop, `the last card ends under the bar: ${g.cardBottom} > ${g.barTop}`);
        } finally { await fixture.stop(); await browser.close(); }
    });
}
