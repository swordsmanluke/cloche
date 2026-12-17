// Layout test for the Projects page: at 375, 768 and 1440px the page does not
// scroll sideways. The page is rendered by the real handler and templates (a
// Go test writes it) and served with the real stylesheet.
//
// Needs `npx playwright install chromium`; SKIPS without playwright or Chromium.
// Run with `npm run test:e2e`.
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
const WIDTHS = [375, 768, 1440];

const PAGES_DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'projects-layout-'));
let pagesError = '';
try {
    execFileSync('go', ['test', '-run', '^TestWriteProjectsLayoutPage$', '-count=1', '.'], {
        cwd: __dirname, env: { ...process.env, CLOCHE_PROJECTS_LAYOUT_DIR: PAGES_DIR }, stdio: 'pipe',
    });
} catch (e) {
    pagesError = 'could not render the page with go test: ' + String(e.stderr || e.stdout || e.message).slice(0, 300);
}
process.on('exit', () => fs.rmSync(PAGES_DIR, { recursive: true, force: true }));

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

for (const width of WIDTHS) {
    test(`the Projects page does not scroll sideways at ${width}px`, async (t) => {
        const why = skipReason || launchError;
        if (why) { t.skip(why); return; }
        assert.ok(!pagesError, pagesError);
        const page = await browser.newPage({ viewport: { width, height: 800 } });
        const html = fs.readFileSync(path.join(PAGES_DIR, 'projects.html'), 'utf8')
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
        const m = await page.evaluate(() => ({
            doc: document.documentElement.scrollWidth, win: window.innerWidth,
            rows: document.querySelectorAll('.prj-row').length,
        }));
        assert.equal(m.rows, 26, 'every project has a row');
        assert.ok(m.doc <= m.win, `the page scrolls sideways at ${width}: ${m.doc} > ${m.win}`);
        await page.close();
    });
}
