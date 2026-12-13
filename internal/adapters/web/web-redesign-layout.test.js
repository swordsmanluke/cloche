// Layout regression test for the redesign pages (templates/header.html,
// templates/status.html, and the ".rd" section of static/style.css):
// no page-level horizontal overflow from 375px to 1440px, a visible focus ring
// on Tab, nav items at least 44px tall, wide tables scrolling inside their
// panel, the shared classes working.  A real browser is required: these are rendered results. The pages
// are built from the real templates and served with the real stylesheet and
// fonts from a route-mocked backend (no Go server, nothing leaves localhost).
//
// Requires `npx playwright install chromium` (and, on a bare Linux host, the
// system libraries Chromium depends on). Not part of `npm test`; run with
// `npm run test:e2e` or `node --test web-redesign-layout.test.js`.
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

// A bare page under the shared header, standing in for the Trends and System
// bodies.
const SHELL = '{{define "content"}}<div class="rd">\n{{template "header" .}}\n<main class="rd-main">\n<h1>{{.Title}}</h1>\n</main>\n</div>\n{{end}}';

const body = (src, name) => src.slice(src.indexOf('{{define "' + name + '"}}') + name.length + 12, src.lastIndexOf('{{end}}'));

// Expands the few template actions these templates use, for page `title`.
function pageHTML(title, extraMain) {
    // Pickers only show on Status; their option lists are template loops, so
    // the fixture keeps one option each.
    const header = body(HEADER, 'header')
        .replace(/\{\{if \.Pickers\}\}(.*?)\{\{end\}\}\s*<\/header>/s,
            (_, inner) => (title === 'Status' ? inner.replace(/^.*\{\{\$(sel|g) :=.*$/gm, '<option value="">All</option>').replace(/\{\{if not \.Project\}\} selected\{\{end\}\}/, '') : '') + '</header>')
        .replace(/\{\{if eq \.Title "(\w+)"\}\}(.*?)\{\{end\}\}/g,
        (_, t, attr) => (t === title ? attr : ''));
    const content = body(title === 'Status' ? STATUS : SHELL, 'content')
        .replace(/\{\{\/\*.*?\*\/\}\}/g, '')
        // The Needs attention section is a template loop; the fixture rows (ATTN_ROWS) stand in for it.
        .replace(/<section aria-labelledby="attn-title">.*?<\/section>/s, '')
        .replace('{{template "header" .}}', header)
        .replace(/\{\{template "engine-strip" \.Strip\}\}/, title === 'Status' ? STRIP : '')
        .replace(/\{\{\.Title\}\}/g, title)
        .replace('</main>', (extraMain || '') + '</main>');
    return layout(title, content, '');
}

function layout(title, content, scripts) {
    return LAYOUT.replace('{{define "layout"}}', '').replace(/\{\{end\}\}\s*$/, '')
        .replace('{{.Title}}', title)
        .replace('{{block "content" .}}{{end}}', content)
        .replace('{{block "scripts" .}}{{end}}', scripts);
}

// The strip as templates/engine_strip.html renders it for the sample data.
const STRIP = '<nav class="strip" aria-label="Engine status">' + [
    ['warnings', ' warn', '/system', '1 engine warning', '<span class="strip-icon" aria-hidden="true">&#9650;</span>', '1 warning'],
    ['loops', '', '/system', '4 of 5 loops running', '<span class="strip-dots" role="img" aria-label="x"><i class="dot on"></i><i class="dot on"></i><i class="dot on"></i><i class="dot on"></i><i class="dot"></i></span>', '4/5'],
    ['slots', '', '/#running', '5 of 5 slots busy, 1 queued', '<span class="strip-bars" role="img" aria-label="x"><i class="bar on"></i><i class="bar on"></i><i class="bar on"></i><i class="bar on"></i><i class="bar on"></i></span>', '5/5 +1 queued'],
    ['burn', '', '/trends', 'Token burn 118.8k tokens an hour', '<svg class="strip-spark" role="img" aria-label="x" viewBox="0 0 48 14" width="48" height="14"><polyline fill="none" stroke="currentColor" points="0,5 24,3 48,2"/></svg>', '118.8k/h'],
    ['today', '', '/trends', '6 of 8 runs passed', '<span class="strip-bars" role="img" aria-label="x"><i class="bar on"></i><i class="bar fail"></i></span>', '6/8'],
    ['disk', ' warn', '/system#host', 'Disk 91% used, above the alert threshold', '<span class="strip-meter" role="img" aria-label="x"><i style="width:91%"></i></span>', 'Disk 91%'],
    ['cpu', '', '/system#host', 'CPU 34% used', '<span class="strip-meter" role="img" aria-label="x"><i style="width:34%"></i></span>', 'CPU 34%'],
    ['mem', '', '/system#host', 'Memory 61% used', '<span class="strip-meter" role="img" aria-label="x"><i style="width:61%"></i></span>', 'Mem 61%'],
    ['version', '', '/system', 'Daemon version v3.21.0', '', 'v3.21.0'],
].map(([k, w, href, label, gfx, text]) => `<a class="strip-w strip-${k}${w}" data-widget="${k}" href="${href}" aria-label="${label}">${gfx}<span class="strip-text mono">${text}</span></a>`).join('') + '</nav>';

const PAGES = { '/': 'Status', '/trends': 'Trends', '/system': 'System' };
const requested = new Set();

async function mock(page, extraMain) {
    await page.route('**/*', (route) => {
        const url = new URL(route.request().url());
        requested.add(url.host);
        const p = url.pathname;
        if (PAGES[p]) return route.fulfill({ contentType: 'text/html', body: pageHTML(PAGES[p], extraMain) });
        if (p.startsWith('/static/')) {
            const types = { '.css': 'text/css', '.js': 'application/javascript', '.woff2': 'font/woff2', '.svg': 'image/svg+xml' };
            return route.fulfill({ contentType: types[path.extname(p)], body: read(p.slice(1)) });
        }
        return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
    });
}

let browser;
test.before(async () => {
    try { browser = await chromium.launch(); } catch (e) { skipReason = 'no Chromium available (npx playwright install chromium): ' + e.message.split('\n')[0]; }
});
test.after(async () => { if (browser) await browser.close(); });

async function open(url, width, extraMain) {
    const page = await browser.newPage({ viewport: { width, height: 800 } });
    await mock(page, extraMain);
    await page.goto('http://localhost' + url);
    await page.evaluate(() => document.fonts.ready);
    return page;
}

// A 900px-wide table: wider than a phone, so it must scroll inside its panel.
const WIDE_TABLE = '<div class="panel" id="t"><div class="row" style="--cols: repeat(6, 150px); --row-min: 900px"><span>a</span><span class="num">1</span></div><div class="row"><span>b</span></div></div>';

for (const width of [375, 600, 1024, 1440]) {
    for (const [url, title] of Object.entries(PAGES)) {
        test(`${url} has no page-level horizontal overflow at ${width}px`, async () => {
            const page = await open(url, width, WIDE_TABLE);
            const m = await page.evaluate(() => ({
                doc: document.documentElement.scrollWidth, win: window.innerWidth,
                panel: document.getElementById('t').scrollWidth, panelBox: document.getElementById('t').clientWidth,
            }));
            assert.equal(m.doc, m.win, title + ' overflows the page');
            if (width < 900) assert.ok(m.panel > m.panelBox, 'the wide table scrolls inside its panel');
            await page.close();
        });
    }
}

test('the current nav item is bold with a 2px accent underline, the others are not', async () => {
    for (const [url, title] of Object.entries(PAGES)) {
        const page = await open(url, 1024);
        const items = await page.$$eval('.rd-nav a', (as) => as.map((a) => {
            const s = getComputedStyle(a);
            return { label: a.textContent, current: a.getAttribute('aria-current'), weight: s.fontWeight, underline: s.borderBottomWidth, colour: s.borderBottomColor };
        }));
        assert.deepEqual(items.map((i) => i.label), ['Status', 'Trends', 'System']);
        for (const i of items) {
            if (i.label === title) {
                assert.equal(i.current, 'page');
                assert.ok(Number(i.weight) >= 600, 'bold');
                assert.equal(i.underline, '2px');
                assert.equal(i.colour, 'rgb(224, 164, 88)');
            } else {
                assert.equal(i.current, null);
                assert.ok(Number(i.weight) < 600);
                assert.equal(i.colour, 'rgba(0, 0, 0, 0)');
            }
        }
        await page.close();
    }
});

test('Tab gives each nav item a visible focus ring, and each item is 44px tall', async () => {
    const page = await open('/', 375);
    for (const label of ['Status', 'Trends', 'System']) {
        await page.keyboard.press('Tab');
        const f = await page.evaluate(() => {
            const s = getComputedStyle(document.activeElement);
            return { text: document.activeElement.textContent, style: s.outlineStyle, width: s.outlineWidth, colour: s.outlineColor, h: document.activeElement.getBoundingClientRect().height };
        });
        assert.equal(f.text, label);
        assert.equal(f.style, 'solid');
        assert.equal(f.width, '2px');
        assert.equal(f.colour, 'rgb(224, 164, 88)');
        assert.ok(f.h >= 44, label + ' is ' + f.h + 'px tall');
    }
    await page.close();
});

test('.btn and .lnk are at least 44px tall on the redesign pages', async () => {
    const page = await open('/', 1024, '<button class="btn">Run once</button><a class="lnk" href="/">See</a><span class="pill p-ok">ok</span>');
    for (const sel of ['.btn', '.lnk']) {
        const h = await page.$eval('.rd ' + sel, (e) => e.getBoundingClientRect().height);
        assert.ok(h >= 44, sel + ' is ' + h + 'px');
    }
    await page.close();
});

// Markup of one Needs attention row, as templates/status.html renders it.
const ATTN_ROWS = '<section><div class="panel" id="attn">' + [
    ['System', 'p-warn', 'Disk 91% full on /var/lib/docker', 'since 08:52', ['lnk']],
    ['Failed 3 times', 'p-bad', 'Intent A/B: bonsai executor wrapper (agent_command CLI)', '22m ago', ['lnk', 'btn', 'btn']],
    ['Waiting for you', 'p-info', 'Agent is waiting for your reply', '18 days', ['btn', 'btn']],
].map(([pill, cls, title, age, actions]) => '<div class="row attn-row"><span class="attn-pill"><span class="pill ' + cls + '">' + pill + '</span></span>' +
    '<div class="attn-main"><a class="attn-title" href="/x">' + title + '</a><div class="attn-reason">cloche-usjb · cloche · Failed at develop > test on every attempt, with the same error.</div></div>' +
    '<span class="attn-age">' + age + '</span><div class="attn-actions">' + actions.map((c) => '<button type="button" class="' + c + '">Action</button>').join('') + '</div></div>').join('') + '</div></section>';

for (const width of [375, 1440]) {
    test(`the Needs attention panel fits ${width}px with 44px actions and a 132px pill column`, async () => {
        const page = await open('/', width, ATTN_ROWS);
        const m = await page.evaluate(() => ({
            doc: document.documentElement.scrollWidth, win: window.innerWidth,
            panel: document.getElementById('attn').scrollWidth, panelBox: document.getElementById('attn').clientWidth,
            heights: [...document.querySelectorAll('.attn-actions button')].map((b) => b.getBoundingClientRect().height),
            pill: document.querySelector('.attn-pill').getBoundingClientRect().width,
        }));
        assert.equal(m.doc, m.win, 'the page overflows');
        assert.equal(m.panel, m.panelBox, 'the panel scrolls sideways');
        assert.ok(m.heights.length > 0 && m.heights.every((h) => h >= 44), 'actions are 44px tall: ' + m.heights);
        if (width >= 900) assert.equal(m.pill, 132);
        await page.keyboard.press('Tab');
        await page.focus('.attn-actions button');
        assert.equal(await page.evaluate(() => getComputedStyle(document.activeElement).outlineStyle), 'solid');
        await page.close();
    });
}

// Markup of the project page's Modules table, as templates/project_modules.html renders it.
const FLOWS = ['list-tasks', 'claim-task', 'close-task', 'release-task', 'create-task', 'update-task'];
const MODULES_TABLE = '<section class="panel" id="pm" aria-label="Modules"><div role="table" aria-label="Modules">' +
    '<div role="row" class="row pm-row pm-head"><span>Module</span><span>Provides these workflows</span><span>Bound</span><span>Requires</span></div>' +
    ['beads-tasks', 'github-tasks'].map((m) => '<div role="rowgroup" class="pm-group"><div role="row" class="row pm-row">' +
        '<span class="pm-module"><b>' + m + '</b><span class="pm-desc">Tasks kept in a tracker</span></span>' +
        '<span class="pm-chips">' + FLOWS.map((f) => '<a class="btn pm-chip" href="/x">' + f + '</a>').join('') + '</span>' +
        '<span><span class="pill pm-bound p-ok">All 6 bound</span></span><span class="mono pm-requires">bd · jq</span></div></div>').join('') +
    '</div></section>';

for (const width of [375, 1440]) {
    test(`the Modules table scrolls inside its panel at ${width}px and the page does not overflow`, async () => {
        const page = await open('/', width, MODULES_TABLE);
        const m = await page.evaluate(() => ({
            doc: document.documentElement.scrollWidth, win: window.innerWidth,
            panel: document.getElementById('pm').scrollWidth, panelBox: document.getElementById('pm').clientWidth,
        }));
        assert.equal(m.doc, m.win, 'the page overflows');
        if (width < 800) assert.ok(m.panel > m.panelBox, 'the table scrolls inside its panel');
        else assert.equal(m.panel, m.panelBox, 'the table fits the panel');
        await page.close();
    });
}

// The Trends lower sections' markup, as templates/trends.html renders it: the
// step table and one of each kind of card.
const TRENDS_LOWER = '<section><div class="panel trends-steps" id="steps">' +
    '<div class="row step-row"><span class="mono">implement</span><span class="num">6m 40s</span><span><svg class="spark" width="110" height="24"></svg></span><span><span class="pill p-mute">no clear change</span></span><span class="num">4%</span><span class="num">52k</span></div></div></section>' +
    '<section><div class="metrics">' + ['4.2 of 5, at the limit 61% of the time', '91%', '2.4'].map((r) =>
        '<article class="metric"><p class="metric-reading">' + r + '</p><svg class="metric-chart" viewBox="0 0 300 90" preserveAspectRatio="none"></svg></article>').join('') + '</div></section>';

for (const width of [375, 1440]) {
    test(`the Trends lower sections fit ${width}px: the step table scrolls in its panel, charts are 90px`, async () => {
        const page = await open('/trends', width, TRENDS_LOWER);
        const m = await page.evaluate(() => ({
            doc: document.documentElement.scrollWidth, win: window.innerWidth,
            table: document.getElementById('steps').scrollWidth, box: document.getElementById('steps').clientWidth,
            charts: [...document.querySelectorAll('.metric-chart')].map((c) => c.getBoundingClientRect().height),
        }));
        assert.equal(m.doc, m.win, 'the page overflows');
        if (width < 760) assert.ok(m.table > m.box, 'the step table scrolls inside its panel');
        else assert.equal(m.table, m.box);
        assert.deepEqual(m.charts, [90, 90, 90]);
        await page.close();
    });
}

test('pages load nothing from another host', async () => {
    assert.deepEqual([...requested], ['localhost']);
});

test('Status engine strip: 9 focusable link widgets, a focus ring, Disk warn, no overflow at 375 and 1440', async () => {
    for (const width of [375, 1440]) {
        const page = await open('/', width);
        const m = await page.evaluate(() => {
            const ws = [...document.querySelectorAll('.strip a')];
            const disk = document.querySelector('[data-widget="disk"]');
            const cpu = document.querySelector('[data-widget="cpu"]');
            return {
                n: ws.length, labels: ws.every((a) => a.getAttribute('aria-label')),
                disk: getComputedStyle(disk).color, cpu: getComputedStyle(cpu).color,
                doc: document.documentElement.scrollWidth, win: window.innerWidth,
                pickers: document.querySelectorAll('.rd-pickers select').length,
                tall: ws.every((a) => a.getBoundingClientRect().height >= 44),
            };
        });
        assert.equal(m.n, 9);
        assert.ok(m.labels && m.tall);
        assert.equal(m.disk, 'rgb(233, 184, 119)', 'Disk is warn coloured');
        assert.notEqual(m.cpu, m.disk);
        assert.equal(m.doc, m.win, 'page overflows at ' + width);
        assert.equal(m.pickers, 2);
        // Tab past the nav and the pickers to the first widget.
        const seen = [];
        for (let i = 0; i < 12; i++) {
            await page.keyboard.press('Tab');
            const f = await page.evaluate(() => ({ w: document.activeElement.dataset.widget, o: getComputedStyle(document.activeElement).outlineStyle }));
            if (f.w) { assert.equal(f.o, 'solid'); seen.push(f.w); }
        }
        assert.equal(seen.length, 9, 'every widget takes focus: ' + seen);
        await page.close();
    }
});
