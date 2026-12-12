// Layout test for the project Tasks tab (templates/project_head.html,
// project_tasks.html, task_sections.html and the ".rd" section of
// static/style.css): in the ready, loading, empty, running-empty and error
// states there is no page-level horizontal overflow at 375px and 1440px, and the
// buttons, tabs and repo sub-tabs are at least 44px tall and wide. The pages are
// fixtures written to match what those templates render, served with the real
// stylesheet and fonts from a route-mocked backend (no Go server, nothing
// leaves localhost). The page scripts are not loaded, so a state stays put.
//
// Needs `npx playwright install chromium`. Without the playwright package or a
// Chromium it SKIPS instead of failing, so `node --test` works in the dev
// container. Not part of `npm test`; run with `npm run test:e2e`.
'use strict';

const test = require('node:test');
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

const read = (p) => fs.readFileSync(path.join(__dirname, p));
const LAYOUT = read('templates/layout.html').toString();
const HEADER = read('templates/header.html').toString();

const STATES = ['ready', 'loading', 'empty', 'running-empty', 'error'];
const WIDTHS = [375, 1440];

function layout(title, content) {
    return LAYOUT.replace('{{define "layout"}}', '').replace(/\{\{end\}\}\s*$/, '')
        .replace('{{.Title}}', title)
        .replace('{{block "content" .}}{{end}}', content)
        .replace('{{block "scripts" .}}{{end}}', '');
}

// The site header as templates/header.html renders it on a project page (no
// pickers, no current nav item).
const SITE_HEADER = HEADER.slice(HEADER.indexOf('{{define "header"}}') + 18, HEADER.lastIndexOf('{{end}}'))
    .replace(/\{\{\/\*.*?\*\/\}\}/g, '')
    .replace(/\{\{if \.HeaderPickers\}\}.*?\{\{end\}\}\s*<\/header>/s, '</header>')
    .replace(/\{\{if eq \.Title "\w+"\}\}.*?\{\{end\}\}/g, '');

const PROJECT_HEAD = '<div class="rd pp-top">' + SITE_HEADER +
    '<div class="pp-head"><nav class="crumbs" aria-label="Breadcrumb"><a href="/system">System</a> <span aria-hidden="true">/</span> <a href="/cloche" aria-current="page">cloche</a></nav>' +
    '<div class="pp-title"><h1>cloche</h1><span class="pill p-ok" id="pp-loop-pill"><span class="sr-only">Loop </span>Running</span>' +
    '<form method="post" action="/system/projects/cloche/loop" id="pp-loop-form"><button type="submit" class="btn" id="pp-loop-button">Stop loop</button></form>' +
    '<button type="button" class="btn pp-remove" id="pp-remove" aria-haspopup="dialog">Remove project</button></div>' +
    '<p class="mono pp-dir">/home/agent/workspace/repos/a-rather-long-project-directory-name/cloche</p>' +
    '<p class="pp-error" id="pp-error" role="alert" hidden></p>' +
    '<nav class="pp-tabs" aria-label="Project"><a href="/cloche" aria-current="page">Tasks <span class="pp-count">6</span></a>' +
    '<a href="/cloche/workflows">Workflows <span class="pp-count">4</span></a><a href="/cloche/modules">Modules <span class="pp-count">2</span></a></nav>' +
    '</div></div>';

const REPO_TABS = '<nav class="pp-repotabs" aria-label="Repositories"><a href="/cloche" aria-current="page">All</a><a href="/cloche/api">api</a><a href="/cloche/web">web</a></nav>';

const section = (title, id, count, body) =>
    `<section aria-labelledby="${id}"><h2 id="${id}" class="sec-title">${title} <span class="sec-count">${count}</span></h2>${body}</section>`;

const ATTENTION = section('Needs attention', 'attn-title', 1, '<div class="panel" id="attention">' +
    '<div class="row attn-row" data-kind="failed"><span class="attn-pill"><span class="pill p-bad">Failed 3 times</span></span>' +
    '<div class="attn-main"><a class="attn-title" href="/cloche/cloche-usjb">Intent A/B: bonsai executor wrapper (agent_command CLI) with a long title</a>' +
    '<div class="attn-reason">cloche-usjb · Failed at develop &gt; test on every attempt, with the same error.</div></div>' +
    '<span class="attn-age">22m ago</span><div class="attn-actions"><button type="button" class="btn">Retry</button><button type="button" class="btn">Dismiss</button></div></div></div>');

const RUNNING = section('Running', 'running-title', '1 of 5 slots', '<div class="panel status-running">' +
    '<div class="row status-row status-head" role="presentation"><span>Task</span><span>Workflow</span><span>Progress</span><span>Current step</span><span>In step</span><span>Attempt</span><span class="num">Tokens</span><span></span></div>' +
    '<div class="row status-row"><span class="status-task"><a class="status-title" href="/cloche/cloche-wssh">Playwright layout test for the project Tasks tab</a><span class="mono status-sub">cloche-wssh</span></span>' +
    '<span>dev</span><span class="status-progress"><span class="segs" role="img" tabindex="0" aria-label="2 of 5 steps"><span class="seg seg-done"></span><span class="seg seg-done"></span><span class="seg seg-run"></span></span><span class="status-sub">2 of 5</span></span>' +
    '<span class="mono">implement</span><span class="mono">4m 12s</span><span><span class="pill p-ok" tabindex="0">1 of 3</span></span><span class="num">52k</span>' +
    '<span><button type="button" class="btn" aria-label="Cancel run cloche-wssh">Cancel</button></span></div></div>');

const RUNNING_EMPTY = section('Running', 'running-title', 'nothing running', '<div class="panel status-empty">' +
    '<p><strong>Nothing running</strong></p><p>The loop is stopped</p>' +
    '<form method="post" action="/system/projects/cloche/loop"><button type="submit" class="btn">Start loop</button></form></div>');

const RECENT = '<section class="rd-recent" aria-labelledby="recent-title"><div class="rd-recent-head"><h2 id="recent-title">Recent <span class="rd-count">3</span></h2>' +
    '<p class="rd-recent-summary">2 passed, 1 failed</p><div class="rd-recent-toggle" role="group" aria-label="Filter recent runs">' +
    '<button type="button" class="btn" aria-pressed="true">All</button><button type="button" class="btn" aria-pressed="false">Failed only</button></div></div>' +
    '<div class="panel"><div class="rd-recent-table" role="table" aria-label="Recent runs"><div class="row rd-recent-row rd-recent-colhead" role="row">' +
    ['Task', 'Workflow', 'Outcome', 'Attempts', 'Duration', 'Tokens', 'Finished'].map((h) => `<span role="columnheader">${h}</span>`).join('') + '</div></div>' +
    '<div class="rd-recent-foot"><button type="button" class="btn">Load earlier</button></div></div></section>';

const SKELETON = ['Needs attention', 'Running', 'Recent'].map((t) =>
    `<section aria-label="${t}" class="tasks-skeleton"><h2 class="sec-title">${t}</h2><div class="panel" aria-hidden="true">` +
    '<div class="row skeleton-row"><span class="skeleton-bar"></span></div>'.repeat(3) + '</div></section>').join('');

const STATE_BODY = {
    ready: ATTENTION + RUNNING + RECENT,
    loading: '<p class="sr-only" role="status">Loading tasks…</p>' + SKELETON,
    empty: '<div class="panel status-empty"><p><strong>No tasks yet</strong></p><p>Open Workflows to see what a loop would pick up.</p><p><a class="btn" href="/cloche/workflows">Open Workflows</a></p></div>',
    'running-empty': ATTENTION + RUNNING_EMPTY + RECENT,
    error: '<div class="panel status-empty" role="alert"><p><strong>Could not load tasks</strong></p><p><a class="btn" id="tasks-retry" href="/cloche">Try again</a></p></div>',
};

function pageHTML(state) {
    return layout('cloche', '<div class="rd-page">' + PROJECT_HEAD + '<div class="rd"><main class="rd-main">' + REPO_TABS +
        `<div id="tasks-live" data-state="${state === 'running-empty' ? 'ready' : state}">${STATE_BODY[state]}</div></main></div></div>`);
}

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
    const why = skipReason || launchError;
    if (why) t.skip(why);
    return !why;
};

async function open(state, width) {
    const page = await browser.newPage({ viewport: { width, height: 800 } });
    await mock(page, state);
    await page.goto('http://localhost/cloche');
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
    assert.deepEqual([...requested], ['localhost']);
});
