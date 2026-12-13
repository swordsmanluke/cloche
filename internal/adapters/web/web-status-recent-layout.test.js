// Layout test for the Status Recent panel: at 375px to 1440px the page does not
// overflow sideways, the table scrolls inside its panel, numeric cells are
// right-aligned mono, and the buttons are at least 44px tall. Builds the page
// from the real status.html and static assets (stubbed Recent runs API) with a
// route-mocked backend. Needs `npx playwright install chromium`; run with
// `npm run test:e2e`.
'use strict';

const nodeTest = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
let chromium = null;
let skipReason = '';
try {
    ({ chromium } = require('playwright'));
} catch (e) {
    skipReason = 'playwright is not installed (npm install in internal/adapters/web)';
}
// Without Chromium every test here SKIPS instead of failing, so a bare
// `node --test` works in the dev container (as the other *-layout tests do).
const test = (name, fn) => nodeTest(name, async (t) => {
    if (skipReason) { t.skip(skipReason); return; }
    return fn(t);
});
test.before = (fn) => nodeTest.before(async () => { if (!skipReason) await fn(); });
test.after = (fn) => nodeTest.after(async () => { if (!skipReason) await fn(); });

const read = (p) => fs.readFileSync(path.join(__dirname, p));
const LAYOUT = read('templates/layout.html').toString();
const HEADER = read('templates/header.html').toString();
const STATUS = read('templates/status.html').toString();

const section = (name) => {
    const open = '{{define "' + name + '"}}';
    const from = STATUS.indexOf(open) + open.length;
    const to = STATUS.indexOf('{{end}}', name === 'content' ? STATUS.indexOf('</main>') : from);
    return STATUS.slice(from, to);
};

function statusHTML() {
    const header = HEADER.slice(HEADER.indexOf('{{define "header"}}') + 18, HEADER.lastIndexOf('{{end}}'))
        .replace(/\{\{\/\*.*?\*\/\}\}/g, '')
        .replace(/\{\{if eq \.Title "(\w+)"\}\}(.*?)\{\{end\}\}/g, (_, t, a) => (t === 'Status' ? a : ''));
    // Keep only the header and the Recent section: the other sections are server-rendered Go templates.
    const whole = section('content');
    const from = whole.indexOf('<section class="rd-recent"');
    const recent = whole.slice(from, whole.indexOf('</section>', from) + '</section>'.length);
    const content = '<div class="rd">' + header + '<main class="rd-main"><h1>Status</h1>' + recent + '</main></div>';
    return LAYOUT.replace('{{define "layout"}}', '').replace(/\{\{end\}\}\s*$/, '').replace('{{.Title}}', 'Status')
        .replace('{{block "content" .}}{{end}}', content).replace('{{block "scripts" .}}{{end}}', section('scripts'));
}

// Stand-in for GET /api/recent-runs: 14 runs with mixed outcomes and notes.
const RUNS = Array.from({ length: 14 }, (_, i) => ({
    id: 'cloche-' + i, runId: 'run-' + i, title: 'Layout check task number ' + i + ' with a reasonably long title',
    project: 'cloche', workflow: 'develop', outcome: i % 3 === 0 ? 'failed' : 'passed',
    note: i % 3 === 0 ? 'at develop > test' : 'on the retry', attempts: 1 + (i % 3), durationSec: 600 + i * 90, tokens: 12000 * i,
    finishedAt: new Date(Date.now() - (i + 1) * 3600000).toISOString(),
}));

let browser;
test.before(async () => {
    try { browser = await chromium.launch(); } catch (e) { skipReason = 'no Chromium available (npx playwright install chromium): ' + e.message.split('\n')[0]; }
});
test.after(async () => { if (browser) await browser.close(); });

async function open(width) {
    const page = await browser.newPage({ viewport: { width, height: 800 } });
    // Last visit 5.5 hours ago: runs 0-4 are new, the rest are earlier, so the divider shows.
    await page.addInitScript((ms) => { if (!window.localStorage.getItem('cloche.status.lastVisit')) window.localStorage.setItem('cloche.status.lastVisit', String(ms)); }, Date.now() - 5.5 * 3600000);
    await page.route('**/*', (route) => {
        const p = new URL(route.request().url()).pathname;
        if (p === '/') return route.fulfill({ contentType: 'text/html', body: statusHTML() });
        if (p.startsWith('/static/')) {
            const types = { '.css': 'text/css', '.js': 'application/javascript', '.woff2': 'font/woff2', '.svg': 'image/svg+xml' };
            return route.fulfill({ contentType: types[path.extname(p)], body: read(p.slice(1)) });
        }
        if (p === '/api/recent-runs') {
            // The first page has a cursor (so Load earlier shows); the "before" page is the rest.
            const earlier = new URL(route.request().url()).searchParams.has('before');
            const body = earlier ? { runs: RUNS.slice(12) } : { runs: RUNS.slice(0, 12), cursor: 'page-2' };
            return route.fulfill({ contentType: 'application/json', body: JSON.stringify(body) });
        }
        return route.fulfill({ status: 404, body: '' });
    });
    await page.goto('http://localhost/');
    await page.waitForSelector('#recent-rows .rd-recent-row');
    await page.evaluate(() => document.fonts.ready);
    return page;
}

for (const width of [375, 600, 1024, 1440]) {
    test(`Recent has no page overflow at ${width}px and scrolls inside its panel between 720px and 900px`, async () => {
        const page = await open(width);
        const m = await page.evaluate(() => {
            const panel = document.querySelector('.rd-recent .panel');
            return { doc: document.documentElement.scrollWidth, win: window.innerWidth, scroll: panel.scrollWidth, box: panel.clientWidth,
                rows: document.querySelectorAll('#recent-rows .rd-recent-row').length };
        });
        assert.ok(m.rows >= 12, 'rows are rendered');
        assert.equal(m.doc, m.win, 'page overflows sideways');
        // Phones (<= 720px) stack each row; wider than 900px the table fits.
        if (width <= 720) assert.ok(m.scroll <= m.box, 'the stacked table does not scroll sideways');
        else if (width < 900) assert.ok(m.scroll > m.box, 'the table scrolls inside the panel');
        await page.close();
    });
}

test('numeric cells are right-aligned mono and the buttons are 44px tall', async () => {
    const page = await open(1024);
    const num = await page.$eval('#recent-rows .rd-recent-row .num', (e) => { const s = getComputedStyle(e); return { a: s.textAlign, f: s.fontFamily }; });
    assert.equal(num.a, 'right');
    assert.match(num.f, /Plex Mono/);
    for (const id of ['recent-load-earlier', 'recent-filter-all', 'recent-filter-failed']) {
        const h = await page.$eval('#' + id, (e) => e.getBoundingClientRect().height);
        assert.ok(h >= 44, id + ' is ' + h + 'px');
    }
    await page.close();
});

test('the divider row has the page background and muted text; Load earlier hides after use', async () => {
    const page = await open(1024);
    const d = await page.$eval('.rd-recent-divider', (e) => { const s = getComputedStyle(e); return { bg: s.backgroundColor, c: s.color }; });
    assert.equal(d.bg, 'rgb(15, 20, 18)');
    assert.equal(d.c, 'rgb(138, 150, 143)');
    await page.click('#recent-load-earlier');
    assert.equal(await page.isVisible('#recent-load-earlier'), false);
    await page.close();
});
