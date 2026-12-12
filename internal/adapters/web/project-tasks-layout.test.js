// Layout test for the project Tasks tab (templates/project_head.html,
// project_tasks.html, task_sections.html and the ".rd" section of
// static/style.css): in the ready, loading, empty, running-empty and error
// states there is no page-level horizontal overflow at 375px and 1440px, and the
// buttons, tabs and repo sub-tabs are at least 44px tall and wide. The pages are
// rendered by the real handler and templates (a Go test writes them), served
// with the real stylesheet and fonts from a route-mocked backend (nothing
// leaves localhost). Recent has long-title, long-workflow and failed rows.
//
// Needs `npx playwright install chromium`. Without the playwright package or a
// Chromium it SKIPS instead of failing, so `node --test` works in the dev
// container. Not part of `npm test`; run with `npm run test:e2e`.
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
// change reaches this test. Skipped (like a missing Chromium) without `go`.
const PAGES_DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'tasks-layout-'));
let pagesError = '';
try {
    execFileSync('go', ['test', '-run', '^TestWriteTasksLayoutPages$', '-count=1', '.'], {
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
test.after(async () => { if (browser) await browser.close(); });

// Skips, rather than fails, when there is no browser to render in.
const needBrowser = (t) => {
    const why = skipReason || pagesError || launchError;
    if (why) t.skip(why);
    return !why;
};

async function open(state, width) {
    const page = await browser.newPage({ viewport: { width, height: 800 } });
    await mock(page, state);
    await page.goto('http://localhost/cloche');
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
