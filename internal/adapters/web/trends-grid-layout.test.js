// Layout test for the Trends overview grid: at 375, 768, 1024 and 1440px the
// page does not scroll sideways, the nine cards are at least 300px wide where
// the width allows, and no card overlaps another. The page is rendered by the real handler and templates (a
// Go test writes it) and served with the real stylesheet from a route-mocked
// backend.
//
// Needs `npx playwright install chromium`. Without the playwright package or a
// Chromium it SKIPS instead of failing, so `node --test` works in the dev
// container. Run with `npm run test:e2e`.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { execFileSync } = require('node:child_process');

let chromium = null;
let skipReason = '';
try {
    ({ chromium } = require('playwright'));
} catch (e) {
    skipReason = 'playwright is not installed (npm install in internal/adapters/web)';
}

const read = (p) => fs.readFileSync(path.join(__dirname, p));
const WIDTHS = [375, 768, 1024, 1440];

const PAGES_DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'trends-grid-layout-'));
let pagesError = '';
try {
    execFileSync('go', ['test', '-run', '^TestWriteTrendsGridLayoutPage$', '-count=1', '.'], {
        cwd: __dirname, env: { ...process.env, CLOCHE_GRID_LAYOUT_DIR: PAGES_DIR }, stdio: 'pipe',
    });
} catch (e) {
    pagesError = 'could not render the page with go test: ' + String(e.stderr || e.stdout || e.message).slice(0, 300);
}
const removePages = () => fs.rmSync(PAGES_DIR, { recursive: true, force: true });
process.on('exit', removePages);

let browser;
let launchError = '';
test.before(async () => {
    if (!chromium) return;
    try {
        browser = await chromium.launch();
    } catch (e) {
        launchError = 'no Chromium available (npx playwright install chromium): ' + String(e.message).split('\n')[0];
    }
});
test.after(async () => { if (browser) await browser.close(); });

async function open(width, file = 'trends-grid.html') {
    const page = await browser.newPage({ viewport: { width, height: 800 } });
    const html = fs.readFileSync(path.join(PAGES_DIR, file), 'utf8')
        .replace(/<script src="\/static\/[^"]+"><\/script>/g, '');
    await page.route('**/*', (route) => {
        const p = new URL(route.request().url()).pathname;
        if (p.startsWith('/static/')) {
            const types = { '.css': 'text/css', '.woff2': 'font/woff2', '.svg': 'image/svg+xml' };
            return route.fulfill({ contentType: types[path.extname(p)] || 'application/octet-stream', body: read(p.slice(1)) });
        }
        return route.fulfill({ contentType: 'text/html', body: html });
    });
    await page.goto('http://localhost/');
    await page.evaluate(() => document.fonts.ready);
    return page;
}

const overlap = (a, b) => a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5;

for (const width of WIDTHS) {
    test(`nine cards fit without overflow or overlap at ${width}px`, async (t) => {
        const why = skipReason || launchError;
        if (why) { t.skip(why); return; }
        assert.ok(!pagesError, pagesError);
        const page = await open(width);
        const m = await page.evaluate(() => ({
            doc: document.documentElement.scrollWidth, win: window.innerWidth,
            cards: [...document.querySelectorAll('.tcard')].map((e) => {
                const r = e.getBoundingClientRect();
                return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, w: r.width, scrollW: e.scrollWidth, clientW: e.clientWidth };
            }),
        }));
        assert.equal(m.cards.length, 9, 'nine cards');
        assert.ok(m.doc <= m.win, `the page scrolls sideways at ${width}: ${m.doc} > ${m.win}`);
        for (let i = 0; i < m.cards.length; i++) {
            // A card is 300px wide where the page has room for that; on a phone it takes the width it has.
            if (width >= 375 + 64) assert.ok(m.cards[i].w >= 300 - 0.5, `card ${i + 1} is ${m.cards[i].w}px wide at ${width}`);
            assert.ok(m.cards[i].scrollW <= m.cards[i].clientW + 1, `card ${i + 1} content overflows at ${width}`);
            for (let j = i + 1; j < m.cards.length; j++) {
                assert.ok(!overlap(m.cards[i], m.cards[j]), `cards ${i + 1} and ${j + 1} overlap at ${width}`);
            }
        }
        await page.close();
    });
}

for (const width of WIDTHS) {
    test(`a detail page does not scroll sideways at ${width}px; its tables scroll inside their panels`, async (t) => {
        const why = skipReason || launchError;
        if (why) { t.skip(why); return; }
        assert.ok(!pagesError, pagesError);
        const page = await open(width, 'trends-detail.html');
        const m = await page.evaluate(() => ({
            doc: document.documentElement.scrollWidth, win: window.innerWidth,
            panels: [...document.querySelectorAll('.tdetail-scroll')].map((e) => ({ scrollW: e.scrollWidth, clientW: e.clientWidth, overflowX: getComputedStyle(e).overflowX })),
        }));
        assert.ok(m.panels.length >= 3, 'workflow, step and agent tables');
        assert.ok(m.doc <= m.win, `the page scrolls sideways at ${width}: ${m.doc} > ${m.win}`);
        for (const p of m.panels) assert.ok(p.scrollW <= p.clientW || p.overflowX === 'auto', 'a wide table scrolls in its panel');
        await page.close();
    });
}
