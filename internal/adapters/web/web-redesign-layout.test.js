// Layout regression test for the redesign pages (templates/header.html,
// templates/placeholder.html, and the ".rd" section of static/style.css):
// no page-level horizontal overflow from 375px to 1440px, a visible focus ring
// on Tab, nav items at least 44px tall, wide tables scrolling inside their
// panel, the shared classes working, and the console's controls keeping their
// sizes. A real browser is required: these are rendered results. The pages
// are built from the real templates and served with the real stylesheet and
// fonts from a route-mocked backend (no Go server, nothing leaves localhost).
//
// Requires `npx playwright install chromium` (and, on a bare Linux host, the
// system libraries Chromium depends on). Not part of `npm test`; run with
// `npm run test:e2e` or `node --test web-redesign-layout.test.js`.
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const read = (p) => fs.readFileSync(path.join(__dirname, p));
const LAYOUT = read('templates/layout.html').toString();
const HEADER = read('templates/header.html').toString();
const PLACEHOLDER = read('templates/placeholder.html').toString();
const CONSOLE = read('templates/console.html').toString();

const body = (src, name) => src.slice(src.indexOf('{{define "' + name + '"}}') + name.length + 12, src.lastIndexOf('{{end}}'));

// Expands the few template actions these templates use, for page `title`.
function pageHTML(title, extraMain) {
    const header = body(HEADER, 'header').replace(/\{\{if eq \.Title "(\w+)"\}\}(.*?)\{\{end\}\}/g,
        (_, t, attr) => (t === title ? attr : ''));
    const content = body(PLACEHOLDER, 'content')
        .replace(/\{\{\/\*.*?\*\/\}\}/g, '')
        .replace('{{template "header" .}}', header)
        .replace(/\{\{\.Title\}\}/g, title)
        .replace('</main>', (extraMain || '') + '</main>');
    return layout(title, content, '');
}

function consoleHTML() {
    const content = body(CONSOLE, 'content')
        .slice(0, CONSOLE.indexOf('{{define "scripts"}}'))
        .replace('{{.ProjectSlug}}', 'rocket').replace('{{.TaskID}}', '').replace('{{clocheVersion}}', 'test');
    return layout('rocket', content.replace(/\{\{end\}\}\s*$/, ''), '<script src="/static/console-tabs.js"></script><script src="/static/console.js"></script>');
}

function layout(title, content, scripts) {
    return LAYOUT.replace('{{define "layout"}}', '').replace(/\{\{end\}\}\s*$/, '')
        .replace('{{.Title}}', title)
        .replace('{{block "content" .}}{{end}}', content)
        .replace('{{block "scripts" .}}{{end}}', scripts);
}

const PAGES = { '/': 'Status', '/trends': 'Trends', '/system': 'System' };
const requested = new Set();

async function mock(page, extraMain) {
    await page.route('**/*', (route) => {
        const url = new URL(route.request().url());
        requested.add(url.host);
        const p = url.pathname;
        if (PAGES[p]) return route.fulfill({ contentType: 'text/html', body: pageHTML(PAGES[p], extraMain) });
        if (p === '/rocket') return route.fulfill({ contentType: 'text/html', body: consoleHTML() });
        if (p.startsWith('/static/')) {
            const types = { '.css': 'text/css', '.js': 'application/javascript', '.woff2': 'font/woff2', '.svg': 'image/svg+xml' };
            return route.fulfill({ contentType: types[path.extname(p)], body: read(p.slice(1)) });
        }
        return route.fulfill({ status: 200, contentType: 'application/json', body: '[]' });
    });
}

let browser;
test.before(async () => { browser = await chromium.launch(); });
test.after(async () => { await browser.close(); });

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

test('the console has no redesign header and keeps its control sizes', async () => {
    const page = await open('/rocket', 1280);
    assert.equal(await page.$('.rd-header'), null);
    assert.equal(await page.$('a[href="/trends"]'), null);
    const box = await page.$eval('.btn', (e) => { const r = e.getBoundingClientRect(), s = getComputedStyle(e); return { h: r.height, font: s.fontFamily, bg: s.backgroundColor }; }).catch(() => null);
    if (box) {
        assert.ok(box.h < 44, 'console .btn is ' + box.h + 'px');
        assert.match(box.font, /Plex Mono/);
    }
    assert.equal(await page.evaluate(() => getComputedStyle(document.body).backgroundColor), 'rgb(15, 20, 18)');
    await page.close();
});

test('pages load nothing from another host', async () => {
    assert.deepEqual([...requested], ['localhost']);
});
