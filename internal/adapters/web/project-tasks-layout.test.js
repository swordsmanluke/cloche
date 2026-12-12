// Layout test for the project Tasks tab (templates/project_head.html,
// project_tasks.html, task_sections.html and the ".rd" section of
// static/style.css): in the ready, loading, empty, running-empty and error
// states there is no page-level horizontal overflow at 375px and 1440px, and the
// buttons, tabs and repo sub-tabs are at least 44px tall and wide. The pages are
// rendered by the real handler and templates (a Go test writes them), served
// with the real stylesheet and fonts from a route-mocked backend (nothing
// leaves localhost). Recent has long-title, long-workflow and failed rows.
//
// At 375px in the ready and running-empty states every Recent row stays inside
// the viewport and the Recent table does not scroll sideways.
//
// Needs `npx playwright install chromium`. Without the playwright package or a
// Chromium it SKIPS instead of failing, so `node --test` works in the dev
// container. With a Chromium, a failure to render the pages FAILS the run.
// Test hooks (used by features/): CLOCHE_TASKS_LAYOUT_GO replaces the go
// command, CLOCHE_RECENT_FORCE_OVERFLOW=1 widens one Recent row, and
// CLOCHE_RECENT_REPORT=<file> receives the Recent measurements as JSON. Not part of `npm test`; run with `npm run test:e2e`.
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

const STATES = ['ready', 'loading', 'empty', 'running-empty', 'error'];
const WIDTHS = [375, 1440];

// The pages are rendered by the real handler and templates: the Go test
// TestWriteTasksLayoutPages writes <state>.html into PAGES_DIR, so a template
// change reaches this test. Removed when the run ends.
const PAGES_DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'tasks-layout-'));
let pagesError = '';
try {
    execFileSync(process.env.CLOCHE_TASKS_LAYOUT_GO || 'go', ['test', '-run', '^TestWriteTasksLayoutPages$', '-count=1', '.'], {
        cwd: __dirname, env: { ...process.env, CLOCHE_TASKS_LAYOUT_DIR: PAGES_DIR }, stdio: 'pipe',
    });
} catch (e) {
    pagesError = 'could not render the pages with go test: ' + String(e.stderr || e.stdout || e.message).slice(0, 300);
}

// The page scripts are not loaded, so a state stays put, except the Recent
// panel's, which draw its rows from the stubbed API below.
const KEEP = ['status-recent.js', 'status-recent-boot.js'];
function pageHTML(state) {
    return fs.readFileSync(path.join(PAGES_DIR, state + '.html'), 'utf8')
        .replace(/<script src="\/static\/([^"]+)"><\/script>/g, (m, f) => (KEEP.includes(f) ? m : ''));
}

const { RUNS } = require('./project-tasks-layout-runs.js');

const requested = new Set();
async function mock(page, state) {
    await page.route('**/*', (route) => {
        const url = new URL(route.request().url());
        requested.add(url.host);
        const p = url.pathname;
        if (p.startsWith('/static/')) {
            const types = { '.css': 'text/css', '.js': 'application/javascript', '.woff2': 'font/woff2', '.svg': 'image/svg+xml' };
            return route.fulfill({ contentType: types[path.extname(p)], body: read(p.slice(1)) });
        }
        if (p === '/api/recent-runs') {
            return route.fulfill({ contentType: 'application/json', body: JSON.stringify({ runs: RUNS }) });
        }
        return route.fulfill({ contentType: 'text/html', body: pageHTML(state) });
    });
}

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

// Measurements of the Recent rows, written to CLOCHE_RECENT_REPORT at the end.
const recentReport = {};
const removePages = () => fs.rmSync(PAGES_DIR, { recursive: true, force: true });
test.after(async () => {
    if (browser) await browser.close();
    removePages();
    if (process.env.CLOCHE_RECENT_REPORT) {
        fs.writeFileSync(process.env.CLOCHE_RECENT_REPORT, JSON.stringify({ pagesDir: PAGES_DIR, pagesError, recent: recentReport }));
    }
});
process.on('exit', removePages);

// Skips only when there is no browser to render in. With a browser, a page
// generation error fails the test.
const needBrowser = (t) => {
    const why = skipReason || launchError;
    if (why) { t.skip(why); return false; }
    assert.ok(!pagesError, pagesError);
    return true;
};

async function open(state, width) {
    const page = await browser.newPage({ viewport: { width, height: 800 } });
    await mock(page, state);
    await page.goto('http://localhost/cloche');
    if (process.env.CLOCHE_RECENT_FORCE_OVERFLOW === '1') {
        await page.addStyleTag({ content: '.rd .rd-recent-row { min-width: 600px !important; }' });
    }
    if (state === 'ready' || state === 'running-empty') await page.waitForSelector('#recent-rows .rd-recent-row');
    await page.evaluate(() => document.fonts.ready);
    return page;
}

for (const state of STATES) {
    for (const width of WIDTHS) {
        test(`Tasks tab "${state}" has no page-level horizontal overflow at ${width}px`, async (t) => {
            if (!needBrowser(t)) return;
            const page = await open(state, width);
            const m = await page.evaluate(() => ({
                doc: document.documentElement.scrollWidth, win: window.innerWidth,
                live: document.getElementById('tasks-live').dataset.state,
            }));
            assert.equal(m.doc, m.win, state + ' overflows the page at ' + width);
            assert.equal(m.live, state === 'running-empty' ? 'ready' : state);
            await page.close();
        });
    }
}

// Every Recent row's right edge is inside the window and the Recent table does
// not scroll sideways. Returns the failures, naming the row.
async function measureRecent(page) {
    return page.evaluate(() => {
        const table = document.querySelector('.rd-recent-table');
        const rows = [...document.querySelectorAll('.rd-recent-row')].map((r) => ({
            name: r.dataset.id || r.textContent.trim().replace(/\s+/g, ' ').slice(0, 30),
            title: (r.querySelector('.rd-recent-title') || {}).textContent || '',
            workflow: ((r.querySelectorAll('[role=cell]')[1]) || {}).textContent || '',
            right: r.getBoundingClientRect().right,
        }));
        return { inner: window.innerWidth, rows, tableScroll: table.scrollWidth, tableClient: table.clientWidth };
    });
}

for (const state of ['ready', 'running-empty']) {
    test(`Tasks tab "${state}" keeps every Recent row inside the viewport at 375px`, async (t) => {
        if (!needBrowser(t)) return;
        const page = await open(state, 375);
        const m = await measureRecent(page);
        recentReport[state] = m;
        await page.close();
        assert.ok(m.rows.length > 0, 'no Recent row was measured');
        const outside = m.rows.filter((r) => r.right > m.inner).map((r) => `Recent row ${r.name} right edge ${r.right} > innerWidth ${m.inner}`);
        assert.deepEqual(outside, [], 'Recent rows extend past the viewport');
        assert.ok(m.tableScroll <= m.tableClient, `Recent table scrollWidth ${m.tableScroll} > clientWidth ${m.tableClient}`);
    });
}

for (const state of STATES) {
    test(`Tasks tab "${state}" controls are at least 44px tall and wide at 375px`, async (t) => {
        if (!needBrowser(t)) return;
        const page = await open(state, 375);
        // Buttons, nav and tab links; breadcrumbs, row titles and other links inside
        // running text are not sized as controls.
        const small = await page.evaluate(() => [...document.querySelectorAll(
            '.rd .btn, .rd button, .rd-nav a, .pp-tabs a, .pp-repotabs a, .rd .lnk')]
            .map((e) => ({ name: (e.id || e.className || e.tagName) + ':' + e.textContent.trim().slice(0, 20), r: e.getBoundingClientRect() }))
            .filter(({ r }) => r.width > 0 && r.height > 0 && (r.height < 44 || r.width < 44))
            .map(({ name, r }) => `${name} ${r.width}x${r.height}`));
        assert.deepEqual(small, [], 'controls under 44px');
        await page.close();
    });
}

test('Tasks tab pages load nothing from another host', async (t) => {
    if (!needBrowser(t)) return;
    assert.ok(requested.size > 0, 'no requests were recorded, so this test proves nothing');
    assert.deepEqual([...requested], ['localhost']);
});
