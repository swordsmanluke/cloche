// Layout test for the Status page engine strip: on a day with 236 finished runs
// the strip's right edge stays inside the window and the page does not scroll
// sideways, at 1280px and 375px. The page is rendered by the real handler and
// templates (a Go test writes it) and served with the real stylesheet from a
// route-mocked backend.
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
const RUNS = 236;

const PAGES_DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'strip-layout-'));
let pagesError = '';
try {
    execFileSync('go', ['test', '-run', '^TestWriteEngineStripLayoutPage$', '-count=1', '.'], {
        cwd: __dirname, env: { ...process.env, CLOCHE_STRIP_LAYOUT_DIR: PAGES_DIR }, stdio: 'pipe',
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

async function open(width) {
    const page = await browser.newPage({ viewport: { width, height: 800 } });
    const html = fs.readFileSync(path.join(PAGES_DIR, 'engine-strip.html'), 'utf8')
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

for (const width of WIDTHS) {
    test(`The engine strip with ${RUNS} runs stays inside the window at ${width}px`, async (t) => {
        const why = skipReason || launchError;
        if (why) { t.skip(why); return; }
        assert.ok(!pagesError, pagesError);
        const page = await open(width);
        const m = await page.evaluate(() => {
            const strip = document.querySelector('nav.strip').getBoundingClientRect();
            const bars = document.querySelector('.strip-today .strip-bars').getBoundingClientRect();
            return {
                doc: document.documentElement.scrollWidth, win: window.innerWidth,
                stripRight: strip.right, barsRight: bars.right,
                text: document.querySelector('.strip-today .strip-text').textContent.trim(),
            };
        });
        assert.equal(m.doc, m.win, 'the page scrolls sideways at ' + width);
        assert.ok(m.stripRight <= m.win, 'the strip runs past the window at ' + width);
        assert.ok(m.barsRight <= m.win, 'the run bars run past the window at ' + width);
        assert.equal(m.text, '178/' + RUNS);
        await page.close();
    });
}
