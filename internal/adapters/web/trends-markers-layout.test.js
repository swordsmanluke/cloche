// Layout test for the Trends pass-rate graph: with EVENTS edits on consecutive
// days (the last with a very long name) no two event badges on the graph
// overlap, none is cut off by the graph edge, no two legend entries overlap,
// every event name is in the legend, and the page does not scroll sideways, at
// 1280px and 375px. The page is rendered by the real handler and templates (a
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
const WIDTHS = [1280, 375];
const EVENTS = 12;

const PAGES_DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'markers-layout-'));
let pagesError = '';
try {
    execFileSync('go', ['test', '-run', '^TestWriteTrendsMarkersLayoutPage$', '-count=1', '.'], {
        cwd: __dirname, env: { ...process.env, CLOCHE_MARKERS_LAYOUT_DIR: PAGES_DIR }, stdio: 'pipe',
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

async function open(width, file = 'trends-markers.html') {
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

const overlap = (a, b) => a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom;

for (const width of WIDTHS) {
    test(`${EVENTS} close events keep readable names at ${width}px`, async (t) => {
        const why = skipReason || launchError;
        if (why) { t.skip(why); return; }
        assert.ok(!pagesError, pagesError);
        const page = await open(width);
        const m = await page.evaluate(() => {
            const box = (e) => { const r = e.getBoundingClientRect(); return { left: r.left, right: r.right, top: r.top, bottom: r.bottom }; };
            const svg = document.querySelector('svg.trends-svg');
            const panel = svg.parentElement.getBoundingClientRect();
            return {
                doc: document.documentElement.scrollWidth, win: window.innerWidth,
                svg: box(svg), panel: { left: panel.left, right: panel.right },
                badges: [...svg.querySelectorAll('.marker-badge')].map(box),
                legend: [...document.querySelectorAll('.marker-legend li')].map((e) => ({ ...box(e), text: e.textContent.replace(/\s+/g, ' ').trim(), scrollW: e.scrollWidth, clientW: e.clientWidth })),
                markers: svg.querySelectorAll('line.marker').length,
            };
        });
        assert.equal(m.markers, EVENTS, 'one dashed marker per event');
        assert.equal(m.badges.length, EVENTS, 'one badge per event');
        assert.equal(m.legend.length, EVENTS, 'one legend entry per event');
        for (let i = 0; i < m.badges.length; i++) {
            for (let j = i + 1; j < m.badges.length; j++) {
                assert.ok(!overlap(m.badges[i], m.badges[j]), `badges ${i + 1} and ${j + 1} overlap at ${width}`);
            }
            assert.ok(m.badges[i].left >= m.svg.left && m.badges[i].right <= m.svg.right &&
                m.badges[i].top >= m.svg.top && m.badges[i].bottom <= m.svg.bottom, `badge ${i + 1} is cut off by the graph edge at ${width}`);
        }
        for (let i = 0; i < m.legend.length; i++) {
            for (let j = i + 1; j < m.legend.length; j++) {
                assert.ok(!overlap(m.legend[i], m.legend[j]), `legend entries ${i + 1} and ${j + 1} overlap at ${width}`);
            }
            assert.ok(m.legend[i].scrollW <= m.legend[i].clientW + 1, `legend entry ${i + 1} is cut off at ${width}`);
            assert.ok(m.legend[i].right <= m.panel.right + 1, `legend entry ${i + 1} runs past its panel at ${width}`);
        }
        assert.ok(m.legend[EVENTS - 1].text.includes('.md edited'), 'the long name is in the legend');
        assert.equal(m.doc, m.win, 'the page scrolls sideways at ' + width);
        await page.close();
    });
}

test('the sample Trends page fits a phone: no sideways scroll, the change table scrolls in its panel', async (t) => {
    const why = skipReason || launchError;
    if (why) { t.skip(why); return; }
    assert.ok(!pagesError, pagesError);
    const page = await open(375, 'trends-sample.html');
    const m = await page.evaluate(() => {
        const panel = document.querySelector('.trends-changes');
        return { doc: document.documentElement.scrollWidth, win: window.innerWidth, scroll: panel.scrollWidth, box: panel.clientWidth };
    });
    assert.equal(m.doc, m.win, 'the page scrolls sideways');
    assert.ok(m.scroll > m.box, 'the change table scrolls inside its own panel');
    await page.close();
});
